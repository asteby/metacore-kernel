package mediavariant

import (
	"bytes"
	"errors"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"testing"

	"golang.org/x/image/webp"
)

func decodeOut(t *testing.T, r *Result) image.Image {
	t.Helper()
	var (
		img image.Image
		err error
	)
	switch r.ContentType {
	case "image/webp":
		img, err = webp.Decode(bytes.NewReader(r.Data))
	case "image/jpeg":
		img, err = jpeg.Decode(bytes.NewReader(r.Data))
	case "image/png":
		img, err = png.Decode(bytes.NewReader(r.Data))
	default:
		t.Fatalf("content type %q", r.ContentType)
	}
	if err != nil {
		t.Fatalf("decode output: %v", err)
	}
	return img
}

var encoders = []Encoder{WebPEncoder{}, StdEncoder{}}

func eachEncoder(t *testing.T, f func(t *testing.T, e Encoder)) {
	for _, e := range encoders {
		if _, isWebP := e.(WebPEncoder); isWebP && raceEnabled {
			continue
		}
		t.Run(e.Name(), func(t *testing.T) { f(t, e) })
	}
}

func TestTransformPhotoGolden(t *testing.T) {
	src := jpegBytes(t, photo(1600, 1200), 90)
	eachEncoder(t, func(t *testing.T, e Encoder) {
		res, err := Transform(src, 480, e, Limits{})
		if err != nil || res.Orig {
			t.Fatalf("res=%+v err=%v", res, err)
		}
		out := decodeOut(t, res)
		b := out.Bounds()
		if b.Dx() != 480 || b.Dy() != 360 {
			t.Fatalf("size %dx%d, want 480x360 (aspect 4:3 kept)", b.Dx(), b.Dy())
		}
		if res.Width != 480 || res.Height != 360 {
			t.Fatalf("result dims %dx%d", res.Width, res.Height)
		}
		if ratio := float64(len(res.Data)) / float64(len(src)); ratio > 0.15 {
			t.Fatalf("output is %.1f%% of the original (want < 15%%)", ratio*100)
		}
	})
}

func TestTransformBoxFitsInside(t *testing.T) {
	// A tall image must fit in the w x w box: height bounds it.
	src := jpegBytes(t, photo(600, 1800), 90)
	res, err := Transform(src, 480, StdEncoder{}, Limits{})
	if err != nil || res.Orig {
		t.Fatal(res, err)
	}
	b := decodeOut(t, res).Bounds()
	if b.Dy() != 480 || b.Dx() != 160 {
		t.Fatalf("got %dx%d want 160x480", b.Dx(), b.Dy())
	}
}

func TestTransformNeverEnlarges(t *testing.T) {
	small := jpegBytes(t, photo(200, 100), 90)
	res, err := Transform(small, 480, StdEncoder{}, Limits{})
	if err != nil || !res.Orig || res.Data != nil {
		t.Fatalf("200x100 at w=480 must reuse the original, got %+v err=%v", res, err)
	}
	res, err = Transform(small, 200, StdEncoder{}, Limits{})
	if err != nil || !res.Orig {
		t.Fatalf("width == image width must reuse the original: %+v %v", res, err)
	}
}

