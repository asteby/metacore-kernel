package translations

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func s(v string) *string { return &v }

var opts = Options{Fields: []string{"name", "description"}, Locales: []string{"es", "en"}}

func upd(loc, field string, exp, val *string) Patch {
	return Patch{Locale: loc, Field: field, Expected: exp, Value: val}
}

func del(loc, field string, exp *string) Patch {
	return Patch{Locale: loc, Field: field, Expected: exp, Delete: true}
}

func TestApplyRejectsEmptySource(t *testing.T) {
	for _, locales := range [][]string{{"", "en"}, {"  ", "es", "en"}} {
		_, err := Apply(nil, []Patch{upd("en", "name", nil, s("Name"))}, Options{Fields: []string{"name"}, Locales: locales})
		if !errors.Is(err, ErrNotMultilingual) {
			t.Fatalf("locales %v: got %v, want ErrNotMultilingual", locales, err)
		}
	}
}

// htmlEscaped mirrors encoding/json: <, > and & inside stored strings are written as unicode escapes.
func htmlEscaped(s string) string {
	bs := string(rune(92))
	return strings.NewReplacer("<", bs+"u003c", ">", bs+"u003e", "&", bs+"u0026").Replace(s)
}

func TestApply(t *testing.T) {
	cases := []struct {
		name    string
		current string
		patches []Patch
		opts    Options
		want    string
	}{
		{"empty input creates", "", []Patch{upd("en", "name", nil, s("Shirt"))}, opts, `{"en":{"name":"Shirt"}}`},
		{"null input creates", "null", []Patch{upd("en", "name", nil, s("Shirt"))}, opts, `{"en":{"name":"Shirt"}}`},
		{"empty object creates", "{}", []Patch{upd("en", "name", nil, s("Shirt"))}, opts, `{"en":{"name":"Shirt"}}`},
		{"whitespace input creates", "  \n", []Patch{upd("en", "name", nil, s("Shirt"))}, opts, `{"en":{"name":"Shirt"}}`},
		{"update existing", `{"en":{"name":"Old"}}`, []Patch{upd("en", "name", s("Old"), s("New"))}, opts, `{"en":{"name":"New"}}`},
		{"empty string is a valid value", `{"en":{"name":"Old"}}`, []Patch{upd("en", "name", s("Old"), s(""))}, opts, `{"en":{"name":""}}`},
		{"update keeps sibling field (omit)", `{"en":{"name":"A","description":"D"}}`, []Patch{upd("en", "name", s("A"), s("B"))}, opts, `{"en":{"description":"D","name":"B"}}`},
		{"delete removes the field, keeps locale", `{"en":{"name":"A","description":"D"}}`, []Patch{del("en", "name", s("A"))}, opts, `{"en":{"description":"D"}}`},
		{"delete last field drops locale", `{"en":{"name":"A"}}`, []Patch{del("en", "name", s("A"))}, opts, `{}`},
		{"delete of absent pair is a no-op", `{"en":{"description":"D"}}`, []Patch{del("en", "name", nil)}, opts, `{"en":{"description":"D"}}`},
		{"delete of absent pair in empty bag", ``, []Patch{del("en", "name", nil)}, opts, `{}`},
		{"unknown locale keys preserved", `{"fr":{"name":"Chemise"},"en":{"name":"A"}}`, []Patch{upd("en", "name", s("A"), s("B"))}, opts, `{"en":{"name":"B"},"fr":{"name":"Chemise"}}`},
		{"unknown fields in locale preserved", `{"en":{"name":"A","legacy":"x"}}`, []Patch{upd("en", "name", s("A"), s("B"))}, opts, `{"en":{"legacy":"x","name":"B"}}`},
		{"source locale entry preserved", `{"es":{"name":"Camisa"}}`, []Patch{upd("en", "name", nil, s("Shirt"))}, opts, `{"en":{"name":"Shirt"},"es":{"name":"Camisa"}}`},
		{"non-string unknown field value preserved", `{"en":{"meta":{"a":1}}}`, []Patch{upd("en", "name", nil, s("X"))}, opts, `{"en":{"meta":{"a":1},"name":"X"}}`},
		{"multiple patches, two locales", `{}`, []Patch{upd("en", "name", nil, s("Shirt")), upd("fr", "name", nil, s("Chemise")), upd("en", "description", nil, s("Nice"))}, Options{Fields: opts.Fields, Locales: []string{"es", "en", "fr"}}, `{"en":{"description":"Nice","name":"Shirt"},"fr":{"name":"Chemise"}}`},
		{"update and delete in one request", `{"en":{"name":"A","description":"D"}}`, []Patch{upd("en", "name", s("A"), s("B")), del("en", "description", s("D"))}, opts, `{"en":{"name":"B"}}`},
		{"BCP-47 patch locale normalized", `{}`, []Patch{upd("en-US", "name", nil, s("Shirt"))}, opts, `{"en":{"name":"Shirt"}}`},
		{"underscore and case normalized", `{}`, []Patch{upd("EN_us", "name", nil, s("Shirt"))}, opts, `{"en":{"name":"Shirt"}}`},
		{"profile locales normalized", `{}`, []Patch{upd("en", "name", nil, s("Shirt"))}, Options{Fields: opts.Fields, Locales: []string{"es-MX", "en-US"}}, `{"en":{"name":"Shirt"}}`},
		{"explicit source differs from first", `{}`, []Patch{upd("es", "name", nil, s("Camisa"))}, Options{Fields: opts.Fields, Locales: []string{"es", "en"}, Source: "en"}, `{"es":{"name":"Camisa"}}`},
		{"unicode and html escaped like OPS", `{}`, []Patch{upd("en", "name", nil, s("Café <b>&"))}, opts, htmlEscaped(`{"en":{"name":"Café <b>&"}}`)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, err := Apply([]byte(c.current), c.patches, c.opts)
			if err != nil {
				t.Fatal(err)
			}
			if !json.Valid([]byte(res.New)) {
				t.Fatalf("invalid output %s", res.New)
			}
			if res.New != c.want {
				t.Fatalf("got  %s\nwant %s", res.New, c.want)
			}
		})
	}
}

