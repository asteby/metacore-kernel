package validate

import (
	"testing"
	"time"
)

func TestParseRuleString_LaravelPipe(t *testing.T) {
	s := ParseRuleString("required|min:2|max:10|email")
	if !s.Required {
		t.Fatal("expected required")
	}
	if s.Min == nil || *s.Min != 2 {
		t.Fatalf("min=%v", s.Min)
	}
	if s.Max == nil || *s.Max != 10 {
		t.Fatalf("max=%v", s.Max)
	}
	if s.Custom != "email" {
		t.Fatalf("custom=%q", s.Custom)
	}
}

func TestParseRuleString_GoPlayground(t *testing.T) {
	s := ParseRuleString("required,min=2,max=100")
	if !s.Required || s.Min == nil || *s.Min != 2 || s.Max == nil || *s.Max != 100 {
		t.Fatalf("got %+v", s)
	}
}

func TestParseRuleString_CustomSlug(t *testing.T) {
	s := ParseRuleString("$org.tax_id_validator")
	if s.Custom != "$org.tax_id_validator" {
		t.Fatalf("custom=%q", s.Custom)
	}
}

func TestParseRuleString_RegexSlashes(t *testing.T) {
	s := ParseRuleString(`regex:/^[A-Z]{3}$/`)
	if s.Regex != `^[A-Z]{3}$` {
		t.Fatalf("regex=%q", s.Regex)
	}
}

func TestParseRuleString_In(t *testing.T) {
	s := ParseRuleString("in:active,inactive")
	if len(s.Options) != 2 || s.Options[0] != "active" {
		t.Fatalf("options=%v", s.Options)
	}
}

func TestCheck_Required(t *testing.T) {
	got := Check("", Spec{Required: true})
	if len(got) != 1 || got[0].Code != CodeRequired {
		t.Fatalf("got %#v", got)
	}
	if Check("x", Spec{Required: true}) != nil {
		t.Fatal("present value should pass")
	}
}

func TestCheck_MinMaxLength(t *testing.T) {
	min := 3.0
	max := 5.0
	got := Check("ab", Spec{Type: "string", Min: &min, Max: &max})
	if len(got) != 1 || got[0].Code != CodeMin || got[0].Params["kind"] != KindLength {
		t.Fatalf("got %#v", got)
	}
	got = Check("abcdef", Spec{Type: "string", Min: &min, Max: &max})
	if len(got) != 1 || got[0].Code != CodeMax {
		t.Fatalf("got %#v", got)
	}
	if Check("abcd", Spec{Type: "string", Min: &min, Max: &max}) != nil {
		t.Fatal("in-range should pass")
	}
}

func TestCheck_MinMaxNumeric(t *testing.T) {
	min := 1.0
	max := 10.0
	got := Check(0, Spec{Type: "int", Min: &min, Max: &max})
	if len(got) != 1 || got[0].Code != CodeMin || got[0].Params["kind"] != KindValue {
		t.Fatalf("got %#v", got)
	}
}

func TestCheck_RegexAndEmail(t *testing.T) {
	got := Check("nope", Spec{Type: "string", Regex: `^[A-Z]+$`})
	if len(got) != 1 || got[0].Code != CodeRegex {
		t.Fatalf("got %#v", got)
	}
	got = Check("not-an-email", Spec{Custom: "email"})
	if len(got) != 1 || got[0].Code != CodeEmail {
		t.Fatalf("got %#v", got)
	}
	if Check("a@b.com", Spec{Custom: "email"}) != nil {
		t.Fatal("valid email should pass")
	}
}

func TestCheck_EmptySkipsOtherRules(t *testing.T) {
	min := 3.0
	if Check("", Spec{Type: "string", Min: &min, Custom: "email"}) != nil {
		t.Fatal("optional empty should not fire min/email")
	}
}

func TestCheck_CollectsAll(t *testing.T) {
	min := 10.0
	got := Check("ab", Spec{Type: "string", Min: &min, Regex: `^[A-Z]+$`})
	if len(got) != 2 {
		t.Fatalf("want 2 issues, got %#v", got)
	}
}

func TestRegisterCustom(t *testing.T) {
	Register("test.always_fail", func(any) (string, map[string]any) {
		return "custom", map[string]any{"reason": "nope"}
	})
	got := Check("x", Spec{Custom: "test.always_fail"})
	if len(got) != 1 || got[0].Code != "custom" {
		t.Fatalf("got %#v", got)
	}
}

func TestCheck_ModelYear(t *testing.T) {
	for _, slug := range []string{"model_year", "year.model"} {
		checkModelYear(t, Spec{Type: "integer", Custom: slug})
	}
}

func checkModelYear(t *testing.T, spec Spec) {
	t.Helper()
	next := time.Now().Year() + 1
	for _, ok := range []any{2020, float64(next), "1999", nil, ""} {
		if got := Check(ok, spec); len(got) != 0 {
			t.Fatalf("model_year %v: want pass, got %v", ok, got)
		}
	}
	cases := map[any]string{next + 1: CodeMax, 1800: CodeMin}
	for v, code := range cases {
		got := Check(v, spec)
		if len(got) != 1 || got[0].Code != code {
			t.Fatalf("model_year %v: want %s, got %v", v, code, got)
		}
	}
}

