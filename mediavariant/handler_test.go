package mediavariant

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

const (
	sha64   = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	dateUID = "20261201_6f9619ff-8b86-d011-b42d-00c04fc964ff"
)

// countEnc wraps an encoder, counting conversions and optionally blocking them.
type countEnc struct {
	Encoder
	n    atomic.Int32
	gate chan struct{} // when non-nil each Encode waits until it is closed
	in   chan struct{} // signalled (non-blocking) when an Encode starts
}

func (c *countEnc) Encode(img *image.NRGBA, a bool) ([]byte, string, error) {
	c.n.Add(1)
	if c.in != nil {
		select {
		case c.in <- struct{}{}:
		default:
		}
	}
	if c.gate != nil {
		<-c.gate
	}
	return c.Encoder.Encode(img, a)
}

// countSrc counts Open calls.
type countSrc struct {
	Source
	opens atomic.Int32
}

func (c *countSrc) Open(rel string) (io.ReadSeekCloser, int64, time.Time, error) {
	c.opens.Add(1)
	return c.Source.Open(rel)
}

type env struct {
	t     *testing.T
	root  string // parent of public/
	pub   string
	src   *countSrc
	cache *DiskLRU
	enc   *countEnc
	h     http.Handler
	next  *atomic.Int32
}

func newEnv(t *testing.T, tweak func(*Config)) *env {
	t.Helper()
	root := t.TempDir()
	pub := filepath.Join(root, "public")
	if err := os.MkdirAll(filepath.Join(pub, "private"), 0o755); err != nil {
		t.Fatal(err)
	}
	ds, err := NewDirSource(pub)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	cache, err := NewDiskLRU(DiskLRUConfig{Root: root, MinFreeBytes: -1})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, root: root, pub: pub, src: &countSrc{Source: ds}, cache: cache, enc: &countEnc{Encoder: StdEncoder{}}, next: new(atomic.Int32)}
	cfg := Config{Enabled: true, Source: e.src, Prefix: "/storage", Encoder: e.enc, Cache: cache, Limiter: NewLimiter(2, 32, 2*time.Second)}
	if tweak != nil {
		tweak(&cfg)
	}
	e.h = Handler(cfg)
	return e
}

