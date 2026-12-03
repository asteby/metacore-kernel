// Package translations applies per-field translation patches to a record's
// `translations` JSON bag. It is pure and stdlib-only so any host (the Go
// server, a WASM module, an importer, an agent) enforces exactly the same
// semantics: which fields are translatable comes from the manifest
// (manifest/v3 Model.TranslatableFields), which languages are allowed comes
// from the host's policy (injected via Options; this package reads no
// markets, branches or database), and the merge itself lives here.
//
// Stored shape: {"<lang>": {"<field>": "<text>", ...}, ...}. Unknown locale
// keys and unknown fields inside a locale are preserved.
//
// Per (locale, field) pair there are three intents:
//
//   - omit: no patch for the pair; the stored value is untouched.
//   - update: Value != nil, Delete false; the stored value becomes *Value.
//   - delete: Delete true; the pair is removed (and the locale object when it
//     ends up empty).
//
// Every touched pair is compare-and-set: Expected is the value the client last
// saw (nil = it saw nothing, i.e. the pair must be absent). A mismatch yields
// *ConflictError carrying the current stored value so the caller can answer
// 409 translation_conflict and let the user reload.
//
// The semantics are a faithful port of OPS handlers/record_translations.go.
// Differences are listed in docs/translations.md.
package translations

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Stable codes the host maps to HTTP (conflict: 409; the rest: 422).
const (
	CodeConflict         = "translation_conflict"
	CodeLocaleNotAllowed = "translation_locale_not_allowed"
	CodeFieldNotTransl   = "translation_field_not_translatable"
)

// MaxPatches bounds one request (same limit as OPS).
const MaxPatches = 256

// Patch is one change to one (Locale, Field) pair.
type Patch struct {
	Locale string
	Field  string
	// Expected is the value the client last saw; nil means "absent".
	Expected *string
	// Value is the new text for an update; ignored when Delete is true.
	Value *string
	// Delete removes the pair. With Delete false, Value must be non-nil.
	Delete bool
}

// Options is the policy the host injects.
type Options struct {
	// Fields are the translatable source fields of the model
	// (v3.Model.TranslatableFields()).
	Fields []string
	// Locales are the languages the destination offers, in any BCP-47 form;
	// they are normalized with Language. An explicitly supplied Source need
	// not be offered by the destination.
	Locales []string
	// Source is the stable language of the source columns. Empty = Locales[0]
	// for compatibility with callers using the original convention.
	Source string
}

// Result carries the bag before and after, both canonical JSON (object keys
// sorted, compact), so callers can use Old for an optimistic WHERE guard.
type Result struct {
	Old, New string
}

var (
	// ErrNotMultilingual: the destination has no language besides the source.
	ErrNotMultilingual = errors.New("translations: destination is not multilingual")
	// ErrInvalidPatch: empty or oversized list, duplicate pair, update without value.
	ErrInvalidPatch = errors.New("translations: invalid patch")
	// ErrInvalidStored: the stored bag is not an object of objects of strings.
	ErrInvalidStored = errors.New("translations: invalid stored translations")
)

// ConflictError: the stored value differs from Expected.
type ConflictError struct {
	Code    string // always CodeConflict
	Field   string
	Locale  string
	Current *string // stored value; nil when the pair is absent
}

func (e *ConflictError) Error() string {
	return "translations: conflict on " + e.Locale + "/" + e.Field + "; reload the record"
}

// LocaleNotAllowedError: the locale is not an allowed non-source language.
type LocaleNotAllowedError struct {
	Code   string // always CodeLocaleNotAllowed
	Locale string
}

func (e *LocaleNotAllowedError) Error() string {
	return fmt.Sprintf("translations: locale %q is not allowed", e.Locale)
}

// FieldNotTranslatableError: the field is not declared translatable.
type FieldNotTranslatableError struct {
	Code  string // always CodeFieldNotTransl
	Field string
}

func (e *FieldNotTranslatableError) Error() string {
	return fmt.Sprintf("translations: field %q is not translatable", e.Field)
}

// Language reduces a BCP-47 tag to its lowercase language subtag:
// "en-US", "EN_us" and " en " all become "en". It returns "" for an empty
// tag. (i18n's catalog normalizer keeps the region for catalog lookup, a
// different job; this one is for the stored translation keys.)
func Language(tag string) string {
	tag = strings.ToLower(strings.TrimSpace(tag))
	if i := strings.IndexAny(tag, "-_"); i >= 0 {
		tag = tag[:i]
	}
	return tag
}