func TestCheck_ParametrizedNumericKeepsValueBounds(t *testing.T) {
	min := 0.0
	for _, typ := range []string{"numeric", "numeric(18,6)", "DECIMAL(10, 2)"} {
		spec := Spec{Type: typ, Min: &min}
		if iss := Check(float64(-50), spec); len(iss) != 1 || iss[0].Code != CodeMin {
			t.Errorf("%s: -50 debe fallar con min; issues=%v", typ, iss)
		}
		if iss := Check(float64(1500.5), spec); len(iss) != 0 {
			t.Errorf("%s: 1500.5 debe pasar; issues=%v", typ, iss)
		}
		if iss := Check("abc", spec); len(iss) != 1 || iss[0].Code != CodeInvalidType {
			t.Errorf("%s: texto debe ser invalid_type; issues=%v", typ, iss)
		}
	}
}

func TestCheck_DateISO(t *testing.T) {
	spec := Spec{Type: "date", Custom: "date.iso"}
	sampleTime := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	var nilTime *time.Time

	for _, ok := range []any{
		nil, "", "   ", time.Time{}, nilTime,
		"2026-12-02",
		"2026-02-28",
		"2024-02-29",
		"2026-12-02T15:30:00Z",
		"2026-12-02T15:30:00.123Z",
		"2026-12-02T11:30:00-04:00",
		sampleTime,
		&sampleTime,
	} {
		if got := Check(ok, spec); len(got) != 0 {
			t.Errorf("date.iso %#v: want pass, got %v", ok, got)
		}
	}

	for _, bad := range []any{
		"2026-13-01",
		"2026-02-30",
		"2025-02-29",
		"02/12/2026",
		"2026-12-02 15:30:00",
		"not-a-date",
		12345,
	} {
		got := Check(bad, spec)
		if len(got) != 1 || got[0].Code != CodeDate {
			t.Errorf("date.iso %#v: want %s, got %v", bad, CodeDate, got)
		}
	}

	// Required + empty still produces required, not date.
	reqSpec := Spec{Type: "date", Required: true, Custom: "date.iso"}
	if got := Check("", reqSpec); len(got) != 1 || got[0].Code != CodeRequired {
		t.Errorf("date.iso required empty: want required, got %v", got)
	}
}

func TestCheck_DateNotPast(t *testing.T) {
	fixed := time.Date(2026, 12, 2, 14, 30, 0, 0, time.UTC)
	prev := nowFunc
	nowFunc = func() time.Time { return fixed }
	t.Cleanup(func() { nowFunc = prev })

	spec := Spec{Type: "date", Custom: "date.not_past"}

	// Empty/nil skipped; today and future pass.
	for _, ok := range []any{
		nil, "", time.Time{},
		"2026-12-02",
		"2026-12-03",
		"2026-12-02T00:00:00Z",
		"2026-12-02T23:59:59Z",
		"2026-12-05T10:00:00-04:00",
		time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
	} {
		if got := Check(ok, spec); len(got) != 0 {
			t.Errorf("date.not_past %#v: want pass, got %v", ok, got)
		}
	}

	// Yesterday and earlier fail with CodeDateNotPast.
	for _, past := range []any{
		"2026-12-01",
		"2020-01-01",
		"2026-12-01T23:59:59Z",
		time.Date(2026, 12, 1, 23, 59, 59, 0, time.UTC),
	} {
		got := Check(past, spec)
		if len(got) != 1 || got[0].Code != CodeDateNotPast {
			t.Errorf("date.not_past %#v: want %s, got %v", past, CodeDateNotPast, got)
		}
	}

	// Invalid format fails with CodeDate.
	if got := Check("not-a-date", spec); len(got) != 1 || got[0].Code != CodeDate {
		t.Errorf("date.not_past bad format: want %s, got %v", CodeDate, got)
	}
}

func TestCheck_DateFuture(t *testing.T) {
	fixed := time.Date(2026, 12, 2, 14, 30, 0, 0, time.UTC)
	prev := nowFunc
	nowFunc = func() time.Time { return fixed }
	t.Cleanup(func() { nowFunc = prev })

	spec := Spec{Type: "date", Custom: "date.future"}

	// Empty/nil skipped; tomorrow (bare date) and instants strictly > now pass.
	for _, ok := range []any{
		nil, "", time.Time{},
		"2026-12-03",
		"2027-01-15",
		"2026-12-02T14:30:01Z",
		"2026-12-02T11:00:00-04:00", // 15:00:00Z > 14:30:00Z
		fixed.Add(time.Second),
	} {
		if got := Check(ok, spec); len(got) != 0 {
			t.Errorf("date.future %#v: want pass, got %v", ok, got)
		}
	}

	// Today (bare date), exact now, and past fail with CodeDateFuture.
	for _, bad := range []any{
		"2026-12-02",
		"2026-12-01",
		"2026-12-02T14:30:00Z",
		"2026-12-02T14:29:59Z",
		fixed,
		fixed.Add(-time.Hour),
	} {
		got := Check(bad, spec)
		if len(got) != 1 || got[0].Code != CodeDateFuture {
			t.Errorf("date.future %#v: want %s, got %v", bad, CodeDateFuture, got)
		}
	}

	// Invalid format fails with CodeDate.
	if got := Check("2026-99-99", spec); len(got) != 1 || got[0].Code != CodeDate {
		t.Errorf("date.future bad format: want %s, got %v", CodeDate, got)
	}
}
