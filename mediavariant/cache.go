package mediavariant

import (
	"container/list"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Defaults of the disk cache.
const (
	DefaultCacheMB   = 1024
	DefaultMinFreeMB = 512
	touchEvery       = 10 * time.Minute
)

// ErrNoSpace: the disk-free guard refused to store a variant (the caller still
// serves the freshly built bytes from memory).
var ErrNoSpace = errors.New("mediavariant: not enough free disk space for the cache")

// extOf maps the served content type to the cache file extension.
var extOf = map[string]string{"image/webp": "webp", "image/jpeg": "jpg", "image/png": "png"}

var typeOfExt = map[string]string{"webp": "image/webp", "jpg": "image/jpeg", "png": "image/png"}

const origExt = "orig"

// CacheKey identifies one cached variant. Source identity (size + mtime) is part
// of it, so replacing a file under the same path invalidates its variants.
type CacheKey struct {
	Rel     string // slash-separated path relative to the source root
	Size    int64
	MTimeNs int64
	Width   int
	Format  string
	Engine  string // Version + encoder name
}

// Hash is the sha256 of the key (hex).
func (k CacheKey) Hash() string {
	h := sha256.New()
	h.Write([]byte(k.Rel))
	h.Write([]byte{0})
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(k.Size))
	h.Write(b[:])
	binary.BigEndian.PutUint64(b[:], uint64(k.MTimeNs))
	h.Write(b[:])
	h.Write([]byte{0})
	h.Write([]byte(strconv.Itoa(k.Width)))
	h.Write([]byte{0})
	h.Write([]byte(k.Format))
	h.Write([]byte{0})
	h.Write([]byte(k.Engine))
	return hex.EncodeToString(h.Sum(nil))
}

// pathHash is h(ruta): sha256 of the relative path, hex.
func pathHash(rel string) string {
	s := sha256.Sum256([]byte(rel))
	return hex.EncodeToString(s[:])
}

// CacheEntry is a stored variant.
type CacheEntry struct {
	Path        string // absolute file path; empty for Orig entries
	Size        int64
	ContentType string
	Orig        bool // the original is the variant (nothing stored but a marker)
}

// DiskLRUConfig configures NewDiskLRU.
type DiskLRUConfig struct {
	// Root is the parent of the public directory. Files go to <Root>/cache/variants,
	// outside anything the host serves statically.
	Root string
	// MaxBytes caps the stored bytes (default 1024 MB).
	MaxBytes int64
	// MinFreeBytes: nothing is written while the volume has less free space (default 512 MB; <0 disables).
	MinFreeBytes int64
	// FreeBytes reports free space of the volume holding dir (default: the OS call; nil result = unknown).
	FreeBytes func(dir string) (uint64, error)
}

type lruItem struct {
	name  string // <shard>/<pathhash>/<file>, slash form
	dir   string // <pathhash>
	size  int64
	touch time.Time
}

// DiskLRU is a size-bounded cache of variants on disk:
//
//	<Root>/cache/variants/<h[0:2]>/<h>/<w>-<key24>.<ext>      (h = sha256(rel path))
//
// <ext> is webp|jpg|png (real type of the bytes) or `orig` (marker: the
// original is the variant). The in-memory LRU index is rebuilt from the files
// on start (oldest modification time = least recently used; hits refresh it).
// Writes are atomic (temp file + rename).
type DiskLRU struct {
	dir       string
	max       int64
	minFree   int64
	freeBytes func(string) (uint64, error)

	mu    sync.Mutex
	used  int64
	ll    *list.List // front = most recently used
	items map[string]*list.Element
	dirs  map[string]*dirInfo // by path hash
}

type dirInfo struct {
	rel   string
	files map[string]struct{}
}

// NewDiskLRU creates the cache and rebuilds the index from disk.
func NewDiskLRU(cfg DiskLRUConfig) (*DiskLRU, error) {
	if cfg.Root == "" {
		return nil, errors.New("mediavariant: cache root required")
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = DefaultCacheMB << 20
	}
	if cfg.MinFreeBytes == 0 {
		cfg.MinFreeBytes = DefaultMinFreeMB << 20
	}
	if cfg.FreeBytes == nil {
		cfg.FreeBytes = freeBytes
	}
	c := &DiskLRU{
		dir:       filepath.Join(cfg.Root, "cache", "variants"),
		max:       cfg.MaxBytes,
		minFree:   cfg.MinFreeBytes,
		freeBytes: cfg.FreeBytes,
		ll:        list.New(),
		items:     map[string]*list.Element{},
		dirs:      map[string]*dirInfo{},
	}
	if err := os.MkdirAll(c.dir, 0o750); err != nil {
		return nil, fmt.Errorf("mediavariant: cache dir: %w", err)
	}
	c.rebuild()
	c.mu.Lock()
	c.evictLocked("")
	c.mu.Unlock()
	return c, nil
}

