package mediavariant

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"strconv"

	"github.com/gen2brain/webp"
)

// Encoder turns the scaled image into the bytes that are cached and served.
type Encoder interface {
	// Name identifies the encoder and its settings; it is part of the cache key
	// (changing it invalidates every cached variant).
	Name() string
	// Encode encodes img. hasAlpha is false when the source was fully opaque.
	Encode(img *image.NRGBA, hasAlpha bool) (data []byte, contentType string, err error)
}

// WebPEncoder is the default encoder: lossy WebP (quality 80) through libwebp
// compiled to WASM and transpiled to Go (github.com/gen2brain/webp, MIT, no
// cgo). Alpha is stored losslessly (libwebp default; the binding does not
// expose alpha_quality). If a system libwebp is installed the binding may use
// it through purego (build tag `nodynamic` disables that); Name records which.
type WebPEncoder struct {
	Quality int // default 80
	Method  int // 1..6, default 4
}

func (e WebPEncoder) opts() webp.Options {
	q, m := e.Quality, e.Method
	if q <= 0 {
		q = 80
	}
	if m <= 0 {
		m = 4
	}
	return webp.Options{Quality: q, Method: m}
}

// Name implements Encoder.
func (e WebPEncoder) Name() string {
	o := e.opts()
	backend := "wasm"
	if webp.Dynamic() == nil {
		backend = "dyn"
	}
	return "webp-lossy-q" + strconv.Itoa(o.Quality) + "-m" + strconv.Itoa(o.Method) + "-" + backend
}

// Encode implements Encoder.
func (e WebPEncoder) Encode(img *image.NRGBA, _ bool) ([]byte, string, error) {
	var buf bytes.Buffer
	if err := webp.Encode(&buf, img, e.opts()); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "image/webp", nil
}

// StdEncoder is plan B with no WASM: JPEG q80 (stdlib) for opaque images and
// PNG for those with transparency. It trades size (about 1.5-2x WebP) for speed
// (5-20x faster) and a smaller dependency surface. The served Content-Type is
// image/jpeg or image/png even though the URL says fm=webp.
type StdEncoder struct {
	Quality int // JPEG quality, default 80
}

func (e StdEncoder) quality() int {
	if e.Quality <= 0 || e.Quality > 100 {
		return 80
	}
	return e.Quality
}

// Name implements Encoder.
func (e StdEncoder) Name() string { return "std-jpeg-q" + strconv.Itoa(e.quality()) + "-png" }

// Encode implements Encoder.
func (e StdEncoder) Encode(img *image.NRGBA, hasAlpha bool) ([]byte, string, error) {
	var buf bytes.Buffer
	if hasAlpha {
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		if err := enc.Encode(&buf, img); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), "image/png", nil
	}
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: e.quality()}); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "image/jpeg", nil
}
