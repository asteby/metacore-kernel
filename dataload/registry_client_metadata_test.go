package dataload

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestRegistryClientMetadataImmutableAndCompatible(t *testing.T) {
	ctx := context.Background()
	g := newRegistry()
	p := baseCatalog("1")
	legacy := StoredProfile{ProfileKey: ProfileKey{Org: "org-a", Name: p.Name, Version: p.Version}, Profile: &p}
	want := canonicalHash(struct {
		K ProfileKey  `json:"k"`
		P *Profile    `json:"p,omitempty"`
		B *ProfileKey `json:"b,omitempty"`
		O *Overrides  `json:"o,omitempty"`
		E *ExtractDoc `json:"e,omitempty"`
	}{legacy.ProfileKey, legacy.Profile, nil, nil, nil})
	if legacy.contentHash() != want {
		t.Fatal("legacy fingerprint changed")
	}
	legacyPublished, err := g.Publish(ctx, legacy)
	if err != nil || legacyPublished.Fingerprint != want {
		t.Fatalf("legacy publish: %v", err)
	}

	p2 := baseCatalog("2")
	meta := map[string]any{"numbersPreview": map[string]any{"sourceColumns": []any{json.Number("0"), json.Number("1")}, "policy": "text"}}
	request := StoredProfile{ProfileKey: ProfileKey{Org: "org-a", Name: p2.Name, Version: p2.Version}, Profile: &p2, ClientMetadata: meta}
	first, err := g.Publish(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	meta["numbersPreview"].(map[string]any)["policy"] = "changed after publish"
	first.ClientMetadata["numbersPreview"].(map[string]any)["policy"] = "changed in return"
	got, ok, err := g.Store.Get(ctx, "org-a", p2.Name, p2.Version)
	if err != nil || !ok || got.ClientMetadata["numbersPreview"].(map[string]any)["policy"] != "text" {
		t.Fatal("stored metadata was mutated")
	}
	got.ClientMetadata["numbersPreview"].(map[string]any)["policy"] = "changed in get"
	got, _, _ = g.Store.Get(ctx, "org-a", p2.Name, p2.Version)
	if got.ClientMetadata["numbersPreview"].(map[string]any)["policy"] != "text" {
		t.Fatal("retrieved metadata aliases storage")
	}
	request.ClientMetadata = map[string]any{"numbersPreview": map[string]any{"policy": "text", "sourceColumns": []any{json.Number("0"), json.Number("1")}}}
	if _, err := g.Publish(ctx, request); err != nil {
		t.Fatalf("identical metadata replay: %v", err)
	}
	request.ClientMetadata["numbersPreview"].(map[string]any)["policy"] = "different"
	if _, err := g.Publish(ctx, request); !errors.Is(err, ErrProfileVersionExists) {
		t.Fatalf("changed metadata accepted: %v", err)
	}
	request.Org = "org-b"
	if _, err := g.Publish(ctx, request); err != nil {
		t.Fatalf("isolated org: %v", err)
	}

	// Large JSON integers must not collapse to the same hash through float64.
	a := legacy
	a.ClientMetadata = map[string]any{"x": map[string]any{"n": json.Number("9007199254740992")}}
	b := legacy
	b.ClientMetadata = map[string]any{"x": map[string]any{"n": json.Number("9007199254740993")}}
	if a.contentHash() == b.contentHash() {
		t.Fatal("distinct metadata integers share a fingerprint")
	}
	request.Version = "3"
	p3 := baseCatalog("3")
	request.Profile = &p3
	request.ClientMetadata = map[string]any{"numbersPreview": "not an object"}
	if _, err := g.Publish(ctx, request); err == nil {
		t.Fatal("invalid metadata accepted")
	}
}