func TestApplyOldIsCanonicalOriginal(t *testing.T) {
	res, err := Apply([]byte(` { "en" : {"name":"A"} , "de":{"x":"y"} } `), []Patch{upd("en", "name", s("A"), s("B"))}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if res.Old != `{"de":{"x":"y"},"en":{"name":"A"}}` {
		t.Fatalf("old = %s", res.Old)
	}
	res, _ = Apply([]byte(`null`), []Patch{upd("en", "name", nil, s("A"))}, opts)
	if res.Old != `{}` {
		t.Fatalf("old of null = %s", res.Old)
	}
}

func TestApplyDoesNotMutateInput(t *testing.T) {
	in := []byte(`{"en":{"name":"A"}}`)
	if _, err := Apply(in, []Patch{upd("en", "name", s("A"), s("B"))}, opts); err != nil {
		t.Fatal(err)
	}
	if string(in) != `{"en":{"name":"A"}}` {
		t.Fatalf("input mutated: %s", in)
	}
}

func TestApplyConflict(t *testing.T) {
	cases := []struct {
		name    string
		current string
		patch   Patch
		stored  *string
	}{
		{"stale expected on update", `{"en":{"name":"Other"}}`, upd("en", "name", s("Old"), s("New")), s("Other")},
		{"expected absent but present (concurrent create)", `{"en":{"name":"Other"}}`, upd("en", "name", nil, s("New")), s("Other")},
		{"expected present but gone (concurrent delete)", `{}`, upd("en", "name", s("Old"), s("New")), nil},
		{"stale delete", `{"en":{"name":"Other"}}`, del("en", "name", s("Old")), s("Other")},
		{"delete with expected nil but present", `{"en":{"name":"Other"}}`, del("en", "name", nil), s("Other")},
		{"delete with expected but absent", `{"en":{"description":"D"}}`, del("en", "name", s("Old")), nil},
		{"case sensitive comparison", `{"en":{"name":"old"}}`, upd("en", "name", s("Old"), s("New")), s("old")},
		{"empty string expected vs absent", `{}`, upd("en", "name", s(""), s("New")), nil},
		{"locale normalized in conflict report", `{"en":{"name":"Other"}}`, upd("en-GB", "name", nil, s("New")), s("Other")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Apply([]byte(c.current), []Patch{c.patch}, opts)
			var ce *ConflictError
			if !errors.As(err, &ce) {
				t.Fatalf("want ConflictError, got %v", err)
			}
			if ce.Code != "translation_conflict" || ce.Field != c.patch.Field || ce.Locale != "en" {
				t.Fatalf("bad conflict %+v", ce)
			}
			if (ce.Current == nil) != (c.stored == nil) || (ce.Current != nil && *ce.Current != *c.stored) {
				t.Fatalf("current = %v, want %v", ce.Current, c.stored)
			}
		})
	}
}

