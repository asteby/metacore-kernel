package dynamic

// Dueño de datos contra Postgres real (T2.1-T2.3). Necesita TEST_POSTGRES_DSN (se omite sin él); en Windows el módulo no compila
// completo por cgo (pg_query), así que estas pruebas corren en CI.
//
// Cubre, por ruta: lista, conteo, get, agregados, opciones (listado y resolución por IDs), búsqueda, update, update guardado,
// delete, delete sellado; el alcance cerrado (Read vacío, RequireOwner sin contexto), el ID ajeno ≡ ID inexistente, el estampado,
// la inmutabilidad, los hijos inline en alta y en edición, el modelo group y la columna gestionada sobre una tabla ya poblada.

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/asteby/metacore-kernel/manifest"
	"github.com/asteby/metacore-kernel/metadata"
	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/asteby/metacore-kernel/query"
)

type ownerPGMeta struct{ table string }

func (m ownerPGMeta) TableName() string { return m.table }
func (m ownerPGMeta) DefineTable() modelbase.TableMetadata {
	return modelbase.TableMetadata{Title: m.table, Columns: []modelbase.ColumnDef{{Key: "id"}, {Key: "label"}, {Key: "qty"}, {Key: "name"}}}
}
func (m ownerPGMeta) DefineModal() modelbase.ModalMetadata {
	return modelbase.ModalMetadata{Title: m.table}
}

type ownerPG struct {
	svc            *Service
	db             *gorm.DB
	org            uuid.UUID
	user           *fakeUser
	item, group    string // claves de modelo
	rule, tier     string
	itemT, groupT  string // tablas
	ruleT, tierT   string
	owners         [2]uuid.UUID
	rowA, rowB, rN uuid.UUID
}

type ownerPGOpts struct {
	enable, require bool
}

