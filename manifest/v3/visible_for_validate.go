package v3

import (
	"fmt"
	"strings"
)

// validateVisibleFor checks every visible_for block (columns and form
// sections). The key is new, so its rules are always strict. Column and
// FormSection are shared types: the places where the host has no way to honour
// the predicate are rejected instead of being silently ignored.
//
// A key naming an addon or capability this manifest does not declare is
// allowed: it is a soft reference resolved per organization.
func validateVisibleFor(m *Manifest) []string {
	var errs []string
	for mi, mod := range m.Models {
		where := fmt.Sprintf("models[%d]", mi)
		for ci, c := range mod.Columns {
			if c.VisibleFor == nil {
				continue
			}
			at := fmt.Sprintf("%s.columns[%d].visible_for", where, ci)
			if isExtends(mod) {
				errs = append(errs, at+" is not supported on a model with extends (its fields already appear only when the addon is enabled)")
				continue
			}
			errs = append(errs, validateVisibleForKeys(at, c.VisibleFor)...)
			if mustBeFilledByUser(c) {
				errs = append(errs, fmt.Sprintf("%s is not allowed: column %q is not_null without default, hiding it would block the create form", at, c.Name))
			}
		}
		// The legacy conversion does not project these columns, so the
		// predicate would be lost without notice.
		for ei, ext := range mod.Extensions {
			for ci, c := range ext.Columns {
				if c.VisibleFor != nil {
					errs = append(errs, fmt.Sprintf("%s.extensions[%d].columns[%d].visible_for is not supported on extension columns (they already appear only when the addon is enabled)", where, ei, ci))
				}
			}
		}
		errs = append(errs, validateSectionsVisibleFor(where, mod)...)
	}
	for ci, c := range m.Connectors {
		errs = append(errs, rejectVisibleFor(fmt.Sprintf("connectors[%d]", ci), c.FormLayout, "is only supported in models[].form_layout")...)
	}
	for di, d := range m.EdgeDevices {
		errs = append(errs, rejectVisibleFor(fmt.Sprintf("edge_devices[%d]", di), d.FormLayout, "is only supported in models[].form_layout")...)
	}
	return errs
}

// validateSectionsVisibleFor checks the visible_for of a model's form sections.
func validateSectionsVisibleFor(where string, mod Model) []string {
	fl := mod.FormLayout
	if fl == nil {
		return nil
	}
	if isExtends(mod) {
		return rejectVisibleFor(where, fl, "is not supported on a model with extends (its fields already appear only when the addon is enabled)")
	}
	if fl.Mode == "steps" {
		return rejectVisibleFor(where, fl, `is not supported with form_layout.mode "steps"`)
	}
	var errs []string
	for si, s := range fl.Sections {
		if s.VisibleFor == nil {
			continue
		}
		at := fmt.Sprintf("%s.form_layout.sections[%d].visible_for", where, si)
		errs = append(errs, validateVisibleForKeys(at, s.VisibleFor)...)
		for _, c := range mod.Columns {
			if c.Section == s.Key && mustBeFilledByUser(c) {
				errs = append(errs, fmt.Sprintf("%s is not allowed: section %q contains column %q, which is not_null without default", at, s.Key, c.Name))
			}
		}
	}
	return errs
}

// rejectVisibleFor reports every section of fl that declares visible_for.
func rejectVisibleFor(where string, fl *FormLayout, why string) []string {
	if fl == nil {
		return nil
	}
	var errs []string
	for si, s := range fl.Sections {
		if s.VisibleFor != nil {
			errs = append(errs, fmt.Sprintf("%s.form_layout.sections[%d].visible_for %s", where, si, why))
		}
	}
	return errs
}

// validateVisibleForKeys checks the lists of one predicate: at least one entry,
// none blank or repeated, and addon keys shaped like addon keys.
func validateVisibleForKeys(at string, v *VisibleFor) []string {
	if len(v.Addons) == 0 && len(v.Capabilities) == 0 {
		return []string{at + " is empty (set addons or capabilities)"}
	}
	var errs []string
	check := func(list string, keys []string) {
		seen := make(map[string]struct{}, len(keys))
		for i, raw := range keys {
			key := strings.TrimSpace(raw)
			if key == "" {
				errs = append(errs, fmt.Sprintf("%s.%s[%d] is blank", at, list, i))
				continue
			}
			if _, dup := seen[key]; dup {
				errs = append(errs, fmt.Sprintf("%s.%s[%d] %q is duplicated", at, list, i, key))
			}
			seen[key] = struct{}{}
			if list == "capabilities" && key != raw {
				errs = append(errs, fmt.Sprintf("%s.%s[%d] %q has surrounding spaces and would never match", at, list, i, raw))
			}
			if list == "addons" && !addonKeyRe.MatchString(raw) {
				errs = append(errs, fmt.Sprintf("%s.%s[%d] %q is not a valid addon key", at, list, i, raw))
			}
		}
	}
	check("addons", v.Addons)
	check("capabilities", v.Capabilities)
	return errs
}

// mustBeFilledByUser reports whether a create fails when the form omits the
// column: not_null, no default, and not a readonly (system-filled) value.
func mustBeFilledByUser(c Column) bool {
	return c.NotNull && c.Default == nil && !c.Readonly
}
