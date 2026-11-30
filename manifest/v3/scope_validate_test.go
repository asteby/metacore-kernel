package v3

import (
	"strings"
	"testing"
)

func scopeModel(scope string, extraCols ...map[string]interface{}) map[string]interface{} {
	cols := []interface{}{
		map[string]interface{}{"name": "id", "type": "uuid"},
		map[string]interface{}{"name": "organization_id", "type": "uuid", "not_null": true},
	}
	for _, c := range extraCols {
		cols = append(cols, c)
	}
	m := map[string]interface{}{"key": "Product", "table": "products", "columns": cols}
	if scope != "" {
		m["scope"] = scope
	}
	return m
}

func TestModelScope_Validation(t *testing.T) {
	markets := map[string]interface{}{"name": "markets", "type": "jsonb"}
	valid := []struct {
		name  string
		model map[string]interface{}
	}{
		{"sin declarar (compatibilidad)", scopeModel("")},
		{"merchant con branch_id uuid", scopeModel("merchant", map[string]interface{}{"name": "branch_id", "type": "uuid"})},
		{"tenant", scopeModel("tenant")},
		{"shared", scopeModel("shared")},
		{"group", scopeModel("group")},
		{"market con su columna markets jsonb", scopeModel("market", markets)},
	}
	for _, c := range valid {
		if err := Validate(mustJSON(t, aliasManifest(c.model))); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}

	cases := map[string]struct {
		model map[string]interface{}
		want  string
	}{
		"valor desconocido":                     {scopeModel("region"), "must be one of"},
		"merchant sin branch_id":                {scopeModel("merchant"), `needs a "branch_id" column`},
		"merchant con branch_id que no es uuid": {scopeModel("merchant", map[string]interface{}{"name": "branch_id", "type": "text"}), `must be uuid`},
		"market sin columna markets":            {scopeModel("market"), `needs a "markets" column`},
		"market con markets que no es jsonb":    {scopeModel("market", map[string]interface{}{"name": "markets", "type": "text"}), `must be jsonb`},
	}
	for name, c := range cases {
		err := Validate(mustJSON(t, aliasManifest(c.model)))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want substring %q", name, err, c.want)
		}
	}
}

func TestScopeKind_Valid(t *testing.T) {
	for _, k := range ScopeKinds {
		if !k.Valid() {
			t.Errorf("%q debería ser válido", k)
		}
	}
	if ScopeKind("").Valid() || ScopeKind("Merchant").Valid() {
		t.Error("el vacío y las mayúsculas no son valores declarables")
	}
}

// El silencio separa: un modelo sin `scope` se trata como tenant, no como
// compartido (God's Nutrition, 28-nov-2026).
func TestEffectiveScopeDefaultsToTenant(t *testing.T) {
	cases := []struct {
		declared ScopeKind
		want     ScopeKind
	}{
		{"", ScopeTenant},
		{ScopeTenant, ScopeTenant},
		{ScopeMerchant, ScopeMerchant},
		{ScopeMarket, ScopeMarket},
		{ScopeShared, ScopeShared},
		{ScopeGroup, ScopeGroup},
	}
	for _, c := range cases {
		if got := c.declared.Effective(); got != c.want {
			t.Fatalf("Effective(%q) = %q, quería %q", c.declared, got, c.want)
		}
	}
	m := Model{Scope: ""}
	if got := m.EffectiveScope(); got != ScopeTenant {
		t.Fatalf("Model.EffectiveScope() = %q, quería tenant", got)
	}
}

// El dueño de datos lo aísla el kernel para la clase tenant (por omisión) y su alias merchant; group queda fuera y
// market/shared son legado inerte.
func TestScopeKind_OwnerManaged(t *testing.T) {
	cases := map[ScopeKind]bool{
		"":            true,
		ScopeTenant:   true,
		ScopeMerchant: true,
		ScopeGroup:    false,
		ScopeMarket:   false,
		ScopeShared:   false,
	}
	for k, want := range cases {
		if got := k.OwnerManaged(); got != want {
			t.Errorf("ScopeKind(%q).OwnerManaged() = %v, quería %v", k, got, want)
		}
		if got := (Model{Scope: k}).OwnerManaged(); got != want {
			t.Errorf("Model{%q}.OwnerManaged() = %v, quería %v", k, got, want)
		}
	}
}

// market y shared se aceptan (no fallan) pero avisan: son legado inerte.
func TestModelScope_LegacyScopesWarn(t *testing.T) {
	markets := map[string]interface{}{"name": "markets", "type": "jsonb"}
	for name, model := range map[string]map[string]interface{}{
		"market": scopeModel("market", markets),
		"shared": scopeModel("shared"),
	} {
		warns, err := ValidateWithOptions(mustJSON(t, aliasManifest(model)), Options{Strict: true})
		if err != nil {
			t.Fatalf("%s: no debe fallar: %v", name, err)
		}
		var found bool
		for _, w := range warns {
			if strings.Contains(w, "[scope_legacy]") && strings.Contains(w, `"`+name+`"`) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: falta el aviso scope_legacy en %v", name, warns)
		}
	}
	for _, scope := range []string{"", "tenant", "group"} {
		warns, err := ValidateWithOptions(mustJSON(t, aliasManifest(scopeModel(scope))), Options{Strict: true})
		if err != nil {
			t.Fatalf("%q: %v", scope, err)
		}
		for _, w := range warns {
			if strings.Contains(w, "scope_legacy") {
				t.Errorf("scope %q no debe avisar: %s", scope, w)
			}
		}
	}
}

// group que declara su propia data_owner_id: el motor la filtrará igual (decide por la columna viva), así que se avisa.
func TestModelScope_GroupWithOwnerColumnWarns(t *testing.T) {
	owner := map[string]interface{}{"name": "data_owner_id", "type": "uuid"}
	warns, err := ValidateWithOptions(mustJSON(t, aliasManifest(scopeModel("group", owner))), Options{Strict: true})
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, w := range warns {
		found = found || strings.Contains(w, "[scope_owner_column]")
	}
	if !found {
		t.Errorf("falta el aviso scope_owner_column en %v", warns)
	}
	for _, scope := range []string{"", "tenant"} {
		warns, err := ValidateWithOptions(mustJSON(t, aliasManifest(scopeModel(scope, owner))), Options{Strict: true})
		if err != nil {
			t.Fatalf("%q: %v", scope, err)
		}
		for _, w := range warns {
			if strings.Contains(w, "scope_owner_column") {
				t.Errorf("scope %q no debe avisar: %s", scope, w)
			}
		}
	}
}