func (e *env) write(rel string, data []byte) {
	e.t.Helper()
	p := filepath.Join(e.pub, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) do(method, target string, hdr ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	r := httptest.NewRequest(method, target, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

func (e *env) get(target string, hdr ...string) *httptest.ResponseRecorder {
	return e.do(http.MethodGet, target, hdr...)
}

func hdr(w *httptest.ResponseRecorder, k string) string { return w.Header().Get(k) }

func TestHandlerMissHitAndHeaders(t *testing.T) {
	e := newEnv(t, nil)
	orig := jpegBytes(t, photo(1600, 1200), 90)
	e.write("products/ab/"+sha64+".jpg", orig)
	url := "/storage/products/ab/" + sha64 + ".jpg?w=480&fm=webp"

	w := e.get(url)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if hdr(w, "X-Image-Variant") != "480-miss" {
		t.Fatalf("variant header %q", hdr(w, "X-Image-Variant"))
	}
	for k, want := range map[string]string{
		"Cache-Control":               "public, max-age=31536000, immutable",
		"X-Content-Type-Options":      "nosniff",
		"Access-Control-Allow-Origin": "*",
		"Timing-Allow-Origin":         "*",
		"Content-Type":                "image/jpeg", // StdEncoder; WebPEncoder yields image/webp
	} {
		if got := hdr(w, k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	etag := hdr(w, "ETag")
	if !strings.HasPrefix(etag, `"`) || strings.HasPrefix(etag, "W/") {
		t.Fatalf("ETag must be strong: %q", etag)
	}
	if hdr(w, "Last-Modified") == "" {
		t.Fatal("Last-Modified missing")
	}
	if w.Body.Len() == 0 || w.Body.Len() >= len(orig)/6 {
		t.Fatalf("variant %d B vs original %d B", w.Body.Len(), len(orig))
	}
	if e.enc.n.Load() != 1 {
		t.Fatalf("conversions %d", e.enc.n.Load())
	}

	// Second request: cache hit, identical bytes, no new conversion.
	w2 := e.get(url)
	if hdr(w2, "X-Image-Variant") != "480-hit" || hdr(w2, "ETag") != etag || !bytes.Equal(w2.Body.Bytes(), w.Body.Bytes()) {
		t.Fatalf("hit: %q etag %q", hdr(w2, "X-Image-Variant"), hdr(w2, "ETag"))
	}
	if e.enc.n.Load() != 1 {
		t.Fatal("hit converted again")
	}

	// 304 via If-None-Match.
	w3 := e.get(url, "If-None-Match", etag)
	if w3.Code != 304 || w3.Body.Len() != 0 {
		t.Fatalf("conditional: %d (%d bytes)", w3.Code, w3.Body.Len())
	}
	// 304 via a list and a weak validator (RFC 9110 weak comparison for GET).
	if w := e.get(url, "If-None-Match", `"nope", W/`+etag); w.Code != 304 {
		t.Fatalf("list/weak: %d", w.Code)
	}

	// Range.
	w4 := e.get(url, "Range", "bytes=0-9")
	if w4.Code != 206 || w4.Body.Len() != 10 || !strings.HasPrefix(hdr(w4, "Content-Range"), "bytes 0-9/") {
		t.Fatalf("range: %d %q", w4.Code, hdr(w4, "Content-Range"))
	}
	if hdr(w4, "Accept-Ranges") != "bytes" {
		t.Fatal("Accept-Ranges")
	}

	// HEAD: same headers, no body.
	w5 := e.do(http.MethodHead, url)
	if w5.Code != 200 || w5.Body.Len() != 0 || hdr(w5, "ETag") != etag || hdr(w5, "Content-Length") != fmt.Sprint(w.Body.Len()) {
		t.Fatalf("head: %d len=%q", w5.Code, hdr(w5, "Content-Length"))
	}
}

func TestHandlerCacheControlByName(t *testing.T) {
	e := newEnv(t, nil)
	img := jpegBytes(t, photo(900, 700), 90)
	for rel, want := range map[string]string{
		"a/" + sha64 + ".jpg":               "public, max-age=31536000, immutable",
		"a/" + dateUID + ".jpg":             "public, max-age=31536000, immutable",
		"a/photo.jpg":                       "public, max-age=86400, stale-while-revalidate=604800",
		"a/" + sha64[:63] + ".jpg":          "public, max-age=86400, stale-while-revalidate=604800",
		"a/2026120_" + dateUID[9:] + ".jpg": "public, max-age=86400, stale-while-revalidate=604800",
	} {
		e.write(rel, img)
		w := e.get("/storage/" + rel + "?w=320&fm=webp")
		if w.Code != 200 || hdr(w, "Cache-Control") != want {
			t.Errorf("%s: %d %q want %q", rel, w.Code, hdr(w, "Cache-Control"), want)
		}
	}
	// The transitional alias is never immutable, even for content names.
	e.write("a/"+sha64+".jpg", img)
	w := e.get("/storage/a/" + sha64 + ".jpg?width=300&height=300")
	if w.Code != 200 || hdr(w, "Cache-Control") != "public, max-age=86400, stale-while-revalidate=604800" {
		t.Fatalf("alias: %d %q", w.Code, hdr(w, "Cache-Control"))
	}
	if hdr(w, "X-Image-Variant") != "320-miss" { // 300 rounds UP to 320
		t.Fatalf("alias width: %q", hdr(w, "X-Image-Variant"))
	}
}

func TestHandlerWebPEncoderEndToEnd(t *testing.T) {
	if raceEnabled {
		t.Skip("WebP encoding is impractically slow under the race detector")
	}
	e := newEnv(t, func(c *Config) { c.Encoder = WebPEncoder{} })
	e.write("p/"+sha64+".png", pngBytes(t, alphaPNG(1200, 1200)))
	w := e.get("/storage/p/" + sha64 + ".png?w=240&fm=webp")
	if w.Code != 200 || hdr(w, "Content-Type") != "image/webp" {
		t.Fatalf("%d %q", w.Code, hdr(w, "Content-Type"))
	}
	if !bytes.HasPrefix(w.Body.Bytes(), []byte("RIFF")) || string(w.Body.Bytes()[8:12]) != "WEBP" {
		t.Fatal("not a WebP file")
	}
}

func TestHandlerSmallImageReusesOriginal(t *testing.T) {
	e := newEnv(t, nil)
	orig := jpegBytes(t, photo(300, 200), 90)
	e.write("p/"+sha64+".jpg", orig)
	w := e.get("/storage/p/" + sha64 + ".jpg?w=480&fm=webp")
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), orig) {
		t.Fatalf("must serve the original bytes (never enlarge): %d", w.Code)
	}
	if hdr(w, "Cache-Control") != "public, max-age=31536000, immutable" || hdr(w, "X-Image-Variant") != "480-miss" {
		t.Fatalf("headers %q %q", hdr(w, "Cache-Control"), hdr(w, "X-Image-Variant"))
	}
	w = e.get("/storage/p/" + sha64 + ".jpg?w=480&fm=webp")
	if hdr(w, "X-Image-Variant") != "480-hit" || !bytes.Equal(w.Body.Bytes(), orig) {
		t.Fatalf("second: %q", hdr(w, "X-Image-Variant"))
	}
	if e.enc.n.Load() != 0 {
		t.Fatal("encoder ran for an image that already fits")
	}
}

func TestHandlerFallbackToOriginalNoStore(t *testing.T) {
	e := newEnv(t, nil)
	gif := animatedGIF()
	cases := map[string][]byte{
		"a/anim.gif":                gif,
		"a/logo.svg":                []byte(svgDoc),
		"a/doc.pdf":                 []byte("%PDF-1.7 hello"),
		"a/clip.mp4":                []byte("\x00\x00\x00\x18ftypmp42"),
		"a/broken.jpg":              jpegBytes(t, photo(800, 800), 90)[:3000],
		"a/" + sha64 + ".png":       pngBytes(t, photo(900, 900))[:2000],
		"a/disguised.png":           []byte("this is not a png at all"),
		"a/bomb.png":                pngHeader(100000, 100000),
		"a/bomb.jpg":                jpegHeader(60000, 60000),
		"a/animated-but-named.webp": []byte("RIFF\x10\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x12\x00\x00\x00\x00\x00\x00\x00\x00\x00"),
		"a/noext":                   []byte("x"),
	}
	for rel, data := range cases {
		e.write(rel, data)
		w := e.get("/storage/" + rel + "?w=96&fm=webp")
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) {
			t.Errorf("%s: status %d, body differs from original", rel, w.Code)
			continue
		}
		if hdr(w, "Cache-Control") != "no-store" || hdr(w, "X-Image-Variant") != "96-fallback" {
			t.Errorf("%s: Cache-Control %q variant %q", rel, hdr(w, "Cache-Control"), hdr(w, "X-Image-Variant"))
		}
		if hdr(w, "ETag") != "" {
			t.Errorf("%s: fallback must not carry a variant ETag", rel)
		}
		if hdr(w, "Access-Control-Allow-Origin") != "*" || hdr(w, "X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: missing CORS/nosniff on fallback", rel)
		}
	}
	if e.enc.n.Load() != 0 {
		t.Fatalf("encoder ran %d times for images that cannot be converted", e.enc.n.Load())
	}
	if e.cache.Len() != 0 {
		t.Fatal("fallbacks must not be cached")
	}
}

func TestHandlerNegativeCacheFiveMinutes(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	e := newEnv(t, func(c *Config) { c.Now = func() time.Time { return now } })
	e.write("a/broken.jpg", jpegBytes(t, photo(800, 800), 90)[:3000])
	url := "/storage/a/broken.jpg?w=96&fm=webp"
	e.get(url)
	first := e.src.opens.Load() // handler open + build open
	if first != 2 {
		t.Fatalf("opens after first request: %d", first)
	}
	e.get(url)
	if got := e.src.opens.Load() - first; got != 1 {
		t.Fatalf("second request (negative cache) opened the file %d times, want 1 (no conversion attempt)", got)
	}
	now = now.Add(5*time.Minute + time.Second)
	before := e.src.opens.Load()
	e.get(url)
	if got := e.src.opens.Load() - before; got != 2 {
		t.Fatalf("after the TTL the conversion must be retried, opens=%d", got)
	}
}

func TestHandlerBadParamsAre400NoStore(t *testing.T) {
	e := newEnv(t, nil)
	e.write("a/"+sha64+".jpg", jpegBytes(t, photo(900, 900), 90))
	for _, q := range []string{
		"w=0&fm=webp", "w=-1&fm=webp", "w=99999&fm=webp", "w=480abc&fm=webp", "w=480&w=96&fm=webp",
		"w=480&fm=svg", "w=480", "fm=webp", "w=480&fm=webp&x=1", "w=100&fm=webp", "width=abc",
		"w=480&fm=webp&pad=" + strings.Repeat("A", 8192),
	} {
		w := e.get("/storage/a/" + sha64 + ".jpg?" + q)
		if w.Code != 400 || hdr(w, "Cache-Control") != "no-store" {
			t.Errorf("%.40s: %d %q", q, w.Code, hdr(w, "Cache-Control"))
		}
	}
	if e.enc.n.Load() != 0 || e.cache.Len() != 0 {
		t.Fatal("bad requests must not convert or cache anything")
	}
}

func TestHandlerMethods(t *testing.T) {
	e := newEnv(t, nil)
	e.write("a/"+sha64+".jpg", jpegBytes(t, photo(900, 900), 90))
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodOptions, http.MethodDelete, http.MethodPatch} {
		w := e.do(m, "/storage/a/"+sha64+".jpg?w=480&fm=webp")
		if w.Code != 405 || hdr(w, "Allow") != "GET, HEAD" {
			t.Errorf("%s: %d allow=%q", m, w.Code, hdr(w, "Allow"))
		}
	}
	if e.enc.n.Load() != 0 {
		t.Fatal("non-GET converted")
	}
}

