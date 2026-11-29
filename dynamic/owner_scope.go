package dynamic

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Owner scope — el DUEÑO de datos que el kernel aplica a todo modelo de todo addon.
//
// organization_id sigue siendo la frontera dura. Dentro de ella, cada fila tiene UN dueño (columna gestionada data_owner_id): en
// modo Individual es la sucursal; en modo Compartido (addon_sharing) es el espacio compartido del addon. El kernel NO sabe qué es una
// sucursal ni un espacio: el HOST resuelve el alcance (quién escribe, qué dueños puede leer) y lo estampa con WithOwnerScope, igual
// que EntityScope (entity_scope.go); el kernel solo lo aplica, igual en lista, get, update, delete, opciones, búsqueda, agregados,
// facetas, rutas guardadas y validaciones (todas pasan por Service.scope), de modo que ningún addon declara ni filtra por dueño.
//
// Es OPT-IN del HOST (Config.EnableOwnerScope): sin ella dynamic.New no envuelve el scoper, no se añade columna alguna y las
// organizaciones no cambian nada al actualizar el kernel. Con ella, una llamada sin alcance (o con Mode legacy) sigue siendo
// idéntica a hoy: la organización no inscrita no nota nada. Solo Mode tenant filtra y estampa.
//
// Qué cubre (T2.1-T2.3 del plan de tenancy) y qué NO:
//
//	cubre     alcance de lectura por dueño (OwnerScoper), estampado en Create, inmutabilidad en Update, herencia en hijos inline,
//	          columna gestionada + índice (audit.go) para la clase tenant efectiva (Model.scope; group excluido).
//	no cubre  verificación de FK cruzadas por dueño, unicidades con dueño, WASM/db_query, importaciones y jobs: PRs siguientes. Los
//	          puntos de extensión son OwnerScopeFromContext (lo que cada ruta debe consultar), ApplyOwnerScope (consultas
//	          escritas a mano) y Service.stampOwner / guardOwnerUpdate (escrituras).

// ColDataOwnerID es la columna gestionada del dueño de datos. Es el nombre que Ops y los addons ya usan.
const ColDataOwnerID = "data_owner_id"

// OwnerMode dice si el alcance de dueño aplica a la llamada.
type OwnerMode string

const (
	// OwnerModeLegacy: organización no inscrita. No-op total: ni filtra, ni estampa, ni rechaza nada.
	OwnerModeLegacy OwnerMode = "legacy"
	// OwnerModeTenant: organización inscrita. Lecturas acotadas a Read, altas estampadas con Write.
	OwnerModeTenant OwnerMode = "tenant"
)

// OwnerScope es la visibilidad resuelta de UNA llamada dentro de una organización. La calcula el host (el kernel no sabe qué es una
// sucursal) y la lleva en el contexto.
type OwnerScope struct {
	// Mode: legacy (o vacío) = sin muro; tenant = aplicar Read/Write.
	Mode OwnerMode `json:"mode,omitempty"`
	// Write es el dueño con el que se estampan las altas de la llamada. Obligatorio en modo tenant para escribir.
	Write uuid.UUID `json:"write,omitempty"`
	// Read es el conjunto cerrado de dueños visibles (el propio, más los espacios compartidos autorizados). Vacío en modo tenant =
	// no se ve nada (falla CERRADO).
	Read []uuid.UUID `json:"read,omitempty"`
	// Revision es la revisión de autorización con la que el host resolvió este alcance. El kernel la transporta (cachés e
	// idempotencia del host la incluyen); no la interpreta.
	Revision int64 `json:"revision,omitempty"`
}

// Active reporta si el alcance filtra y estampa (modo tenant).
func (s OwnerScope) Active() bool { return s.Mode == OwnerModeTenant }

type ownerScopeKey struct{}
type ownerInheritKey struct{}

// WithOwnerScope devuelve un contexto hijo con el alcance resuelto por el host.
func WithOwnerScope(ctx context.Context, s OwnerScope) context.Context {
	return context.WithValue(ctx, ownerScopeKey{}, s)
}

// OwnerScopeFromContext extrae el alcance puesto por WithOwnerScope. ok=false: el host no lo fijó (el llamador lo trata como «sin
// muro», salvo que el host exija dueño: Config.RequireOwner).
func OwnerScopeFromContext(ctx context.Context) (OwnerScope, bool) {
	if ctx == nil {
		return OwnerScope{}, false
	}
	v, ok := ctx.Value(ownerScopeKey{}).(OwnerScope)
	return v, ok
}

// withOwnerInherit fija el dueño que heredan las altas anidadas (hijos inline de un padre): el del padre, no el de la llamada.
// "" devuelve ctx tal cual.
func withOwnerInherit(ctx context.Context, owner string) context.Context {
	if owner == "" {
		return ctx
	}
	return context.WithValue(ctx, ownerInheritKey{}, owner)
}