// Dir returns the cache directory.
func (c *DiskLRU) Dir() string { return c.dir }

// Bytes returns the stored bytes tracked by the index.
func (c *DiskLRU) Bytes() int64 { c.mu.Lock(); defer c.mu.Unlock(); return c.used }

// Len returns the number of tracked files.
func (c *DiskLRU) Len() int { c.mu.Lock(); defer c.mu.Unlock(); return c.ll.Len() }

func (c *DiskLRU) rebuild() {
	type found struct {
		it lruItem
		mt time.Time
	}
	var all []found
	shards, _ := os.ReadDir(c.dir)
	for _, s := range shards {
		if !s.IsDir() || len(s.Name()) != 2 {
			continue
		}
		hdirs, _ := os.ReadDir(filepath.Join(c.dir, s.Name()))
		for _, hd := range hdirs {
			h := hd.Name()
			if !hd.IsDir() || len(h) != 64 || h[:2] != s.Name() {
				continue
			}
			full := filepath.Join(c.dir, s.Name(), h)
			files, _ := os.ReadDir(full)
			di := &dirInfo{files: map[string]struct{}{}}
			if b, err := os.ReadFile(filepath.Join(full, "path.txt")); err == nil {
				di.rel = string(b)
			}
			for _, f := range files {
				n := f.Name()
				if strings.Contains(n, ".tmp") { // leftovers of interrupted writes
					_ = os.Remove(filepath.Join(full, n))
					continue
				}
				if !validFileName(n) {
					continue
				}
				info, err := f.Info()
				if err != nil {
					continue
				}
				di.files[n] = struct{}{}
				all = append(all, found{lruItem{name: s.Name() + "/" + h + "/" + n, dir: h, size: sizeOf(n, info.Size()), touch: info.ModTime()}, info.ModTime()})
			}
			if len(di.files) == 0 {
				_ = os.RemoveAll(full)
				continue
			}
			c.dirs[h] = di
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].mt.Before(all[j].mt) })
	for _, f := range all { // oldest first → pushed to front first → ends at the back
		it := f.it
		c.items[it.name] = c.ll.PushFront(&it)
		c.used += it.size
	}
}

func sizeOf(name string, onDisk int64) int64 {
	if strings.HasSuffix(name, "."+origExt) {
		return 0
	}
	return onDisk
}

// validFileName: <w>-<24 hex>.<ext>
func validFileName(n string) bool {
	dot := strings.LastIndexByte(n, '.')
	if dot < 0 {
		return false
	}
	ext := n[dot+1:]
	if _, ok := typeOfExt[ext]; !ok && ext != origExt {
		return false
	}
	base := n[:dot]
	dash := strings.IndexByte(base, '-')
	if dash < 1 || len(base)-dash-1 != 24 {
		return false
	}
	if _, err := strconv.Atoi(base[:dash]); err != nil {
		return false
	}
	_, err := hex.DecodeString(base[dash+1:])
	return err == nil
}

func fileName(k CacheKey, ext string) string {
	return strconv.Itoa(k.Width) + "-" + k.Hash()[:24] + "." + ext
}

func (c *DiskLRU) itemName(h, file string) string { return h[:2] + "/" + h + "/" + file }

// Get looks a variant up and marks it recently used.
func (c *DiskLRU) Get(k CacheKey) (CacheEntry, bool) {
	h := pathHash(k.Rel)
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, ext := range []string{"webp", "jpg", "png", origExt} {
		fn := fileName(k, ext)
		el, ok := c.items[c.itemName(h, fn)]
		if !ok {
			continue
		}
		it := el.Value.(*lruItem)
		c.ll.MoveToFront(el)
		full := filepath.Join(c.dir, h[:2], h, fn)
		if time.Since(it.touch) > touchEvery { // persist recency across restarts, cheaply
			now := time.Now()
			it.touch = now
			_ = os.Chtimes(full, now, now)
		}
		if ext == origExt {
			return CacheEntry{Orig: true}, true
		}
		return CacheEntry{Path: full, Size: it.size, ContentType: typeOfExt[ext]}, true
	}
	return CacheEntry{}, false
}

