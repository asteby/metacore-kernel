package mediavariant

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"
)

// Version is part of every cache key: bump it when the scaling pipeline changes
// in a way that alters output bytes, so stale variants are never served.
const Version = "mv1"

// Cache-Control values.
const (
	cacheImmutable = "public, max-age=31536000, immutable"
	cacheRevalid   = "public, max-age=86400, stale-while-revalidate=604800"
	cacheNoStore   = "no-store"
)

// convTimeout bounds one conversion (wait for a slot + decode + scale + encode).
const convTimeout = 30 * time.Second

// Config configures Handler.
type Config struct {
	// Enabled is the master switch. Off: every request is answered as if it had no
	// variant parameters (the original, exactly as before).
	Enabled bool
	// Source opens the original files (required).
	Source Source
	// Prefix is the URL prefix mapped to the Source root (e.g. "/storage").
	Prefix string
	// Next serves requests that carry no variant parameters (the host's static
	// server, which keeps its headers byte for byte). Nil: the handler serves the
	// original itself from Source.
	Next http.Handler
	// Encoder defaults to StdEncoder{}; use webpenc.ForOptions for lossy WebP.
	Encoder Encoder
	// Cache stores variants. Nil: nothing is persisted (only concurrent requests share a build).
	Cache *DiskLRU
	// Limiter bounds conversions; default NewLimiter(2, 32, 2s).
	Limiter *Limiter
	// Limits for inputs (default 25 MB, 16 MP).
	Limits Limits
	// NegativeTTL: how long unconvertible images are remembered (default 5 min).
	NegativeTTL time.Duration
	// Metrics and Logger are optional.
	Metrics *Metrics
	Logger  *slog.Logger
	// Now is a test hook for the negative cache clock.
	Now func() time.Time
}

type handler struct {
	cfg    Config
	enc    Encoder
	engine string
	prefix string
	neg    *negCache
	flight singleflight.Group
}

// Handler returns the net/http handler (Fiber hosts wrap it with an adaptor).
func Handler(cfg Config) http.Handler {
	h := &handler{cfg: cfg, prefix: strings.TrimRight(cfg.Prefix, "/")}
	if cfg.Encoder == nil {
		h.enc = StdEncoder{}
	} else {
		h.enc = cfg.Encoder
	}
	if h.cfg.Limiter == nil {
		h.cfg.Limiter = NewLimiter(0, 0, 0)
	}
	h.engine = Version + "/" + h.enc.Name()
	h.neg = newNegCache(cfg.NegativeTTL, cfg.Now)
	return h
}

func (h *handler) log() *slog.Logger {
	if h.cfg.Logger != nil {
		return h.cfg.Logger
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// ServeHTTP implements http.Handler.
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p, active, perr := ParseQuery(r.URL.RawQuery)
	if !h.cfg.Enabled || !active {
		h.plain(w, r)
		return
	}
	hd := w.Header()
	hardenHeaders(hd)
	hd.Set("Access-Control-Allow-Origin", "*")
	hd.Set("Timing-Allow-Origin", "*")
	if perr != nil {
		h.cfg.Metrics.result("bad_request")
		h.fail(w, http.StatusBadRequest, "invalid image variant: "+perr.Error())
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		hd.Set("Allow", "GET, HEAD")
		h.fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	rel, status := h.cleanRel(r)
	if status != 0 {
		h.cfg.Metrics.result("bad_request")
		h.fail(w, status, http.StatusText(status))
		return
	}
	// Not an image this package converts (SVG, XML, HTML, PDF, GIF, video...): the
	// request is NOT ours. It goes to the host exactly as without the query, so
	// the host's own protections for active content (CSP sandbox, attachment) apply.
	if !supportedExt[strings.ToLower(path.Ext(rel))] {
		for _, k := range []string{"X-Content-Type-Options", "Content-Security-Policy", "Access-Control-Allow-Origin", "Timing-Allow-Origin"} {
			hd.Del(k)
		}
		h.plain(w, r)
		return
	}
	src, size, mtime, err := h.cfg.Source.Open(rel)
	if err != nil {
		code := http.StatusNotFound
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, ErrNotRegular) {
			code = http.StatusInternalServerError
			h.log().Warn("mediavariant: open", "path", rel, "error", err)
		}
		h.fail(w, code, http.StatusText(code))
		return
	}
	defer src.Close()

	state := &req{h: h, w: w, r: r, rel: rel, src: src, size: size, mtime: mtime, p: p}
	state.serve()
}

// req is one variant request in flight.
type req struct {
	h     *handler
	w     http.ResponseWriter
	r     *http.Request
	rel   string
	src   io.ReadSeekCloser
	size  int64
	mtime time.Time
	p     Params
}

var supportedExt = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".webp": true}