func newOwnerPG(t *testing.T, o ownerPGOpts) *ownerPG {
	t.Helper()
	db, sfx := pgTestDB(t)
	e := &ownerPG{db: db, org: uuid.New(), owners: [2]uuid.UUID{uuid.New(), uuid.New()}}
	e.user = newUser(e.org)
	e.item, e.group, e.rule, e.tier = "OwnerItem"+sfx, "OwnerGroup"+sfx, "OwnerRule"+sfx, "OwnerTier"+sfx
	e.itemT, e.groupT, e.ruleT, e.tierT = "owner_items_"+sfx, "owner_groups_"+sfx, "owner_rules_"+sfx, "owner_tiers_"+sfx

	defs := map[string]manifest.ModelDefinition{
		e.item: {ModelKey: e.item, TableName: e.itemT, OrgScoped: true,
			Columns: []manifest.ColumnDef{{Name: "label", Type: "string"}, {Name: "qty", Type: "integer"}}},
		e.group: {ModelKey: e.group, TableName: e.groupT, OrgScoped: true, Scope: "group",
			Columns: []manifest.ColumnDef{{Name: "name", Type: "string"}}},
		e.rule: {ModelKey: e.rule, TableName: e.ruleT, OrgScoped: true,
			Columns: []manifest.ColumnDef{{Name: "name", Type: "string"}},
			Relations: []manifest.RelationDef{
				{Name: "tiers", Kind: "one_to_many", Through: e.tier, ForeignKey: "rule_id", Embed: true, CreateInline: true},
			}},
		e.tier: {ModelKey: e.tier, TableName: e.tierT, OrgScoped: true,
			Columns: []manifest.ColumnDef{{Name: "rule_id", Type: "uuid"}, {Name: "label", Type: "string"}}},
	}
	types := map[string]reflect.Type{}
	for name, def := range defs {
		stmts, err := ToDDL(def, DDLOptions{Schema: "public", AlwaysOrgColumn: true, DataOwnerColumn: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range stmts {
			mustExec(t, db, s)
		}
		table := def.TableName
		t.Cleanup(func() { db.Exec("DROP TABLE IF EXISTS " + table) })
		typ, err := BuildStructTypeWithOptions(def, StructOptions{DataOwnerField: true, SoftDeleteGorm: true, IncludeCreatedBy: true})
		if err != nil {
			t.Fatal(err)
		}
		types[name] = typ
		modelbase.Register(name, func() modelbase.ModelDefiner { return ownerPGMeta{table: table} })
	}
	svc := New(Config{
		AllowUnconfiguredPermissions: true,
		DB:                           db,
		Metadata:                     metadata.New(metadata.Config{CacheTTL: -1}),
		EnableOwnerScope:             o.enable,
		RequireOwner:                 o.require,
		ModelResolver: func(_ context.Context, name string) (any, bool) {
			typ, ok := types[name]
			if !ok {
				return nil, false
			}
			return reflect.New(typ).Interface(), true
		},
		TableNameResolver: func(_ context.Context, name string) (string, bool) {
			d, ok := defs[name]
			return d.TableName, ok
		},
		InlineRelationsResolver: func(_ context.Context, model string) ([]InlineRelation, bool) {
			d, ok := defs[model]
			if !ok {
				return nil, false
			}
			rels := DeriveInlineRelations(d)
			return rels, len(rels) > 0
		},
		OptionsConfigResolver: optionsConfigFor(OptionsConfig{Fields: map[string]FieldOptionsConfig{
			"label": {Type: "dynamic", Source: e.item, Value: "id", Label: "label"},
		}}),
		SearchConfigResolver: searchConfigFor(SearchConfig{SearchIn: []string{"label"}, Value: "id", Label: "label"}),
	})
	e.svc = svc

	// Una fila de A, una de B y una sin dueño (NULL: aún sin rellenar).
	seed := func(label string, qty int, owner any) uuid.UUID {
		id := uuid.New()
		mustExecArgs(t, db, fmt.Sprintf(`INSERT INTO %s (id, organization_id, label, qty, data_owner_id) VALUES (?, ?, ?, ?, ?)`, e.itemT),
			id.String(), e.org.String(), label, qty, owner)
		return id
	}
	e.rowA = seed("alpha", 1, e.owners[0].String())
	e.rowB = seed("beta", 10, e.owners[1].String())
	e.rN = seed("gamma", 100, nil)
	return e
}

func (e *ownerPG) ctxFor(read ...uuid.UUID) context.Context {
	return tenantCtx(e.owners[0], read...)
}

func (e *ownerPG) ownerOfRow(t *testing.T, table string, id uuid.UUID) any {
	t.Helper()
	return rawRow(t, e.db, table, id.String())["data_owner_id"]
}

func ownerRowIDs(rows []map[string]any) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, fmt.Sprint(r["id"]))
	}
	sort.Strings(out)
	return out
}

func idSet(ids ...uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	sort.Strings(out)
	return out
}

func (e *ownerPG) list(t *testing.T, ctx context.Context) []string {
	t.Helper()
	rows, meta, err := e.svc.List(ctx, e.item, e.user, query.Params{Page: 1, PerPage: 50})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if int(meta.Total) != len(rows) {
		t.Fatalf("el total (%d) debe coincidir con lo listado (%d): el conteo usa el mismo alcance", meta.Total, len(rows))
	}
	return ownerRowIDs(rows)
}