// Check reports whether file is still there; a vanished file is dropped from the index.
func (c *DiskLRU) Check(e CacheEntry) bool {
	if e.Orig {
		return true
	}
	if _, err := os.Stat(e.Path); err == nil {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	rel, _ := filepath.Rel(c.dir, e.Path)
	name := filepath.ToSlash(rel)
	if el, ok := c.items[name]; ok {
		c.removeElLocked(el, false)
	}
	return false
}

// Put stores a variant (contentType image/webp|jpeg|png) atomically. Returns ErrNoSpace
// when the disk-free guard refuses; the caller can still serve data from memory.
func (c *DiskLRU) Put(k CacheKey, data []byte, contentType string) (CacheEntry, error) {
	ext, ok := extOf[contentType]
	if !ok {
		return CacheEntry{}, fmt.Errorf("mediavariant: cache: unsupported type %q", contentType)
	}
	if int64(len(data)) > c.max {
		return CacheEntry{}, ErrNoSpace
	}
	if err := c.guard(int64(len(data))); err != nil {
		return CacheEntry{}, err
	}
	full, err := c.write(k, ext, data)
	if err != nil {
		return CacheEntry{}, err
	}
	return CacheEntry{Path: full, Size: int64(len(data)), ContentType: contentType}, nil
}

// PutOrig records that the original is the variant for k.
func (c *DiskLRU) PutOrig(k CacheKey) error {
	_, err := c.write(k, origExt, nil)
	return err
}

func (c *DiskLRU) guard(need int64) error {
	if c.minFree < 0 {
		return nil
	}
	free, err := c.freeBytes(c.dir)
	if err != nil {
		return nil // unknown: do not block on it
	}
	if int64(free) < c.minFree+need {
		return ErrNoSpace
	}
	return nil
}

func (c *DiskLRU) write(k CacheKey, ext string, data []byte) (string, error) {
	h := pathHash(k.Rel)
	dir := filepath.Join(c.dir, h[:2], h)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(dir, "path.txt")); err != nil {
		_ = os.WriteFile(filepath.Join(dir, "path.txt"), []byte(k.Rel), 0o640)
	}
	fn := fileName(k, ext)
	full := filepath.Join(dir, fn)
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tmp := full + ".tmp" + hex.EncodeToString(rnd[:])
	if err := os.WriteFile(tmp, data, 0o640); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	// Rename + index under ONE lock: a concurrent purge or eviction never sees a
	// file the index does not know about (or the reverse). The slow part (writing
	// the temp file) happens outside it.
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.Rename(tmp, full); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	di := c.dirs[h]
	if di == nil {
		di = &dirInfo{rel: k.Rel, files: map[string]struct{}{}}
		c.dirs[h] = di
	}
	name := c.itemName(h, fn)
	if el, ok := c.items[name]; ok { // same file rewritten: only the accounting changes
		c.ll.Remove(el)
		delete(c.items, name)
		c.used -= el.Value.(*lruItem).size
	}
	di.files[fn] = struct{}{}
	// Stale generations of the same width (older size/mtime/engine) are garbage.
	prefix := strconv.Itoa(k.Width) + "-"
	for f := range di.files {
		if f != fn && strings.HasPrefix(f, prefix) {
			if el, ok := c.items[c.itemName(h, f)]; ok {
				c.removeElLocked(el, true)
			}
		}
	}
	it := &lruItem{name: name, dir: h, size: sizeOf(fn, int64(len(data))), touch: time.Now()}
	c.items[name] = c.ll.PushFront(it)
	c.used += it.size
	c.evictLocked(name)
	return full, nil
}

// evictLocked drops least-recently-used files until under the cap; `keep` is never evicted.
func (c *DiskLRU) evictLocked(keep string) {
	for c.used > c.max {
		el := c.ll.Back()
		for el != nil && el.Value.(*lruItem).name == keep {
			el = el.Prev()
		}
		if el == nil {
			return
		}
		c.removeElLocked(el, true)
	}
}

func (c *DiskLRU) removeElLocked(el *list.Element, deleteFile bool) {
	it := el.Value.(*lruItem)
	c.ll.Remove(el)
	delete(c.items, it.name)
	c.used -= it.size
	fn := it.name[strings.LastIndexByte(it.name, '/')+1:]
	if deleteFile {
		_ = os.Remove(filepath.Join(c.dir, filepath.FromSlash(it.name)))
	}
	if di := c.dirs[it.dir]; di != nil {
		delete(di.files, fn)
		if len(di.files) == 0 {
			delete(c.dirs, it.dir)
			_ = os.RemoveAll(filepath.Join(c.dir, it.dir[:2], it.dir))
		}
	}
}

// PurgePath removes every variant of one original (e.g. after replacing the file).
func (c *DiskLRU) PurgePath(rel string) int {
	return c.purge(func(r string) bool { return r == rel })
}

// PurgePrefix removes every variant whose original path starts with prefix
// (e.g. "products/ab/"). An empty prefix purges everything.
func (c *DiskLRU) PurgePrefix(prefix string) int {
	return c.purge(func(r string) bool { return strings.HasPrefix(r, prefix) })
}

func (c *DiskLRU) purge(match func(string) bool) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for h, di := range c.dirs {
		if !match(di.rel) {
			continue
		}
		for f := range di.files {
			if el, ok := c.items[c.itemName(h, f)]; ok {
				c.ll.Remove(el)
				delete(c.items, c.itemName(h, f))
				c.used -= el.Value.(*lruItem).size
				n++
			}
		}
		delete(c.dirs, h)
		_ = os.RemoveAll(filepath.Join(c.dir, h[:2], h))
	}
	return n
}
