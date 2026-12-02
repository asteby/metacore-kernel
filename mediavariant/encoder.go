package mediavariant

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"strconv"
)

// Encoder turns the scaled image into the bytes that are cached and served.
type Encoder interface {
	// Name identifies the encoder and its settings; it is part of the cache key
	// (changing it invalidates every cached variant).
	Name() string
	// Encode encodes img. hasAlpha is false when the source was fully opaque.
	Encode(img *image.NRGBA, hasAlpha bool) (data []byte, contentType string, err error)
}

// StdEncoder is the default, dependency-free encoder: JPEG q80 (stdlib) for
// opaque images and PNG for those with transparency. For lossy WebP (about
// 1.5-3x smaller, 5-20x slower) opt in to the mediavariant/webpenc package. The
// served Content-Type is image/jpeg or image/png even though the URL says
// fm=webp: the header always tells the truth.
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
