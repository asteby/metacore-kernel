package v3

import "fmt"

// Model.scope — política de alcance declarada por modelo (RFC 0006, contrato de región y de comercio).
//
// Un manifiesto dice QUÉ ES cada modelo respecto de las fronteras de una organización con varios países/comercios, en vez de que el
// host lo adivine por convención (hoy: «tiene una columna markets jsonb»):
//
//	merchant  pertenece a un comercio (por su sucursal): solo visible en él.            pedidos, cobros, facturas, movimientos
//	market    maestro compartido, visible según su columna `markets`.                    productos, reglas de descuento
//	shared    maestro global de la organización, visible desde cualquier comercio.       clientes, categorías, marcas
//	group     solo para la vista de grupo (consolidados, configuración de comercios).
//
// Vacío = sin declarar: el kernel lo trata como tenant (ScopeKind.Effective). El silencio separa; compartir se declara.
// `market` y `shared` se aceptan como LEGADO INERTE: el kernel no los consume para el dueño de datos y la validación avisa (no falla).
// `group` es la excepción declarable: sin columna data_owner_id ni aislamiento por dueño.
// El alcance por mercado es opt-in: el host compone dynamic.MarketScoper; dynamic.New no lo envuelve por defecto.

// ScopeKind es el valor de Model.scope.
type ScopeKind string

const (
	// ScopeTenant: la fila pertenece a su dueño de datos (sucursal en modo Individual, espacio compartido en modo Compartido).
	// Es la clase por omisión (ScopeKind.Effective) y la única que el kernel aísla con data_owner_id (dynamic.OwnerScoper).
	ScopeTenant ScopeKind = "tenant"
	// ScopeMerchant: alias heredado de tenant (mismo tratamiento del dueño); se conserva por compatibilidad con manifiestos ya publicados.
	ScopeMerchant ScopeKind = "merchant"
	ScopeMarket   ScopeKind = "market"
	ScopeShared   ScopeKind = "shared"
	ScopeGroup    ScopeKind = "group"
)

// ScopeKinds son los valores declarables, en el orden en que se documentan.
var ScopeKinds = []ScopeKind{ScopeTenant, ScopeMerchant, ScopeMarket, ScopeShared, ScopeGroup}

// Effective es el alcance que el kernel aplica DE VERDAD: el declarado o, en su
// silencio, tenant.
//
// El silencio NO significa «compartido»: una fila de un modelo sin declarar
// pertenece a la sucursal que la creó, igual que una de `merchant`. Si el
// silencio significara «visible en todas», un addon que olvidara declarar
// filtraría el catálogo de una sucursal a otra del mismo mercado — el caso de
// God's Nutrition (28-nov-2026): todo se mezclaba porque nadie había dicho
// nada. Separa por defecto; compartir se declara (`shared`, `market`, `group`).
func (k ScopeKind) Effective() ScopeKind {
	if k == "" {
		return ScopeTenant
	}
	return k
}

// OwnerManaged reporta si el kernel aísla las filas del modelo por dueño de datos (columna data_owner_id, dynamic.OwnerScoper):
// tenant (por omisión) y su alias heredado merchant. group queda fuera; market y shared son legado inerte (el kernel no los consume).
func (k ScopeKind) OwnerManaged() bool {
	e := k.Effective()
	return e == ScopeTenant || e == ScopeMerchant
}

// OwnerManaged es ScopeKind.OwnerManaged sobre el alcance efectivo del modelo.
func (m Model) OwnerManaged() bool { return m.Scope.OwnerManaged() }

// scopeLegacyWarnings avisa de los modelos que declaran un alcance heredado e inerte (market, shared). No es un error: el manifiesto
// sigue instalando; el aviso invita a retirar la declaración (el mercado deja de ser un eje, RFC 2026-11-28).
func scopeLegacyWarnings(m *Manifest) []string {
	var out []string
	for mi, mod := range m.Models {
		if mod.Scope == ScopeMarket || mod.Scope == ScopeShared {
			out = append(out, fmt.Sprintf("[scope_legacy] models[%d] (%s).scope %q is legacy and inert: the kernel isolates by data owner (tenant by default; use \"group\" to opt out)", mi, mod.Key, mod.Scope))
		}
		// group queda fuera del aislamiento por dueño: si aun así declara su propia data_owner_id, el motor decide por la columna viva
		// y la filtrará y estampará igual (docs/data-owner.md). Se avisa para que el autor lo retire o lo asuma.
		if !mod.Scope.OwnerManaged() {
			for _, c := range mod.Columns {
				if c.Name == "data_owner_id" {
					out = append(out, fmt.Sprintf("[scope_owner_column] models[%d] (%s).scope %q is not owner-managed but declares a data_owner_id column: the kernel filters and stamps any live data_owner_id column, so it will isolate this model by owner anyway", mi, mod.Key, mod.Scope))
				}
			}
		}
	}
	return out
}