func TestHandlerPathSecurity(t *testing.T) {
	e := newEnv(t, nil)
	secret := []byte("TOP-SECRET")
	e.write("private/secret.png", append(pngBytes(t, photo(800, 800)), secret...))
	e.write("a/ok.jpg", jpegBytes(t, photo(800, 800), 90))
	if err := os.WriteFile(filepath.Join(e.root, "outside.png"), append(pngBytes(t, photo(800, 800)), secret...), 0o644); err != nil {
		t.Fatal(err)
	}
	bad := []string{
		"/storage/../outside.png",
		"/storage/a/../../outside.png",
		"/storage/%2e%2e/outside.png",
		"/storage/%2E%2E/outside.png",
		"/storage/a/%2e%2e/%2e%2e/outside.png",
		"/storage/..%2foutside.png",
		"/storage/a%2f..%2f..%2foutside.png",
		"/storage/..%5coutside.png",
		"/storage/a\\..\\outside.png",
		"/storage/a%5c..%5coutside.png",
		"/storage/a/ok.jpg%00.png",
		"/storage/a/ok.jpg%00",
		"/storage//a/ok.jpg",
		"/storage/a//ok.jpg",
		"/storage/private/secret.png",
		"/storage/PRIVATE/secret.png",
		"/storage/Private/secret.png",
		"/storage/a/../private/secret.png",
		"/storage/%70rivate/secret.png",
		"/storage/.hidden.png",
		"/storage/a/.env.png",
		"/storage/C:/Windows/win.ini.png",
		"/storage/a/ok.jpg::$DATA",
		"/storage/",
		"/storage",
		"/other/a/ok.jpg",
	}
	for _, p := range bad {
		for _, q := range []string{"", "?w=96&fm=webp", "?width=96"} {
			w := e.get(p + q)
			if w.Code == 200 || bytes.Contains(w.Body.Bytes(), secret) {
				t.Errorf("%s%s -> %d (must be refused)", p, q, w.Code)
			}
			if q != "" && hdr(w, "Cache-Control") != "no-store" {
				t.Errorf("%s%s: error not no-store: %q", p, q, hdr(w, "Cache-Control"))
			}
		}
	}
	// The legitimate neighbour still works, with and without a variant.
	if w := e.get("/storage/a/ok.jpg?w=96&fm=webp"); w.Code != 200 {
		t.Fatalf("control request: %d", w.Code)
	}
	if w := e.get("/storage/a/ok.jpg"); w.Code != 200 {
		t.Fatalf("plain request: %d", w.Code)
	}
}

