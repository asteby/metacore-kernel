// Package mediavariant serves resized variants of public images on demand:
// `GET /storage/<path>?w=480&fm=webp` returns the same image scaled to fit a
// 480x480 box (never enlarged, never cropped), encoded as WebP, cached on disk
// and served with HTTP caching headers. It is a host-agnostic net/http handler
// (Fiber hosts adapt it) with no dependency on Ops and no cgo.
//
// The package never intervenes when the request carries no variant parameters:
// the host serves the original exactly as before. On ANY failure (queue full,
// corrupt/huge/unsupported image, disabled switch) the ORIGINAL is served under
// the same URL with `Cache-Control: no-store`, so a variant is an optimisation,
// never a point of failure.
package mediavariant

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
)

// Widths is the CLOSED list of allowed variant widths (px). It is the single
// source of truth: testdata/mediavariant/widths.json mirrors it and other
// repos (the storefront SDK) compare against that fixture in their tests. Do
// not mutate it at runtime.
var Widths = [...]int{64, 96, 128, 160, 192, 240, 320, 384, 480, 640, 768, 960, 1024, 1280, 1600}

// FormatWebP is the only canonical output format token (`fm=webp`). The real
// bytes served may be another type when the encoder falls back (see Encoder);
// the Content-Type header always tells the truth.
const FormatWebP = "webp"

// MaxQueryLen bounds the raw query of a variant request.
const MaxQueryLen = 512

// Params is a validated variant request.
type Params struct {
	// Width is the allowed width (an element of Widths) the image must fit in.
	Width int
	// Format is always FormatWebP today.
	Format string
	// Alias is true when the request used the transitional `width=` form.
	Alias bool
}

// Typed parameter errors; the handler answers 400 no-store.
var (
	ErrQueryTooLong   = errors.New("mediavariant: query too long")
	ErrBadQuery       = errors.New("mediavariant: malformed query")
	ErrRepeatedParam  = errors.New("mediavariant: repeated parameter")
	ErrExtraParam     = errors.New("mediavariant: unexpected parameter")
	ErrMissingParam   = errors.New("mediavariant: w and fm are required together")
	ErrBadWidth       = errors.New("mediavariant: invalid width")
	ErrWidthNotListed = errors.New("mediavariant: width not allowed")
	ErrBadFormat      = errors.New("mediavariant: unsupported format")
)

// IsAllowedWidth reports whether w is in Widths.
func IsAllowedWidth(w int) bool {
	for _, a := range Widths {
		if a == w {
			return true
		}
	}
	return false
}

// RoundUpWidth returns the smallest allowed width >= w, clamped to the largest.
func RoundUpWidth(w int) int {
	for _, a := range Widths {
		if a >= w {
			return a
		}
	}
	return Widths[len(Widths)-1]
}

// ParseQuery inspects a raw query string (no leading '?').
//
//   - active=false, err=nil: not a variant request (no w/fm/width) — the host serves the original unchanged.
//   - canonical form: exactly `w=<allowed>&fm=webp`, nothing else, nothing repeated; STRICT (400 otherwise).
//   - transitional alias: `width=<n>` optionally with `height=<n>` (ignored): n is rounded UP to the
//     allowed width and the format is WebP. LENIENT: any unknown, repeated or invalid parameter in this
//     form (`&v=2`, `&quality=`, `width=0`) makes it a non-variant request (original, as today).
//
// Unknown parameters alone (cache busters such as `?v=3`) are not variant requests.
func ParseQuery(raw string) (p Params, active bool, err error) {
	if raw == "" {
		return Params{}, false, nil
	}
	// Cheap pre-scan so a huge junk query never costs a parse.
	if !strings.Contains(raw, "w=") && !strings.Contains(raw, "fm=") && !strings.Contains(raw, "width=") {
		return Params{}, false, nil
	}
	vals := map[string]string{}
	count := map[string]int{}
	n := 0
	for _, part := range strings.Split(raw, "&") {
		if part == "" {
			continue
		}
		n++
		k, v, _ := strings.Cut(part, "=")
		key, e1 := url.QueryUnescape(k)
		val, e2 := url.QueryUnescape(v)
		if e1 != nil || e2 != nil {
			if isVariantKey(k) {
				return Params{}, true, ErrBadQuery
			}
			continue
		}
		count[key]++
		vals[key] = val
	}
	_, hasW := vals["w"]
	_, hasFm := vals["fm"]
	_, hasWidth := vals["width"]
	if !hasW && !hasFm && !hasWidth {
		return Params{}, false, nil
	}
	if !hasW && !hasFm {
		// Transitional alias form. Callers in the wild add other parameters to
		// it (`&v=2`, `&quality=`, `&fit=`) and today they get the original, so
		// anything unexpected or invalid is NOT a variant request: the host
		// serves the original exactly as before. Only the canonical form is strict.
		for k, c := range count {
			if c > 1 || (k != "width" && k != "height") {
				return Params{}, false, nil
			}
		}
		w, ok := atoi(vals["width"])
		if !ok {
			return Params{}, false, nil
		}
		if h, has := vals["height"]; has {
			if _, ok := atoi(h); !ok {
				return Params{}, false, nil
			}
		}
		return Params{Width: RoundUpWidth(w), Format: FormatWebP, Alias: true}, true, nil
	}
	// Canonical form: exactly w + fm, strictly validated.
	if len(raw) > MaxQueryLen {
		return Params{}, true, ErrQueryTooLong
	}
	for _, k := range []string{"w", "fm", "width", "height"} {
		if count[k] > 1 {
			return Params{}, true, ErrRepeatedParam
		}
	}
	if hasWidth || len(count) != 2 || !hasW || !hasFm {
		if len(count) == 1 {
			return Params{}, true, ErrMissingParam
		}
		return Params{}, true, ErrExtraParam
	}
	if vals["fm"] != FormatWebP {
		return Params{}, true, ErrBadFormat
	}
	w, ok := atoi(vals["w"])
	if !ok {
		return Params{}, true, ErrBadWidth
	}
	if !IsAllowedWidth(w) {
		return Params{}, true, ErrWidthNotListed
	}
	return Params{Width: w, Format: FormatWebP}, true, nil
}

func isVariantKey(k string) bool { return k == "w" || k == "fm" }

// atoi parses a plain decimal of 1..6 digits (no sign, no spaces, no suffix).
func atoi(s string) (int, bool) {
	if len(s) == 0 || len(s) > 6 {
		return 0, false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n > 0
}
