package textsearch

import "testing"

func TestSingular(t *testing.T) {
	for in, want := range map[string]string{
		"balatas": "balata", "BALATAS": "BALATA", "discos": "disco", "rótulas": "rótula",
		"amortiguadores": "amortiguador", "bases": "base", "gas": "gas", "SPC1000S": "SPC1000S", "": "",
	} {
		if got := Singular(in); got != want {
			t.Errorf("Singular(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWiden(t *testing.T) {
	for in, want := range map[string]string{"balatas": "balata", " discos ventilados ": "discos ventilado", "": ""} {
		if got := Widen(in); got != want {
			t.Errorf("Widen(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSynonyms(t *testing.T) {
	s := ParseSynonyms("Pastillas = balatas\nroto, = x; chicote=cable", nil)
	if got := s.Apply("pastilla delantera", nil); got != "balatas delantera" {
		t.Errorf("Apply = %q", got)
	}
	if got := s.Apply("chicotes", nil); got != "cable" {
		t.Errorf("Apply = %q", got)
	}
	if len(s) != 2 {
		t.Errorf("malformed pairs kept: %v", s)
	}
}

func TestPhraseSynonyms(t *testing.T) {
	s := ParseSynonyms("pastillas = balatas\npastillas de freno = balatas\nbalatas de freno=balatas", nil)
	for in, want := range map[string]string{
		"pastillas de freno":             "balatas",
		"Pastilla de frenos delanteras": "balatas delanteras",
		"balatas de freno versa":        "balatas versa",
		"pastillas versa":               "balatas versa",
		"discos de freno":               "discos de freno",
		"pastillas de":                  "balatas de",
	} {
		if got := s.Apply(in, nil); got != want {
			t.Errorf("Apply(%q) = %q, want %q", in, got, want)
		}
	}
}
