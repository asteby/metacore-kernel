package viewprofile

import (
	"encoding/json"
	"reflect"
	"testing"

	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

func model(t *testing.T, raw string) v3.ViewModel {
	t.Helper()
	var m v3.ViewModel
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func layer(t *testing.T, source, raw string) Layer {
	return Layer{Source: source, Model: model(t, raw)}
}

func field(name string) Field { return Field{Name: name, Surfaces: surfaces} }

// levels renders the result of one field as table/card/form/detail.
func levels(r Resolved, name string) string {
	out := ""
	for _, s := range surfaces {
		a, ok := r.Fields[name][s]
		switch {
		case !ok:
			out += "-"
		case a.Level == LevelMain:
			out += "M"
		case a.Level == LevelSecondary:
			out += "s"
		case a.Level == LevelOff:
			out += "X"
		default:
			out += "?"
		}
	}
	return out
}

func TestResolve_InheritanceWithinALayer(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{}`, "MMMM"},
		{`{"all": {"off": ["f"]}}`, "XXXX"},
		{`{"table": {"off": ["f"]}}`, "XXMM"},
		{`{"form": {"off": ["f"]}}`, "MMXX"},
		{`{"card": {"off": ["f"]}}`, "MXMM"},
		{`{"detail": {"off": ["f"]}}`, "MMMX"},
		{`{"all": {"off": ["f"]}, "table": {"main": ["f"]}, "form": {"secondary": ["f"]}}`, "MMss"},
		{`{"all": {"off": ["f"]}, "table": {"main": ["f"]}, "card": {"secondary": ["f"]}, "form": {"main": ["f"]}, "detail": {"off": ["f"]}}`, "MsMX"},
		{`{"table": {"rest": "secondary"}}`, "ssMM"},
		{`{"all": {"rest": "secondary"}, "form": {"rest": "main"}}`, "ssMM"},
		// Invalid input: still a deterministic, visible answer.
		{`{"all": {"main": ["f"], "off": ["f"]}}`, "MMMM"},
		{`{"all": {"rest": "off"}}`, "MMMM"},
	} {
		r := Resolve([]Layer{layer(t, SourceTemplate, tc.raw)}, []Field{field("f")})
		if got := levels(r, "f"); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.raw, got, tc.want)
		}
	}
}

func TestResolve_LastLayerThatNamesTheFieldWins(t *testing.T) {
	layers := []Layer{
		layer(t, SourceHost, `{"all": {"secondary": ["a", "b", "c", "d", "unknown"]}}`),
		layer(t, SourceTemplate, `{"form": {"main": ["b"], "rest": "secondary"}}`),
		layer(t, SourcePreset, `{"all": {"off": ["b", "c"]}}`),
		layer(t, SourceOrg, `{"form": {"main": ["c"]}}`),
	}
	r := Resolve(layers, []Field{field("a"), field("b"), field("c"), field("e")})
	for name, want := range map[string]string{"a": "ssss", "b": "XXXX", "c": "XXMM", "e": "MMss"} {
		if got := levels(r, name); got != want {
			t.Errorf("%s: got %s, want %s", name, got, want)
		}
	}
	for _, tc := range []struct{ name, surface, source string }{
		{"a", SurfaceTable, SourceHost}, {"b", SurfaceForm, SourcePreset},
		{"c", SurfaceForm, SourceOrg}, {"c", SurfaceTable, SourcePreset},
		{"e", SurfaceForm, SourceTemplate}, // rest belongs to the layer that set it
		{"e", SurfaceTable, ""},            // nobody
	} {
		if got := r.Fields[tc.name][tc.surface].Source; got != tc.source {
			t.Errorf("%s/%s: source %q, want %q", tc.name, tc.surface, got, tc.source)
		}
	}
	if _, ok := r.Fields["unknown"]; ok {
		t.Error("an unknown field must be ignored")
	}
	if again := Resolve(layers, []Field{field("a"), field("b"), field("c"), field("e")}); !reflect.DeepEqual(r, again) {
		t.Error("not deterministic")
	}
}

func TestResolve_LastRestWins(t *testing.T) {
	r := Resolve([]Layer{
		layer(t, SourceTemplate, `{"all": {"rest": "secondary"}}`),
		layer(t, SourceOrg, `{"form": {"rest": "main"}}`),
	}, []Field{field("f")})
	if got := levels(r, "f"); got != "ssMM" {
		t.Errorf("got %s", got)
	}
}

func TestResolve_OrgUnmet(t *testing.T) {
	f := field("f")
	f.OrgUnmet = true
	for _, tc := range []struct{ source, raw, want string }{
		{SourceTemplate, `{}`, "ssss"},
		{SourceTemplate, `{"all": {"main": ["f"]}}`, "ssss"},
		{SourceTemplate, `{"all": {"off": ["f"]}}`, "XXXX"},
		{SourceOrg, `{"all": {"main": ["f"]}}`, "MMMM"},
		{SourceOrg, `{"form": {"main": ["f"]}}`, "ssMM"},
		{SourceOrg, `{"all": {"rest": "main"}}`, "ssss"}, // rest does not name it
	} {
		r := Resolve([]Layer{layer(t, tc.source, tc.raw)}, []Field{f})
		if got := levels(r, "f"); got != tc.want {
			t.Errorf("%s %s: got %s, want %s", tc.source, tc.raw, got, tc.want)
		}
	}
	if got := Resolve(nil, []Field{f}).Fields["f"][SurfaceTable].Forced; got != ForcedOrgUnmet {
		t.Errorf("forced = %q", got)
	}
}

func TestResolve_RequiredIsAlwaysMainInTheForm(t *testing.T) {
	f := field("f")
	f.Required, f.OrgUnmet = true, true
	r := Resolve([]Layer{layer(t, SourceOrg, `{"all": {"off": ["f"]}}`)}, []Field{f})
	if got := levels(r, "f"); got != "XXMX" {
		t.Errorf("got %s", got)
	}
	want := Assignment{Level: LevelMain, Source: SourceOrg, Forced: ForcedRequired}
	if got := r.Fields["f"][SurfaceForm]; got != want {
		t.Errorf("got %+v", got)
	}
	// Marked also when the layers already show it: the panel locks it.
	if got := Resolve(nil, []Field{f}).Fields["f"][SurfaceForm].Forced; got != ForcedRequired {
		t.Errorf("forced = %q", got)
	}
}

func TestResolve_ControllersFollowTheirDependents(t *testing.T) {
	a, b, c, d := field("a"), field("b"), field("c"), field("d")
	a.Controls, b.Controls, c.Controls = []string{"b"}, []string{"c"}, []string{"a", "gone"} // chain with a cycle
	d.Controls = []string{"x"}
	x := Field{Name: "x", Surfaces: []string{SurfaceTable}} // never in the form
	layers := []Layer{layer(t, SourceTemplate, `{"all": {"off": ["a", "d"], "secondary": ["b"], "main": ["c", "x"]}}`)}
	r := Resolve(layers, []Field{a, b, c, d, x})
	for name, want := range map[string]string{"a": "XXMX", "b": "ssMs", "c": "MMMM", "d": "XXXX", "x": "M---"} {
		if got := levels(r, name); got != want {
			t.Errorf("%s: got %s, want %s", name, got, want)
		}
	}
	if got := r.Fields["a"][SurfaceForm].Forced; got != ForcedControls {
		t.Errorf("forced = %q", got)
	}
	if got := r.Fields["c"][SurfaceForm].Forced; got != "" {
		t.Errorf("c is not forced, got %q", got)
	}
}

func TestResolve_CardHidden(t *testing.T) {
	f := field("f")
	f.CardHidden = true
	for _, tc := range []struct{ raw, want string }{
		{`{}`, "M-MM"},
		{`{"all": {"main": ["f"]}}`, "M-MM"},
		{`{"table": {"main": ["f"]}}`, "M-MM"},
		{`{"card": {"rest": "main"}}`, "M-MM"},
		{`{"card": {"main": ["f"]}}`, "MMMM"},
		{`{"card": {"secondary": ["f"]}}`, "MsMM"},
		{`{"card": {"off": ["f"]}}`, "M-MM"},
	} {
		if got := levels(Resolve([]Layer{layer(t, SourceTemplate, tc.raw)}, []Field{f}), "f"); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.raw, got, tc.want)
		}
	}
	// A later layer that speaks of the field without a card block takes it out.
	r := Resolve([]Layer{
		layer(t, SourceTemplate, `{"card": {"main": ["f"]}}`),
		layer(t, SourceOrg, `{"all": {"secondary": ["f"]}}`),
	}, []Field{f})
	if got := levels(r, "f"); got != "s-ss" {
		t.Errorf("got %s", got)
	}
}

func TestResolve_NeverAddsASurface(t *testing.T) {
	f := Field{Name: "relation:lines", Surfaces: []string{SurfaceForm, SurfaceDetail}}
	r := Resolve([]Layer{layer(t, SourceOrg, `{"all": {"main": ["relation:lines"]}, "table": {"main": ["relation:lines"]}}`)}, []Field{f, {Name: "none"}})
	if got := levels(r, "relation:lines"); got != "--MM" {
		t.Errorf("got %s", got)
	}
	if got := levels(r, "none"); got != "----" {
		t.Errorf("got %s", got)
	}
}

func TestResolve_RenameSpeaksOnlyForItsOwnFields(t *testing.T) {
	ext := layer(t, SourceTemplate, `{"all": {"off": ["width", "name"], "rest": "secondary", "order": ["width"]}}`)
	ext.Rename = map[string]string{"width": "Size.width"}
	r := Resolve([]Layer{ext}, []Field{field("name"), field("width"), field("Size.width")})
	for name, want := range map[string]string{"name": "MMMM", "width": "MMMM", "Size.width": "XXXX"} {
		if got := levels(r, name); got != want {
			t.Errorf("%s: got %s, want %s", name, got, want)
		}
	}
	if len(r.Order) != 0 {
		t.Errorf("order = %v", r.Order)
	}
}

func TestResolve_Order(t *testing.T) {
	r := Resolve([]Layer{
		layer(t, SourceTemplate, `{"all": {"order": ["a", "b"]}, "table": {"order": ["b", "gone", "a", "b"]}}`),
		layer(t, SourceOrg, `{"form": {"order": ["b"]}}`),
	}, []Field{field("a"), field("b")})
	want := map[string][]string{
		SurfaceTable: {"b", "a"}, SurfaceCard: {"b", "a"}, SurfaceForm: {"b"}, SurfaceDetail: {"b"},
	}
	if !reflect.DeepEqual(r.Order, want) {
		t.Errorf("got %v, want %v", r.Order, want)
	}
	if got := Resolve(nil, []Field{field("a")}).Order; len(got) != 0 {
		t.Errorf("no layer, no order: %v", got)
	}
}

// "complete" is the org layer alone: everything shown, except what the
// organization itself decided.
func TestResolve_Complete(t *testing.T) {
	fields := []Field{field("a"), field("b")}
	r := Resolve(nil, fields)
	for _, f := range fields {
		for s, a := range r.Fields[f.Name] {
			if a != (Assignment{Level: LevelMain}) {
				t.Errorf("%s/%s = %+v", f.Name, s, a)
			}
		}
	}
	r = Resolve([]Layer{layer(t, SourceOrg, `{"all": {"off": ["b"]}}`)}, fields)
	if levels(r, "a") != "MMMM" || levels(r, "b") != "XXXX" {
		t.Errorf("got %s %s", levels(r, "a"), levels(r, "b"))
	}
}

func TestResolve_DoesNotModifyItsInput(t *testing.T) {
	l := []Layer{layer(t, SourceTemplate, `{"all": {"off": ["b"], "order": ["b", "a"]}}`)}
	a := field("a")
	a.Controls = []string{"b"}
	f := []Field{a, field("b")}
	before, _ := json.Marshal([]any{l, f})
	r := Resolve(l, f)
	r.Order[SurfaceTable][0] = "changed"
	if after, _ := json.Marshal([]any{l, f}); string(after) != string(before) {
		t.Error("the input changed")
	}
}

func TestValidateModels(t *testing.T) {
	name := field("name")
	name.Required = true
	folio := Field{Name: "folio", Surfaces: []string{SurfaceTable}, Required: true}
	known := map[string][]Field{"shop.Product": {name, folio, field("weight"), field("Size.width")}}
	parse := func(raw string) map[string]v3.ViewModel {
		var m map[string]v3.ViewModel
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	for _, ok := range []string{
		`{}`,
		`{"shop.Product": {"all": {"off": ["weight", "folio", "Size.width"], "rest": "secondary"}, "form": {"order": ["name", "weight"]}}}`,
		`{"shop.Product": {"all": {"off": ["name"]}, "form": {"main": ["name"]}}}`,
		`{"shop.Product": {"table": {"off": ["name"]}}}`,
	} {
		if got := ValidateModels(parse(ok), known); len(got) != 0 {
			t.Errorf("%s: %+v", ok, got)
		}
	}
	for _, tc := range []struct {
		raw  string
		want [][2]string
	}{
		{`{"shop.Nope": {"all": {"off": ["x"]}}, "a.B": {}}`, [][2]string{{"models.a.B", CodeUnknownModel}, {"models.shop.Nope", CodeUnknownModel}}},
		{`{"shop.Product": {"all": {"off": ["weight", "nope"]}, "table": {"order": ["gone"]}}}`,
			[][2]string{{"models.shop.Product.all.off[1]", CodeUnknownField}, {"models.shop.Product.table.order[0]", CodeUnknownField}}},
		{`{"shop.Product": {"form": {"main": ["weight"], "off": ["weight"], "order": ["name", "name"]}}}`,
			[][2]string{{"models.shop.Product.form.off[0]", CodeDuplicateField}, {"models.shop.Product.form.order[1]", CodeDuplicateField}}},
		{`{"shop.Product": {"all": {"off": ["name"]}}}`, [][2]string{{"models.shop.Product.all.off[0]", CodeRequiredField}}},
		{`{"shop.Product": {"all": {"main": ["name"]}, "form": {"secondary": ["name"]}}}`, [][2]string{{"models.shop.Product.form.secondary[0]", CodeRequiredField}}},
		{`{"shop.Product": {"detail": {"rest": "off"}}}`, [][2]string{{"models.shop.Product.detail.rest", CodeInvalidRest}}},
	} {
		var got [][2]string
		for _, i := range ValidateModels(parse(tc.raw), known) {
			if i.Message == "" {
				t.Errorf("%s: empty message", i.Path)
			}
			got = append(got, [2]string{i.Path, i.Code})
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.raw, got, tc.want)
		}
	}
}
