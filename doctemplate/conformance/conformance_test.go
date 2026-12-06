package conformance

import (
	"html"
	"strings"
	"testing"

	"github.com/asteby/metacore-kernel/doctemplate"
)

// The reference implementation conforms to its own kit.
func TestReferenceConforms(t *testing.T) {
	Run(t, Reference{})
}

func TestVectorsAreWellFormed(t *testing.T) {
	vs, fs, err := Vectors()
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) < 60 || len(fs) < 5 {
		t.Fatalf("the kit shrank: %d vectors, %d filenames", len(vs), len(fs))
	}
	seen := map[string]bool{}
	for _, v := range vs {
		if seen[v.ID] {
			t.Errorf("duplicate id %s", v.ID)
		}
		seen[v.ID] = true
		if (v.Want == nil) == (v.WantError == "") {
			t.Errorf("%s: exactly one of want / want_error", v.ID)
		}
	}
}

// brokenEngine wraps the reference and breaks one behavior; the kit must
// notice, or it would certify anything.
type brokenEngine struct {
	Reference
	hydrate func(tmpl string, ctx doctemplate.Context, opts doctemplate.Options) (string, error)
}

func (b brokenEngine) Hydrate(tmpl string, ctx doctemplate.Context, opts doctemplate.Options) (string, error) {
	return b.hydrate(tmpl, ctx, opts)
}

func TestKitCatchesBrokenEngines(t *testing.T) {
	ref := Reference{}
	cases := map[string]func(string, doctemplate.Context, doctemplate.Options) (string, error){
		"no escaping at all": func(tm string, c doctemplate.Context, o doctemplate.Options) (string, error) {
			out, err := ref.Hydrate(tm, c, o)
			return html.UnescapeString(out), err
		},
		"limits ignored": func(tm string, c doctemplate.Context, o doctemplate.Options) (string, error) {
			o.Limits = doctemplate.Limits{}
			return ref.Hydrate(tm, c, o)
		},
		"strict ignored": func(tm string, c doctemplate.Context, o doctemplate.Options) (string, error) {
			o.Strict = false
			return ref.Hydrate(tm, c, o)
		},
		"partials ignored": func(tm string, c doctemplate.Context, o doctemplate.Options) (string, error) {
			o.Partials = nil
			return ref.Hydrate(tm, c, o)
		},
		"data can inject": func(tm string, c doctemplate.Context, o doctemplate.Options) (string, error) {
			out, err := ref.Hydrate(tm, c, o)
			return strings.ReplaceAll(out, "&#123;", "{"), err
		},
	}
	for name, fn := range cases {
		fails, err := Check(brokenEngine{hydrate: fn})
		if err != nil {
			t.Fatal(err)
		}
		if len(fails) == 0 {
			t.Errorf("%s: the kit certified a broken engine", name)
		}
	}
}