func TestApplySimulatedConcurrentEditors(t *testing.T) {
	stored := `{"en":{"name":"Base"}}`
	a := []Patch{upd("en", "name", s("Base"), s("From A"))}
	b := []Patch{upd("en", "name", s("Base"), s("From B"))}
	ra, err := Apply([]byte(stored), a, opts)
	if err != nil {
		t.Fatal(err)
	}
	// B read the same original; the row now holds A's write.
	_, err = Apply([]byte(ra.New), b, opts)
	var ce *ConflictError
	if !errors.As(err, &ce) || ce.Current == nil || *ce.Current != "From A" {
		t.Fatalf("B must conflict with A's value, got %v", err)
	}
	// After reloading, B succeeds.
	rb, err := Apply([]byte(ra.New), []Patch{upd("en", "name", s("From A"), s("From B"))}, opts)
	if err != nil || rb.New != `{"en":{"name":"From B"}}` {
		t.Fatalf("retry: %v %s", err, rb.New)
	}
}

func TestApplyConflictIsAtomic(t *testing.T) {
	_, err := Apply([]byte(`{"en":{"name":"A","description":"D"}}`), []Patch{
		upd("en", "name", s("A"), s("B")),
		upd("en", "description", s("stale"), s("X")),
	}, opts)
	var ce *ConflictError
	if !errors.As(err, &ce) || ce.Field != "description" {
		t.Fatalf("want description conflict, got %v", err)
	}
}

func TestApplyPolicyErrors(t *testing.T) {
	cur := []byte(`{}`)
	t.Run("locale not allowed", func(t *testing.T) {
		for _, loc := range []string{"fr", "", "es", "es-MX", "xx-en"} {
			_, err := Apply(cur, []Patch{upd(loc, "name", nil, s("x"))}, opts)
			var le *LocaleNotAllowedError
			if !errors.As(err, &le) || le.Code != "translation_locale_not_allowed" || le.Locale != loc {
				t.Fatalf("%q: got %v", loc, err)
			}
		}
	})
	t.Run("field not translatable", func(t *testing.T) {
		for _, f := range []string{"price", "", "Name", "translations"} {
			_, err := Apply(cur, []Patch{upd("en", f, nil, s("x"))}, opts)
			var fe *FieldNotTranslatableError
			if !errors.As(err, &fe) || fe.Code != "translation_field_not_translatable" || fe.Field != f {
				t.Fatalf("%q: got %v", f, err)
			}
		}
	})
	t.Run("errors are distinct types", func(t *testing.T) {
		_, e1 := Apply(cur, []Patch{upd("fr", "name", nil, s("x"))}, opts)
		_, e2 := Apply(cur, []Patch{upd("en", "price", nil, s("x"))}, opts)
		var fe *FieldNotTranslatableError
		var le *LocaleNotAllowedError
		if errors.As(e1, &fe) || errors.As(e2, &le) {
			t.Fatal("error types must not overlap")
		}
	})
	t.Run("policy error wins over conflict", func(t *testing.T) {
		_, err := Apply([]byte(`{"en":{"name":"A"}}`), []Patch{upd("en", "name", s("stale"), s("x")), upd("fr", "name", nil, s("y"))}, opts)
		var le *LocaleNotAllowedError
		if !errors.As(err, &le) {
			t.Fatalf("got %v", err)
		}
	})
}