func TestHandlerSymlinkEscapeRefused(t *testing.T) {
	e := newEnv(t, nil)
	outside := filepath.Join(e.root, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := append(pngBytes(t, photo(800, 800)), "TOP-SECRET"...)
	if err := os.WriteFile(filepath.Join(outside, "s.png"), secret, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(e.pub, "link")); err != nil {
		t.Skipf("cannot create symlinks here: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "s.png"), filepath.Join(e.pub, "file.png")); err != nil {
		t.Skipf("cannot create symlinks here: %v", err)
	}
	for _, p := range []string{"/storage/link/s.png", "/storage/file.png"} {
		for _, q := range []string{"", "?w=96&fm=webp"} {
			w := e.get(p + q)
			if w.Code == 200 || bytes.Contains(w.Body.Bytes(), []byte("TOP-SECRET")) {
				t.Errorf("%s%s escaped the root: %d", p, q, w.Code)
			}
		}
	}
}

func TestHandlerCacheIsOutsidePublicRoot(t *testing.T) {
	e := newEnv(t, nil)
	e.write("a/"+sha64+".jpg", jpegBytes(t, photo(900, 900), 90))
	if w := e.get("/storage/a/" + sha64 + ".jpg?w=96&fm=webp"); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if !strings.HasPrefix(e.cache.Dir(), e.root) || strings.HasPrefix(e.cache.Dir(), e.pub) {
		t.Fatalf("cache dir %s must be under the root but outside %s", e.cache.Dir(), e.pub)
	}
	if !strings.HasSuffix(filepath.ToSlash(e.cache.Dir()), "/cache/variants") {
		t.Fatal(e.cache.Dir())
	}
	for _, p := range []string{"/storage/cache/variants", "/storage/../cache/variants/x.webp"} {
		if w := e.get(p); w.Code == 200 {
			t.Fatalf("%s reachable", p)
		}
	}
}

func TestHandlerCompatibilityWithoutVariantParams(t *testing.T) {
	orig := jpegBytes(t, photo(900, 900), 90)
	var nextCalls atomic.Int32
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalls.Add(1)
		w.Header().Set("Cache-Control", "public, max-age=1")
		w.Header().Set("X-From", "host-static")
		_, _ = w.Write(orig)
	})
	for name, on := range map[string]bool{"enabled": true, "disabled": false} {
		t.Run(name, func(t *testing.T) {
			nextCalls.Store(0)
			e := newEnv(t, func(c *Config) { c.Next = next; c.Enabled = on })
			e.write("a/x.jpg", orig)
			qs := []string{"", "?v=3", "?height=96", "?foo=bar&show=1"}
			if !on {
				qs = append(qs, "?w=96&fm=webp", "?width=96", "?w=oops&fm=nope") // switch off: everything is the original
			}
			for _, q := range qs {
				w := e.get("/storage/a/x.jpg" + q)
				if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), orig) || hdr(w, "X-From") != "host-static" || hdr(w, "Cache-Control") != "public, max-age=1" {
					t.Errorf("%q: not the host's original response (%d, %q)", q, w.Code, hdr(w, "X-From"))
				}
				if hdr(w, "X-Image-Variant") != "" || hdr(w, "ETag") != "" {
					t.Errorf("%q: variant headers leaked", q)
				}
			}
			if int(nextCalls.Load()) != len(qs) {
				t.Fatalf("Next called %d times for %d requests", nextCalls.Load(), len(qs))
			}
			if e.enc.n.Load() != 0 {
				t.Fatal("encoder ran")
			}
		})
	}
	// With Next == nil the handler serves the original itself, same bytes.
	e := newEnv(t, func(c *Config) { c.Enabled = false })
	e.write("a/x.jpg", orig)
	if w := e.get("/storage/a/x.jpg?w=96&fm=webp"); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), orig) || hdr(w, "X-Image-Variant") != "" {
		t.Fatalf("disabled without Next: %d", w.Code)
	}
	if w := e.get("/storage/a/missing.jpg"); w.Code != 404 {
		t.Fatalf("missing: %d", w.Code)
	}
	if w := e.do(http.MethodPost, "/storage/a/x.jpg"); w.Code != 405 {
		t.Fatalf("POST without Next: %d", w.Code)
	}
}

