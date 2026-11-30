package manifest_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/asteby/metacore-kernel/manifest"
	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

// seedManifestJSON declares a PaymentMethod model with a declarative seed block
// (key "code" + two default rows). It exercises the additive v3 seeders contract
// end-to-end: parse → validate → FromV3 carries it onto the host ModelDefinition.
const seedManifestJSON = `{
  "apiVersion": "asteby.com/v3",
  "kind": "Addon",
  "metadata": { "key": "pos", "name": "POS", "version": "0.1.0" },
  "compatibility": { "requires": [{ "key": "kernel", "version": ">=3.0.0 <4.0.0" }] },
  "models": [
    {
      "key": "PaymentMethod",
      "table": "payment_methods",
      "columns": [
        { "name": "id", "type": "uuid", "primary_key": true },
        { "name": "organization_id", "type": "uuid", "not_null": true },
        { "name": "name", "type": "text", "not_null": true },
        { "name": "code", "type": "text", "not_null": true },
        { "name": "is_active", "type": "boolean" },
        { "name": "sort_order", "type": "integer" }
      ],
      "seed": {
        "key": "code",
        "rows": [
          { "name": "Efectivo", "code": "cash", "is_active": true, "sort_order": 0 },
          { "name": "Tarjeta", "code": "card", "is_active": true, "sort_order": 1 }
        ]
      }
    }
  ]
}`

func TestV3Parse_AcceptsModelSeed(t *testing.T) {
	m, err := v3.Parse([]byte(seedManifestJSON))
	if err != nil {
		t.Fatalf("v3.Parse: %v", err)
	}
	s := m.Models[0].Seed
	if s == nil {
		t.Fatal("expected seed on model, got nil")
	}
	if s.Key != "code" {
		t.Fatalf("expected seed.key=code, got %q", s.Key)
	}
	if len(s.Rows) != 2 || s.Rows[0]["code"] != "cash" || s.Rows[1]["code"] != "card" {
		t.Fatalf("seed rows not parsed: %+v", s.Rows)
	}
}

func TestFromV3_CarriesSeedToHostModelDefinition(t *testing.T) {
	m, err := v3.Parse([]byte(seedManifestJSON))
	if err != nil {
		t.Fatalf("v3.Parse: %v", err)
	}
	out := manifest.FromV3(m)
	if len(out.ModelDefinitions) != 1 {
		t.Fatalf("expected 1 model def, got %d", len(out.ModelDefinitions))
	}
	def := out.ModelDefinitions[0]
	if def.Seed == nil {
		t.Fatal("expected def.Seed on host ModelDefinition, got nil")
	}
	if def.Seed.Key != "code" {
		t.Fatalf("expected def.Seed.Key=code, got %q", def.Seed.Key)
	}
	if len(def.Seed.Rows) != 2 || def.Seed.Rows[0]["name"] != "Efectivo" {
		t.Fatalf("seed rows lost in FromV3: %+v", def.Seed.Rows)
	}

	// The host (ops executor) consumes def.Seed as JSON; confirm the round-trip
	// keeps the natural key + rows so the seeder can read them.
	raw, err := json.Marshal(def.Seed)
	if err != nil {
		t.Fatalf("marshal seed: %v", err)
	}
	var back manifest.SeedDef
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("unmarshal seed: %v", err)
	}
	if back.Key != "code" || len(back.Rows) != 2 || back.Rows[1]["code"] != "card" {
		t.Fatalf("host seed JSON round-trip dropped data: %+v", back)
	}
}

// TestFromV3_NoSeedIsNil confirms a model without a seed block maps to a nil
// host ModelDefinition.Seed (additive, backward-compatible).
func TestFromV3_NoSeedIsNil(t *testing.T) {
	const noSeed = `{
  "apiVersion": "asteby.com/v3",
  "kind": "Addon",
  "metadata": { "key": "pos", "name": "POS", "version": "0.1.0" },
  "compatibility": { "requires": [{ "key": "kernel", "version": ">=3.0.0 <4.0.0" }] },
  "models": [
    {
      "key": "PaymentMethod",
      "table": "payment_methods",
      "columns": [ { "name": "id", "type": "uuid", "primary_key": true },
        { "name": "organization_id", "type": "uuid", "not_null": true } ]
    }
  ]
}`
	m, err := v3.Parse([]byte(noSeed))
	if err != nil {
		t.Fatalf("v3.Parse: %v", err)
	}
	out := manifest.FromV3(m)
	if out.ModelDefinitions[0].Seed != nil {
		t.Fatalf("expected nil Seed, got %+v", out.ModelDefinitions[0].Seed)
	}
}

// TestFromV3_CarriesSeedOnlyIfEmpty: `only_if_empty` survives parse (the schema
// is additionalProperties:false, so an undeclared flag would be rejected) and
// the v3 → host conversion; omitting it keeps the legacy false.
func TestFromV3_CarriesSeedOnlyIfEmpty(t *testing.T) {
	withFlag := strings.Replace(seedManifestJSON, `"key": "code",`, `"key": "code", "only_if_empty": true,`, 1)
	if withFlag == seedManifestJSON {
		t.Fatal("test fixture not patched")
	}
	m, err := v3.Parse([]byte(withFlag))
	if err != nil {
		t.Fatalf("v3.Parse rejected only_if_empty: %v", err)
	}
	if !m.Models[0].Seed.OnlyIfEmpty {
		t.Fatal("v3 seed lost only_if_empty")
	}
	def := manifest.FromV3(m).ModelDefinitions[0]
	if def.Seed == nil || !def.Seed.OnlyIfEmpty {
		t.Fatalf("host seed lost only_if_empty: %+v", def.Seed)
	}
	raw, _ := json.Marshal(def.Seed)
	if !strings.Contains(string(raw), `"only_if_empty":true`) {
		t.Fatalf("host seed JSON lacks only_if_empty: %s", raw)
	}

	plain, err := v3.Parse([]byte(seedManifestJSON))
	if err != nil {
		t.Fatal(err)
	}
	if plain.Models[0].Seed.OnlyIfEmpty || manifest.FromV3(plain).ModelDefinitions[0].Seed.OnlyIfEmpty {
		t.Fatal("only_if_empty must default to false")
	}
	rawPlain, _ := json.Marshal(manifest.FromV3(plain).ModelDefinitions[0].Seed)
	if strings.Contains(string(rawPlain), "only_if_empty") {
		t.Fatalf("default seed JSON must omit only_if_empty: %s", rawPlain)
	}
}

// A non-boolean only_if_empty must be rejected by the manifest validator (the
// schema types it as boolean), so a typo like "yes" never silently seeds.
func TestV3Parse_RejectsNonBooleanOnlyIfEmpty(t *testing.T) {
	bad := strings.Replace(seedManifestJSON, `"key": "code",`, `"key": "code", "only_if_empty": "yes",`, 1)
	_, err := v3.Parse([]byte(bad))
	if err == nil {
		t.Fatal("expected a validation error for a non-boolean only_if_empty")
	}
	// A kernel that does not know the field would say "additional properties
	// not allowed"; a kernel that knows it must complain about the TYPE.
	if strings.Contains(err.Error(), "additional properties") || !strings.Contains(err.Error(), "boolean") {
		t.Fatalf("expected a type error (boolean), got: %v", err)
	}
}
