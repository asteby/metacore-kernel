package feeds

import (
	"sort"
	"strings"
	"sync"

	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

var (
	captorMu sync.RWMutex
	captors  = map[string]Captor{}

	sinkMu sync.RWMutex
	sinks  = map[string]Sink{}
)

// RegisterCaptor registers a Captor under c.Kind(). Registering twice under
// the same kind replaces the previous implementation (importer.RegisterGenerator pattern).
func RegisterCaptor(c Captor) {
	if c == nil {
		return
	}
	kind := strings.TrimSpace(c.Kind())
	if kind == "" {
		return
	}
	captorMu.Lock()
	defer captorMu.Unlock()
	captors[kind] = c
}

// LookupCaptor returns the registered Captor for kind, if any.
func LookupCaptor(kind string) (Captor, bool) {
	captorMu.RLock()
	defer captorMu.RUnlock()
	c, ok := captors[strings.TrimSpace(kind)]
	return c, ok
}

// CaptorKinds returns the sorted list of registered captor kinds.
func CaptorKinds() []string {
	captorMu.RLock()
	defer captorMu.RUnlock()
	out := make([]string, 0, len(captors))
	for k := range captors {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// RegisterSink registers a Sink under s.Kind() and marks the kind as known in
// manifest/v3 validation. Registering twice under the same kind replaces the
// previous implementation.
func RegisterSink(s Sink) {
	if s == nil {
		return
	}
	kind := strings.TrimSpace(s.Kind())
	if kind == "" {
		return
	}
	sinkMu.Lock()
	sinks[kind] = s
	sinkMu.Unlock()
	v3.RegisterKnownFeedSink(kind)
}

// LookupSink returns the registered Sink for kind, if any.
func LookupSink(kind string) (Sink, bool) {
	sinkMu.RLock()
	defer sinkMu.RUnlock()
	s, ok := sinks[strings.TrimSpace(kind)]
	return s, ok
}

// SinkKinds returns the sorted list of registered sink kinds.
func SinkKinds() []string {
	sinkMu.RLock()
	defer sinkMu.RUnlock()
	out := make([]string, 0, len(sinks))
	for k := range sinks {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