func TestHandlerHugeFileServedAsOriginal(t *testing.T) {
	e := newEnv(t, nil)
	// 60 MB "PNG": valid signature, then filler. Rejected by size before any decoding.
	big := make([]byte, 60<<20)
	copy(big, "\x89PNG\r\n\x1a\n")
	e.write("a/huge.png", big)
	w := e.get("/storage/a/huge.png?w=96&fm=webp")
	if w.Code != 200 || w.Body.Len() != len(big) || hdr(w, "Cache-Control") != "no-store" || hdr(w, "X-Image-Variant") != "96-fallback" {
		t.Fatalf("%d len=%d cc=%q", w.Code, w.Body.Len(), hdr(w, "Cache-Control"))
	}
	if e.enc.n.Load() != 0 {
		t.Fatal("encoder ran")
	}
}

func TestHandlerMissingFileIs404(t *testing.T) {
	e := newEnv(t, nil)
	w := e.get("/storage/a/nope.jpg?w=96&fm=webp")
	if w.Code != 404 || hdr(w, "Cache-Control") != "no-store" {
		t.Fatalf("%d %q", w.Code, hdr(w, "Cache-Control"))
	}
	e.write("a/dir/x.jpg", jpegBytes(t, photo(200, 200), 90))
	if w := e.get("/storage/a/dir?w=96&fm=webp"); w.Code != 404 {
		t.Fatalf("directory: %d", w.Code)
	}
}

