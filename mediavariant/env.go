package mediavariant

import (
	"strconv"
	"strings"
)

// Suggested environment variables for hosts (the kernel never reads the
// process environment on its own; the host passes os.Getenv).
const (
	EnvEnabled     = "MEDIA_VARIANTS"            // on|1|true enables variants (default off)
	EnvCacheMB     = "MEDIA_VARIANT_CACHE_MB"    // disk cache cap (default 1024)
	EnvConcurrency = "MEDIA_VARIANT_CONCURRENCY" // parallel conversions (default 2)
	EnvQueue       = "MEDIA_VARIANT_QUEUE"       // requests waiting for a slot (default 32)
	EnvMinFreeMB   = "MEDIA_VARIANT_MIN_FREE_MB" // stop writing below this free disk (default 512)
	EnvEncoder     = "MEDIA_VARIANT_ENCODER"     // webp (default) | std
)

// Options is the host-facing summary of the environment.
type Options struct {
	Enabled     bool
	CacheMB     int
	Concurrency int
	Queue       int
	MinFreeMB   int
	Encoder     string
}

// OptionsFromEnv reads the MEDIA_VARIANT* variables through getenv (os.Getenv in a host).
// Invalid or missing numbers fall back to the defaults.
func OptionsFromEnv(getenv func(string) string) Options {
	num := func(k string, def int) int {
		n, err := strconv.Atoi(strings.TrimSpace(getenv(k)))
		if err != nil || n <= 0 {
			return def
		}
		return n
	}
	on := false
	switch strings.ToLower(strings.TrimSpace(getenv(EnvEnabled))) {
	case "on", "1", "true", "yes":
		on = true
	}
	return Options{Enabled: on, CacheMB: num(EnvCacheMB, DefaultCacheMB), Concurrency: num(EnvConcurrency, DefaultConcurrency), Queue: num(EnvQueue, DefaultQueue), MinFreeMB: num(EnvMinFreeMB, DefaultMinFreeMB), Encoder: encoderName(getenv)}
}

func encoderName(getenv func(string) string) string {
	if strings.EqualFold(strings.TrimSpace(getenv(EnvEncoder)), "std") {
		return "std"
	}
	return "webp"
}

// Limiter returns the conversion gate for these options.
func (o Options) Limiter() *Limiter { return NewLimiter(o.Concurrency, o.Queue, DefaultQueueWait) }

// NewEncoder returns the configured encoder.
func (o Options) NewEncoder() Encoder {
	if o.Encoder == "std" {
		return StdEncoder{}
	}
	return WebPEncoder{}
}

// NewCache opens the disk cache under root.
func (o Options) NewCache(root string) (*DiskLRU, error) {
	return NewDiskLRU(DiskLRUConfig{Root: root, MaxBytes: int64(o.CacheMB) << 20, MinFreeBytes: int64(o.MinFreeMB) << 20})
}
