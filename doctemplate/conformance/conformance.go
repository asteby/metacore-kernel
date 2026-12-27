// Package conformance is the minimal conformance kit for a document
// renderer: language-neutral test vectors (vectors.json, embedded) that any
// implementation of the doctemplate semantics must satisfy, and a runner for
// Go implementations. The reference implementation is doctemplate.Hydrate; a
// host that re-implements the engine (a TypeScript preview, a WASM guest
// built from other tooling) loads vectors.json and checks the same cases.
//
// What the vectors pin:
//
//   - the legacy contract (tokens, blocks, sections, escaping, unknown tokens
//     expanding to nothing, comment stripping, filenames);
//   - escaping is unconditional and data cannot inject template syntax;
//   - the opt-in capabilities (translations with fallback, money in the
//     document currency and locale, dates in the document zone, partials,
//     sections over any variable, safe URLs);
//   - the bounds (partial depth/cycles/expansions, rows, output) fail with a
//     stable error code instead of exhausting memory.
//
// A vector has either "want" (the exact output) or "want_error" (the stable
// error code the call must fail with).
package conformance

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/asteby/metacore-kernel/doctemplate"
)

//go:embed vectors.json
var vectorsJSON []byte

// Vector is one conformance case.
type Vector struct {
	ID       string              `json:"id"`
	Why      string              `json:"why,omitempty"`
	Template string              `json:"template"`
	Context  doctemplate.Context `json:"context"`
	Options  VectorOptions       `json:"options,omitempty"`
	// Want is the exact expected output.
	Want *string `json:"want,omitempty"`
	// WantError is the doctemplate error code the call must fail with.
	WantError string `json:"want_error,omitempty"`
}

// VectorOptions is the JSON form of the policy fields of doctemplate.Options.
type VectorOptions struct {
	Strict      bool              `json:"strict,omitempty"`
	NestedPaths bool              `json:"nested_paths,omitempty"`
	URLSchemes  []string          `json:"url_schemes,omitempty"`
	Partials    map[string]string `json:"partials,omitempty"`
	// QR "stub" installs the deterministic encoder
	// payload -> "data:image/png;base64,QR[" + payload + "]".
	QR     string             `json:"qr,omitempty"`
	Limits doctemplate.Limits `json:"limits,omitempty"`
}

// FilenameVector is one FilenameFor case.
type FilenameVector struct {
	ID       string         `json:"id"`
	Filename string         `json:"filename"`
	Key      string         `json:"key"`
	DocID    string         `json:"doc_id"`
	Record   map[string]any `json:"record"`
	Want     string         `json:"want"`
}

type suite struct {
	Version   int              `json:"version"`
	Vectors   []Vector         `json:"vectors"`
	Filenames []FilenameVector `json:"filenames"`
}

// Version of the vector set. It only grows; a vector is never changed, only
// added (an implementation that passed version N keeps passing N).
const Version = 1

// Engine is the renderer under test.
type Engine interface {
	Hydrate(tmpl string, ctx doctemplate.Context, opts doctemplate.Options) (string, error)
	FilenameFor(filename, key string, record map[string]any, id string) string
}

// Reference is the kernel's own implementation.
type Reference struct{}

// Hydrate implements Engine.
func (Reference) Hydrate(tmpl string, ctx doctemplate.Context, opts doctemplate.Options) (string, error) {
	return doctemplate.Hydrate(tmpl, ctx, opts)
}

// FilenameFor implements Engine.
func (Reference) FilenameFor(filename, key string, record map[string]any, id string) string {
	return doctemplate.FilenameFor(filename, key, record, id)
}

func load() (suite, error) {
	var s suite
	dec := json.NewDecoder(strings.NewReader(string(vectorsJSON)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return s, err
	}
	if s.Version != Version {
		return s, fmt.Errorf("vectors.json is version %d, the package expects %d", s.Version, Version)
	}
	return s, nil
}

// Vectors returns the embedded vectors (for runners in other languages that
// want the Go view, and for tests).
func Vectors() ([]Vector, []FilenameVector, error) {
	s, err := load()
	return s.Vectors, s.Filenames, err
}

// Failure is one vector an engine did not satisfy.
type Failure struct {
	ID     string
	Detail string
}

func (f Failure) String() string { return f.ID + ": " + f.Detail }

func (o VectorOptions) options() doctemplate.Options {
	opts := doctemplate.Options{
		Strict: o.Strict, NestedPaths: o.NestedPaths, URLSchemes: o.URLSchemes,
		Partials: doctemplate.Partials(o.Partials), Limits: o.Limits,
	}
	if o.QR == "stub" {
		opts.QR = func(p string) string {
			p = strings.TrimSpace(p)
			if p == "" {
				return ""
			}
			return "data:image/png;base64,QR[" + p + "]"
		}
	}
	return opts
}

// Check runs every vector against e and returns the failures (none = the
// engine conforms).
func Check(e Engine) ([]Failure, error) {
	s, err := load()
	if err != nil {
		return nil, err
	}
	var fails []Failure
	for _, v := range s.Vectors {
		got, err := e.Hydrate(v.Template, v.Context, v.Options.options())
		switch {
		case v.WantError != "":
			var de *doctemplate.Error
			if err == nil {
				fails = append(fails, Failure{v.ID, fmt.Sprintf("expected error %s, got output %q", v.WantError, got)})
			} else if !errors.As(err, &de) || de.Code != v.WantError {
				fails = append(fails, Failure{v.ID, fmt.Sprintf("expected error %s, got %v", v.WantError, err)})
			}
		case err != nil:
			fails = append(fails, Failure{v.ID, "unexpected error: " + err.Error()})
		case v.Want == nil:
			fails = append(fails, Failure{v.ID, "vector has neither want nor want_error"})
		case got != *v.Want:
			fails = append(fails, Failure{v.ID, fmt.Sprintf("got %q want %q", got, *v.Want)})
		}
	}
	for _, f := range s.Filenames {
		if got := e.FilenameFor(f.Filename, f.Key, f.Record, f.DocID); got != f.Want {
			fails = append(fails, Failure{f.ID, fmt.Sprintf("filename got %q want %q", got, f.Want)})
		}
	}
	return fails, nil
}

// Run is Check as a Go test: one failure per vector.
func Run(t *testing.T, e Engine) {
	t.Helper()
	fails, err := Check(e)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fails {
		t.Errorf("%s", f)
	}
}
