package webpenc

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"golang.org/x/image/webp"

	"github.com/asteby/metacore-kernel/mediavariant"
)

func skipRace(t testing.TB) {
	if raceEnabled {
		t.Skip("WebP encoding is impractically slow under the race detector")
	}
}

func photo(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewSource(7))
	c := func(v float64) uint8 { return uint8(math.Max(0, math.Min(255, v))) }
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			fx, fy := float64(x)/float64(w), float64(y)/float64(h)
			n := rng.NormFloat64() * 10
			img.SetNRGBA(x, y, color.NRGBA{c(128 + 100*math.Sin(6*fx+2*fy) + n), c(128 + 100*math.Sin(5*fy-3*fx+1) + n), c(128 + 100*math.Cos(4*fx*fy+2*fx) + n), 255})
		}
	}
	return img
}

func alpha(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	cx, cy, r := float64(w)/2, float64(h)/2, float64(w)*0.45
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := uint8(0)
			if math.Hypot(float64(x)-cx, float64(y)-cy) < r {
				a = 255
			}
			img.SetNRGBA(x, y, color.NRGBA{uint8(255 * x / w), 80, uint8(255 * y / h), a})
		}
	}
	return img
}

func jpg(t testing.TB, img image.Image) []byte {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func pngb(t testing.TB, img image.Image) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestEncoderLossyWebP(t *testing.T) {
	skipRace(t)
	src := jpg(t, photo(1200, 900))
	res, err := mediavariant.Transform(src, 320, Encoder{}, mediavariant.Limits{})
	if err != nil || res.Orig || res.ContentType != "image/webp" {
		t.Fatalf("%+v %v", res, err)
	}
	img, err := webp.Decode(bytes.NewReader(res.Data))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 320 || b.Dy() != 240 {
		t.Fatalf("size %v", b)
	}
	if ratio := float64(len(res.Data)) / float64(len(src)); ratio > 0.15 {
		t.Fatalf("%.1f%% of the original", ratio*100)
	}
	// No metadata of any kind in the output.
	for _, m := range []string{"EXIF", "XMP ", "ICCP"} {
		if bytes.Contains(res.Data, []byte(m)) {
			t.Fatalf("output has a %s chunk", m)
		}
	}
}

func TestEncoderKeepsAlpha(t *testing.T) {
	skipRace(t)
	res, err := mediavariant.Transform(pngb(t, alpha(1000, 1000)), 240, Encoder{}, mediavariant.Limits{})
	if err != nil || res.Orig {
		t.Fatalf("%+v %v", res, err)
	}
	img, err := webp.Decode(bytes.NewReader(res.Data))
	if err != nil {
		t.Fatal(err)
	}
	if a := color.NRGBAModel.Convert(img.At(2, 2)).(color.NRGBA).A; a > 8 {
		t.Fatalf("corner alpha %d", a)
	}
	if a := color.NRGBAModel.Convert(img.At(120, 120)).(color.NRGBA).A; a < 250 {
		t.Fatalf("center alpha %d", a)
	}
}

func TestHandlerWithWebPEncoder(t *testing.T) {
	skipRace(t)
	root := t.TempDir()
	pub := filepath.Join(root, "public")
	if err := os.MkdirAll(pub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pub, "p.png"), pngb(t, alpha(1200, 1200)), 0o644); err != nil {
		t.Fatal(err)
	}
	ds, err := mediavariant.NewDirSource(pub)
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	cache, err := mediavariant.NewDiskLRU(mediavariant.DiskLRUConfig{Root: root, MinFreeBytes: -1})
	if err != nil {
		t.Fatal(err)
	}
	h := mediavariant.Handler(mediavariant.Config{Enabled: true, Source: ds, Prefix: "/storage", Encoder: Encoder{}, Cache: cache})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/storage/p.png?w=240&fm=webp", nil))
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/webp" || w.Header().Get("X-Image-Variant") != "240-miss" {
		t.Fatalf("%d %q %q", w.Code, w.Header().Get("Content-Type"), w.Header().Get("X-Image-Variant"))
	}
	if b := w.Body.Bytes(); len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		t.Fatal("not a WebP file")
	}
}

func TestForOptions(t *testing.T) {
	std, err := ForOptions(mediavariant.Options{Encoder: "std"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := std.(mediavariant.StdEncoder); !ok {
		t.Fatalf("%T", std)
	}
	enc, err := ForOptions(mediavariant.Options{Encoder: "webp"})
	if Dynamic() {
		if err != ErrDynamic {
			t.Fatalf("a system libwebp is active, want ErrDynamic, got %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := enc.(Encoder); !ok {
		t.Fatalf("%T", enc)
	}
}

func TestNameIsPartOfTheCacheKey(t *testing.T) {
	if (Encoder{}).Name() == (Encoder{Quality: 60}).Name() {
		t.Fatal("quality must change Name")
	}
}

// TestEncoderSpike prints the comparison table used to pick the default encoder
// (docs/mediavariant.md): MEDIAVARIANT_SPIKE=1 go test ./mediavariant/webpenc -run Spike -v
func TestEncoderSpike(t *testing.T) {
	if os.Getenv("MEDIAVARIANT_SPIKE") != "1" {
		t.Skip("set MEDIAVARIANT_SPIKE=1")
	}
	fixtures := map[string][]byte{"JPEG photo 2400x1800": jpg(t, photo(2400, 1800)), "PNG alpha 2000x2000": pngb(t, alpha(2000, 2000))}
	for name, data := range fixtures {
		for _, w := range []int{240, 480, 1024} {
			for _, e := range []mediavariant.Encoder{Encoder{}, mediavariant.StdEncoder{}} {
				runtime.GC()
				var m0, m1 runtime.MemStats
				runtime.ReadMemStats(&m0)
				t0 := time.Now()
				res, err := mediavariant.Transform(data, w, e, mediavariant.Limits{})
				ms := float64(time.Since(t0).Microseconds()) / 1000
				runtime.ReadMemStats(&m1)
				if err != nil {
					t.Fatal(err)
				}
				fmt.Printf("%-22s w=%-5d %-26s %9d B %8.1f ms %6.1f MiB heap\n", name, w, e.Name(), len(res.Data), ms, float64(int64(m1.HeapSys)-int64(m0.HeapSys))/(1<<20))
			}
		}
	}
}

func BenchmarkTransform(b *testing.B) {
	src := jpg(b, photo(2400, 1800))
	for _, e := range []mediavariant.Encoder{Encoder{}, mediavariant.StdEncoder{}} {
		b.Run(e.Name(), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := mediavariant.Transform(src, 480, e, mediavariant.Limits{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
