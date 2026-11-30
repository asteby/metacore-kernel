package relsummary

import (
	"strings"
	"testing"
)

func TestPlaceholders(t *testing.T) {
	got, err := Placeholders("{quantity} x {product_name} ({quantity})")
	if err != nil || len(got) != 2 || got[0] != "quantity" || got[1] != "product_name" {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, bad := range []string{"", "  ", "no placeholder", "{a", "a}", "{A}", "{a b}", "{}", "{1a}", strings.Repeat("x", MaxTemplateRunes) + "{a}"} {
		if _, err := Placeholders(bad); err == nil {
			t.Errorf("Placeholders(%q) should fail", bad)
		}
	}
}

func TestClampLimit(t *testing.T) {
	for in, want := range map[int]int{-1: DefaultLimit, 0: DefaultLimit, 1: 1, MaxLimit: MaxLimit, MaxLimit + 5: MaxLimit} {
		if got := ClampLimit(in); got != want {
			t.Errorf("ClampLimit(%d)=%d want %d", in, got, want)
		}
	}
}

func TestRenderAndClean(t *testing.T) {
	if got := Render("{quantity} x {name}", map[string]string{"quantity": "2", "name": "Whey\n\tProtein"}); got != "2 x Whey Protein" {
		t.Fatalf("got %q", got)
	}
	if got := Render("{a}{b}", nil); got != "" {
		t.Fatalf("empty row should render empty, got %q", got)
	}
	long := Clean(strings.Repeat("ñ", 500))
	if r := []rune(long); len(r) != MaxItemRunes || r[len(r)-1] != '…' {
		t.Fatalf("not cut: %d", len(r))
	}
}

func TestFallbackGrammar(t *testing.T) {
	got, err := Placeholders("{qty|1} x {name|sin nombre}")
	if err != nil || len(got) != 2 || got[0] != "qty" || got[1] != "name" {
		t.Fatalf("%v %v", got, err)
	}
	if out := Render("{qty|1} x {name|sin nombre}", map[string]string{"qty": "", "name": ""}); out != "1 x sin nombre" {
		t.Fatalf("fallbacks: %q", out)
	}
	if out := Render("{qty|1} x {name|sin nombre}", map[string]string{"qty": "2", "name": "Whey"}); out != "2 x Whey" {
		t.Fatalf("values win: %q", out)
	}
	for _, bad := range []string{"{a|" + strings.Repeat("x", MaxFallbackRunes+1) + "}", "{a|b{c}", "{A|x}"} {
		if _, err := Placeholders(bad); err == nil {
			t.Errorf("%q should fail", bad)
		}
	}
}
