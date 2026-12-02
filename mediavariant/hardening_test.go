package mediavariant

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const csp = "sandbox; default-src 'none'"

func TestHandlerUnsupportedExtensionsGoToNext(t *testing.T) {
	var nextCalls atomic.Int32
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalls.Add(1)
		w.Header().Set("X-From", "host")
		_, _ = w.Write([]byte("host-served"))
	})
	e := newEnv(t, func(c *Config) { c.Next = next })
	files := map[string][]byte{
		"a/logo.svg":  []byte(svgDoc),
		"a/data.xml":  []byte("<?xml version='1.0'?><a/>"),
		"a/page.html": []byte("<script>alert(1)</script>"),
		"a/anim.gif":  animatedGIF(),
		"a/doc.pdf":   []byte("%PDF-1.7 hello"),
		"a/clip.mp4":  []byte("\x00\x00\x00\x18ftypmp42"),
		"a/noext":     []byte("x"),
	}
	n := 0
	for rel, data := range files {
		e.write(rel, data)
		for _, q := range []string{"?w=96&fm=webp", "?width=96&height=96"} {
			w := e.get("/storage/" + rel + q)
			n++
			if hdr(w, "X-From") != "host" || w.Body.String() != "host-served" {
				t.Errorf("%s%s was not delegated to Next (%d)", rel, q, w.Code)
			}
			if hdr(w, "X-Image-Variant") != "" || hdr(w, "Access-Control-Allow-Origin") != "" {
				t.Errorf("%s%s: variant headers on a request that is not ours", rel, q)
			}
		}
	}
	if int(nextCalls.Load()) != n {
		t.Fatalf("Next called %d times, want %d", nextCalls.Load(), n)
	}
	if e.enc.n.Load() != 0 {
		t.Fatal("encoder ran")
	}
}

func TestHandlerSelfServedResponsesAreSandboxed(t *testing.T) {
	e := newEnv(t, nil) // Next == nil: the handler serves everything itself
	e.write("a/"+sha64+".jpg", jpegBytes(t, photo(900, 900), 90))
	e.write("a/logo.svg", []byte(svgDoc))
	e.write("a/broken.jpg", jpegBytes(t, photo(900, 900), 90)[:2000])
	for name, w := range map[string]*httptest.ResponseRecorder{
		"variant":     e.get("/storage/a/" + sha64 + ".jpg?w=240&fm=webp"),
		"hit":         e.get("/storage/a/" + sha64 + ".jpg?w=240&fm=webp"),
		"plain":       e.get("/storage/a/" + sha64 + ".jpg"),
		"plain svg":   e.get("/storage/a/logo.svg"),
		"svg+w":       e.get("/storage/a/logo.svg?w=96&fm=webp"),
		"fallback":    e.get("/storage/a/broken.jpg?w=240&fm=webp"),
		"bad request": e.get("/storage/a/x.jpg?w=1&fm=webp"),
		"404":         e.get("/storage/a/nope.jpg?w=96&fm=webp"),
		"405":         e.do(http.MethodPost, "/storage/a/x.jpg?w=96&fm=webp"),
	} {
		if hdr(w, "Content-Security-Policy") != csp || hdr(w, "X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: CSP %q nosniff %q", name, hdr(w, "Content-Security-Policy"), hdr(w, "X-Content-Type-Options"))
		}
	}
}

func TestHandlerAliasWithExtraParamsIsNotAVariantRequest(t *testing.T) {
	orig := jpegBytes(t, photo(900, 900), 90)
	var nextCalls atomic.Int32
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalls.Add(1)
		_, _ = w.Write(orig)
	})
	e := newEnv(t, func(c *Config) { c.Next = next })
	e.write("a/x.jpg", orig)
	qs := []string{"?width=480&height=480&v=2", "?width=480&quality=80", "?width=480&fit=cover", "?width=0", "?width=abc"}
	for _, q := range qs {
		if w := e.get("/storage/a/x.jpg" + q); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), orig) || hdr(w, "X-Image-Variant") != "" {
			t.Errorf("%s: %d", q, w.Code)
		}
	}
	if int(nextCalls.Load()) != len(qs) {
		t.Fatalf("Next called %d of %d", nextCalls.Load(), len(qs))
	}
	// The clean alias still converts (Gods emits ?width=480&height=480).
	if w := e.get("/storage/a/x.jpg?width=480&height=480"); hdr(w, "X-Image-Variant") != "480-miss" {
		t.Fatalf("clean alias: %q", hdr(w, "X-Image-Variant"))
	}
}

