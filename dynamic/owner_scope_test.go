package dynamic

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/asteby/metacore-kernel/manifest"
	"github.com/asteby/metacore-kernel/metadata"
	"github.com/asteby/metacore-kernel/modelbase"
)

func tenantCtx(write uuid.UUID, read ...uuid.UUID) context.Context {
	return WithOwnerScope(context.Background(), OwnerScope{Mode: OwnerModeTenant, Write: write, Read: read, Revision: 7})
}

// ---------------------------------------------------------------------------
// Portador de contexto
// ---------------------------------------------------------------------------

func TestOwnerScopeContext(t *testing.T) {
	if _, ok := OwnerScopeFromContext(context.Background()); ok {
		t.Fatal("sin WithOwnerScope no debe haber alcance")
	}
	if _, ok := OwnerScopeFromContext(nil); ok { //nolint:staticcheck // nil ctx tolerado a propósito
		t.Fatal("ctx nil no debe haber alcance")
	}
	a := uuid.New()
	got, ok := OwnerScopeFromContext(tenantCtx(a, a))
	if !ok || !got.Active() || got.Write != a || got.Revision != 7 || len(got.Read) != 1 {
		t.Fatalf("alcance = %+v, ok = %v", got, ok)
	}
	for _, mode := range []OwnerMode{"", OwnerModeLegacy} {
		if (OwnerScope{Mode: mode}).Active() {
			t.Fatalf("modo %q no debe estar activo", mode)
		}
	}
}

// ---------------------------------------------------------------------------
// OwnerScoper (SQL contra sqlmock, como los tests de mercado)
// ---------------------------------------------------------------------------

const ownerSchemaLookup = "SELECT data_type FROM information_schema.columns"

func ownerType(typ string) *sqlmock.Rows {
	r := sqlmock.NewRows([]string{"data_type"})
	if typ != "" {
		r.AddRow(typ)
	}
	return r
}

