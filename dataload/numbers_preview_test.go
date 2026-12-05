package dataload

import (
	"context"
	"errors"
	"testing"
)

func sampleNumbersPreview() *NumbersPreview {
	return &NumbersPreview{SourceColumns: []int{0, 2}, Mapping: NumbersMapping{RequireUniqueIdentifiers: true, Columns: []NumbersColumn{{SourceHeader: "SKU", Role: "identifier", NumericIdentifierPolicy: "safe_nonnegative_integer"}, {SourceHeader: "Stock", Role: "quantity", MissingTextValues: []string{"#N/D"}}}}, UnavailableFields: []string{"Precio"}}
}

func TestNumbersPreviewImmutableAndLegacyHash(t *testing.T) {
	p := baseCatalog("1")
	sp := StoredProfile{ProfileKey: ProfileKey{Org: "org-a", Name: p.Name, Version: p.Version}, Profile: &p}
	legacy := canonicalHash(struct {
		K ProfileKey  `json:"k"`
		P *Profile    `json:"p,omitempty"`
		B *ProfileKey `json:"b,omitempty"`
		O *Overrides  `json:"o,omitempty"`
		E *ExtractDoc `json:"e,omitempty"`
	}{sp.ProfileKey, sp.Profile, sp.Base, sp.Overrides, sp.Extract})
	if got := sp.contentHash(); got != legacy {
		t.Fatal("legacy fingerprint changed")
	}
	g := newRegistry()
	sp.NumbersPreview = sampleNumbersPreview()
	first, err := g.Publish(context.Background(), sp)
	if err != nil {
		t.Fatal(err)
	}
	if first.Fingerprint == legacy {
		t.Fatal("metadata must be fingerprinted")
	}
	sp.NumbersPreview = sampleNumbersPreview()
	sp.NumbersPreview.Mapping.Columns[0].NumericIdentifierPolicy = ""
	if _, err = g.Publish(context.Background(), sp); !errors.Is(err, ErrProfileVersionExists) {
		t.Fatalf("changed mapping: %v", err)
	}
	if _, ok, err := g.Store.Get(context.Background(), "org-b", sp.Name, sp.Version); err != nil || ok {
		t.Fatalf("other org: %v %v", ok, err)
	}
}

func TestNumbersPreviewValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*StoredProfile)
	}{
		{"shared", func(s *StoredProfile) { s.Org = "" }},
		{"no unique IDs", func(s *StoredProfile) { s.NumbersPreview.Mapping.RequireUniqueIdentifiers = false }},
		{"duplicate indices", func(s *StoredProfile) { s.NumbersPreview.SourceColumns[1] = 0 }},
		{"bad policy", func(s *StoredProfile) {
			s.NumbersPreview.Mapping.Columns[1].NumericIdentifierPolicy = "safe_nonnegative_integer"
		}},
		{"marker on text", func(s *StoredProfile) { s.NumbersPreview.Mapping.Columns[1].Role = "text" }},
		{"missing ID", func(s *StoredProfile) {
			s.NumbersPreview.Mapping.Columns[0].Role = "text"
			s.NumbersPreview.Mapping.Columns[0].NumericIdentifierPolicy = ""
		}},
		{"unavailable selected", func(s *StoredProfile) { s.NumbersPreview.UnavailableFields = []string{"SKU"} }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := baseCatalog("1")
			sp := StoredProfile{ProfileKey: ProfileKey{Org: "org-a", Name: p.Name, Version: p.Version}, Profile: &p, NumbersPreview: sampleNumbersPreview()}
			tc.mutate(&sp)
			if _, err := newRegistry().Publish(context.Background(), sp); err == nil {
				t.Fatal("invalid metadata accepted")
			}
		})
	}
}