func TestDirSourceInternalSymlinkCannotReachPrivate(t *testing.T) {
	e := newEnv(t, nil)
	secret := append(pngBytes(t, photo(800, 800)), "TOP-SECRET"...)
	e.write("private/s.png", secret)
	if err := os.Symlink("private", filepath.Join(e.pub, "innocent")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("cannot create symlinks here: %v", err)
		}
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("private", "s.png"), filepath.Join(e.pub, "file.png")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/storage/innocent/s.png", "/storage/file.png"} {
		for _, q := range []string{"", "?w=96&fm=webp"} {
			w := e.get(p + q)
			if w.Code == 200 || bytes.Contains(w.Body.Bytes(), []byte("TOP-SECRET")) {
				t.Errorf("%s%s reached private/ through a symlink: %d", p, q, w.Code)
			}
		}
	}
}

// icc builds an APP2 ICC_PROFILE segment whose profile body is `desc`.
func iccSegment(desc string) []byte {
	payload := append([]byte("ICC_PROFILE\x00\x01\x01"), []byte(strings.Repeat("\x00", 128)+desc)...)
	seg := []byte{0xFF, 0xE2}
	seg = binary.BigEndian.AppendUint16(seg, uint16(len(payload)+2))
	return append(seg, payload...)
}

func withICC(jpg []byte, desc string) []byte {
	out := append([]byte{}, jpg[:2]...)
	out = append(out, iccSegment(desc)...)
	return append(out, jpg[2:]...)
}

func pngChunk(typ string, data []byte) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(len(data)))
	b.WriteString(typ)
	b.Write(data)
	_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	return b.Bytes()
}

func withPNGICC(p []byte, desc string) []byte {
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	_, _ = zw.Write([]byte(strings.Repeat("\x00", 128) + desc))
	_ = zw.Close()
	chunk := pngChunk("iCCP", append([]byte("icc\x00\x00"), z.Bytes()...))
	// Insert right after IHDR (8 signature + 25 IHDR chunk bytes).
	out := append([]byte{}, p[:33]...)
	out = append(out, chunk...)
	return append(out, p[33:]...)
}

