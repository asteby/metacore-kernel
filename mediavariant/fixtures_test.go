package mediavariant

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// photo builds a deterministic photo-like image: smooth gradients, a few shapes
// and sensor-like noise (so the JPEG has realistic entropy).
var (
	fxMu    sync.Mutex
	fxImgs  = map[[3]int]*image.NRGBA{}
	fxBytes = map[fxKey][]byte{}
)

type fxKey struct {
	img *image.NRGBA
	fmt string
	q   int
}

// photo is memoized (the tests share a few big fixtures; the race detector makes
// generating them again and again expensive). The result is read-only.
func photo(w, h int) *image.NRGBA {
	fxMu.Lock()
	defer fxMu.Unlock()
	if m, ok := fxImgs[[3]int{0, w, h}]; ok {
		return m
	}
	m := buildPhoto(w, h)
	fxImgs[[3]int{0, w, h}] = m
	return m
}

func buildPhoto(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewSource(7))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			fx, fy := float64(x)/float64(w), float64(y)/float64(h)
			r := 128 + 100*math.Sin(6*fx+2*fy)
			g := 128 + 100*math.Sin(5*fy-3*fx+1)
			b := 128 + 100*math.Cos(4*fx*fy+2*fx)
			n := rng.NormFloat64() * 10
			img.SetNRGBA(x, y, color.NRGBA{clamp8(r + n), clamp8(g + n), clamp8(b + n), 255})
		}
	}
	return img
}

func clamp8(v float64) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func jpegBytes(t testing.TB, img image.Image, q int) []byte {
	t.Helper()
	if n, ok := img.(*image.NRGBA); ok {
		fxMu.Lock()
		b, hit := fxBytes[fxKey{n, "jpeg", q}]
		fxMu.Unlock()
		if hit {
			return bytes.Clone(b)
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: q}); err != nil {
		t.Fatal(err)
	}
	if n, ok := img.(*image.NRGBA); ok {
		fxMu.Lock()
		fxBytes[fxKey{n, "jpeg", q}] = bytes.Clone(b.Bytes())
		fxMu.Unlock()
	}
	return b.Bytes()
}

func pngBytes(t testing.TB, img image.Image) []byte {
	t.Helper()
	if n, ok := img.(*image.NRGBA); ok {
		fxMu.Lock()
		b, hit := fxBytes[fxKey{n, "png", 0}]
		fxMu.Unlock()
		if hit {
			return bytes.Clone(b)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	if n, ok := img.(*image.NRGBA); ok {
		fxMu.Lock()
		fxBytes[fxKey{n, "png", 0}] = bytes.Clone(b.Bytes())
		fxMu.Unlock()
	}
	return b.Bytes()
}

// alphaPNG is a w x h PNG with a soft-edged opaque disc and a fully transparent corner.
func alphaPNG(w, h int) *image.NRGBA {
	fxMu.Lock()
	defer fxMu.Unlock()
	if m, ok := fxImgs[[3]int{1, w, h}]; ok {
		return m
	}
	m := buildAlphaPNG(w, h)
	fxImgs[[3]int{1, w, h}] = m
	return m
}

func buildAlphaPNG(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	cx, cy, rad := float64(w)/2, float64(h)/2, float64(min(w, h))*0.45
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			d := math.Hypot(float64(x)-cx, float64(y)-cy) / rad
			a := 1.0
			if d > 1 {
				a = 0
			} else if d > 0.9 {
				a = (1 - d) / 0.1
			}
			img.SetNRGBA(x, y, color.NRGBA{uint8(255 * float64(x) / float64(w)), 80, uint8(255 * float64(y) / float64(h)), uint8(a * 255)})
		}
	}
	return img
}

// halves is red on the left, blue on the right.
func halves(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < w/2 {
				img.SetNRGBA(x, y, color.NRGBA{255, 0, 0, 255})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{0, 0, 255, 255})
			}
		}
	}
	return img
}

// withEXIFOrientation inserts an APP1/Exif segment (big-endian TIFF) after SOI.
func withEXIFOrientation(jpg []byte, o int) []byte {
	var tiff bytes.Buffer
	tiff.WriteString("MM")
	binary.Write(&tiff, binary.BigEndian, uint16(42))
	binary.Write(&tiff, binary.BigEndian, uint32(8))
	binary.Write(&tiff, binary.BigEndian, uint16(1)) // one entry
	binary.Write(&tiff, binary.BigEndian, uint16(0x0112))
	binary.Write(&tiff, binary.BigEndian, uint16(3))
	binary.Write(&tiff, binary.BigEndian, uint32(1))
	binary.Write(&tiff, binary.BigEndian, uint16(o))
	binary.Write(&tiff, binary.BigEndian, uint16(0))
	binary.Write(&tiff, binary.BigEndian, uint32(0))
	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	// Add some XMP-like and GPS-like junk too: it must not survive.
	seg := []byte{0xFF, 0xE1}
	seg = binary.BigEndian.AppendUint16(seg, uint16(len(payload)+2))
	seg = append(seg, payload...)
	xmp := []byte("http://ns.adobe.com/xap/1.0/\x00<x:xmpmeta>SECRET-GPS</x:xmpmeta>")
	seg2 := []byte{0xFF, 0xE1}
	seg2 = binary.BigEndian.AppendUint16(seg2, uint16(len(xmp)+2))
	seg2 = append(seg2, xmp...)
	out := append([]byte{}, jpg[:2]...)
	out = append(out, seg...)
	out = append(out, seg2...)
	return append(out, jpg[2:]...)
}

func testdataFile(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "testdata", "mediavariant", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func animatedGIF() []byte {
	pal := color.Palette{color.Black, color.White}
	g := &gif.GIF{}
	for i := 0; i < 3; i++ {
		fr := image.NewPaletted(image.Rect(0, 0, 300, 300), pal)
		fr.SetColorIndex(i, i, 1)
		g.Image = append(g.Image, fr)
		g.Delay = append(g.Delay, 10)
	}
	var b bytes.Buffer
	_ = gif.EncodeAll(&b, g)
	return b.Bytes()
}

func png16(w, h int) []byte {
	img := image.NewNRGBA64(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA64(x, y, color.NRGBA64{uint16(x * 65535 / w), uint16(y * 65535 / h), 30000, 65535})
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

const svgDoc = `<svg xmlns="http://www.w3.org/2000/svg" width="800" height="800"><rect width="800" height="800" fill="red"/></svg>`

func px(img image.Image, x, y int) color.NRGBA {
	return color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
}

func near(c color.NRGBA, r, g, b uint8, tol int) bool {
	d := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	return d(c.R, r) <= tol && d(c.G, g) <= tol && d(c.B, b) <= tol
}