// AllowedLocales returns the normalized, de-duplicated languages that may be
// patched: Options.Locales minus the source, in order.
func (o Options) AllowedLocales() []string {
	src := Language(o.Source)
	if src == "" && len(o.Locales) > 0 {
		src = Language(o.Locales[0])
	}
	// An empty default is not a source language. In particular, an empty
	// entry in Locales must not make an otherwise invalid policy patchable.
	if src == "" {
		return nil
	}
	var out []string
	for _, l := range o.Locales {
		l = Language(l)
		if l != "" && l != src && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

// Apply validates patches against the policy and merges them into current
// (the stored JSON; empty, "null" and "{}" mean no translations yet).
// Validation of the whole list happens before any merge, so a policy error is
// never masked by a conflict. On error the returned Result is zero.
func Apply(current []byte, patches []Patch, opts Options) (Result, error) {
	allowed := opts.AllowedLocales()
	if len(allowed) == 0 {
		return Result{}, ErrNotMultilingual
	}
	if len(patches) == 0 || len(patches) > MaxPatches {
		return Result{}, fmt.Errorf("%w: between 1 and %d changes required", ErrInvalidPatch, MaxPatches)
	}
	norm := make([]Patch, len(patches))
	seen := map[[2]string]bool{}
	for i, p := range patches {
		p.Locale = Language(p.Locale)
		if !slices.Contains(allowed, p.Locale) {
			return Result{}, &LocaleNotAllowedError{Code: CodeLocaleNotAllowed, Locale: patches[i].Locale}
		}
		if !slices.Contains(opts.Fields, p.Field) {
			return Result{}, &FieldNotTranslatableError{Code: CodeFieldNotTransl, Field: p.Field}
		}
		key := [2]string{p.Locale, p.Field}
		if seen[key] {
			return Result{}, fmt.Errorf("%w: duplicate %s/%s", ErrInvalidPatch, p.Locale, p.Field)
		}
		seen[key] = true
		if !p.Delete && p.Value == nil {
			return Result{}, fmt.Errorf("%w: %s/%s is neither an update nor a delete", ErrInvalidPatch, p.Locale, p.Field)
		}
		norm[i] = p
	}

	bag := map[string]json.RawMessage{}
	if t := strings.TrimSpace(string(current)); t != "" && t != "null" {
		// Legacy JSONB may contain the JSON object encoded as a string.
		// Unwrap exactly one layer; unrelated keys remain raw JSON.
		var legacy string
		if json.Unmarshal([]byte(t), &legacy) == nil {
			t = strings.TrimSpace(legacy)
		}
		if err := json.Unmarshal([]byte(t), &bag); err != nil {
			return Result{}, fmt.Errorf("%w: %v", ErrInvalidStored, err)
		}
		if bag == nil {
			bag = map[string]json.RawMessage{}
		}
	}
	original, err := json.Marshal(bag)
	if err != nil {
		return Result{}, err
	}
	for _, p := range norm {
		fields := map[string]json.RawMessage{}
		if raw, ok := bag[p.Locale]; ok {
			if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
				return Result{}, fmt.Errorf("%w: locale %q", ErrInvalidStored, p.Locale)
			}
		}
		var stored *string
		raw, present := fields[p.Field]
		if present {
			if err := json.Unmarshal(raw, &stored); err != nil || stored == nil {
				return Result{}, fmt.Errorf("%w: %s/%s", ErrInvalidStored, p.Locale, p.Field)
			}
		}
		if (p.Expected != nil) != present || (present && *stored != *p.Expected) {
			return Result{}, &ConflictError{Code: CodeConflict, Field: p.Field, Locale: p.Locale, Current: stored}
		}
		if p.Delete {
			delete(fields, p.Field)
		} else {
			fields[p.Field], _ = json.Marshal(*p.Value)
		}
		if len(fields) == 0 {
			delete(bag, p.Locale)
		} else {
			bag[p.Locale], _ = json.Marshal(fields)
		}
	}
	result, err := json.Marshal(bag)
	if err != nil {
		return Result{}, err
	}
	return Result{Old: string(original), New: string(result)}, nil
}