func (q *req) serve() {
	h := q.h
	lim := h.cfg.Limits.norm()
	if q.size > lim.MaxBytes {
		q.fallback("too_large")
		return
	}
	negKey := fmt.Sprintf("%s|%d|%d", q.rel, q.size, q.mtime.UnixNano())
	if h.neg.has(negKey) {
		q.fallback("negative")
		return
	}
	key := CacheKey{Rel: q.rel, Size: q.size, MTimeNs: q.mtime.UnixNano(), Width: q.p.Width, Format: q.p.Format, Engine: h.engine}
	kh := key.Hash()
	if c := h.cfg.Cache; c != nil {
		if e, ok := c.Get(key); ok && c.Check(e) {
			q.deliver(e, nil, "", false, kh, "hit")
			return
		}
	}
	// Miss: one conversion per key (singleflight), gated by the limiter.
	ch := h.flight.DoChan(kh, func() (any, error) { return h.build(key) })
	var res singleflight.Result
	select {
	case res = <-ch:
	case <-q.r.Context().Done():
		return // client left
	}
	if res.Err != nil {
		switch {
		case errors.Is(res.Err, ErrQueueFull):
			q.fallback("queue_full")
		case errors.Is(res.Err, ErrQueueWaited):
			q.fallback("queue_wait")
		case errors.Is(res.Err, errChanged):
			q.fallback("changed")
		default:
			if errors.Is(res.Err, ErrUnsupported) || errors.Is(res.Err, ErrTooLarge) || errors.Is(res.Err, ErrCorrupt) || errors.Is(res.Err, errEncode) {
				h.neg.add(negKey)
			}
			h.log().Warn("mediavariant: conversion failed", "path", q.rel, "width", q.p.Width, "error", res.Err)
			q.fallback(reasonOf(res.Err))
		}
		return
	}
	b := res.Val.(*built)
	q.deliver(b.entry, b.data, b.ct, b.orig, kh, "miss")
}

func reasonOf(err error) string {
	switch {
	case errors.Is(err, ErrUnsupported):
		return "unsupported"
	case errors.Is(err, ErrTooLarge):
		return "too_large"
	case errors.Is(err, ErrCorrupt):
		return "corrupt"
	case errors.Is(err, errEncode):
		return "encode"
	}
	return "error"
}

var (
	errChanged = errors.New("mediavariant: source changed while converting")
	errEncode  = errors.New("mediavariant: encoder failure")
)

type built struct {
	entry CacheEntry
	data  []byte
	ct    string
	orig  bool
}