func TestTransformNeverLargerThanOriginal(t *testing.T) {
	// A tiny, flat PNG re-encodes to more bytes than it has: the original wins.
	flat := image.NewNRGBA(image.Rect(0, 0, 700, 700))
	src := pngBytes(t, flat)
	res, err := Transform(src, 640, StdEncoder{Quality: 100}, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Orig && len(res.Data) >= len(src) {
		t.Fatalf("variant (%d B) larger than original (%d B)", len(res.Data), len(src))
	}
}

func TestTransformAlphaKept(t *testing.T) {
	src := pngBytes(t, alphaPNG(2000, 2000))
	eachEncoder(t, func(t *testing.T, e Encoder) {
		res, err := Transform(src, 480, e, Limits{})
		if err != nil || res.Orig {
			t.Fatalf("%+v %v", res, err)
		}
		out := decodeOut(t, res)
		b := out.Bounds()
		if b.Dx() != 480 || b.Dy() != 480 {
			t.Fatalf("size %v", b)
		}
		if a := px(out, 2, 2).A; a > 8 {
			t.Fatalf("corner alpha %d, want transparent", a)
		}
		if a := px(out, 240, 240).A; a < 250 {
			t.Fatalf("center alpha %d, want opaque", a)
		}
		if res.ContentType == "image/jpeg" {
			t.Fatal("an image with alpha must never be encoded as JPEG")
		}
	})
}

func TestTransformOpaquePNGPicksJPEGWithStdEncoder(t *testing.T) {
	src := pngBytes(t, photo(1200, 900))
	res, err := Transform(src, 480, StdEncoder{}, Limits{})
	if err != nil || res.ContentType != "image/jpeg" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestTransformEXIFOrientation(t *testing.T) {
	// 400x200: red left, blue right. Each orientation has a known appearance.
	base := jpegBytes(t, halves(400, 200), 95)
	type want struct {
		w, h           int
		probeA, probeB [2]int
		colA, colB     [3]uint8
		description    string
	}
	cases := map[int]want{
		// 3: rotated 180 -> blue left, red right.
		3: {w: 400, h: 200, probeA: [2]int{20, 100}, probeB: [2]int{380, 100}, colA: [3]uint8{0, 0, 255}, colB: [3]uint8{255, 0, 0}, description: "180"},
		// 6: 90 CW -> portrait; red on top, blue at the bottom.
		6: {w: 200, h: 400, probeA: [2]int{100, 20}, probeB: [2]int{100, 380}, colA: [3]uint8{255, 0, 0}, colB: [3]uint8{0, 0, 255}, description: "90cw"},
		// 8: 90 CCW -> portrait; blue on top, red at the bottom.
		8: {w: 200, h: 400, probeA: [2]int{100, 20}, probeB: [2]int{100, 380}, colA: [3]uint8{0, 0, 255}, colB: [3]uint8{255, 0, 0}, description: "90ccw"},
		// 1: untouched.
		1: {w: 400, h: 200, probeA: [2]int{20, 100}, probeB: [2]int{380, 100}, colA: [3]uint8{255, 0, 0}, colB: [3]uint8{0, 0, 255}, description: "none"},
	}
	for o, c := range cases {
		src := withEXIFOrientation(base, o)
		if got := jpegOrientation(src); got != o {
			t.Fatalf("orientation parse %d != %d", got, o)
		}
		eachEncoder(t, func(t *testing.T, e Encoder) {
			res, err := Transform(src, 160, e, Limits{})
			if err != nil || res.Orig {
				t.Fatalf("o=%d: %+v %v", o, res, err)
			}
			out := decodeOut(t, res)
			b := out.Bounds()
			// box 160: long axis -> 160
			wantW, wantH := 160, 80
			if c.w < c.h {
				wantW, wantH = 80, 160
			}
			if b.Dx() != wantW || b.Dy() != wantH {
				t.Fatalf("o=%d (%s) size %dx%d want %dx%d", o, c.description, b.Dx(), b.Dy(), wantW, wantH)
			}
			sx, sy := float64(wantW)/float64(c.w), float64(wantH)/float64(c.h)
			pa := px(out, int(float64(c.probeA[0])*sx), int(float64(c.probeA[1])*sy))
			pb := px(out, int(float64(c.probeB[0])*sx), int(float64(c.probeB[1])*sy))
			if !near(pa, c.colA[0], c.colA[1], c.colA[2], 40) || !near(pb, c.colB[0], c.colB[1], c.colB[2], 40) {
				t.Fatalf("o=%d (%s): probes %v %v do not match expected orientation", o, c.description, pa, pb)
			}
		})
	}
}

func TestTransformStripsMetadata(t *testing.T) {
	src := withEXIFOrientation(jpegBytes(t, photo(800, 600), 90), 1)
	if !bytes.Contains(src, []byte("SECRET-GPS")) {
		t.Fatal("fixture must carry XMP")
	}
	eachEncoder(t, func(t *testing.T, e Encoder) {
		res, err := Transform(src, 320, e, Limits{})
		if err != nil || res.Orig {
			t.Fatal(res, err)
		}
		for _, m := range []string{"SECRET-GPS", "Exif", "XMP ", "xmpmeta", "EXIF"} {
			if bytes.Contains(res.Data, []byte(m)) {
				t.Fatalf("output still contains %q", m)
			}
		}
	})
}

func TestTransformCMYKAndProgressive(t *testing.T) {
	for _, name := range []string{"video-001.cmyk.jpeg", "video-001.progressive.jpeg"} {
		src := testdataFile(t, name)
		eachEncoder(t, func(t *testing.T, e Encoder) {
			res, err := Transform(src, 64, e, Limits{})
			if err != nil || res.Orig {
				t.Fatalf("%s: %+v %v", name, res, err)
			}
			b := decodeOut(t, res).Bounds()
			if b.Dx() > 64 || b.Dy() > 64 || b.Dx() != 64 {
				t.Fatalf("%s: size %v", name, b)
			}
			// 150x103 -> 64 x 44 (aspect kept within 1px)
			if b.Dy() < 43 || b.Dy() > 45 {
				t.Fatalf("%s: aspect lost %v", name, b)
			}
		})
	}
}

func TestTransform16BitPNG(t *testing.T) {
	src := png16(900, 600)
	eachEncoder(t, func(t *testing.T, e Encoder) {
		res, err := Transform(src, 320, e, Limits{})
		if err != nil {
			t.Fatal(err)
		}
		if res.Orig {
			return // allowed when not smaller
		}
		b := decodeOut(t, res).Bounds()
		if b.Dx() != 320 || b.Dy() != 213 && b.Dy() != 214 {
			t.Fatalf("size %v", b)
		}
	})
}

func TestTransformWebPInput(t *testing.T) {
	if raceEnabled {
		t.Skip("WebP encoding is impractically slow under the race detector")
	}
	// A real lossy WebP produced by our own encoder, scaled again.
	first, err := Transform(jpegBytes(t, photo(1000, 800), 92), 800, WebPEncoder{}, Limits{})
	if err != nil || first.Orig {
		t.Fatal(first, err)
	}
	res, err := Transform(first.Data, 320, WebPEncoder{}, Limits{})
	if err != nil || res.Orig {
		t.Fatal(res, err)
	}
	if b := decodeOut(t, res).Bounds(); b.Dx() != 320 {
		t.Fatalf("size %v", b)
	}
}

func TestTransformPassthroughFormats(t *testing.T) {
	for name, data := range map[string][]byte{
		"animated gif": animatedGIF(),
		"svg":          []byte(svgDoc),
		"pdf":          []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n"),
		"mp4":          append([]byte{0, 0, 0, 0x18}, []byte("ftypmp42\x00\x00\x00\x00mp42isom")...),
		"text":         []byte("hello"),
		"empty":        nil,
	} {
		if _, err := Transform(data, 64, StdEncoder{}, Limits{}); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("%s: err=%v, want ErrUnsupported", name, err)
		}
	}
}

func TestTransformCorruptAndTruncated(t *testing.T) {
	// A partial progressive JPEG from the Go test data: tolerated by the decoder, must never panic.
	if _, err := Transform(testdataFile(t, "video-001.progressive.truncated.jpeg"), 64, StdEncoder{}, Limits{}); err != nil && !errors.Is(err, ErrCorrupt) {
		t.Fatalf("partial progressive JPEG: %v", err)
	}
	j := jpegBytes(t, photo(800, 800), 90)
	if _, err := Transform(j[:len(j)/2], 64, StdEncoder{}, Limits{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("truncated JPEG: %v", err)
	}
	p := pngBytes(t, photo(800, 800))
	if _, err := Transform(p[:len(p)/2], 64, StdEncoder{}, Limits{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("truncated PNG: %v", err)
	}
	if _, err := Transform([]byte("\xff\xd8\xff garbage"), 64, StdEncoder{}, Limits{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("garbage JPEG: %v", err)
	}
}

func TestTransformLimitsBeforeDecoding(t *testing.T) {
	// PNG header declaring 100000 x 100000 (10 gigapixels) with no pixel data at all.
	bomb := pngHeader(100000, 100000)
	if _, err := Transform(bomb, 64, StdEncoder{}, Limits{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("png bomb: %v", err)
	}
	// Same with a JPEG SOF0 header.
	jb := jpegHeader(60000, 60000)
	if _, err := Transform(jb, 64, StdEncoder{}, Limits{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("jpeg bomb: %v", err)
	}
	// Over the byte limit.
	if _, err := Transform(make([]byte, 100), 64, StdEncoder{}, Limits{MaxBytes: 50}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("bytes limit: %v", err)
	}
	// Exactly over 24 MP (5000x5000 = 25 MP) from a real tiny-bodied header.
	if _, err := Transform(pngHeader(5000, 5000), 64, StdEncoder{}, Limits{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("25MP: %v", err)
	}
}

func TestJPEGOrientationMalformed(t *testing.T) {
	good := withEXIFOrientation(jpegBytes(t, halves(40, 20), 90), 6)
	for n := 0; n < 80 && n < len(good); n++ { // every truncation must be safe and yield 1 or 6
		if o := jpegOrientation(good[:n]); o != 1 && o != 6 {
			t.Fatalf("truncated at %d: %d", n, o)
		}
	}
	if jpegOrientation([]byte("not a jpeg")) != 1 {
		t.Fatal("non-JPEG")
	}
}

var crc32IEEE = crc32.ChecksumIEEE

func pngHeader(w, h uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	ihdr[0], ihdr[1], ihdr[2], ihdr[3] = byte(w>>24), byte(w>>16), byte(w>>8), byte(w)
	ihdr[4], ihdr[5], ihdr[6], ihdr[7] = byte(h>>24), byte(h>>16), byte(h>>8), byte(h)
	ihdr[8], ihdr[9] = 8, 6
	b.Write([]byte{0, 0, 0, 13})
	b.WriteString("IHDR")
	b.Write(ihdr)
	crc := crc32IEEE(append([]byte("IHDR"), ihdr...))
	b.Write([]byte{byte(crc >> 24), byte(crc >> 16), byte(crc >> 8), byte(crc)})
	return b.Bytes()
}

func jpegHeader(w, h uint16) []byte {
	return []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 16, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0, 0xFF, 0xC0, 0, 17, 8, byte(h >> 8), byte(h), byte(w >> 8), byte(w), 3, 1, 0x22, 0, 2, 0x11, 1, 3, 0x11, 1}
}