// EffectiveScope es el alcance efectivo del modelo (ver ScopeKind.Effective).
func (m Model) EffectiveScope() ScopeKind { return m.Scope.Effective() }

// Valid reporta si k es un valor declarable (el vacío no lo es: «sin declarar» se representa con "").
func (k ScopeKind) Valid() bool {
	for _, v := range ScopeKinds {
		if k == v {
			return true
		}
	}
	return false
}

// marketsColumnName es la columna convencional que el host usa para filtrar por mercado (dynamic.MarketsColumn).
const marketsColumnName = "markets"

// branchColumnName es la columna por la que el host filtra la visibilidad de una sucursal (dynamic.
const branchColumnName = "branch_id"

// validateScope comprueba la coherencia de Model.scope: valor conocido y, para `market`, la columna `markets` jsonb que el filtro
// necesita (sin ella el modelo declararía un alcance que nadie puede hacer cumplir).
func validateScope(m *Manifest) []string {
	var errs []string
	for mi, mod := range m.Models {
		if fields := mod.TranslatableFields(); len(fields) > 0 {
			types := make(map[string]string, len(mod.Columns))
			for _, col := range mod.Columns {
				types[col.Name] = col.Type
			}
			if types["translations"] != "jsonb" {
				errs = append(errs, fmt.Sprintf("model %q: translatable columns (or translation_fields) require a translations jsonb column", mod.Key))
			}
			for _, name := range fields {
				if types[name] != "text" && types[name] != "varchar" {
					errs = append(errs, fmt.Sprintf("model %q: translation field %q must be a text column", mod.Key, name))
				}
			}
		}
		if mod.Scope == "" {
			continue
		}
		where := fmt.Sprintf("models[%d] (%s).scope", mi, mod.Key)
		if !mod.Scope.Valid() {
			errs = append(errs, fmt.Sprintf("%s %q must be one of tenant, merchant, market, shared, group", where, mod.Scope))
			continue
		}
		if mod.Scope == ScopeMerchant {
			// merchant sin branch_id es letra muerta: el host filtra por esa columna y, sin ella,
			// el modelo declarese «de una sucursal» pero se ve en todas (gods, 28-nov-2026).
			var found bool
			for _, c := range mod.Columns {
				if c.Name == branchColumnName {
					found = true
					if c.Type != "uuid" {
						errs = append(errs, fmt.Sprintf("%s \"merchant\": column %q must be uuid, got %q", where, branchColumnName, c.Type))
					}
					break
				}
			}
			if !found {
				errs = append(errs, fmt.Sprintf("%s \"merchant\" needs a %q column (uuid): without it the host cannot filter by branch", where, branchColumnName))
			}
			continue
		}
		if mod.Scope != ScopeMarket {
			continue
		}
		var col *Column
		for ci := range mod.Columns {
			if mod.Columns[ci].Name == marketsColumnName {
				col = &mod.Columns[ci]
				break
			}
		}
		if col == nil {
			errs = append(errs, fmt.Sprintf("%s \"market\" needs a %q column (jsonb: list of market codes, empty = every market)", where, marketsColumnName))
		} else if col.Type != "jsonb" {
			errs = append(errs, fmt.Sprintf("%s \"market\": column %q must be jsonb, got %q", where, marketsColumnName, col.Type))
		}
	}
	return errs
}

// TranslatableFields is the single source of truth for a model's translatable
// columns: the union of `columns[].translatable: true` (canonical) and the
// legacy `translation_fields` alias, deduplicated. Order: the alias list as
// written, then the flagged columns in column order. Nil when none.
func (m Model) TranslatableFields() []string {
	var out []string
	seen := map[string]bool{}
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	for _, name := range m.TranslationFields {
		add(name)
	}
	for _, c := range m.Columns {
		if c.Translatable {
			add(c.Name)
		}
	}
	return out
}