func TestHandlerSourceChangeInvalidatesVariant(t *testing.T) {
	e := newEnv(t, nil)
	rel := "a/photo.jpg"
	e.write(rel, jpegBytes(t, photo(900, 900), 90))
	url := "/storage/" + rel + "?w=240&fm=webp"
	w1 := e.get(url)
	e.write(rel, jpegBytes(t, halves(1000, 1000), 90))
	future := time.Now().Add(time.Hour)
	_ = os.Chtimes(filepath.Join(e.pub, rel), future, future)
	w2 := e.get(url)
	if hdr(w2, "X-Image-Variant") != "240-miss" || hdr(w2, "ETag") == hdr(w1, "ETag") || bytes.Equal(w1.Body.Bytes(), w2.Body.Bytes()) {
		t.Fatal("replacing the original must produce a new variant")
	}
	if e.cache.Len() != 1 {
		t.Fatalf("stale generation kept: %d files", e.cache.Len())
	}
}

func TestHandlerConcurrentIdenticalRequestsConvertOnce(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Limiter = NewLimiter(2, 200, 5*time.Second) })
	e.enc.gate = make(chan struct{})
	e.enc.in = make(chan struct{}, 1)
	e.write("a/"+sha64+".jpg", jpegBytes(t, photo(1200, 900), 90))
	url := "/storage/a/" + sha64 + ".jpg?w=320&fm=webp"
	var wg sync.WaitGroup
	codes := make([]int, 100)
	bodies := make([][]byte, 100)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := e.get(url)
			codes[i], bodies[i] = w.Code, w.Body.Bytes()
		}()
	}
	<-e.enc.in // the first conversion started and is held at the gate
	time.Sleep(200 * time.Millisecond)
	close(e.enc.gate)
	wg.Wait()
	for i := range codes {
		if codes[i] != 200 || !bytes.Equal(bodies[i], bodies[0]) {
			t.Fatalf("request %d: %d", i, codes[i])
		}
	}
	if n := e.enc.n.Load(); n != 1 {
		t.Fatalf("100 identical requests ran %d conversions, want 1", n)
	}
}

