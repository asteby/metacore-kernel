package feeds

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/asteby/metacore-kernel/dataload"
)

// ProfileResolver resolves a FeedProfile.Ref (e.g. "preset:lista-existencias-2-bodegas@1")
// into a base dataload.Profile.
type ProfileResolver interface {
	ResolveProfile(ctx context.Context, org, ref string) (dataload.Profile, error)
}

// ParseProfileRef splits a ref like "preset:lista-existencias-2-bodegas@1" into
// namespace ("preset"), name ("lista-existencias-2-bodegas"), and version ("1").
func ParseProfileRef(ref string) (namespace, name, version string) {
	s := strings.TrimSpace(ref)
	if idx := strings.Index(s, ":"); idx >= 0 {
		namespace = s[:idx]
		s = s[idx+1:]
	}
	if idx := strings.LastIndex(s, "@"); idx >= 0 {
		name = s[:idx]
		version = s[idx+1:]
	} else {
		name = s
	}
	return strings.TrimSpace(namespace), strings.TrimSpace(name), strings.TrimSpace(version)
}

// DecodeOverrides converts a FeedProfile.Overrides map into *dataload.Overrides.
func DecodeOverrides(raw map[string]any) (*dataload.Overrides, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, wrapErr(err, CodeOverridesInvalid)
	}
	var ov dataload.Overrides
	if err := json.Unmarshal(b, &ov); err != nil {
		return nil, wrapErr(err, CodeOverridesInvalid)
	}
	return &ov, nil
}

// RegistryProfileResolver adapts a *dataload.Registry to ProfileResolver.
type RegistryProfileResolver struct {
	Registry *dataload.Registry
}

func (r RegistryProfileResolver) ResolveProfile(ctx context.Context, org, ref string) (dataload.Profile, error) {
	if r.Registry == nil {
		return dataload.Profile{}, newErr(CodeProfileNotFound, "ref", ref)
	}
	_, name, version := ParseProfileRef(ref)
	resolved, err := r.Registry.Resolve(ctx, org, name, version)
	if err != nil {
		return dataload.Profile{}, wrapErr(err, CodeProfileNotFound, "ref", ref)
	}
	return resolved.Profile, nil
}

// MapProfileResolver is an in-memory ProfileResolver useful for built-in presets
// and unit tests.
type MapProfileResolver struct {
	mu       sync.RWMutex
	profiles map[string]dataload.Profile
}

// NewMapProfileResolver creates a MapProfileResolver pre-populated with profiles
// keyed by ref (and also by "preset:<name>@<version>" / "<name>@<version>").
func NewMapProfileResolver(profiles ...dataload.Profile) *MapProfileResolver {
	m := &MapProfileResolver{profiles: map[string]dataload.Profile{}}
	for _, p := range profiles {
		m.Add(p)
	}
	return m
}

// Add registers a profile under its canonical ref forms.
func (m *MapProfileResolver) Add(p dataload.Profile) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.Name == "" {
		return
	}
	if p.Version != "" {
		m.profiles["preset:"+p.Name+"@"+p.Version] = p
		m.profiles[p.Name+"@"+p.Version] = p
	}
	m.profiles["preset:"+p.Name] = p
	m.profiles[p.Name] = p
}

// AddRef registers a profile under an explicit ref string.
func (m *MapProfileResolver) AddRef(ref string, p dataload.Profile) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.profiles[strings.TrimSpace(ref)] = p
}

func (m *MapProfileResolver) ResolveProfile(_ context.Context, _ string, ref string) (dataload.Profile, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if p, ok := m.profiles[strings.TrimSpace(ref)]; ok {
		return p, nil
	}
	return dataload.Profile{}, newErr(CodeProfileNotFound, "ref", ref)
}