func ownerInheritFromContext(ctx context.Context) string {
	v, _ := ctx.Value(ownerInheritKey{}).(string)
	return v
}

var (
	// ErrOwnerScopeRequired: el host exige dueño (Config.RequireOwner) o el alcance tenant no trae dueño de escritura. Envuelve
	// ErrForbidden (403): desde fuera, la petición simplemente no está permitida.
	ErrOwnerScopeRequired = fmt.Errorf("%w: data owner scope is required for this write", ErrForbidden)
	// ErrOwnerImmutable: el cliente envió data_owner_id en un alta, o intentó cambiarlo en una edición. Envuelve ErrInvalidInput (422).
	ErrOwnerImmutable = fmt.Errorf("%w: %s is assigned by the server and cannot be set or changed", ErrInvalidInput, ColDataOwnerID)
)

// OwnerScoper envuelve cualquier TenantScoper y le añade el dueño de datos de la llamada. Es composable (como MarketScoper).
//
//   - sin alcance en el contexto: sin filtro, salvo Require (entonces 1 = 0 en tablas con dueño);
//   - Mode legacy: sin filtro (no-op total);
//   - Mode tenant: tabla con columna data_owner_id uuid → data_owner_id IN (Read); Read vacío → 1 = 0;
//   - tabla sin data_owner_id (p. ej. scope: group): sin filtro, el modelo no tiene dueño.
//
// Una fila con data_owner_id NULL NO es visible en modo tenant: el relleno de lo existente es del host al inscribir la organización.
type OwnerScoper struct {
	Inner   TenantScoper
	Require bool
}

func (s OwnerScoper) inner() TenantScoper {
	if s.Inner == nil {
		return OrganizationScoper{}
	}
	return s.Inner
}

func (s OwnerScoper) ScopeQuery(db *gorm.DB, user modelbase.AuthUser) *gorm.DB {
	db = s.inner().ScopeQuery(db, user)
	if db == nil || db.Statement == nil || db.Statement.Context == nil {
		return db
	}
	sc, ok := OwnerScopeFromContext(db.Statement.Context)
	switch {
	case ok && !sc.Active():
		return db // legacy: no-op total
	case !ok && !s.Require:
		return db
	}
	table, _ := statementTable(db)
	return applyOwnerPredicate(db, table, sc)
}

func (s OwnerScoper) InjectOnCreate(input map[string]any, user modelbase.AuthUser) {
	s.inner().InjectOnCreate(input, user)
}

// ApplyOwnerScope aplica el alcance de dueño de ctx a una consulta que el scoper no arma (SQL escrito a mano). No-op en legacy, sin
// alcance, o tabla sin data_owner_id. require=true: sin alcance en el contexto se comporta como tenant sin dueños visibles.
func ApplyOwnerScope(ctx context.Context, db *gorm.DB, table string, require bool) *gorm.DB {
	sc, ok := OwnerScopeFromContext(ctx)
	if (ok && !sc.Active()) || (!ok && !require) {
		return db
	}
	return applyOwnerPredicate(db, table, sc)
}

// simpleTableExpr reconoce el FROM que gorm arma con db.Table("t") o db.Table("schema.t"): uno o dos identificadores, con o sin comillas.
var simpleTableExpr = regexp.MustCompile(`^"?[A-Za-z_][A-Za-z0-9_]*"?(\."?[A-Za-z_][A-Za-z0-9_]*"?)?$`)

// statementTable devuelve la tabla (con su esquema, si lo trae) sobre la que corre la consulta. gorm guarda en Statement.Table solo el
// nombre sin esquema; buscar la columna sin el esquema la miraría en current_schema() y una tabla del addon parecería «sin dueño»
// (fallaría ABIERTO), así que se lee de TableExpr. ok=false: alias, subconsulta o consulta sin tabla (no se puede resolver).
func statementTable(db *gorm.DB) (string, bool) {
	st := db.Statement
	if st.TableExpr == nil {
		return st.Table, st.Table != ""
	}
	if sql := strings.TrimSpace(st.TableExpr.SQL); len(st.TableExpr.Vars) == 0 && simpleTableExpr.MatchString(sql) {
		return strings.ReplaceAll(sql, `"`, ""), true
	}
	return "", false
}

