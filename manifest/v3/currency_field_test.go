package v3

import (
	"strings"
	"testing"
)

func TestValidateCurrencyField(t *testing.T) {
	cols := map[string]Column{
		"currency_code": {Name: "currency_code", Type: "text"},
		"code3":         {Name: "code3", Type: "varchar(3)"},
		"rate":          {Name: "rate", Type: "decimal"},
	}
	cases := []struct {
		field   string
		wantErr string
	}{
		{"", ""},
		{"currency_code", ""},
		{"code3", ""},
		{"nope", "not a declared column"},
		{"rate", "must be a text column"},
	}
	for _, c := range cases {
		errs := validateCurrencyField(0, Model{CurrencyField: c.field}, cols)
		switch {
		case c.wantErr == "" && len(errs) != 0:
			t.Errorf("%q: unexpected errors %v", c.field, errs)
		case c.wantErr != "" && (len(errs) != 1 || !strings.Contains(errs[0], c.wantErr)):
			t.Errorf("%q: errors %v, want one containing %q", c.field, errs, c.wantErr)
		}
	}
}
