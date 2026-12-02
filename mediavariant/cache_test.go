package mediavariant

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func key(rel string, w int) CacheKey {
	return CacheKey{Rel: rel, Size: 10, MTimeNs: 20, Width: w, Format: "webp", Engine: "mv1/test"}
}

func blob(n int, b byte) []byte { return bytes.Repeat([]byte{b}, n) }

// body is n bytes that start with the magic number of the given content type
// (the cache sniffs it when it rebuilds its index).
func body(ct string, n int, b byte) []byte {
	out := blob(n, b)
	magic := map[string]string{"image/webp": "RIFF\x10\x00\x00\x00WEBP", "image/jpeg": "\xff\xd8\xff", "image/png": "\x89PNG\r\n\x1a\n"}[ct]
	copy(out, magic)
	return out
}

func newLRU(t *testing.T, root string, max int64) *DiskLRU {
	t.Helper()
	c, err := NewDiskLRU(DiskLRUConfig{Root: root, MaxBytes: max, MinFreeBytes: -1})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDiskLRULayoutAndRoundTrip(t *testing.T) {
	root := t.TempDir()
	c := newLRU(t, root, 1<<20)
	k := key("products/a.png", 480)
	if _, ok := c.Get(k); ok {
		t.Fatal("empty cache hit")
	}
	e, err := c.Put(k, body("image/webp", 100, 1), "image/webp")
	if err != nil {
		t.Fatal(err)
	}
	h := pathHash("products/a.png")
	wantDir := filepath.Join(root, "cache", "variants", h[:2], h)
	if filepath.Dir(e.Path) != wantDir || !strings.HasPrefix(filepath.Base(e.Path), "480-") || !strings.HasSuffix(e.Path, ".webp") {
		t.Fatalf("layout: %s", e.Path)
	}
	got, ok := c.Get(k)
	if !ok || got.Path != e.Path || got.ContentType != "image/webp" || got.Size != 100 {
		t.Fatalf("get: %+v %v", got, ok)
	}
	// Any change of identity is a different entry.
	for name, k2 := range map[string]CacheKey{
		"size":   {Rel: k.Rel, Size: 11, MTimeNs: 20, Width: 480, Format: "webp", Engine: "mv1/test"},
		"mtime":  {Rel: k.Rel, Size: 10, MTimeNs: 21, Width: 480, Format: "webp", Engine: "mv1/test"},
		"width":  key(k.Rel, 640),
		"engine": {Rel: k.Rel, Size: 10, MTimeNs: 20, Width: 480, Format: "webp", Engine: "mv2/test"},
		"path":   key("products/b.png", 480),
	} {
		if _, ok := c.Get(k2); ok {
			t.Errorf("%s change must miss", name)
		}
	}
	// No temp files are left behind (atomic write).
	files, _ := os.ReadDir(wantDir)
	for _, f := range files {
		if strings.Contains(f.Name(), ".tmp") {
			t.Fatalf("leftover %s", f.Name())
		}
	}
}

func TestDiskLRURespectsCapAndEvictsLeastRecentlyUsed(t *testing.T) {
	c := newLRU(t, t.TempDir(), 350)
	for i, rel := range []string{"a", "b", "c"} {
		if _, err := c.Put(key(rel, 96), body("image/webp", 100, byte(i)), "image/webp"); err != nil {
			t.Fatal(err)
		}
	}
	c.Get(key("a", 96)) // a is now the most recent; b the oldest
	if _, err := c.Put(key("d", 96), body("image/webp", 100, 9), "image/webp"); err != nil {
		t.Fatal(err)
	}
	if c.Bytes() > 350 {
		t.Fatalf("over the cap: %d", c.Bytes())
	}
	if _, ok := c.Get(key("b", 96)); ok {
		t.Fatal("b (least recently used) must have been evicted")
	}
	for _, rel := range []string{"a", "c", "d"} {
		if _, ok := c.Get(key(rel, 96)); !ok {
			t.Fatalf("%s evicted too early", rel)
		}
	}
	// Eviction removes the file from disk too, and the emptied directory.
	h := pathHash("b")
	if _, err := os.Stat(filepath.Join(c.Dir(), h[:2], h)); !os.IsNotExist(err) {
		t.Fatal("evicted directory still on disk")
	}
	if n := diskBytes(t, c.Dir()); n > 350 {
		t.Fatalf("disk usage %d over the cap", n)
	}
	// A single entry larger than the cap is refused rather than evicting everything.
	if _, err := c.Put(key("huge", 96), body("image/webp", 400, 1), "image/webp"); !errors.Is(err, ErrNoSpace) {
		t.Fatalf("oversized: %v", err)
	}
}

func diskBytes(t *testing.T, dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() != "path.txt" {
			i, _ := d.Info()
			n += i.Size()
		}
		return nil
	})
	return n
}