// applyOwnerPredicate es el predicado de dueño: mira el esquema (la tabla puede no tener dueño) y falla CERRADO ante cualquier duda.
func applyOwnerPredicate(db *gorm.DB, table string, sc OwnerScope) *gorm.DB {
	if table == "" {
		return failedQuery(db, fmt.Errorf("dynamic: owner scope: cannot resolve the table of this query (no table, alias or subquery): %w", ErrOwnerScopeRequired))
	}
	typ, err := columnDataType(db, table, ColDataOwnerID)
	if err != nil {
		return failedQuery(db, err)
	}
	switch typ {
	case "":
		return db // el modelo no tiene dueño (scope: group, tabla del host)
	case "uuid":
	default:
		return failedQuery(db, fmt.Errorf("dynamic: owner scope: %s.%s must be uuid, got %q", table, ColDataOwnerID, typ))
	}
	ids := ownerIDStrings(sc.Read)
	if len(ids) == 0 {
		return db.Where("1 = 0")
	}
	return db.Where(qualifiedColumn(table, ColDataOwnerID)+" IN ?", ids)
}

// failedQuery marca db con err sin contaminar el handle compartido: la consulta falla al ejecutarse en vez de correr sin filtro.
func failedQuery(db *gorm.DB, err error) *gorm.DB {
	failed := db.Session(&gorm.Session{})
	failed.AddError(err)
	return failed
}

// ownerIDStrings deduplica y descarta uuid.Nil: un dueño nulo no es un dueño.
func ownerIDStrings(in []uuid.UUID) []string {
	out := make([]string, 0, len(in))
	seen := make(map[uuid.UUID]struct{}, len(in))
	for _, id := range in {
		if id == uuid.Nil {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id.String())
	}
	return out
}

// qualifiedColumn devuelve table.column con cada parte entrecomillada (table puede venir como schema.table, con o sin comillas).
func qualifiedColumn(table, column string) string {
	col := quoteIdent(column)
	if table == "" {
		return col
	}
	parts := strings.Split(strings.ReplaceAll(table, `"`, ""), ".")
	for i, part := range parts {
		parts[i] = quoteIdent(part)
	}
	return strings.Join(parts, ".") + "." + col
}

// ownerEnforced reporta si, para esta llamada, el kernel debe estampar/vigilar el dueño de las escrituras. active=false: opción
// apagada, legacy, o sin alcance (y sin Require): no-op. err no nulo: Require sin alcance.
func (s *Service) ownerEnforced(ctx context.Context) (OwnerScope, bool, error) {
	if !s.ownerScope {
		return OwnerScope{}, false, nil
	}
	sc, ok := OwnerScopeFromContext(ctx)
	switch {
	case ok && !sc.Active():
		return sc, false, nil
	case !ok && !s.requireOwner:
		return sc, false, nil
	case !ok:
		return sc, true, ErrOwnerScopeRequired
	}
	return sc, true, nil
}

// stampOwner estampa el dueño en un alta (Create) y rechaza el que envíe el cliente. No-op: opción apagada, legacy, o modelo sin
// columna de dueño (scope: group). El dueño es el heredado del padre (hijos inline) o, si no, el Write del alcance.
func (s *Service) stampOwner(ctx context.Context, instance any, input map[string]any) error {
	if !s.ownerScope {
		return nil
	}
	if _, owned := structColumnSet(instance)[ColDataOwnerID]; !owned {
		return nil
	}
	sc, active, err := s.ownerEnforced(ctx)
	if err != nil {
		return err
	}
	if !active {
		return nil
	}
	if _, sent := input[ColDataOwnerID]; sent {
		return ErrOwnerImmutable
	}
	owner := ownerInheritFromContext(ctx)
	if owner == "" && sc.Write != uuid.Nil {
		owner = sc.Write.String()
	}
	if owner == "" {
		return ErrOwnerScopeRequired
	}
	input[ColDataOwnerID] = owner
	return nil
}

// guardOwnerUpdate impide que una edición mueva la fila de dueño: un data_owner_id igual al guardado se descarta en silencio (un
// formulario que reenvía el registro entero no falla); uno distinto se rechaza. before es la fila ya cargada (y acotada).
func (s *Service) guardOwnerUpdate(ctx context.Context, instance any, before, input map[string]any) error {
	if !s.ownerScope {
		return nil
	}
	if _, owned := structColumnSet(instance)[ColDataOwnerID]; !owned {
		return nil
	}
	if _, active, err := s.ownerEnforced(ctx); err != nil || !active {
		return err
	}
	sent, present := input[ColDataOwnerID]
	if !present {
		return nil
	}
	if sent == nil || fmt.Sprint(sent) != fmt.Sprint(before[ColDataOwnerID]) {
		return ErrOwnerImmutable
	}
	delete(input, ColDataOwnerID)
	return nil
}

// ownerOf lee el dueño de una fila ya convertida a mapa ("" si no lo trae).
func ownerOf(row map[string]any) string {
	switch v := row[ColDataOwnerID].(type) {
	case string:
		return v
	case *string:
		if v != nil {
			return *v
		}
	case fmt.Stringer:
		return v.String()
	}
	return ""
}