// build converts one image. It runs once per key no matter how many requests wait for it.
func (h *handler) build(key CacheKey) (*built, error) {
	ctx, cancel := context.WithTimeout(context.Background(), convTimeout)
	defer cancel()
	release, err := h.cfg.Limiter.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	c := h.cfg.Cache
	if c != nil { // another flight may have finished while this one waited for a slot
		if e, ok := c.Get(key); ok && c.Check(e) {
			return &built{entry: e, orig: e.Orig}, nil
		}
	}
	src, size, mt, err := h.cfg.Source.Open(key.Rel)
	if err != nil {
		return nil, err
	}
	lim := h.cfg.Limits.norm()
	if size != key.Size || mt.UnixNano() != key.MTimeNs {
		src.Close()
		return nil, errChanged
	}
	data, err := io.ReadAll(io.LimitReader(src, lim.MaxBytes+1))
	src.Close()
	if err != nil {
		return nil, fmt.Errorf("mediavariant: read: %w", err)
	}
	t0 := time.Now()
	res, err := safeTransform(data, key.Width, h.enc, lim)
	if err != nil {
		h.cfg.Metrics.converted("error", time.Since(t0))
		if !errors.Is(err, ErrUnsupported) && !errors.Is(err, ErrTooLarge) && !errors.Is(err, ErrCorrupt) {
			err = fmt.Errorf("%w: %v", errEncode, err)
		}
		return nil, err
	}
	if res.Orig {
		h.cfg.Metrics.converted("orig", time.Since(t0))
		if c != nil {
			if err := c.PutOrig(key); err != nil {
				h.log().Warn("mediavariant: cache write", "error", err)
			}
		}
		return &built{orig: true}, nil
	}
	h.cfg.Metrics.converted("ok", time.Since(t0))
	b := &built{data: res.Data, ct: res.ContentType}
	if c != nil {
		e, err := c.Put(key, res.Data, res.ContentType)
		if err != nil {
			if !errors.Is(err, ErrNoSpace) {
				h.log().Warn("mediavariant: cache write", "error", err)
			}
		} else {
			b.entry = e
		}
	}
	return b, nil
}

func safeTransform(data []byte, width int, enc Encoder, lim Limits) (res *Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			res, err = nil, fmt.Errorf("%w: panic: %v", ErrCorrupt, r)
		}
	}()
	return Transform(data, width, enc, lim)
}

// deliver answers with a variant: a cached file, in-memory bytes, or the original (orig).
func (q *req) deliver(e CacheEntry, data []byte, ct string, orig bool, kh, state string) {
	h := q.h
	hd := q.w.Header()
	hd.Set("ETag", `"`+kh[:32]+`"`)
	hd.Set("Cache-Control", cacheControl(q.rel, q.p.Alias))
	hd.Set("X-Image-Variant", fmt.Sprintf("%d-%s", q.p.Width, state))
	switch {
	case orig || e.Orig:
		h.cfg.Metrics.result("orig")
		if _, err := q.src.Seek(0, io.SeekStart); err != nil {
			q.fallback("error")
			return
		}
		http.ServeContent(q.w, q.r, q.rel, time.Time{}, q.src)
	case e.Path != "":
		f, err := os.Open(e.Path)
		if err != nil {
			h.cfg.Cache.Check(e) // forget it
			q.fallback("cache_read")
			return
		}
		defer f.Close()
		h.cfg.Metrics.result(state)
		hd.Set("Content-Type", e.ContentType)
		http.ServeContent(q.w, q.r, q.rel, time.Time{}, f)
	default:
		h.cfg.Metrics.result(state)
		hd.Set("Content-Type", ct)
		http.ServeContent(q.w, q.r, q.rel, time.Time{}, bytes.NewReader(data))
	}
}

// fallback serves the ORIGINAL under the variant URL with no-store.
func (q *req) fallback(reason string) {
	q.h.cfg.Metrics.fellBack(reason)
	hd := q.w.Header()
	for _, k := range []string{"ETag", "Content-Type"} {
		hd.Del(k)
	}
	hd.Set("Cache-Control", cacheNoStore)
	hd.Set("X-Image-Variant", fmt.Sprintf("%d-fallback", q.p.Width))
	if _, err := q.src.Seek(0, io.SeekStart); err != nil {
		q.h.fail(q.w, http.StatusInternalServerError, "error")
		return
	}
	http.ServeContent(q.w, q.r, q.rel, q.mtime, q.src)
}