func TestHandlerQueueFullServesOriginalNoStore(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Limiter = NewLimiter(1, -1, time.Second) }) // one slot, no waiting line
	e.enc.gate = make(chan struct{})
	e.enc.in = make(chan struct{}, 1)
	a := jpegBytes(t, photo(900, 900), 90)
	b := jpegBytes(t, photo(901, 901), 90)
	e.write("a/a.jpg", a)
	e.write("a/b.jpg", b)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- e.get("/storage/a/a.jpg?w=240&fm=webp") }()
	<-e.enc.in
	w := e.get("/storage/a/b.jpg?w=240&fm=webp")
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), b) || hdr(w, "Cache-Control") != "no-store" || hdr(w, "X-Image-Variant") != "240-fallback" {
		t.Fatalf("queue full: %d %q %q", w.Code, hdr(w, "Cache-Control"), hdr(w, "X-Image-Variant"))
	}
	close(e.enc.gate)
	if wa := <-done; wa.Code != 200 || hdr(wa, "X-Image-Variant") != "240-miss" {
		t.Fatalf("held conversion: %d %q", wa.Code, hdr(wa, "X-Image-Variant"))
	}
	// The queue-full answer was not remembered: b converts fine once there is room.
	if w := e.get("/storage/a/b.jpg?w=240&fm=webp"); hdr(w, "X-Image-Variant") != "240-miss" {
		t.Fatalf("after relief: %q", hdr(w, "X-Image-Variant"))
	}
}

func TestHandlerQueueWaitTimeoutServesOriginal(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Limiter = NewLimiter(1, 4, 100*time.Millisecond) })
	e.enc.gate = make(chan struct{})
	e.enc.in = make(chan struct{}, 1)
	e.write("a/a.jpg", jpegBytes(t, photo(900, 900), 90))
	e.write("a/b.jpg", jpegBytes(t, photo(901, 901), 90))
	done := make(chan struct{})
	go func() { e.get("/storage/a/a.jpg?w=240&fm=webp"); close(done) }()
	<-e.enc.in
	start := time.Now()
	w := e.get("/storage/a/b.jpg?w=240&fm=webp")
	if hdr(w, "X-Image-Variant") != "240-fallback" || hdr(w, "Cache-Control") != "no-store" {
		t.Fatalf("%q %q", hdr(w, "X-Image-Variant"), hdr(w, "Cache-Control"))
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Fatalf("waited %v", el)
	}
	close(e.enc.gate)
	<-done
}

func TestHandlerMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	var m *Metrics
	e := newEnv(t, func(c *Config) { m = NewMetrics(reg, c.Cache); c.Metrics = m })
	e.write("a/"+sha64+".jpg", jpegBytes(t, photo(900, 900), 90))
	e.write("a/x.gif", animatedGIF())
	e.get("/storage/a/" + sha64 + ".jpg?w=240&fm=webp")
	e.get("/storage/a/" + sha64 + ".jpg?w=240&fm=webp")
	e.get("/storage/a/x.gif?w=240&fm=webp")
	e.get("/storage/a/" + sha64 + ".jpg?w=1")
	mf, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, f := range mf {
		for _, mm := range f.Metric {
			if f.GetName() == "mediavariant_requests_total" {
				got[mm.Label[0].GetValue()] = mm.Counter.GetValue()
			}
		}
	}
	if got["miss"] != 1 || got["hit"] != 1 || got["fallback"] != 1 || got["bad_request"] != 1 {
		t.Fatalf("counters %v", got)
	}
	var nilM *Metrics // all methods are nil-safe
	nilM.result("x")
	nilM.fellBack("x")
	nilM.converted("x", 0)
}

func TestOptionsFromEnv(t *testing.T) {
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	o := OptionsFromEnv(get)
	if o.Enabled || o.CacheMB != 1024 || o.Concurrency != 2 || o.Queue != 32 || o.MinFreeMB != 512 || o.Encoder != "webp" {
		t.Fatalf("defaults %+v", o)
	}
	env["MEDIA_VARIANTS"], env["MEDIA_VARIANT_CACHE_MB"], env["MEDIA_VARIANT_CONCURRENCY"], env["MEDIA_VARIANT_ENCODER"] = "on", "256", "4", "std"
	env["MEDIA_VARIANT_QUEUE"] = "junk"
	o = OptionsFromEnv(get)
	if !o.Enabled || o.CacheMB != 256 || o.Concurrency != 4 || o.Queue != 32 || o.Encoder != "std" {
		t.Fatalf("env %+v", o)
	}
	if _, ok := o.NewEncoder().(StdEncoder); !ok {
		t.Fatal("encoder")
	}
}

func TestDirSourceNotFound(t *testing.T) {
	d, err := NewDirSource(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, _, _, err := d.Open("nope.png"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%v", err)
	}
	if _, _, _, err := d.Open("a\\b.png"); err == nil {
		t.Fatal("backslash must be refused")
	}
}
