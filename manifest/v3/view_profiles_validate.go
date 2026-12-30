package v3

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Rule ids of view_profiles. Every rule is a hard error in both modes: the key
// is new, so no published manifest can break. Messages are prefixed "[id] ".
const (
	RuleViewProfileKey          = "view_profiles.key"
	RuleViewProfileModel        = "view_profiles.model"
	RuleViewProfileField        = "view_profiles.field"
	RuleViewProfileDuplicate    = "view_profiles.duplicate"
	RuleViewProfileStandardOff  = "view_profiles.standard_off"
	RuleViewProfileRequired     = "view_profiles.required"
	RuleViewProfileForeignBlock = "view_profiles.foreign_block"
	RuleViewProfileRest         = "view_profiles.rest"
)

var viewProfileKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,39}$`)

// viewProfileManaged are columns the host scopes and stamps by itself: no
// profile may name them.
var viewProfileManaged = map[string]bool{"id": true, "organization_id": true, "deleted_at": true}

// viewFields is what a profile may name on one model. The value tells whether
// the field is one the user must fill in the create form.
type viewFields struct {
	fields map[string]bool
	own    bool // false = a model of another addon that this manifest extends
}

func (v *viewFields) addColumns(prefix string, cols []Column) {
	for _, c := range cols {
		if c.Name == "" || viewProfileManaged[c.Name] {
			continue
		}
		// A column that never reaches the form cannot block it.
		inForm := c.Visibility == "" || c.Visibility == "all" || c.Visibility == "modal"
		v.fields[prefix+c.Name] = v.fields[prefix+c.Name] || (inForm && mustBeFilledByUser(c))
	}
}

// viewProfileModels indexes, by "<addon_key>.<ModelKey>", every model a profile
// of this manifest may configure.
func viewProfileModels(m *Manifest) map[string]*viewFields {
	out := make(map[string]*viewFields, len(m.Models))
	for _, mod := range m.Models {
		vf := &viewFields{fields: map[string]bool{}, own: true}
		vf.addColumns("", mod.Columns)
		for _, r := range mod.Relations {
			if r.Embed && r.Name != "" {
				vf.fields[ViewRelationPrefix+r.Name] = false
			}
			// The summary is a virtual list column of this model.
			if r.Summary != nil && r.Summary.Key != "" {
				vf.fields[r.Summary.Key] = false
			}
		}
		out[m.Metadata.Key+"."+mod.Key] = vf
	}
	// Fields contributed to other models. On another addon's model they are
	// named by their own name; on an own model by the served key, since there
	// is no other addon whose names could be confused with them.
	contribute := func(target, servedPrefix string, cols []Column) {
		target = strings.TrimSpace(target)
		if target == "" {
			return
		}
		vf := out[target]
		if vf == nil {
			vf = &viewFields{fields: map[string]bool{}}
			out[target] = vf
		}
		if !vf.own {
			servedPrefix = ""
		}
		vf.addColumns(servedPrefix, cols)
	}
	for _, mod := range m.Models {
		contribute(mod.Extends, mod.Key+".", mod.Columns)
		for _, ext := range mod.Extensions {
			bag := ext.JSONBag
			if bag == "" {
				bag = "fiscal_data"
			}
			contribute(ext.TargetModel, bag+".", ext.Columns)
		}
	}
	return out
}

// validateViewProfiles checks Manifest.ViewProfiles. The output order is
// deterministic.
func validateViewProfiles(m *Manifest) []string {
	if m.ViewProfiles == nil {
		return nil
	}
	if m.Kind != KindAddon {
		return []string{fmt.Sprintf("[%s] view_profiles is only valid on kind=Addon (a preset chooses one with preset.defaults.view_profile)", RuleViewProfileKey)}
	}
	var errs []string
	models := viewProfileModels(m)
	for _, key := range sortedViewKeys(m.ViewProfiles) {
		at := fmt.Sprintf("view_profiles.%s", key)
		switch {
		case key == ViewProfileComplete:
			errs = append(errs, fmt.Sprintf("[%s] %s: %q is reserved for the host (it means no profile at all)", RuleViewProfileKey, at, key))
		case !viewProfileKeyRe.MatchString(key):
			errs = append(errs, fmt.Sprintf("[%s] view_profiles key %q must match %s", RuleViewProfileKey, key, viewProfileKeyRe))
		}
		profile := m.ViewProfiles[key]
		for _, modelKey := range sortedViewKeys(profile.Models) {
			where := fmt.Sprintf("%s.models[%s]", at, modelKey)
			known := models[modelKey]
			if known == nil {
				errs = append(errs, fmt.Sprintf("[%s] %s is neither a model of this addon nor one it extends (use \"<addon_key>.<ModelKey>\")", RuleViewProfileModel, where))
				continue
			}
			errs = append(errs, validateViewModel(where, key, profile.Models[modelKey], known)...)
		}
	}
	return errs
}

func validateViewModel(where, profileKey string, vm ViewModel, known *viewFields) []string {
	var errs []string
	add := func(rule, format string, args ...any) {
		errs = append(errs, fmt.Sprintf("[%s] ", rule)+fmt.Sprintf(format, args...))
	}
	for _, s := range []struct {
		name  string
		block *ViewSurface
	}{{"all", vm.All}, {"table", vm.Table}, {"card", vm.Card}, {"form", vm.Form}, {"detail", vm.Detail}} {
		b := s.block
		if b == nil {
			continue
		}
		at := where + "." + s.name
		level := map[string]string{}
		for _, l := range []struct {
			name   string
			fields []string
		}{{"main", b.Main}, {"secondary", b.Secondary}, {"off", b.Off}, {"order", b.Order}} {
			inOrder := map[string]bool{}
			for i, f := range l.fields {
				if _, ok := known.fields[f]; !ok {
					add(RuleViewProfileField, "%s.%s[%d] %q %s", at, l.name, i, f, unknownViewFieldReason(f, known.own))
					continue
				}
				if l.name == "order" {
					if inOrder[f] {
						add(RuleViewProfileDuplicate, "%s.order[%d] %q is repeated", at, i, f)
					}
					inOrder[f] = true
					continue
				}
				if prev, dup := level[f]; dup {
					add(RuleViewProfileDuplicate, "%s.%s[%d] %q is already in %s", at, l.name, i, f, prev)
					continue
				}
				level[f] = l.name
			}
		}
		if profileKey == ViewProfileStandard && len(b.Off) > 0 {
			add(RuleViewProfileStandardOff, "%s.off: the %q profile applies to every organization and cannot turn fields off (use secondary)", at, ViewProfileStandard)
		}
		if b.Rest != "" && b.Rest != ViewRestMain && b.Rest != ViewRestSecondary {
			add(RuleViewProfileRest, "%s.rest %q is not one of main|secondary", at, b.Rest)
		}
		if !known.own && (b.Rest != "" || len(b.Order) > 0) {
			add(RuleViewProfileForeignBlock, "%s: rest and order belong to the addon that owns the model; an extension only names its own fields", at)
		}
	}

	required := make([]string, 0, len(known.fields))
	for f, req := range known.fields {
		if req {
			required = append(required, f)
		}
	}
	sort.Strings(required)
	for _, f := range required {
		// The form surface reads "form", then "all": the first block that
		// names the field decides.
		for _, s := range []struct {
			name  string
			block *ViewSurface
		}{{"form", vm.Form}, {"all", vm.All}} {
			level := s.block.level(f)
			if level == "" {
				continue
			}
			if level != ViewRestMain {
				add(RuleViewProfileRequired, "%s.%s.%s names %q, which is not_null without default: the create form cannot hide it (add it to form.main)", where, s.name, level, f)
			}
			break
		}
	}
	return errs
}

func unknownViewFieldReason(f string, own bool) string {
	switch {
	case viewProfileManaged[f]:
		return "is managed by the host and cannot be configured"
	case !own:
		return "is not a field this addon contributes to that model"
	case strings.HasPrefix(f, ViewRelationPrefix):
		return "is not an embedded relation (embed: true) of the model"
	}
	return "is not a declared column of the model"
}

// level returns the list of the block that names the field ("main",
// "secondary" or "off"), or "" when none does.
func (b *ViewSurface) level(field string) string {
	if b == nil {
		return ""
	}
	for _, l := range []struct {
		name   string
		fields []string
	}{{"main", b.Main}, {"secondary", b.Secondary}, {"off", b.Off}} {
		for _, f := range l.fields {
			if f == field {
				return l.name
			}
		}
	}
	return ""
}

func sortedViewKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
