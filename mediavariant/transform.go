package mediavariant

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

// Default input limits. The checks happen on the header (DecodeConfig) BEFORE
// any pixel is decoded, so a decompression bomb costs a few bytes of work.
const (
	DefaultMaxBytes  = 25 << 20
	DefaultMaxPixels = 16_000_000
)

// Errors of Transform. Every one of them makes the handler serve the original.
var (
	// ErrUnsupported: not a JPEG/PNG/WebP still image (GIF, SVG, PDF, video, ...): passthrough.
	ErrUnsupported = errors.New("mediavariant: format not supported")
	// ErrTooLarge: more bytes or pixels than the limits allow.
	ErrTooLarge = errors.New("mediavariant: image too large")
	// ErrCorrupt: truncated or undecodable image.
	ErrCorrupt = errors.New("mediavariant: corrupt image")
)

// Limits bounds what Transform accepts. Zero values mean the defaults.
type Limits struct {
	MaxBytes  int64
	MaxPixels int64
}

func (l Limits) norm() Limits {
	if l.MaxBytes <= 0 {
		l.MaxBytes = DefaultMaxBytes
	}
	if l.MaxPixels <= 0 {
		l.MaxPixels = DefaultMaxPixels
	}
	return l
}

// Result is the outcome of Transform.
type Result struct {
	// Orig is true when the variant IS the original: the image already fits in
	// the box (never enlarged) or the re-encoded bytes were not smaller. Data is nil.
	Orig bool
	// Data and ContentType are the encoded variant (Orig == false).
	Data        []byte
	ContentType string
	// Width/Height of the variant (or of the original when Orig), after EXIF orientation.
	Width, Height int
	// SrcWidth/SrcHeight of the original after EXIF orientation.
	SrcWidth, SrcHeight int
}

type kind int

const (
	kindNone kind = iota
	kindJPEG
	kindPNG
	kindWebP
)

func sniff(b []byte) kind {
	switch {
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return kindJPEG
	case len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n":
		return kindPNG
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return kindWebP
	}
	return kindNone
}

// Sniffable reports whether the leading bytes look like a format Transform handles.
func Sniffable(head []byte) bool { return sniff(head) != kindNone }

// Transform scales data (a JPEG, PNG or still WebP) to fit inside a box of
// width x width pixels keeping the aspect ratio: it never crops and never
// enlarges. EXIF orientation (1-8, JPEG) is applied; EXIF/XMP are not copied to
// the output; transparency is kept. Scaling is a bilinear pre-scale to 2x the
// target followed by Catmull-Rom (sharp, little aliasing, cheap).
func Transform(data []byte, width int, enc Encoder, lim Limits) (*Result, error) {
	lim = lim.norm()
	if width < 1 {
		return nil, fmt.Errorf("mediavariant: width %d", width)
	}
	if int64(len(data)) > lim.MaxBytes {
		return nil, ErrTooLarge
	}
	k := sniff(data)
	if k == kindNone {
		return nil, ErrUnsupported
	}
	var cfg image.Config
	var err error
	switch k {
	case kindJPEG:
		cfg, err = jpeg.DecodeConfig(bytes.NewReader(data))
	case kindPNG:
		cfg, err = png.DecodeConfig(bytes.NewReader(data))
	case kindWebP:
		cfg, err = webp.DecodeConfig(bytes.NewReader(data))
		if err != nil { // animated/unknown WebP: not our business
			return nil, ErrUnsupported
		}
	}
	if err != nil {
		return nil, ErrCorrupt
	}
	if cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > lim.MaxPixels {
		return nil, ErrTooLarge
	}
	if hasForeignICC(data, k) { // wide-gamut profile: re-encoding would desaturate it
		ores := &Result{Orig: true, SrcWidth: cfg.Width, SrcHeight: cfg.Height, Width: cfg.Width, Height: cfg.Height}
		return ores, nil
	}
	orient := 1
	if k == kindJPEG {
		orient = jpegOrientation(data)
	}
	ow, oh := cfg.Width, cfg.Height
	if orient >= 5 {
		ow, oh = oh, ow
	}
	res := &Result{SrcWidth: ow, SrcHeight: oh}
	if ow <= width && oh <= width { // already fits: never enlarge
		res.Orig, res.Width, res.Height = true, ow, oh
		return res, nil
	}
	var src image.Image
	switch k {
	case kindJPEG:
		src, err = jpeg.Decode(bytes.NewReader(data))
	case kindPNG:
		src, err = png.Decode(bytes.NewReader(data))
	case kindWebP:
		src, err = webp.Decode(bytes.NewReader(data))
	}
	if err != nil || src == nil {
		return nil, ErrCorrupt
	}
	// Target size in the oriented frame, then in the stored frame.
	tw, th := fitInside(ow, oh, width)
	sw, sh := tw, th
	if orient >= 5 {
		sw, sh = th, tw
	}
	opaque := isOpaque(src)
	dst := scale(src, sw, sh)
	if orient != 1 {
		dst = orientImage(dst, orient)
	}
	out, ct, err := enc.Encode(dst, !opaque)
	if err != nil {
		return nil, fmt.Errorf("mediavariant: encode: %w", err)
	}
	if len(out) >= len(data) { // not smaller: the original is the variant
		res.Orig, res.Width, res.Height = true, ow, oh
		return res, nil
	}
	res.Data, res.ContentType, res.Width, res.Height = out, ct, tw, th
	return res, nil
}

// fitInside returns the size of (w x h) scaled to fit a box x box, >= 1px.
func fitInside(w, h, box int) (int, int) {
	if w >= h {
		return box, max1(int(float64(h)*float64(box)/float64(w) + 0.5))
	}
	return max1(int(float64(w)*float64(box)/float64(h) + 0.5)), box
}

func max1(n int) int {
	if n < 1 {
		return 1
	}
	return n
}

func isOpaque(img image.Image) bool {
	if o, ok := img.(interface{ Opaque() bool }); ok {
		return o.Opaque()
	}
	return false
}

// scale resizes with a bilinear pre-scale to ~2x the target (cheap, kills the
// bulk of the aliasing) and a final Catmull-Rom pass.
func scale(src image.Image, tw, th int) *image.NRGBA {
	sb := src.Bounds()
	if sb.Dx() > 2*tw && sb.Dy() > 2*th {
		mid := image.NewNRGBA(image.Rect(0, 0, 2*tw, 2*th))
		xdraw.ApproxBiLinear.Scale(mid, mid.Bounds(), src, sb, xdraw.Src, nil)
		src = mid
		sb = mid.Bounds()
	}
	dst := image.NewNRGBA(image.Rect(0, 0, tw, th))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, sb, xdraw.Src, nil)
	return dst
}

// orientImage applies EXIF orientation o (2..8) to img.
func orientImage(img *image.NRGBA, o int) *image.NRGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	nw, nh := w, h
	if o >= 5 {
		nw, nh = h, w
	}
	out := image.NewNRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch o {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			default:
				dx, dy = x, y
			}
			si := img.PixOffset(x, y)
			di := out.PixOffset(dx, dy)
			copy(out.Pix[di:di+4], img.Pix[si:si+4])
		}
	}
	return out
}