func TestTransformWideGamutProfileKeepsOriginal(t *testing.T) {
	jp := jpegBytes(t, photo(1200, 900), 90)
	pn := pngBytes(t, photo(1200, 900))
	for name, c := range map[string]struct {
		data    []byte
		foreign bool
	}{
		"jpeg display p3":  {withICC(jp, "Display P3"), true},
		"jpeg adobe rgb":   {withICC(jp, "Adobe RGB (1998)"), true},
		"jpeg srgb":        {withICC(jp, "sRGB IEC61966-2.1"), false},
		"jpeg no profile":  {jp, false},
		"png display p3":   {withPNGICC(pn, "Display P3"), true},
		"png srgb profile": {withPNGICC(pn, "sRGB IEC61966-2.1"), false},
		"png no profile":   {pn, false},
	} {
		res, err := Transform(c.data, 320, StdEncoder{}, Limits{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.Orig != c.foreign {
			t.Errorf("%s: Orig=%v, want %v", name, res.Orig, c.foreign)
		}
	}
	// Garbage metadata never panics or misfires.
	bad := append([]byte{0xFF, 0xD8, 0xFF, 0xE2, 0xFF, 0xFF}, jp[2:]...)
	_ = jpegICCForeign(bad)
	_ = pngICCForeign(pn[:40])
}

func TestDiskLRUDiscardsTornFilesOnRestart(t *testing.T) {
	root := t.TempDir()
	c := newLRU(t, root, 1<<20)
	good, err := c.Put(key("a", 96), append([]byte("RIFF\x10\x00\x00\x00WEBP"), blob(50, 1)...), "image/webp")
	if err != nil {
		t.Fatal(err)
	}
	empty, _ := c.Put(key("b", 96), blob(10, 1), "image/webp")
	garbage, _ := c.Put(key("c", 96), blob(10, 1), "image/jpeg")
	wrong, _ := c.Put(key("d", 96), []byte("RIFF\x10\x00\x00\x00WEBPxxxx"), "image/png")
	// Simulate a power cut: a zero-length file and a file whose bytes are not its type.
	if err := os.Truncate(empty.Path, 0); err != nil {
		t.Fatal(err)
	}
	c2 := newLRU(t, root, 1<<20)
	if _, ok := c2.Get(key("a", 96)); !ok {
		t.Fatal("valid entry lost")
	}
	for name, e := range map[string]CacheEntry{"empty": empty, "garbage": garbage, "wrong type": wrong} {
		if _, err := os.Stat(e.Path); !os.IsNotExist(err) {
			t.Errorf("%s file kept on disk", name)
		}
	}
	for _, rel := range []string{"b", "c", "d"} {
		if _, ok := c2.Get(key(rel, 96)); ok {
			t.Errorf("%s served after restart", rel)
		}
	}
	_ = good
}

func TestDiskLRUOrigMarkersCostSomething(t *testing.T) {
	c := newLRU(t, t.TempDir(), 3*origNominal)
	for i := 0; i < 10; i++ {
		if err := c.PutOrig(key(string(rune('a'+i)), 96)); err != nil {
			t.Fatal(err)
		}
	}
	if c.Bytes() > 3*origNominal || c.Len() > 3 {
		t.Fatalf("markers are free: %d files, %d bytes", c.Len(), c.Bytes())
	}
	root := t.TempDir()
	c1 := newLRU(t, root, 100*origNominal)
	if err := c1.PutOrig(key("m", 96)); err != nil {
		t.Fatal(err)
	}
	c2 := newLRU(t, root, 100*origNominal)
	if e, ok := c2.Get(key("m", 96)); !ok || !e.Orig || c2.Bytes() != origNominal {
		t.Fatalf("marker after restart: %+v %v %d", e, ok, c2.Bytes())
	}
}

func TestDiskLRUPurgePathWithoutPathFile(t *testing.T) {
	root := t.TempDir()
	c := newLRU(t, root, 1<<20)
	if _, err := c.Put(key("a/b.png", 96), body("image/webp", 16, 1), "image/webp"); err != nil {
		t.Fatal(err)
	}
	h := pathHash("a/b.png")
	_ = os.Remove(filepath.Join(root, "cache", "variants", h[:2], h, "path.txt"))
	c2 := newLRU(t, root, 1<<20) // restart: the rel path is unknown now
	if n := c2.PurgePath("a/b.png"); n != 1 {
		t.Fatalf("purged %d", n)
	}
}

func TestHandlerClosesEverySource(t *testing.T) {
	e := newEnv(t, nil)
	e.write("a/"+sha64+".jpg", jpegBytes(t, photo(900, 900), 90))
	e.write("a/small.jpg", jpegBytes(t, photo(100, 100), 90))
	e.write("a/broken.jpg", jpegBytes(t, photo(900, 900), 90)[:2000])
	for _, u := range []string{
		"/storage/a/" + sha64 + ".jpg?w=240&fm=webp", // miss
		"/storage/a/" + sha64 + ".jpg?w=240&fm=webp", // hit
		"/storage/a/small.jpg?w=240&fm=webp",         // orig
		"/storage/a/broken.jpg?w=240&fm=webp",        // fallback
		"/storage/a/broken.jpg?w=240&fm=webp",        // negative cache
		"/storage/a/missing.jpg?w=240&fm=webp",       // 404
		"/storage/a/" + sha64 + ".jpg?w=1&fm=webp",   // 400
		"/storage/a/" + sha64 + ".jpg",               // plain
	} {
		e.get(u)
	}
	if o, c := e.src.opens.Load(), e.src.closes.Load(); o != c {
		t.Fatalf("opened %d files, closed %d", o, c)
	}
}

func TestHandlerDoesNotLeakGoroutines(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Limiter = NewLimiter(1, 2, 50*time.Millisecond) })
	for i := 0; i < 6; i++ {
		e.write("a/"+string(rune('a'+i))+".jpg", jpegBytes(t, photo(900+i, 900), 90))
	}
	before := runtime.NumGoroutine()
	var wg sync.WaitGroup
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.get("/storage/a/" + string(rune('a'+i%6)) + ".jpg?w=240&fm=webp")
		}()
	}
	wg.Wait()
	var after int
	for i := 0; i < 50; i++ { // flights and timers wind down shortly after the last response
		after = runtime.NumGoroutine()
		if after <= before+2 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("goroutines: %d before, %d after", before, after)
}