// Cada ruta que pasa por el alcance del motor acota por dueño: solo se ve lo de Read.
func TestOwnerScopePostgres_TenantScopesEveryRoute(t *testing.T) {
	{
		{
			e := newOwnerPG(t, ownerPGOpts{enable: true})
			ctx := e.ctxFor(e.owners[0])

			// lista y conteo
			if got := e.list(t, ctx); !reflect.DeepEqual(got, idSet(e.rowA)) {
				t.Fatalf("list = %v, quería solo A %v (B ajena y NULL sin dueño no se ven)", got, idSet(e.rowA))
			}
			// get: la ajena y la inexistente responden IGUAL.
			if _, err := e.svc.Get(ctx, e.item, e.user, e.rowA); err != nil {
				t.Fatalf("get propia: %v", err)
			}
			_, errForeign := e.svc.Get(ctx, e.item, e.user, e.rowB)
			_, errMissing := e.svc.Get(ctx, e.item, e.user, uuid.New())
			if !errors.Is(errForeign, ErrRecordNotFound) || errForeign.Error() != errMissing.Error() {
				t.Fatalf("ajena = %v, inexistente = %v: deben ser indistinguibles", errForeign, errMissing)
			}
			if _, err := e.svc.Get(ctx, e.item, e.user, e.rN); !errors.Is(err, ErrRecordNotFound) {
				t.Fatalf("fila sin dueño no visible en modo tenant: %v", err)
			}
			// agregados
			agg, err := e.svc.Aggregate(ctx, e.item, e.user, query.Params{
				Aggregations: []query.Aggregation{{Func: query.AggSum, Field: "qty", Alias: "total"}},
			}, []string{"qty"})
			if err != nil {
				t.Fatalf("aggregate: %v", err)
			}
			if fmt.Sprint(agg["total"]) != "1" {
				t.Fatalf("suma = %v, quería 1 (solo A)", agg["total"])
			}
			// opciones: listado y resolución por IDs
			opts, err := e.svc.Options(ctx, e.user, OptionsQuery{Model: e.item, Field: "label"})
			if err != nil {
				t.Fatalf("options: %v", err)
			}
			if len(opts.Options) != 1 || fmt.Sprint(opts.Options[0].Value) != e.rowA.String() {
				t.Fatalf("options = %+v", opts.Options)
			}
			res, err := e.svc.Options(ctx, e.user, OptionsQuery{Model: e.item, Field: "label", IDs: []string{e.rowA.String(), e.rowB.String(), e.rN.String()}})
			if err != nil {
				t.Fatalf("options por IDs: %v", err)
			}
			if len(res.Options) != 1 || fmt.Sprint(res.Options[0].Value) != e.rowA.String() {
				t.Fatalf("options por IDs = %+v: el ID ajeno debe estar ausente", res.Options)
			}
			// búsqueda: «a» está en alpha, beta y gamma; solo alpha es visible.
			hits, err := e.svc.Search(ctx, e.user, SearchQuery{Model: e.item, Q: "a"})
			if err != nil {
				t.Fatalf("search: %v", err)
			}
			if len(hits) != 1 || fmt.Sprint(hits[0].Value) != e.rowA.String() {
				t.Fatalf("search = %+v", hits)
			}
			// update / update guardado / delete / delete sellado sobre la ajena: no encontrada y sin tocar
			if _, err := e.svc.Update(ctx, e.item, e.user, e.rowB, map[string]any{"label": "hackeada"}); !errors.Is(err, ErrRecordNotFound) {
				t.Fatalf("update ajena = %v", err)
			}
			g := &WriteGuard{Field: "label", Stale: func(any) (bool, error) { return false, nil }}
			if _, err := e.svc.UpdateGuarded(ctx, e.item, e.user, e.rowB, map[string]any{"label": "hackeada"}, g); !errors.Is(err, ErrRecordNotFound) {
				t.Fatalf("update guardado ajena = %v", err)
			}
			if err := e.svc.Delete(ctx, e.item, e.user, e.rowB); err != nil && !errors.Is(err, ErrRecordNotFound) {
				t.Fatalf("delete ajena = %v", err)
			}
			if err := e.svc.DeleteSealed(ctx, e.item, e.user, e.rowB, map[string]any{"label": "sellada"}, nil); !errors.Is(err, ErrRecordNotFound) {
				t.Fatalf("delete sellado ajena = %v", err)
			}
			row := rawRow(t, e.db, e.itemT, e.rowB.String())
			if row["label"] != "beta" || row["deleted_at"] != nil {
				t.Fatalf("la fila ajena se tocó: %v", row)
			}
			// y las propias sí se editan y se borran
			if _, err := e.svc.Update(ctx, e.item, e.user, e.rowA, map[string]any{"label": "alpha2"}); err != nil {
				t.Fatalf("update propia: %v", err)
			}
			if err := e.svc.Delete(ctx, e.item, e.user, e.rowA); err != nil {
				t.Fatalf("delete propia: %v", err)
			}
			if rawRow(t, e.db, e.itemT, e.rowA.String())["deleted_at"] == nil {
				t.Fatal("la propia debió quedar borrada")
			}
		}
	}
}

