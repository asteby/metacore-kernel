// Package webpenc is the OPT-IN lossy WebP encoder for mediavariant: libwebp
// (v1.6.0, i.e. past CVE-2023-4863) compiled to WASM and transpiled to Go by
// github.com/gen2brain/webp (MIT, no cgo).
//
// It lives in its own package on purpose: importing github.com/gen2brain/webp
// has process-wide effects (an init() that tries to dlopen a system libwebp
// through purego, and a global image.RegisterFormat("webp")). The core
// mediavariant package (StdEncoder) never imports it.
//
// Hosts that import this package MUST build with `-tags nodynamic`: it disables
// the dlopen/LoadLibrary path (no DLL planting on Windows, no libwebp.so lookup
// on Linux, and a CGO_ENABLED=0 binary stays static). ForOptions refuses to
// work when the dynamic backend got loaded anyway.
package webpenc

import (
	"bytes"
	"errors"
	"image"
	"strconv"

	"github.com/gen2brain/webp"

	"github.com/asteby/metacore-kernel/mediavariant"
)

// ErrDynamic: the binding loaded a system libwebp; build with -tags nodynamic.
var ErrDynamic = errors.New("webpenc: a system libwebp was loaded; build with -tags nodynamic")

// Encoder is lossy WebP (default quality 80, method 4). Alpha is stored
// losslessly (the binding does not expose alpha_quality).
type Encoder struct {
	Quality int // default 80
	Method  int // 1..6, default 4
}

func (e Encoder) opts() webp.Options {
	q, m := e.Quality, e.Method
	if q <= 0 {
		q = 80
	}
	if m <= 0 {
		m = 4
	}
	return webp.Options{Quality: q, Method: m}
}

// Name implements mediavariant.Encoder (it is part of the cache key).
func (e Encoder) Name() string {
	o := e.opts()
	backend := "wasm"
	if webp.Dynamic() == nil {
		backend = "dyn"
	}
	return "webp-lossy-q" + strconv.Itoa(o.Quality) + "-m" + strconv.Itoa(o.Method) + "-" + backend
}

// Encode implements mediavariant.Encoder.
func (e Encoder) Encode(img *image.NRGBA, _ bool) ([]byte, string, error) {
	var buf bytes.Buffer
	if err := webp.Encode(&buf, img, e.opts()); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "image/webp", nil
}

// Dynamic reports whether the binding loaded a system libwebp.
func Dynamic() bool { return webp.Dynamic() == nil }

// ForOptions returns the encoder selected by MEDIA_VARIANT_ENCODER: StdEncoder
// for "std", this package's Encoder otherwise. It fails when the dynamic
// backend is active (see the package comment).
func ForOptions(o mediavariant.Options) (mediavariant.Encoder, error) {
	if o.Encoder == "std" {
		return mediavariant.StdEncoder{}, nil
	}
	if Dynamic() {
		return nil, ErrDynamic
	}
	return Encoder{}, nil
}
