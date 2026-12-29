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