// Read con varios dueños = su unión; Read vacío = nada (falla CERRADO).
func TestOwnerScopePostgres_ReadSetAndClosedFailure(t *testing.T) {
	e := newOwnerPG(t, ownerPGOpts{enable: true})
	if got := e.list(t, e.ctxFor(e.owners[0], e.owners[1])); !reflect.DeepEqual(got, idSet(e.rowA, e.rowB)) {
		t.Fatalf("unión A+B = %v", got)
	}
	for name, ctx := range map[string]context.Context{
		"Read vacío":         e.ctxFor(),
		"Read de otro dueño": e.ctxFor(uuid.New()),
	} {
		if got := e.list(t, ctx); len(got) != 0 {
			t.Fatalf("%s: lista = %v, debe ser vacía", name, got)
		}
		if _, err := e.svc.Get(ctx, e.item, e.user, e.rowA); !errors.Is(err, ErrRecordNotFound) {
			t.Fatalf("%s: get = %v", name, err)
		}
	}
}

// Legacy no cambia nada; RequireOwner solo cierra la llamada SIN contexto.
func TestOwnerScopePostgres_LegacyChangesNothing_RequireClosesSilence(t *testing.T) {
	e := newOwnerPG(t, ownerPGOpts{enable: true})
	every := idSet(e.rowA, e.rowB, e.rN)
	legacy := WithOwnerScope(context.Background(), OwnerScope{Mode: OwnerModeLegacy})
	for name, ctx := range map[string]context.Context{"sin alcance": context.Background(), "legacy": legacy} {
		if got := e.list(t, ctx); !reflect.DeepEqual(got, every) {
			t.Fatalf("%s: lista = %v, quería todo %v", name, got, every)
		}
	}
	// El alta legacy no estampa ni rechaza, pero data_owner_id es gestionado: lo que mande el cliente se DESCARTA (no se puede forjar el
	// dueño antes de inscribir la organización).
	own := uuid.New()
	out, err := e.svc.Create(legacy, e.item, e.user, map[string]any{"label": "viejo", "data_owner_id": own.String()})
	if err != nil {
		t.Fatalf("create legacy: %v", err)
	}
	if got := e.ownerOfRow(t, e.itemT, uuid.MustParse(fmt.Sprint(out["id"]))); got != nil {
		t.Fatalf("legacy no puede guardar un dueño enviado por el cliente: %v", got)
	}

	req := newOwnerPG(t, ownerPGOpts{enable: true, require: true})
	if got := req.list(t, context.Background()); len(got) != 0 {
		t.Fatalf("RequireOwner sin contexto: lista = %v, debe ser vacía", got)
	}
	if _, err := req.svc.Create(context.Background(), req.item, req.user, map[string]any{"label": "x"}); !errors.Is(err, ErrOwnerScopeRequired) {
		t.Fatalf("RequireOwner sin contexto: create = %v", err)
	}
	if got := req.list(t, WithOwnerScope(context.Background(), OwnerScope{Mode: OwnerModeLegacy})); len(got) != 3 {
		t.Fatalf("legacy explícito con RequireOwner sigue viendo todo: %v", got)
	}
}