func TestOwnerScoper_TenantFiltersByReadSet(t *testing.T) {
	db, mock := marketAccessDB(t)
	org, a, b := uuid.New(), uuid.New(), uuid.New()
	u := &fakeUser{orgID: org}
	// Duplicado y uuid.Nil se descartan.
	ctx := tenantCtx(a, a, b, a, uuid.Nil)

	mock.ExpectQuery(ownerSchemaLookup).WithArgs("products", ColDataOwnerID).WillReturnRows(ownerType("uuid"))
	mock.ExpectQuery(`organization_id = \$1 AND "products"\."data_owner_id" IN \(\$2,\$3\)`).
		WithArgs(org.String(), a.String(), b.String()).WillReturnRows(sqlmock.NewRows([]string{"id"}))

	if err := (OwnerScoper{}).ScopeQuery(db.WithContext(ctx).Table("products"), u).Find(&[]map[string]any{}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestOwnerScoper_SchemaQualifiedTable(t *testing.T) {
	db, mock := marketAccessDB(t)
	a := uuid.New()
	// La columna se busca en el ESQUEMA de la tabla (no en current_schema()): si no, una tabla de addon parecería «sin dueño».
	mock.ExpectQuery(ownerSchemaLookup).WithArgs("s", "products", ColDataOwnerID).WillReturnRows(ownerType("uuid"))
	mock.ExpectQuery(`"s"\."products"\."data_owner_id" IN \(\$2\)`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	ctx := tenantCtx(a, a)
	if err := (OwnerScoper{}).ScopeQuery(db.WithContext(ctx).Table("s.products"), &fakeUser{orgID: uuid.New()}).Find(&[]map[string]any{}).Error; err != nil {
		t.Fatal(err)
	}
}

// Modo tenant sin dueños legibles: 1 = 0 (falla CERRADO), nunca «todo».
func TestOwnerScoper_TenantEmptyReadFailsClosed(t *testing.T) {
	for name, read := range map[string][]uuid.UUID{"vacío": nil, "solo uuid.Nil": {uuid.Nil}} {
		t.Run(name, func(t *testing.T) {
			db, mock := marketAccessDB(t)
			mock.ExpectQuery(ownerSchemaLookup).WithArgs("products", ColDataOwnerID).WillReturnRows(ownerType("uuid"))
			mock.ExpectQuery(`organization_id = \$1 AND 1 = 0`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
			ctx := tenantCtx(uuid.New(), read...)
			if err := (OwnerScoper{}).ScopeQuery(db.WithContext(ctx).Table("products"), &fakeUser{orgID: uuid.New()}).Find(&[]map[string]any{}).Error; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Legacy y «sin alcance» (sin Require) son no-op TOTAL: ni siquiera consultan el esquema.
func TestOwnerScoper_LegacyAndAbsentAreNoop(t *testing.T) {
	for name, ctx := range map[string]context.Context{
		"sin alcance":    context.Background(),
		"legacy":         WithOwnerScope(context.Background(), OwnerScope{Mode: OwnerModeLegacy}),
		"modo vacío":     WithOwnerScope(context.Background(), OwnerScope{}),
		"legacy+Read":    WithOwnerScope(context.Background(), OwnerScope{Mode: OwnerModeLegacy, Read: []uuid.UUID{uuid.New()}}),
		"legacy+Require": WithOwnerScope(context.Background(), OwnerScope{Mode: OwnerModeLegacy}),
	} {
		t.Run(name, func(t *testing.T) {
			db, mock := marketAccessDB(t)
			mock.ExpectQuery(`^SELECT \* FROM "products" WHERE organization_id = \$1$`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
			s := OwnerScoper{Require: strings.HasSuffix(name, "Require")}
			if err := s.ScopeQuery(db.WithContext(ctx).Table("products"), &fakeUser{orgID: uuid.New()}).Find(&[]map[string]any{}).Error; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// RequireOwner: sin alcance en el contexto no se ve ninguna fila con dueño.
func TestOwnerScoper_RequireWithoutScopeIsEmpty(t *testing.T) {
	db, mock := marketAccessDB(t)
	mock.ExpectQuery(ownerSchemaLookup).WithArgs("products", ColDataOwnerID).WillReturnRows(ownerType("uuid"))
	mock.ExpectQuery(`organization_id = \$1 AND 1 = 0`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	if err := (OwnerScoper{Require: true}).ScopeQuery(db.WithContext(context.Background()).Table("products"), &fakeUser{orgID: uuid.New()}).Find(&[]map[string]any{}).Error; err != nil {
		t.Fatal(err)
	}
}

// Una tabla sin data_owner_id (scope: group, tabla del host) no tiene dueño que filtrar, ni con Require.
func TestOwnerScoper_TableWithoutOwnerColumnIsUnfiltered(t *testing.T) {
	for name, s := range map[string]OwnerScoper{"tenant": {}, "require": {Require: true}} {
		t.Run(name, func(t *testing.T) {
			db, mock := marketAccessDB(t)
			mock.ExpectQuery(ownerSchemaLookup).WithArgs("groups", ColDataOwnerID).WillReturnRows(ownerType(""))
			mock.ExpectQuery(`^SELECT \* FROM "groups" WHERE organization_id = \$1$`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
			ctx := tenantCtx(uuid.New(), uuid.New())
			if name == "require" {
				ctx = context.Background()
			}
			if err := s.ScopeQuery(db.WithContext(ctx).Table("groups"), &fakeUser{orgID: uuid.New()}).Find(&[]map[string]any{}).Error; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Ante la duda el filtro falla: tipo inesperado, esquema ilegible o consulta sin tabla.
func TestOwnerScoper_FailsClosedOnDoubt(t *testing.T) {
	t.Run("tipo inesperado", func(t *testing.T) {
		db, mock := marketAccessDB(t)
		mock.ExpectQuery(ownerSchemaLookup).WillReturnRows(ownerType("text"))
		err := (OwnerScoper{}).ScopeQuery(db.WithContext(tenantCtx(uuid.New(), uuid.New())).Table("products"), &fakeUser{orgID: uuid.New()}).Find(&[]map[string]any{}).Error
		if err == nil || !strings.Contains(err.Error(), "must be uuid") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("esquema ilegible", func(t *testing.T) {
		db, mock := marketAccessDB(t)
		want := errors.New("schema unavailable")
		mock.ExpectQuery(ownerSchemaLookup).WillReturnError(want)
		err := (OwnerScoper{}).ScopeQuery(db.WithContext(tenantCtx(uuid.New(), uuid.New())).Table("products"), &fakeUser{orgID: uuid.New()}).Find(&[]map[string]any{}).Error
		if !errors.Is(err, want) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("sin tabla", func(t *testing.T) {
		db, _ := marketAccessDB(t)
		err := (OwnerScoper{}).ScopeQuery(db.WithContext(tenantCtx(uuid.New(), uuid.New())), &fakeUser{orgID: uuid.New()}).Find(&[]map[string]any{}).Error
		if err == nil || !strings.Contains(err.Error(), "cannot resolve the table") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("alias", func(t *testing.T) {
		db, _ := marketAccessDB(t)
		err := (OwnerScoper{}).ScopeQuery(db.WithContext(tenantCtx(uuid.New(), uuid.New())).Table("products p"), &fakeUser{orgID: uuid.New()}).Find(&[]map[string]any{}).Error
		if err == nil || !strings.Contains(err.Error(), "cannot resolve the table") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestApplyOwnerScope_HandWrittenQueries(t *testing.T) {
	a := uuid.New()
	db, mock := marketAccessDB(t)
	base := db.Table("products")
	if ApplyOwnerScope(context.Background(), base, "products", false) != base {
		t.Fatal("sin alcance y sin Require: no-op")
	}
	if ApplyOwnerScope(WithOwnerScope(context.Background(), OwnerScope{Mode: OwnerModeLegacy}), base, "products", true) != base {
		t.Fatal("legacy: no-op incluso con Require")
	}
	mock.ExpectQuery(ownerSchemaLookup).WillReturnRows(ownerType("uuid"))
	mock.ExpectQuery(`"products"\."data_owner_id" IN \(\$1\)`).WithArgs(a.String()).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	if err := ApplyOwnerScope(tenantCtx(a, a), base, "products", false).Find(&[]map[string]any{}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestOwnerScoperComposesAndInjectsOrg(t *testing.T) {
	org := uuid.New()
	in := map[string]any{}
	OwnerScoper{}.InjectOnCreate(in, &fakeUser{orgID: org})
	if in["organization_id"] != org {
		t.Fatalf("InjectOnCreate delega al scoper interno: %v", in)
	}
	if _, ok := in[ColDataOwnerID]; ok {
		t.Fatal("el scoper no estampa el dueño: lo hace Service.Create (tiene el contexto)")
	}
}

// ---------------------------------------------------------------------------
// dynamic.New: solo el host que lo habilita cambia algo
// ---------------------------------------------------------------------------

func newOwnerWiringService(t *testing.T, cfg Config) *Service {
	t.Helper()
	modelbase.Register("test_products", func() modelbase.ModelDefiner { return &TestProduct{} })
	cfg.AllowUnconfiguredPermissions = true
	cfg.DB = &gorm.DB{}
	cfg.Metadata = metadata.New(metadata.Config{CacheTTL: -1})
	return New(cfg)
}

func TestNewWrapsOwnerScoperOnlyWhenEnabled(t *testing.T) {
	// Por omisión: el scoper del host intacto (los tenants actuales no notan nada).
	svc := newOwnerWiringService(t, Config{})
	if _, ok := svc.scope.(OrganizationScoper); !ok || svc.ownerScope || svc.requireOwner {
		t.Fatalf("por omisión no se envuelve: scope=%T owner=%v require=%v", svc.scope, svc.ownerScope, svc.requireOwner)
	}
	// RequireOwner solo no activa nada.
	svc = newOwnerWiringService(t, Config{RequireOwner: true})
	if _, ok := svc.scope.(OrganizationScoper); !ok || svc.ownerScope || svc.requireOwner {
		t.Fatalf("RequireOwner sin Enable no tiene efecto: scope=%T", svc.scope)
	}
	// Habilitado: compone sobre el scoper del host, sea el que sea (incluido el de mercado).
	host := MarketScoper{Inner: OrganizationScoper{}}
	svc = newOwnerWiringService(t, Config{EnableOwnerScope: true, Scoper: host})
	os, ok := svc.scope.(OwnerScoper)
	if !ok || !svc.ownerScope || svc.requireOwner || os.Require {
		t.Fatalf("habilitado: scope=%T", svc.scope)
	}
	if _, ok := os.Inner.(MarketScoper); !ok {
		t.Fatalf("debe envolver el scoper del host, envuelve %T", os.Inner)
	}
	svc = newOwnerWiringService(t, Config{EnableOwnerScope: true, RequireOwner: true})
	if os, ok := svc.scope.(OwnerScoper); !ok || !os.Require || !svc.requireOwner {
		t.Fatalf("RequireOwner con Enable: scope=%T", svc.scope)
	}
}

// ---------------------------------------------------------------------------
// Estampado e inmutabilidad (sin base de datos)
// ---------------------------------------------------------------------------

func ownerInstance(t *testing.T, owned bool) any {
	t.Helper()
	def := auditDef()
	typ, err := BuildStructTypeWithOptions(def, StructOptions{DataOwnerField: owned})
	if err != nil {
		t.Fatal(err)
	}
	return reflect.New(typ).Interface()
}

// stampFor emula lo que hace Service.Create con el cuerpo del cliente: saca data_owner_id (takeOwnerInput) y estampa.
func stampFor(s *Service, ctx context.Context, instance any, in map[string]any) error {
	oi := s.takeOwnerInput(instance, in)
	return s.stampOwner(ctx, "", instance, in, oi)
}

func guardFor(s *Service, ctx context.Context, instance any, before, in map[string]any) error {
	oi := s.takeOwnerInput(instance, in)
	return s.guardOwnerUpdate(ctx, "", instance, before, oi)
}

func TestStampOwner(t *testing.T) {
	a, parent := uuid.New(), uuid.New()
	owned, plain := ownerInstance(t, true), ownerInstance(t, false)
	on := &Service{ownerScope: true}

	t.Run("estampa el Write del alcance", func(t *testing.T) {
		in := map[string]any{"label": "x"}
		if err := stampFor(on, tenantCtx(a, a), owned, in); err != nil || in[ColDataOwnerID] != a.String() {
			t.Fatalf("err=%v in=%v", err, in)
		}
	})
	t.Run("el hijo hereda el dueño del padre, no el Write", func(t *testing.T) {
		in := map[string]any{}
		ctx := withOwnerInherit(tenantCtx(a, a, parent), parent.String())
		if err := stampFor(on, ctx, owned, in); err != nil || in[ColDataOwnerID] != parent.String() {
			t.Fatalf("err=%v in=%v", err, in)
		}
	})
	t.Run("la herencia se puede retirar del contexto", func(t *testing.T) {
		ctx := withOwnerInherit(context.Background(), parent.String())
		if ownerInheritFromContext(clearOwnerInherit(ctx)) != "" {
			t.Fatal("clearOwnerInherit debe vaciar la herencia")
		}
		if ownerInheritFromContext(ctx) != parent.String() {
			t.Fatal("el contexto original no cambia")
		}
	})
	t.Run("rechaza el dueño enviado por el cliente", func(t *testing.T) {
		for _, sent := range []any{uuid.NewString(), a.String(), nil, ""} {
			in := map[string]any{ColDataOwnerID: sent}
			if err := stampFor(on, tenantCtx(a, a), owned, in); !errors.Is(err, ErrOwnerImmutable) || !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("enviado %v: err=%v", sent, err)
			}
		}
	})
	t.Run("sin dueño de escritura no hay alta", func(t *testing.T) {
		err := stampFor(on, tenantCtx(uuid.Nil, a), owned, map[string]any{})
		if !errors.Is(err, ErrOwnerScopeRequired) || !errors.Is(err, ErrForbidden) {
			t.Fatalf("err=%v", err)
		}
	})
	t.Run("legacy y sin alcance: no estampa ni rechaza, pero el campo del cliente se DESCARTA", func(t *testing.T) {
		for name, ctx := range map[string]context.Context{
			"legacy": WithOwnerScope(context.Background(), OwnerScope{Mode: OwnerModeLegacy, Write: a}),
			"sin":    context.Background(),
		} {
			in := map[string]any{ColDataOwnerID: uuid.NewString(), "label": "x"}
			if err := stampFor(on, ctx, owned, in); err != nil {
				t.Fatalf("%s: err=%v", name, err)
			}
			if _, forged := in[ColDataOwnerID]; forged || in["label"] != "x" {
				t.Fatalf("%s: un data_owner_id forjado no puede llegar al INSERT: %v", name, in)
			}
		}
	})
	t.Run("RequireOwner sin alcance rechaza; legacy explícito no", func(t *testing.T) {
		req := &Service{ownerScope: true, requireOwner: true}
		if err := stampFor(req, context.Background(), owned, map[string]any{}); !errors.Is(err, ErrOwnerScopeRequired) {
			t.Fatalf("err=%v", err)
		}
		legacy := WithOwnerScope(context.Background(), OwnerScope{Mode: OwnerModeLegacy})
		if err := stampFor(req, legacy, owned, map[string]any{}); err != nil {
			t.Fatalf("legacy: %v", err)
		}
	})
	t.Run("modelo sin campo de dueño (group): ni estampa ni rechaza ni toca el cuerpo", func(t *testing.T) {
		in := map[string]any{ColDataOwnerID: "x"}
		if err := stampFor(on, tenantCtx(a, a), plain, in); err != nil || in[ColDataOwnerID] != "x" {
			t.Fatalf("err=%v in=%v", err, in)
		}
	})
	t.Run("opción apagada: no-op total (el nombre no es del kernel)", func(t *testing.T) {
		in := map[string]any{ColDataOwnerID: "del-addon"}
		if err := stampFor(&Service{}, tenantCtx(a, a), owned, in); err != nil || in[ColDataOwnerID] != "del-addon" {
			t.Fatalf("err=%v in=%v", err, in)
		}
	})
}

func TestGuardOwnerUpdate(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	owned := ownerInstance(t, true)
	on := &Service{ownerScope: true}
	before := map[string]any{ColDataOwnerID: a.String()}

	in := map[string]any{"label": "x"}
	if err := guardFor(on, tenantCtx(a, a), owned, before, in); err != nil {
		t.Fatalf("sin dueño en el body: %v", err)
	}
	in = map[string]any{ColDataOwnerID: a.String(), "label": "x"}
	if err := guardFor(on, tenantCtx(a, a), owned, before, in); err != nil {
		t.Fatalf("mismo dueño: %v", err)
	}
	if _, still := in[ColDataOwnerID]; still {
		t.Fatal("el dueño igual al guardado se descarta del body (no se reescribe)")
	}
	for _, sent := range []any{b.String(), nil, ""} {
		in = map[string]any{ColDataOwnerID: sent}
		if err := guardFor(on, tenantCtx(a, a), owned, before, in); !errors.Is(err, ErrOwnerImmutable) {
			t.Fatalf("enviado %v: err=%v", sent, err)
		}
	}
	// Legacy / sin alcance: no rechaza, pero el dueño del cliente NO llega al UPDATE.
	legacy := WithOwnerScope(context.Background(), OwnerScope{Mode: OwnerModeLegacy})
	for name, ctx := range map[string]context.Context{"legacy": legacy, "sin": context.Background()} {
		in = map[string]any{ColDataOwnerID: b.String(), "label": "x"}
		if err := guardFor(on, ctx, owned, before, in); err != nil {
			t.Fatalf("%s: err=%v", name, err)
		}
		if _, forged := in[ColDataOwnerID]; forged {
			t.Fatalf("%s: el dueño forjado no puede llegar al UPDATE: %v", name, in)
		}
	}
	// Opción apagada y modelo sin campo: no se toca el cuerpo.
	in = map[string]any{ColDataOwnerID: b.String()}
	if err := guardFor(&Service{}, tenantCtx(a, a), owned, before, in); err != nil || in[ColDataOwnerID] != b.String() {
		t.Fatalf("apagado: err=%v in=%v", err, in)
	}
	if err := guardFor(on, tenantCtx(a, a), ownerInstance(t, false), before, in); err != nil || in[ColDataOwnerID] != b.String() {
		t.Fatalf("sin campo: err=%v in=%v", err, in)
	}
}

func TestOwnerOf(t *testing.T) {
	a := uuid.New().String()
	s := a
	for name, row := range map[string]map[string]any{
		"string": {ColDataOwnerID: a}, "ptr": {ColDataOwnerID: &s},
	} {
		if got := ownerOf(row); got != a {
			t.Errorf("%s: %q", name, got)
		}
	}
	if ownerOf(map[string]any{ColDataOwnerID: nil}) != "" || ownerOf(nil) != "" {
		t.Error("sin dueño = \"\"")
	}
}

// ---------------------------------------------------------------------------
// Columna gestionada + índice (mecanismo de auditoría)
// ---------------------------------------------------------------------------

func ownerDef(scope string) manifest.ModelDefinition {
	d := auditDef()
	d.Scope = scope
	return d
}

func TestToDDL_DataOwnerColumn(t *testing.T) {
	const col = `"data_owner_id" uuid`
	const idx = `"idx_audit_items_org_owner" ON "addon_aud"."audit_items" ("organization_id", "data_owner_id")`
	opts := func(on bool) DDLOptions {
		return DDLOptions{AddonKey: "aud", Isolation: IsolationShared, DataOwnerColumn: on}
	}
	for _, c := range []struct {
		name  string
		def   manifest.ModelDefinition
		on    bool
		wants bool
	}{
		{"opción apagada: DDL idéntico al de antes", ownerDef(""), false, false},
		{"tenant por omisión", ownerDef(""), true, true},
		{"tenant declarado", ownerDef("tenant"), true, true},
		{"merchant (alias heredado)", ownerDef("merchant"), true, true},
		{"group queda fuera", ownerDef("group"), true, false},
		{"market: legado inerte", ownerDef("market"), true, false},
		{"shared: legado inerte", ownerDef("shared"), true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := joined(mustToDDL(t, c.def, opts(c.on)))
			if has := strings.Contains(out, col); has != c.wants {
				t.Fatalf("columna presente=%v, quería %v:\n%s", has, c.wants, out)
			}
			if has := strings.Contains(out, idx); has != c.wants {
				t.Fatalf("índice presente=%v, quería %v:\n%s", has, c.wants, out)
			}
			if strings.Contains(out, "CONCURRENTLY") {
				t.Fatal("CREATE TABLE no necesita CONCURRENTLY")
			}
		})
	}

	t.Run("sin organization_id no hay dueño", func(t *testing.T) {
		d := ownerDef("")
		d.OrgScoped = false
		out := joined(mustToDDL(t, d, DDLOptions{AddonKey: "aud", Isolation: IsolationPerTenant, DataOwnerColumn: true}))
		if strings.Contains(out, col) {
			t.Fatalf("modelo sin organización con data_owner_id:\n%s", out)
		}
	})
	t.Run("vista y extensión 1:1 quedan fuera", func(t *testing.T) {
		ext := ownerDef("")
		ext.Extends = "Other"
		out := joined(mustToDDL(t, ext, DDLOptions{AddonKey: "aud", Isolation: IsolationShared, DataOwnerColumn: true, ResolveModelTarget: func(string) (ModelTarget, bool) { return ModelTarget{}, false }}))
		if strings.Contains(out, col) {
			t.Fatalf("extensión con data_owner_id:\n%s", out)
		}
	})
	t.Run("declarada por el manifiesto: no se duplica pero se indexa", func(t *testing.T) {
		d := ownerDef("")
		d.Columns = append(d.Columns, manifest.ColumnDef{Name: "data_owner_id", Type: "uuid"})
		out := joined(mustToDDL(t, d, opts(true)))
		if n := strings.Count(out, `"data_owner_id" uuid`); n != 1 {
			t.Fatalf("la columna debe aparecer una vez, aparece %d:\n%s", n, out)
		}
		if !strings.Contains(out, idx) {
			t.Fatalf("falta el índice:\n%s", out)
		}
	})
}

func mustToDDL(t *testing.T, def manifest.ModelDefinition, opts DDLOptions) []string {
	t.Helper()
	stmts, err := ToDDL(def, opts)
	if err != nil {
		t.Fatal(err)
	}
	return stmts
}

// Tabla existente: ADD COLUMN aditivo + índice; CONCURRENTLY solo si el host lo pide (fuera de transacción).
func TestAuditColumnsDDL_DataOwnerOnExistingTable(t *testing.T) {
	existing := map[string]struct{}{"organization_id": {}}
	for _, k := range []string{"created_at", "updated_at", "deleted_at", "created_by_id", "updated_by_id", "deleted_by_id"} {
		existing[k] = struct{}{}
	}
	eng := SchemaEngine{}

	if got := joined(eng.AuditColumnsDDL("public", ownerDef(""), existing, DDLOptions{})); strings.Contains(got, "data_owner_id") {
		t.Fatalf("apagado: no debe emitir nada del dueño:\n%s", got)
	}
	got := joined(eng.AuditColumnsDDL("public", ownerDef(""), existing, DDLOptions{DataOwnerColumn: true}))
	if !strings.Contains(got, `ALTER TABLE "public"."audit_items" ADD COLUMN IF NOT EXISTS "data_owner_id" uuid`) ||
		!strings.Contains(got, `CREATE INDEX IF NOT EXISTS "idx_audit_items_org_owner" ON "public"."audit_items" ("organization_id", "data_owner_id")`) {
		t.Fatalf("aditivo e idempotente:\n%s", got)
	}
	if strings.Contains(got, "NOT NULL") && strings.Contains(got, `"data_owner_id" uuid NOT NULL`) {
		t.Fatal("la columna es NULL (sin relleno forzado)")
	}
	got = joined(eng.AuditColumnsDDL("public", ownerDef(""), existing, DDLOptions{DataOwnerColumn: true, ConcurrentOwnerIndex: true}))
	if !strings.Contains(got, `CREATE INDEX CONCURRENTLY IF NOT EXISTS "idx_audit_items_org_owner"`) {
		t.Fatalf("tabla poblada: índice sin bloqueo:\n%s", got)
	}
	// Ya al día: ningún ALTER.
	existing["data_owner_id"] = struct{}{}
	for _, s := range eng.AuditColumnsDDL("public", ownerDef(""), existing, DDLOptions{DataOwnerColumn: true}) {
		if strings.HasPrefix(s, "ALTER") {
			t.Fatalf("tabla al día no emite ALTER: %s", s)
		}
	}
	// group: nada.
	if got := joined(eng.AuditColumnsDDL("public", ownerDef("group"), map[string]struct{}{"organization_id": {}}, DDLOptions{DataOwnerColumn: true})); strings.Contains(got, "data_owner_id") {
		t.Fatalf("group no lleva dueño:\n%s", got)
	}
}

func TestBuildStructType_DataOwnerField(t *testing.T) {
	has := func(def manifest.ModelDefinition, o StructOptions) bool {
		typ, err := BuildStructTypeWithOptions(def, o)
		if err != nil {
			t.Fatal(err)
		}
		_, ok := typ.FieldByName("DataOwnerID")
		return ok
	}
	if has(ownerDef(""), StructOptions{}) {
		t.Fatal("sin la opción del host el struct es el de siempre")
	}
	if !has(ownerDef(""), StructOptions{DataOwnerField: true}) {
		t.Fatal("tenant por omisión con la opción: debe tener DataOwnerID")
	}
	if has(ownerDef("group"), StructOptions{DataOwnerField: true}) {
		t.Fatal("group queda fuera")
	}
	if has(ownerDef("market"), StructOptions{DataOwnerField: true}) || has(ownerDef("shared"), StructOptions{DataOwnerField: true}) {
		t.Fatal("market/shared son legado inerte")
	}
	noOrg := ownerDef("")
	noOrg.OrgScoped = false
	if has(noOrg, StructOptions{DataOwnerField: true}) {
		t.Fatal("sin organization_id no hay dueño")
	}
	if !has(noOrg, StructOptions{DataOwnerField: true, AlwaysOrgField: true}) {
		t.Fatal("AlwaysOrgField cuenta como organization_id")
	}
}

func TestAuditPlanFor_UnchangedByDefault(t *testing.T) {
	if AuditPlanFor(ownerDef(""), false, false).DataOwner {
		t.Fatal("AuditPlanFor público no enciende el dueño")
	}
	for _, c := range AuditColumns(ownerDef(""), false, false) {
		if c.Name == ColDataOwnerID {
			t.Fatal("AuditColumns público no incluye el dueño")
		}
	}
}
