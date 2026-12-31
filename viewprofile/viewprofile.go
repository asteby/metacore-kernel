// Package viewprofile resolves view profiles: which fields of a model are
// shown, which are one tap away and which are off, per surface, for one
// organization. Pure, no I/O: the host builds the layers and the field list,
// and uses the result to serve metadata and to preview a change.
//
// It is presentation only. Permissions, visibility and hidden are applied by
// the host BEFORE this package (Field.Surfaces and the field list itself), so
// a profile can never make something appear where it could not be. It fails
// open: a name nobody knows is ignored and a field nobody names is shown.
package viewprofile

import (
	"fmt"
	"slices"
	"sort"

	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

// Levels of a field on a surface.
const (
	LevelMain      = "main"
	LevelSecondary = "secondary"
	LevelOff       = "off"
)

// Surfaces.
const (
	SurfaceTable  = "table"
	SurfaceCard   = "card"
	SurfaceForm   = "form"
	SurfaceDetail = "detail"
)

// Sources of a layer, and so of a level.
const (
	SourceHost     = "host"
	SourceTemplate = "template"
	SourcePreset   = "preset"
	SourceOrg      = "org"
)

// Reserved profile keys.
const (
	ProfileStandard = v3.ViewProfileStandard
	ProfileComplete = v3.ViewProfileComplete
)

// Values of Assignment.Forced.
const (
	ForcedRequired = "required"
	ForcedControls = "controls"
	ForcedOrgUnmet = "org_unmet"
)

// Codes of Issue.
const (
	CodeUnknownModel   = "unknown_model"
	CodeUnknownField   = "unknown_field"
	CodeDuplicateField = "duplicate_field"
	CodeRequiredField  = "required_field"
	CodeInvalidRest    = "invalid_rest"
)

// Layer is the configuration of ONE model coming from one source. Layers are
// passed in order: the last one that names a field wins.
//
// For the "complete" profile the caller passes only the org layer (or none,
// and then there is nothing to resolve).
type Layer struct {
	Source string
	Model  v3.ViewModel
	// Rename maps an addon's own field names to the served keys, for the layer
	// of an addon that extends the model. When it is not nil, a name it does
	// not list is ignored and so are rest and order: an extension only speaks
	// for its own fields.
	Rename map[string]string
}

// Field is one field of the model as the host serves it today.
type Field struct {
	Name       string   // served key, or "relation:<name>"
	Surfaces   []string // surfaces where it can appear today
	Required   bool     // not_null, no default, not readonly: the create form needs it
	OrgUnmet   bool     // visible_for not met by the organization
	CardHidden bool     // card_role "hidden"
	Controls   []string // served keys whose visible_when / depends_on points at this one
}

// Assignment is the resolved level of a field on a surface.
type Assignment struct {
	Level  string `json:"level"`
	Source string `json:"source"` // host|template|preset|org; "" = nobody named it
	// Forced says a rule decides the level, whatever the layers say:
	// required (always set on a required field of the form), controls (raised to
	// show a field that depends on it) or org_unmet (lowered).
	Forced   string `json:"forced,omitempty"`
	Explicit bool   `json:"-"` // named by a card block, not inherited
}

// Resolved is the result for one model.
type Resolved struct {
	// Fields is field -> surface. An absent surface means the field does not go
	// there.
	Fields map[string]map[string]Assignment
	// Order is surface -> served keys that go first. Absent = current order.
	Order map[string][]string
}

var surfaces = []string{SurfaceTable, SurfaceCard, SurfaceForm, SurfaceDetail}

// chain returns the blocks a surface reads within one layer, first wins.
func chain(m v3.ViewModel, surface string) []*v3.ViewSurface {
	switch surface {
	case SurfaceTable:
		return []*v3.ViewSurface{m.Table, m.All}
	case SurfaceCard:
		return []*v3.ViewSurface{m.Card, m.Table, m.All}
	case SurfaceForm:
		return []*v3.ViewSurface{m.Form, m.All}
	case SurfaceDetail:
		return []*v3.ViewSurface{m.Detail, m.Form, m.All}
	}
	return nil
}

// Resolve computes the level of every field on every surface where it can
// appear. It never fails and does not modify its arguments.
func Resolve(layers []Layer, fields []Field) Resolved {
	out := Resolved{Fields: make(map[string]map[string]Assignment, len(fields)), Order: map[string][]string{}}
	for _, f := range fields {
		out.Fields[f.Name] = map[string]Assignment{}
	}
	for _, surface := range surfaces {
		named, rest, order := collapse(layers, surface)
		for _, f := range fields {
			if !slices.Contains(f.Surfaces, surface) {
				continue
			}
			a, ok := named[f.Name]
			if !ok {
				a = rest
			}
			// The organization does not have what this field is for: one tap
			// away, unless it was asked for by name.
			if f.OrgUnmet && a.Level == LevelMain && (!ok || a.Source != SourceOrg) {
				a.Level, a.Forced = LevelSecondary, ForcedOrgUnmet
			}
			if surface == SurfaceForm && f.Required {
				a.Level, a.Forced = LevelMain, ForcedRequired
			}
			// A field kept out of the card only gets in when a card block
			// asks for it.
			if surface == SurfaceCard && f.CardHidden && (!a.Explicit || a.Level == LevelOff) {
				continue
			}
			out.Fields[f.Name][surface] = a
		}
		if surface == SurfaceForm {
			raiseControllers(fields, out.Fields)
		}
		if o := knownOrder(order, surface, out.Fields); len(o) > 0 {
			out.Order[surface] = o
		}
	}
	return out
}

// collapse folds the layers for one surface: the winning assignment of every
// named field, the level of the unnamed ones and the order.
func collapse(layers []Layer, surface string) (named map[string]Assignment, rest Assignment, order []string) {
	named = map[string]Assignment{}
	rest = Assignment{Level: LevelMain}
	for _, l := range layers {
		seen := map[string]bool{}
		restSet, orderSet := false, false
		for i, b := range chain(l.Model, surface) {
			if b == nil {
				continue
			}
			// Listed twice (invalid): the most visible level wins.
			for _, list := range []struct {
				level string
				names []string
			}{{LevelMain, b.Main}, {LevelSecondary, b.Secondary}, {LevelOff, b.Off}} {
				for _, name := range list.names {
					if l.Rename != nil {
						served, ok := l.Rename[name]
						if !ok {
							continue
						}
						name = served
					}
					if seen[name] {
						continue
					}
					seen[name] = true
					named[name] = Assignment{Level: list.level, Source: l.Source, Explicit: surface == SurfaceCard && i == 0}
				}
			}
			if l.Rename != nil {
				continue
			}
			if !restSet && (b.Rest == LevelMain || b.Rest == LevelSecondary) {
				rest, restSet = Assignment{Level: b.Rest, Source: l.Source}, true
			}
			if !orderSet && len(b.Order) > 0 {
				order, orderSet = b.Order, true
			}
		}
	}
	return named, rest, order
}

// raiseControllers makes the field that shows or feeds others at least as
// visible as the most visible of them, transitively. Levels only go up, so the
// loop ends and its result does not depend on the order.
func raiseControllers(fields []Field, levels map[string]map[string]Assignment) {
	for changed := true; changed; {
		changed = false
		for _, f := range fields {
			own, ok := levels[f.Name][SurfaceForm]
			if !ok {
				continue
			}
			best := own.Level
			for _, dep := range f.Controls {
				if d, ok := levels[dep][SurfaceForm]; ok && rank(d.Level) < rank(best) {
					best = d.Level
				}
			}
			if best != own.Level {
				own.Level, own.Forced = best, ForcedControls
				levels[f.Name][SurfaceForm] = own
				changed = true
			}
		}
	}
}

func rank(level string) int {
	switch level {
	case LevelOff:
		return 2
	case LevelSecondary:
		return 1
	}
	return 0
}

// knownOrder keeps the names that go on the surface, once each.
func knownOrder(order []string, surface string, levels map[string]map[string]Assignment) []string {
	var out []string
	for _, name := range order {
		if _, ok := levels[name][surface]; ok && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// Issue is one problem found by ValidateModels.
type Issue struct {
	Path    string `json:"path"` // e.g. "models.products.Product.all.off[0]"
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ValidateModels checks the shape and the names of a preset or organization
// configuration against the host's catalog: known is "<addon_key>.<ModelKey>"
// -> its fields, by served key. The order of the result is deterministic.
//
// A required field may be named in all.off as long as form.main names it too.
func ValidateModels(models map[string]v3.ViewModel, known map[string][]Field) []Issue {
	var issues []Issue
	keys := make([]string, 0, len(models))
	for k := range models {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		at := "models." + key
		catalog, ok := known[key]
		if !ok {
			issues = append(issues, Issue{at, CodeUnknownModel, fmt.Sprintf("model %q does not exist", key)})
			continue
		}
		fields := make(map[string]Field, len(catalog))
		for _, f := range catalog {
			fields[f.Name] = f
		}
		issues = append(issues, validateModel(at, models[key], fields)...)
	}
	return issues
}

type mention struct{ level, path string }

func validateModel(at string, m v3.ViewModel, fields map[string]Field) []Issue {
	var issues []Issue
	named := map[string]map[string]mention{} // block -> field -> where
	for _, s := range []struct {
		name  string
		block *v3.ViewSurface
	}{{"all", m.All}, {SurfaceTable, m.Table}, {SurfaceCard, m.Card}, {SurfaceForm, m.Form}, {SurfaceDetail, m.Detail}} {
		if s.block == nil {
			continue
		}
		b := s.block
		levels := map[string]mention{}
		named[s.name] = levels
		for _, l := range []struct {
			name  string
			names []string
		}{{LevelMain, b.Main}, {LevelSecondary, b.Secondary}, {LevelOff, b.Off}, {"order", b.Order}} {
			ordered := map[string]bool{}
			for i, name := range l.names {
				path := fmt.Sprintf("%s.%s.%s[%d]", at, s.name, l.name, i)
				if _, ok := fields[name]; !ok {
					issues = append(issues, Issue{path, CodeUnknownField, fmt.Sprintf("field %q does not exist in this model", name)})
					continue
				}
				if l.name == "order" {
					if ordered[name] {
						issues = append(issues, Issue{path, CodeDuplicateField, fmt.Sprintf("field %q is repeated in order", name)})
					}
					ordered[name] = true
					continue
				}
				if prev, dup := levels[name]; dup {
					issues = append(issues, Issue{path, CodeDuplicateField, fmt.Sprintf("field %q is already listed in %s", name, prev.level)})
					continue
				}
				levels[name] = mention{l.name, path}
			}
		}
		if b.Rest != "" && b.Rest != LevelMain && b.Rest != LevelSecondary {
			issues = append(issues, Issue{at + "." + s.name + ".rest", CodeInvalidRest, fmt.Sprintf("rest %q is not main or secondary", b.Rest)})
		}
	}

	names := make([]string, 0, len(fields))
	for n, f := range fields {
		if f.Required && slices.Contains(f.Surfaces, SurfaceForm) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		w, ok := named[SurfaceForm][n]
		if !ok {
			w, ok = named["all"][n]
		}
		if ok && w.level != LevelMain {
			issues = append(issues, Issue{w.path, CodeRequiredField, fmt.Sprintf("field %q is required: the form must show it (add it to form.main)", n)})
		}
	}
	return issues
}