func TestDiskLRURebuildsIndexOnRestart(t *testing.T) {
	root := t.TempDir()
	c := newLRU(t, root, 1000)
	base := time.Now().Add(-time.Hour)
	for i, rel := range []string{"a", "b", "c", "d"} {
		e, err := c.Put(key(rel, 96), body("image/jpeg", 200, byte(i)), "image/jpeg")
		if err != nil {
			t.Fatal(err)
		}
		mt := base.Add(time.Duration(i) * time.Minute) // a oldest ... d newest
		if err := os.Chtimes(e.Path, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	wantBytes, wantLen := c.Bytes(), c.Len()
	// A leftover of an interrupted write must be cleaned up on start.
	h := pathHash("a")
	stale := filepath.Join(root, "cache", "variants", h[:2], h, "96-"+strings.Repeat("0", 24)+".webp.tmpdeadbeef")
	if err := os.WriteFile(stale, []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}

	c2 := newLRU(t, root, 1000) // "restart"
	if c2.Bytes() != wantBytes || c2.Len() != wantLen {
		t.Fatalf("rebuilt %d B / %d files, want %d / %d", c2.Bytes(), c2.Len(), wantBytes, wantLen)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("temp leftover kept")
	}
	if e, ok := c2.Get(key("c", 96)); !ok || e.ContentType != "image/jpeg" {
		t.Fatalf("content type after rebuild: %+v %v", e, ok)
	}
	// The oldest file (a) goes first when room is needed; the rebuilt order is by recency.
	c2.Get(key("d", 96))
	if _, err := c2.Put(key("e", 96), body("image/webp", 300, 5), "image/webp"); err != nil {
		t.Fatal(err)
	}
	if _, ok := c2.Get(key("a", 96)); ok {
		t.Fatal("a (oldest after rebuild) should have been evicted first")
	}
	if c2.Bytes() > 1000 {
		t.Fatalf("over cap after restart: %d", c2.Bytes())
	}
	// A smaller cap on restart trims at start.
	c3 := newLRU(t, root, 400)
	if c3.Bytes() > 400 {
		t.Fatalf("restart with a smaller cap kept %d bytes", c3.Bytes())
	}
}

func TestDiskLRUPurge(t *testing.T) {
	root := t.TempDir()
	c := newLRU(t, root, 1<<20)
	for _, rel := range []string{"products/a/1.png", "products/a/2.png", "products/b/3.png", "logos/x.png"} {
		for _, w := range []int{96, 480} {
			if _, err := c.Put(key(rel, w), body("image/webp", 16, 1), "image/webp"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n := c.PurgePath("logos/x.png"); n != 2 {
		t.Fatalf("PurgePath removed %d", n)
	}
	if _, ok := c.Get(key("logos/x.png", 96)); ok {
		t.Fatal("still cached")
	}
	if n := c.PurgePrefix("products/a/"); n != 4 {
		t.Fatalf("PurgePrefix removed %d", n)
	}
	if _, ok := c.Get(key("products/b/3.png", 480)); !ok {
		t.Fatal("unrelated entry purged")
	}
	// Purge survives a restart (the path is persisted next to the files).
	c2 := newLRU(t, root, 1<<20)
	if n := c2.PurgePrefix("products/"); n != 2 {
		t.Fatalf("after restart: %d", n)
	}
	if c2.Len() != 0 || c2.Bytes() != 0 {
		t.Fatalf("left %d files %d bytes", c2.Len(), c2.Bytes())
	}
}

func TestDiskLRUStaleGenerationReplaced(t *testing.T) {
	c := newLRU(t, t.TempDir(), 1<<20)
	old := key("a", 96)
	if _, err := c.Put(old, body("image/webp", 50, 1), "image/webp"); err != nil {
		t.Fatal(err)
	}
	nw := old
	nw.MTimeNs++
	if _, err := c.Put(nw, body("image/webp", 60, 2), "image/webp"); err != nil {
		t.Fatal(err)
	}
	if c.Len() != 1 || c.Bytes() != 60 {
		t.Fatalf("%d files %d bytes", c.Len(), c.Bytes())
	}
	if _, ok := c.Get(old); ok {
		t.Fatal("old generation served")
	}
}

func TestDiskLRUFreeDiskGuard(t *testing.T) {
	free := uint64(10 << 20)
	c, err := NewDiskLRU(DiskLRUConfig{Root: t.TempDir(), MaxBytes: 1 << 20, MinFreeBytes: 5 << 20,
		FreeBytes: func(string) (uint64, error) { return free, nil }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Put(key("a", 96), body("image/webp", 100, 1), "image/webp"); err != nil {
		t.Fatalf("plenty of space: %v", err)
	}
	free = 5<<20 + 50 // 100 bytes would dip under the floor
	if _, err := c.Put(key("b", 96), body("image/webp", 100, 1), "image/webp"); !errors.Is(err, ErrNoSpace) {
		t.Fatalf("low disk: %v", err)
	}
	if _, ok := c.Get(key("b", 96)); ok {
		t.Fatal("refused entry is indexed")
	}
}

func TestDiskLRUConcurrentUse(t *testing.T) {
	c := newLRU(t, t.TempDir(), 2000)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				k := key(string(rune('a'+(g+i)%10)), 96+i%3)
				_, _ = c.Put(k, body("image/webp", 100, byte(i)), "image/webp")
				c.Get(k)
				if i%17 == 0 {
					c.PurgePrefix("a")
				}
			}
		}()
	}
	wg.Wait()
	if c.Bytes() > 2000 {
		t.Fatalf("cap exceeded under concurrency: %d", c.Bytes())
	}
	if n := diskBytes(t, c.Dir()); n != c.Bytes() {
		t.Fatalf("index says %d B, disk has %d B", c.Bytes(), n)
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter(2, 1, 100*time.Millisecond)
	r1, err := l.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r2, err := l.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Third waits (queue of 1) and times out after ~100 ms.
	start := time.Now()
	errc := make(chan error, 2)
	go func() { _, err := l.Acquire(context.Background()); errc <- err }()
	time.Sleep(20 * time.Millisecond)
	// Fourth finds the queue full immediately.
	if _, err := l.Acquire(context.Background()); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("queue full: %v", err)
	}
	if err := <-errc; !errors.Is(err, ErrQueueWaited) || time.Since(start) < 90*time.Millisecond {
		t.Fatalf("wait: %v after %v", err, time.Since(start))
	}
	r1()
	r3, err := l.Acquire(context.Background())
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	r2()
	r3()
	// Defaults.
	d := NewLimiter(0, 0, 0)
	if cap(d.sem) != 2 || d.maxQueue != 32 || d.maxWait != 2*time.Second {
		t.Fatalf("defaults: %d %d %v", cap(d.sem), d.maxQueue, d.maxWait)
	}
	// A cancelled context frees the waiter.
	l2 := NewLimiter(1, 1, time.Minute)
	rel, _ := l2.Acquire(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	if _, err := l2.Acquire(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("ctx: %v", err)
	}
	rel()
}

func TestNegCacheBounded(t *testing.T) {
	now := time.Unix(1, 0)
	n := newNegCache(time.Minute, func() time.Time { return now })
	for i := 0; i < negativeMax+500; i++ {
		n.add(string(rune(i)) + "k")
	}
	if len(n.m) > negativeMax {
		t.Fatalf("unbounded: %d", len(n.m))
	}
	n.add("x")
	if !n.has("x") {
		t.Fatal("not remembered")
	}
	now = now.Add(2 * time.Minute)
	if n.has("x") {
		t.Fatal("did not expire")
	}
}