// Sin EnableOwnerScope el kernel se comporta como siempre aunque el contexto traiga un alcance tenant.
func TestOwnerScopePostgres_DisabledIgnoresScope(t *testing.T) {
	e := newOwnerPG(t, ownerPGOpts{enable: false})
	if got := e.list(t, e.ctxFor(e.owners[0])); !reflect.DeepEqual(got, idSet(e.rowA, e.rowB, e.rN)) {
		t.Fatalf("opción apagada: lista = %v", got)
	}
	out, err := e.svc.Create(e.ctxFor(e.owners[0], e.owners[0]), e.item, e.user, map[string]any{"label": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.ownerOfRow(t, e.itemT, uuid.MustParse(fmt.Sprint(out["id"]))); got != nil {
		t.Fatalf("opción apagada no estampa: %v", got)
	}
}

func TestOwnerScopePostgres_StampsAndIsImmutable(t *testing.T) {
	e := newOwnerPG(t, ownerPGOpts{enable: true})
	ctx := e.ctxFor(e.owners[0], e.owners[1])

	out, err := e.svc.Create(ctx, e.item, e.user, map[string]any{"label": "nueva"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	id := uuid.MustParse(fmt.Sprint(out["id"]))
	if got := e.ownerOfRow(t, e.itemT, id); fmt.Sprint(got) != e.owners[0].String() {
		t.Fatalf("dueño estampado = %v, quería %s", got, e.owners[0])
	}
	// El cliente no puede fijarlo en el alta.
	if _, err := e.svc.Create(ctx, e.item, e.user, map[string]any{"label": "x", "data_owner_id": e.owners[1].String()}); !errors.Is(err, ErrOwnerImmutable) {
		t.Fatalf("alta con dueño del cliente = %v", err)
	}
	// Ni moverlo en una edición (ni siquiera a otro dueño que sí puede leer).
	for name, update := range map[string]func() error{
		"update": func() error {
			_, err := e.svc.Update(ctx, e.item, e.user, id, map[string]any{"data_owner_id": e.owners[1].String()})
			return err
		},
		"update guardado": func() error {
			g := &WriteGuard{Field: "label", Stale: func(any) (bool, error) { return false, nil }}
			_, err := e.svc.UpdateGuarded(ctx, e.item, e.user, id, map[string]any{"data_owner_id": e.owners[1].String()}, g)
			return err
		},
	} {
		if err := update(); !errors.Is(err, ErrOwnerImmutable) {
			t.Fatalf("%s con otro dueño = %v", name, err)
		}
		if got := e.ownerOfRow(t, e.itemT, id); fmt.Sprint(got) != e.owners[0].String() {
			t.Fatalf("%s: el dueño cambió a %v", name, got)
		}
	}
	// Reenviar el MISMO dueño (un formulario que devuelve el registro entero) no falla ni cambia nada.
	if _, err := e.svc.Update(ctx, e.item, e.user, id, map[string]any{"label": "editada", "data_owner_id": e.owners[0].String()}); err != nil {
		t.Fatalf("update con el mismo dueño: %v", err)
	}
	if rawRow(t, e.db, e.itemT, id.String())["label"] != "editada" {
		t.Fatal("la edición no se aplicó")
	}
}

// Hijos inline: en el alta heredan el dueño del padre; en la edición, el del PADRE guardado (no el Write de la llamada).
func TestOwnerScopePostgres_InlineChildrenInheritParentOwner(t *testing.T) {
	e := newOwnerPG(t, ownerPGOpts{enable: true})
	ctx := e.ctxFor(e.owners[0], e.owners[1])

	out, err := e.svc.Create(ctx, e.rule, e.user, map[string]any{
		"name": "regla", "_children": map[string]any{"tiers": []any{map[string]any{"label": "t1"}, map[string]any{"label": "t2"}}},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	ruleID := fmt.Sprint(out["id"])
	var owners []string
	e.db.Raw(fmt.Sprintf(`SELECT DISTINCT data_owner_id::text FROM %s WHERE rule_id = ?`, e.tierT), ruleID).Scan(&owners)
	if len(owners) != 1 || owners[0] != e.owners[0].String() {
		t.Fatalf("dueños de los hijos = %v, quería solo %s", owners, e.owners[0])
	}

	// Una regla de B que A (con B en Read) edita añadiéndole un hijo: el hijo es de B, no de A.
	ruleB := uuid.New()
	mustExecArgs(t, e.db, fmt.Sprintf(`INSERT INTO %s (id, organization_id, name, data_owner_id) VALUES (?, ?, 'de B', ?)`, e.ruleT),
		ruleB.String(), e.org.String(), e.owners[1].String())
	if _, err := e.svc.Update(ctx, e.rule, e.user, ruleB, map[string]any{
		"name": "de B editada", "_children": map[string]any{"tiers": []any{map[string]any{"label": "nuevo"}}},
	}); err != nil {
		t.Fatalf("update con hijos: %v", err)
	}
	owners = nil
	e.db.Raw(fmt.Sprintf(`SELECT DISTINCT data_owner_id::text FROM %s WHERE rule_id = ?`, e.tierT), ruleB.String()).Scan(&owners)
	if len(owners) != 1 || owners[0] != e.owners[1].String() {
		t.Fatalf("hijo añadido en la edición: dueños = %v, quería el del padre %s", owners, e.owners[1])
	}
}

// scope: group no tiene columna de dueño: sin filtro, sin estampado y sin rechazo, ni con RequireOwner.
func TestOwnerScopePostgres_GroupModelIsExcluded(t *testing.T) {
	e := newOwnerPG(t, ownerPGOpts{enable: true, require: true})
	if has := columnExists(t, e.db, e.groupT, "data_owner_id"); has {
		t.Fatal("el modelo group no debe llevar data_owner_id")
	}
	if !columnExists(t, e.db, e.itemT, "data_owner_id") {
		t.Fatal("el modelo tenant sí debe llevarlo")
	}
	mustExecArgs(t, e.db, fmt.Sprintf(`INSERT INTO %s (id, organization_id, name) VALUES (?, ?, 'g1')`, e.groupT), uuid.NewString(), e.org.String())
	// Con alcance tenant de otro dueño, y sin alcance (RequireOwner): se ve igual.
	for _, ctx := range []context.Context{e.ctxFor(uuid.New()), context.Background()} {
		rows, _, err := e.svc.List(ctx, e.group, e.user, query.Params{Page: 1, PerPage: 10})
		if err != nil || len(rows) != 1 {
			t.Fatalf("group: filas = %d, err = %v", len(rows), err)
		}
	}
	out, err := e.svc.Create(context.Background(), e.group, e.user, map[string]any{"name": "g2"})
	if err != nil {
		t.Fatalf("create en group sin alcance: %v", err)
	}
	if _, has := rawRow(t, e.db, e.groupT, fmt.Sprint(out["id"]))["data_owner_id"]; has {
		t.Fatal("group no se estampa")
	}
}

func columnExists(t *testing.T, db *gorm.DB, table, col string) bool {
	t.Helper()
	var n int64
	if err := db.Raw(`SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`, table, col).Scan(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n > 0
}

func ownerIndexValid(t *testing.T, db *gorm.DB, name string) (exists, valid bool) {
	t.Helper()
	var rows []struct{ Valid bool }
	if err := db.Raw(`SELECT i.indisvalid AS valid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE c.relname = ?`, name).Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		return false, false
	}
	return true, rows[0].Valid
}

// La columna gestionada sobre una tabla YA POBLADA: aditiva, sin tocar las filas, índice válido, idempotente, y solo con la opción.
func TestOwnerScopePostgres_EnsureAuditColumnsAddsOwnerColumnOnPopulatedTable(t *testing.T) {
	db, sfx := pgTestDB(t)
	table := "owner_legacy_" + sfx
	mustExec(t, db, fmt.Sprintf(`CREATE TABLE %s (id uuid PRIMARY KEY, organization_id uuid, label text,
		created_at timestamptz NOT NULL DEFAULT NOW(), updated_at timestamptz NOT NULL DEFAULT NOW(), deleted_at timestamptz, created_by_id uuid)`, table))
	t.Cleanup(func() { db.Exec("DROP TABLE IF EXISTS " + table) })
	org := uuid.NewString()
	for i := 0; i < 3; i++ {
		mustExecArgs(t, db, fmt.Sprintf(`INSERT INTO %s (id, organization_id, label) VALUES (?, ?, 'x')`, table), uuid.NewString(), org)
	}
	def := auditDef()
	def.TableName = table
	idx := "idx_" + table + "_org_owner"

	// Sin la opción: nada del dueño (los tenants actuales no notan nada al actualizar).
	if err := EnsureAuditColumns(db, "public", def); err != nil {
		t.Fatal(err)
	}
	if columnExists(t, db, table, "data_owner_id") {
		t.Fatal("EnsureAuditColumns no debe añadir el dueño sin la opción del host")
	}
	// Con la opción, fuera de transacción: índice CONCURRENTLY, válido.
	if err := EnsureAuditColumnsWith(db, "public", def, AuditOptions{DataOwnerColumn: true}); err != nil {
		t.Fatalf("EnsureAuditColumnsWith: %v", err)
	}
	if !columnExists(t, db, table, "data_owner_id") {
		t.Fatal("falta la columna")
	}
	if ok, valid := ownerIndexValid(t, db, idx); !ok || !valid {
		t.Fatalf("índice existe=%v válido=%v", ok, valid)
	}
	var nulls int64
	db.Raw(fmt.Sprintf(`SELECT count(*) FROM %s WHERE data_owner_id IS NULL`, table)).Scan(&nulls)
	if nulls != 3 {
		t.Fatalf("las filas existentes quedan con dueño NULL (el relleno es del host): %d", nulls)
	}
	// Idempotente.
	if err := EnsureAuditColumnsWith(db, "public", def, AuditOptions{DataOwnerColumn: true}); err != nil {
		t.Fatalf("segunda pasada: %v", err)
	}
	// Dentro de una transacción no se puede CONCURRENTLY: el camino sigue funcionando (índice normal).
	table2 := "owner_legacy_tx_" + sfx
	mustExec(t, db, fmt.Sprintf(`CREATE TABLE %s (id uuid PRIMARY KEY, organization_id uuid, created_at timestamptz NOT NULL DEFAULT NOW(), updated_at timestamptz NOT NULL DEFAULT NOW())`, table2))
	t.Cleanup(func() { db.Exec("DROP TABLE IF EXISTS " + table2) })
	def2 := auditDef()
	def2.TableName = table2
	if err := db.Transaction(func(tx *gorm.DB) error {
		return EnsureAuditColumnsWith(tx, "public", def2, AuditOptions{DataOwnerColumn: true})
	}); err != nil {
		t.Fatalf("dentro de transacción: %v", err)
	}
	if ok, valid := ownerIndexValid(t, db, "idx_"+table2+"_org_owner"); !ok || !valid {
		t.Fatalf("índice en transacción existe=%v válido=%v", ok, valid)
	}
	// group: aunque se pida, no hay columna.
	table3 := "owner_legacy_g_" + sfx
	mustExec(t, db, fmt.Sprintf(`CREATE TABLE %s (id uuid PRIMARY KEY, organization_id uuid)`, table3))
	t.Cleanup(func() { db.Exec("DROP TABLE IF EXISTS " + table3) })
	def3 := auditDef()
	def3.TableName, def3.Scope = table3, "group"
	if err := EnsureAuditColumnsWith(db, "public", def3, AuditOptions{DataOwnerColumn: true}); err != nil {
		t.Fatal(err)
	}
	if columnExists(t, db, table3, "data_owner_id") {
		t.Fatal("group no lleva dueño")
	}
}

// SyncSchema/CreateTable (camino del instalador) con la opción del host.
func TestOwnerScopePostgres_CreateTableWithOptionsAddsOwnerColumn(t *testing.T) {
	db, sfx := pgTestDB(t)
	addon := "ownerpg" + sfx
	org := uuid.New()
	if err := EnsureSchema(db, addon, org, IsolationShared); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = DropSchema(db, addon, org, IsolationShared) })
	schema := SchemaName(addon, org, IsolationShared)
	has := func(table string) bool {
		var n int64
		db.Raw(`SELECT count(*) FROM information_schema.columns WHERE table_schema = ? AND table_name = ? AND column_name = 'data_owner_id'`, schema, table).Scan(&n)
		return n > 0
	}
	tenant := manifest.ModelDefinition{ModelKey: "T", TableName: "tenant_things", OrgScoped: true, Columns: []manifest.ColumnDef{{Name: "label", Type: "string"}}}
	group := manifest.ModelDefinition{ModelKey: "G", TableName: "group_things", OrgScoped: true, Scope: "group", Columns: []manifest.ColumnDef{{Name: "label", Type: "string"}}}
	for _, def := range []manifest.ModelDefinition{tenant, group} {
		if err := CreateTableWithOptions(db, addon, org, IsolationShared, def, TableOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if has("tenant_things") {
		t.Fatal("sin la opción no se añade el dueño")
	}
	// El host lo habilita y reaplica (upgrade): la tabla ya existente lo recibe, el modelo group no.
	for _, def := range []manifest.ModelDefinition{tenant, group} {
		if err := CreateTableWithOptions(db, addon, org, IsolationShared, def, TableOptions{DataOwnerColumn: true}); err != nil {
			t.Fatal(err)
		}
	}
	if !has("tenant_things") || has("group_things") {
		t.Fatalf("tenant=%v group=%v", has("tenant_things"), has("group_things"))
	}
}

// Una tabla con esquema se busca en SU esquema (no en current_schema()): si no, parecería «sin dueño» y el filtro fallaría ABIERTO.
func TestOwnerScopePostgres_SchemaQualifiedTableIsFiltered(t *testing.T) {
	e := newOwnerPG(t, ownerPGOpts{enable: true})
	ctx := e.ctxFor(e.owners[0])
	var rows []map[string]any
	q := (OwnerScoper{}).ScopeQuery(e.db.WithContext(ctx).Table("public."+e.itemT), e.user)
	if err := q.Find(&rows).Error; err != nil {
		t.Fatalf("consulta con esquema: %v", err)
	}
	if got := ownerRowIDs(rows); !reflect.DeepEqual(got, idSet(e.rowA)) {
		t.Fatalf("con esquema = %v, quería solo A", got)
	}
	// Fuera del search_path de la sesión: un esquema distinto del actual debe seguir filtrando.
	mustExec(t, e.db, "CREATE SCHEMA IF NOT EXISTS owner_other")
	t.Cleanup(func() { e.db.Exec("DROP SCHEMA IF EXISTS owner_other CASCADE") })
	mustExec(t, e.db, "CREATE TABLE owner_other."+e.itemT+" (id uuid PRIMARY KEY, organization_id uuid, data_owner_id uuid)")
	other := uuid.New()
	mustExecArgs(t, e.db, "INSERT INTO owner_other."+e.itemT+" (id, organization_id, data_owner_id) VALUES (?, ?, ?), (?, ?, ?)",
		other.String(), e.org.String(), e.owners[0].String(), uuid.NewString(), e.org.String(), e.owners[1].String())
	rows = nil
	if err := (OwnerScoper{}).ScopeQuery(e.db.WithContext(ctx).Table("owner_other."+e.itemT), e.user).Find(&rows).Error; err != nil {
		t.Fatalf("otro esquema: %v", err)
	}
	if got := ownerRowIDs(rows); !reflect.DeepEqual(got, idSet(other)) {
		t.Fatalf("otro esquema = %v, quería solo %s", got, other)
	}
}