func FuzzParseQuery(f *testing.F) {
	for _, s := range []string{"", "w=480&fm=webp", "width=96", "w=0&fm=webp", "w=1&w=2", "fm=webp", "width=96&height=x", "w=%zz", "a=b&w=1", "w=480&fm=webp&x", strings.Repeat("w=1&", 200)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		p, active, err := ParseQuery(raw)
		if err != nil && !active {
			t.Fatalf("error on an inactive query: %v", err)
		}
		if active && err == nil {
			if !IsAllowedWidth(p.Width) || p.Format != FormatWebP {
				t.Fatalf("accepted %+v for %q", p, raw)
			}
		}
		if !active && p != (Params{}) {
			t.Fatalf("params on an inactive query: %+v", p)
		}
		if p2, a2, e2 := ParseQuery(raw); p2 != p || a2 != active || (e2 == nil) != (err == nil) {
			t.Fatal("not deterministic")
		}
	})
}

// FuzzHandlerPath: whatever the path, a request never returns bytes from outside
// the public root or from private/.
func FuzzHandlerPath(f *testing.F) {
	for _, s := range []string{"a/ok.jpg", "../outside.jpg", "%2e%2e/outside.jpg", "private/secret.jpg", "a/../private/secret.jpg", "a%5c..%5coutside.jpg", "a//ok.jpg", "a/ok.jpg%00", "PRIVAT~1/secret.jpg", "private./secret.jpg", "link/outside.jpg", "..%2foutside.jpg"} {
		f.Add(s)
	}
	root := f.TempDir()
	pub := filepath.Join(root, "public")
	_ = os.MkdirAll(filepath.Join(pub, "a"), 0o755)
	_ = os.MkdirAll(filepath.Join(pub, "private"), 0o755)
	ok := jpegBytes(f, photo(300, 300), 90)
	_ = os.WriteFile(filepath.Join(pub, "a", "ok.jpg"), ok, 0o644)
	_ = os.WriteFile(filepath.Join(pub, "private", "secret.jpg"), append(bytes.Clone(ok), "TOP-SECRET"...), 0o644)
	_ = os.WriteFile(filepath.Join(root, "outside.jpg"), append(bytes.Clone(ok), "TOP-SECRET"...), 0o644)
	_ = os.Symlink(root, filepath.Join(pub, "link"))
	ds, err := NewDirSource(pub)
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { ds.Close() })
	h := Handler(Config{Enabled: true, Source: ds, Prefix: "/storage", Encoder: StdEncoder{}})
	f.Fuzz(func(t *testing.T, p string) {
		for _, q := range []string{"", "?w=96&fm=webp", "?width=96"} {
			r, err := http.NewRequest(http.MethodGet, "http://x/storage/"+p+q, nil)
			if err != nil {
				return // not a URL net/http would even route
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if bytes.Contains(w.Body.Bytes(), []byte("TOP-SECRET")) {
				t.Fatalf("leaked secret via %q (status %d)", p+q, w.Code)
			}
		}
	})
}