func TestApplyNotMultilingual(t *testing.T) {
	for name, o := range map[string]Options{
		"no locales":           {Fields: opts.Fields},
		"only source":          {Fields: opts.Fields, Locales: []string{"es"}},
		"source twice":         {Fields: opts.Fields, Locales: []string{"es", "es-MX", "ES"}},
		"blank entries":        {Fields: opts.Fields, Locales: []string{"es", " ", ""}},
		"explicit source only": {Fields: opts.Fields, Locales: []string{"en", "en-US"}, Source: "en"},
	} {
		_, err := Apply([]byte(`{}`), []Patch{upd("en", "name", nil, s("x"))}, o)
		if !errors.Is(err, ErrNotMultilingual) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestApplySourceLocaleNeverPatchable(t *testing.T) {
	// OPS compared against Locales[1:] raw, so a profile listing the source
	// twice would have let the source be patched; here it cannot.
	o := Options{Fields: opts.Fields, Locales: []string{"es", "es", "en"}}
	_, err := Apply([]byte(`{}`), []Patch{upd("es", "name", nil, s("x"))}, o)
	var le *LocaleNotAllowedError
	if !errors.As(err, &le) {
		t.Fatalf("got %v", err)
	}
}

func TestApplySourceIsIndependentOfDestination(t *testing.T) {
	us := Options{Fields: []string{"name"}, Source: "es", Locales: []string{"en-US"}}
	result, err := Apply([]byte(`{"fr":{"name":"Chemise"}}`), []Patch{upd("en", "name", nil, s("Shirt"))}, us)
	if err != nil || result.New != `{"en":{"name":"Shirt"},"fr":{"name":"Chemise"}}` {
		t.Fatalf("US translation: %s, %v", result.New, err)
	}
	_, err = Apply([]byte(result.New), []Patch{upd("en", "name", nil, s("Other"))}, us)
	var conflict *ConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("stale patch: %v", err)
	}
	_, err = Apply(nil, []Patch{upd("es", "name", nil, s("Camisa"))}, us)
	var locale *LocaleNotAllowedError
	if !errors.As(err, &locale) {
		t.Fatalf("source patch: %v", err)
	}
	_, err = Apply(nil, []Patch{upd("en", "name", nil, s("Shirt"))}, Options{Fields: us.Fields, Source: "es", Locales: []string{"es-MX"}})
	if !errors.Is(err, ErrNotMultilingual) {
		t.Fatalf("MX only offers source: %v", err)
	}
}

func TestApplyLegacyJSONString(t *testing.T) {
	result, err := Apply([]byte(`"{\"fr\":{\"name\":\"Chemise\"}}"`), []Patch{upd("en", "name", nil, s("Shirt"))}, opts)
	if err != nil || result.New != `{"en":{"name":"Shirt"},"fr":{"name":"Chemise"}}` {
		t.Fatalf("legacy JSONB: %s, %v", result.New, err)
	}
}

func TestApplyInvalidPatchList(t *testing.T) {
	cur := []byte(`{}`)
	many := make([]Patch, MaxPatches+1)
	for i := range many {
		many[i] = upd("en", "name", nil, s("x"))
	}
	ok := make([]Patch, MaxPatches)
	for i := range ok {
		ok[i] = upd("en", "name", nil, s("x"))
	}
	for name, p := range map[string][]Patch{
		"nil list":             nil,
		"empty list":           {},
		"too many":             many,
		"duplicate pair":       {upd("en", "name", nil, s("a")), upd("en", "name", nil, s("b"))},
		"duplicate after norm": {upd("en", "name", nil, s("a")), upd("en-US", "name", nil, s("b"))},
		"update without value": {{Locale: "en", Field: "name"}},
	} {
		if _, err := Apply(cur, p, opts); !errors.Is(err, ErrInvalidPatch) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	// MaxPatches distinct is fine; MaxPatches duplicates is not (sanity of the bound only).
	if _, err := Apply(cur, ok, opts); !errors.Is(err, ErrInvalidPatch) {
		t.Errorf("duplicates at the bound must still fail: %v", err)
	}
	// Same field in two locales or two fields in one locale is not a duplicate.
	_, err := Apply(cur, []Patch{upd("en", "name", nil, s("a")), upd("fr", "name", nil, s("b")), upd("en", "description", nil, s("c"))},
		Options{Fields: opts.Fields, Locales: []string{"es", "en", "fr"}})
	if err != nil {
		t.Errorf("distinct pairs: %v", err)
	}
}

func TestApplyInvalidStored(t *testing.T) {
	p := []Patch{upd("en", "name", nil, s("x"))}
	for name, cur := range map[string]string{
		"not json":      `{"en":`,
		"array":         `[]`,
		"string":        `"x"`,
		"number":        `1`,
		"locale null":   `{"en":null}`,
		"locale string": `{"en":"x"}`,
		"locale array":  `{"en":[]}`,
		"field number":  `{"en":{"name":1}}`,
		"field null":    `{"en":{"name":null}}`,
		"field object":  `{"en":{"name":{}}}`,
	} {
		_, err := Apply([]byte(cur), p, opts)
		if !errors.Is(err, ErrInvalidStored) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	// Corrupt data in a locale or field we do not touch is preserved, not an error.
	res, err := Apply([]byte(`{"fr":"junk","en":{"other":1}}`), p, opts)
	if err != nil || res.New != `{"en":{"name":"x","other":1},"fr":"junk"}` {
		t.Fatalf("untouched junk: %v %s", err, res.New)
	}
}

func TestApplyEmptyLocaleObjectRemovedOnDelete(t *testing.T) {
	res, err := Apply([]byte(`{"en":{}}`), []Patch{del("en", "name", nil)}, opts)
	if err != nil || res.New != `{}` {
		t.Fatalf("%v %s", err, res.New)
	}
}

func TestLanguage(t *testing.T) {
	for in, want := range map[string]string{
		"en": "en", "EN": "en", " en ": "en", "en-US": "en", "en_US": "en",
		"pt-BR": "pt", "zh-Hant-TW": "zh", "es_MX": "es", "": "", "  ": "", "-": "", "fil": "fil",
	} {
		if got := Language(in); got != want {
			t.Errorf("Language(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAllowedLocales(t *testing.T) {
	got := Options{Locales: []string{"es-MX", "en-US", "EN", "fr_CA", "", "es"}}.AllowedLocales()
	if strings.Join(got, ",") != "en,fr" {
		t.Fatalf("got %v", got)
	}
	if got := (Options{}).AllowedLocales(); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestErrorMessages(t *testing.T) {
	if !strings.Contains((&ConflictError{Locale: "en", Field: "name"}).Error(), "en/name") {
		t.Error("conflict message")
	}
	if !strings.Contains((&LocaleNotAllowedError{Locale: "fr"}).Error(), `"fr"`) {
		t.Error("locale message")
	}
	if !strings.Contains((&FieldNotTranslatableError{Field: "price"}).Error(), `"price"`) {
		t.Error("field message")
	}
}