// fail writes a small no-store error.
func (h *handler) fail(w http.ResponseWriter, code int, msg string) {
	hd := w.Header()
	hardenHeaders(hd)
	hd.Set("Access-Control-Allow-Origin", "*")
	hd.Set("Cache-Control", cacheNoStore)
	hd.Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, msg+"\n")
}

// plain handles requests without variant parameters (or with the switch off).
func (h *handler) plain(w http.ResponseWriter, r *http.Request) {
	if h.cfg.Next != nil {
		h.cfg.Next.ServeHTTP(w, r)
		return
	}
	hd := w.Header()
	hardenHeaders(hd)
	hd.Set("Access-Control-Allow-Origin", "*")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		hd.Set("Allow", "GET, HEAD")
		h.fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	rel, status := h.cleanRel(r)
	if status != 0 {
		h.fail(w, status, http.StatusText(status))
		return
	}
	src, _, mtime, err := h.cfg.Source.Open(rel)
	if err != nil {
		code := http.StatusNotFound
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, ErrNotRegular) {
			code = http.StatusInternalServerError
		}
		h.fail(w, code, http.StatusText(code))
		return
	}
	defer src.Close()
	hd.Set("Cache-Control", cacheControl(rel, false))
	http.ServeContent(w, r, rel, mtime, src)
}

// cleanRel validates the request path and returns the slash-separated path
// relative to the source root. status != 0 means refuse with that code.
// Nothing here touches the file system: os.Root enforces confinement later.
func (h *handler) cleanRel(r *http.Request) (string, int) {
	raw := r.URL.EscapedPath()
	low := strings.ToLower(raw)
	for _, bad := range []string{"%2e", "%00", "%5c", "%2f"} {
		if strings.Contains(low, bad) {
			return "", http.StatusBadRequest
		}
	}
	if strings.Contains(raw, `\`) || strings.Contains(raw, "//") {
		return "", http.StatusBadRequest
	}
	p := r.URL.Path
	for _, c := range p {
		if c < 0x20 || c == 0x7f || c == '\\' || c == ':' {
			return "", http.StatusBadRequest
		}
	}
	if h.prefix != "" {
		if !strings.HasPrefix(p, h.prefix+"/") {
			return "", http.StatusNotFound
		}
		p = p[len(h.prefix)+1:]
	} else {
		p = strings.TrimPrefix(p, "/")
	}
	if p == "" || len(p) > 1024 || strings.HasSuffix(p, "/") {
		return "", http.StatusNotFound
	}
	segs := strings.Split(p, "/")
	for _, s := range segs {
		if s == "" || strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") || strings.HasSuffix(s, " ") || hasShortNameTilde(s) {
			// hidden files; names Windows trims (`private.`); 8.3 aliases (`PRIVAT~1`)
			return "", http.StatusBadRequest
		}
	}
	if strings.EqualFold(segs[0], "private") {
		return "", http.StatusNotFound
	}
	return p, 0
}

var contentName = regexp.MustCompile(`^(?:[0-9a-f]{64}|\d{8}_[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})$`)

// IsContentName reports whether a file name (extension included or not) is a
// content-addressed name whose bytes never change: a sha256 (64 hex) or
// YYYYMMDD_<uuid>.
func IsContentName(name string) bool {
	base := path.Base(name)
	if i := strings.LastIndexByte(base, '.'); i > 0 {
		base = base[:i]
	}
	return contentName.MatchString(base)
}

func cacheControl(rel string, alias bool) string {
	if !alias && IsContentName(rel) {
		return cacheImmutable
	}
	return cacheRevalid
}

// hardenHeaders marks everything this handler serves itself as inert: images
// are never sniffed into something else and, should a script-capable file ever
// slip through, a sandboxed empty policy stops it from running.
func hardenHeaders(hd http.Header) {
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "sandbox; default-src 'none'")
}

// hasShortNameTilde reports an 8.3 short-name alias such as PRIVAT~1.
func hasShortNameTilde(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '~' && s[i+1] >= '0' && s[i+1] <= '9' {
			return true
		}
	}
	return false
}
