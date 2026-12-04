package installer

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/asteby/metacore-kernel/bundle"
	"github.com/asteby/metacore-kernel/dynamic"
	"github.com/asteby/metacore-kernel/manifest"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestInstallerSeparatedSchemaPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL required")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("PostgreSQL URL required")
	}
	open := func(dsn string) *gorm.DB {
		t.Helper()
		db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard, PrepareStmt: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s, _ := db.DB(); s.Close() })
		return db
	}
	admin := open(dsn)
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	name, role, password := "installer_split_"+suffix, "installer_runtime_"+suffix, uuid.NewString()
	exec := func(db *gorm.DB, q string) {
		t.Helper()
		if err := db.Exec(q).Error; err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(admin, "CREATE ROLE "+role+" LOGIN PASSWORD '"+password+"'")
	t.Cleanup(func() {
		if err := admin.Exec("DROP ROLE " + role).Error; err != nil {
			t.Error(err)
		}
	})
	exec(admin, "CREATE DATABASE "+name)
	t.Cleanup(func() {
		if err := admin.Exec("DROP DATABASE " + name + " WITH (FORCE)").Error; err != nil {
			t.Error(err)
		}
	})
	u.Path = "/" + name
	owner := open(u.String())
	runtimeURL := *u
	runtimeURL.User = url.UserPassword(role, password)
	runtime := open(runtimeURL.String())
	exec(owner, "ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO "+role)
	exec(owner, "ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO "+role)
	ctx := context.Background()
	inst := freshInstaller(runtime)
	if err := inst.WithSchemaDB(ctx, runtime); err == nil {
		t.Fatal("same pool accepted")
	}
	otherOwner := open(u.String())
	if err := validateSchemaDB(ctx, owner, otherOwner); err == nil {
		t.Fatal("same privileged login accepted")
	}
	wrongURL := runtimeURL
	wrongURL.Path = "/postgres"
	if err := validateSchemaDB(ctx, open(wrongURL.String()), owner); err == nil {
		t.Fatal("different database accepted")
	}
	masked := open(u.String())
	maskedSQL, err := masked.DB()
	if err != nil {
		t.Fatal(err)
	}
	maskedSQL.SetMaxOpenConns(1)
	exec(masked, "SET ROLE "+role)
	if err := validateSchemaDB(ctx, masked, owner); err == nil {
		t.Fatal("privileged login hidden by SET ROLE accepted")
	}
	exec(masked, "RESET ROLE")
	differentPath := open(u.String())
	pathSQL, err := differentPath.DB()
	if err != nil {
		t.Fatal(err)
	}
	pathSQL.SetMaxOpenConns(1)
	exec(differentPath, "SET search_path TO pg_catalog, public")
	if err := validateSchemaDB(ctx, runtime, differentPath); err == nil {
		t.Fatal("different search_path accepted")
	}
	if err := inst.WithSchemaDB(ctx, owner); err != nil {
		t.Fatal(err)
	}
	var schemaRole string
	if err := owner.Raw("SELECT current_user").Scan(&schemaRole).Error; err != nil {
		t.Fatal(err)
	}
	if err := runtime.Exec(`CREATE TABLE public.runtime_forbidden (id int)`).Error; err == nil {
		t.Fatal("runtime can create tables")
	}
	table, key := "split_model_"+suffix, "split"+suffix
	m := manifest.Manifest{Key: key, Name: key, Description: "x", Category: "utility", Version: "1.0.0", ModelDefinitions: []manifest.ModelDefinition{{ModelKey: "Move", TableName: table, Columns: []manifest.ColumnDef{{Name: "qty", Type: "int"}, {Name: "seq", Type: "int"}}}}}
	m.I18n = map[string]map[string]string{"es": {"label": "Etiqueta"}}
	var materializerRole string
	inst.WithModelMaterializer(func(db *gorm.DB, m manifest.Manifest) error {
		if err := db.Raw("SELECT current_user").Scan(&materializerRole).Error; err != nil {
			return err
		}
		return hostMaterializer(db, m)
	})
	first := dynamic.File{Version: "001_alter", SQL: `ALTER TABLE public.` + table + ` ADD COLUMN extra_id uuid`}
	org := uuid.New()
	if _, _, err := inst.Install(org, &bundle.Bundle{Manifest: m, Migrations: []dynamic.File{first}}); err != nil {
		t.Fatalf("install: %v", err)
	}
	if materializerRole != schemaRole {
		t.Fatalf("materializer ran as %s, want %s", materializerRole, schemaRole)
	}
	if !owner.Migrator().HasTable("metacore_addon_i18n") {
		t.Fatal("i18n schema was not initialized on schema pool")
	}
	var translations int64
	if err := runtime.Table("metacore_addon_i18n").Where("addon_key=? AND lang=? AND key=?", key, "es", "label").Count(&translations).Error; err != nil || translations != 1 {
		t.Fatalf("runtime i18n write missing: %d %v", translations, err)
	}
	if !owner.Migrator().HasColumn(table, "extra_id") {
		t.Fatal("migration missing")
	}
	if err := runtime.Exec(`ALTER TABLE public.` + table + ` ADD COLUMN bypass integer`).Error; err == nil {
		t.Fatal("runtime altered owner table")
	}
	upgrade := m
	upgrade.Version = "1.1.0"
	broken := dynamic.File{Version: "002_fail", SQL: `ALTER TABLE public.` + table + ` ADD COLUMN should_rollback int; SELECT * FROM no_such_install_relation;`}
	if _, err := inst.Upgrade(ctx, org, &bundle.Bundle{Manifest: upgrade, Migrations: []dynamic.File{first, broken}}); err == nil {
		t.Fatal("broken upgrade accepted")
	}
	if owner.Migrator().HasColumn(table, "should_rollback") {
		t.Fatal("upgrade dry run left DDL")
	}
	var saved Installation
	if err := runtime.Where("organization_id=? AND addon_key=?", org, key).Take(&saved).Error; err != nil || saved.Version != "1.0.0" {
		t.Fatalf("old installation changed: %s %v", saved.Version, err)
	}
	second := dynamic.File{Version: "002_good", SQL: `ALTER TABLE public.` + table + ` ADD COLUMN final_value integer`}
	if _, err := inst.Upgrade(ctx, org, &bundle.Bundle{Manifest: upgrade, Migrations: []dynamic.File{first, second}}); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if !owner.Migrator().HasColumn(table, "final_value") {
		t.Fatal("upgrade DDL missing")
	}
	// Install intentionally keeps its existing per-migration commit and
	// compensation contract: a later failure does not erase earlier DDL.
	failTable, failKey := "split_fail_"+suffix, "splitfail"+suffix
	failedManifest := m
	failedManifest.Key, failedManifest.Name = failKey, failKey
	failedManifest.ModelDefinitions = []manifest.ModelDefinition{{ModelKey: "Move", TableName: failTable, Columns: []manifest.ColumnDef{{Name: "qty", Type: "int"}, {Name: "seq", Type: "int"}}}}
	committed := dynamic.File{Version: "001_committed", SQL: `ALTER TABLE public.` + failTable + ` ADD COLUMN retained integer`}
	bad := dynamic.File{Version: "002_bad", SQL: `SELECT * FROM nonexistent_install_relation`}
	if _, _, err := inst.Install(uuid.New(), &bundle.Bundle{Manifest: failedManifest, Migrations: []dynamic.File{committed, bad}}); err == nil {
		t.Fatal("failed install accepted")
	}
	if !owner.Migrator().HasColumn(failTable, "retained") {
		t.Fatal("existing per-migration commit behavior changed")
	}
	var ledger int64
	if err := owner.Table("public.metacore_addon_migrations").Where("addon_key=? AND version=?", failKey, "001_committed").Count(&ledger).Error; err != nil || ledger != 1 {
		t.Fatalf("first committed migration missing: %d %v", ledger, err)
	}
	exec(admin, "GRANT "+schemaRole+" TO "+role)
	if _, _, err := inst.Install(uuid.New(), &bundle.Bundle{Manifest: m}); err == nil {
		t.Fatal("later privileged membership accepted")
	}
	exec(admin, "REVOKE "+schemaRole+" FROM "+role)
}
