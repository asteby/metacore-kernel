package hub

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/Masterminds/semver/v3"

	"github.com/asteby/metacore-kernel/manifest"
)

// CodeRequiresNewerKernel is the stable error code hosts surface when an addon
// release needs a newer metacore-kernel than the one running.
const CodeRequiresNewerKernel = "requires_newer_kernel"

// ErrRequiresNewerKernel matches every *RequiresNewerKernelError via errors.Is.
var ErrRequiresNewerKernel = errors.New("hub: addon requires a newer kernel")

// detectHostRuntime is overridable in tests (build info has no kernel dep there).
var detectHostRuntime = func() string { return normalizeRuntime(manifest.HostRuntimeVersion()) }

func normalizeRuntime(v string) string { return strings.TrimPrefix(strings.TrimSpace(v), "v") }

// HostRuntime returns the kernel release the client reports ("" = unknown).
func (c *Client) HostRuntime() string { return c.hostRuntime }

func (c *Client) addRuntime(q url.Values) {
	if c.hostRuntime != "" {
		q.Set("runtime", c.hostRuntime)
	}
}

func (c *Client) runtimeQuery() string {
	q := url.Values{}
	c.addRuntime(q)
	return q.Encode()
}

// RequiresNewerKernelError: the release (Addon@Version) needs kernel Requires
// and the host runs Host. It is raised BEFORE downloading the bundle.
type RequiresNewerKernelError struct {
	Addon    string
	Version  string
	Requires string // runtime range, e.g. ">=0.343.0"
	Host     string
}

func (e *RequiresNewerKernelError) Error() string {
	return fmt.Sprintf("%s %s requiere kernel %s; este host tiene %s — actualiza la plataforma antes de actualizar el módulo",
		e.Addon, e.Version, e.Requires, e.Host)
}

func (e *RequiresNewerKernelError) Is(target error) bool { return target == ErrRequiresNewerKernel }

// Code is the machine-readable error code (CodeRequiresNewerKernel).
func (e *RequiresNewerKernelError) Code() string { return CodeRequiresNewerKernel }

// RuntimeSatisfied reports whether host satisfies the runtime range. An empty
// range is satisfied; an unknown host or unparseable range cannot be proven
// either way, so it is treated as satisfied (the installer re-checks with the
// bundle's own manifest).
func RuntimeSatisfied(rng, host string) bool {
	rng, host = strings.TrimSpace(rng), normalizeRuntime(host)
	if rng == "" || host == "" {
		return true
	}
	c, err := semver.NewConstraint(rng)
	if err != nil {
		return true
	}
	v, err := semver.NewVersion(host)
	if err != nil {
		return true
	}
	return c.Check(v)
}

// MinRuntime extracts the lowest kernel release a range admits (">=0.343.0
// <1.0.0" -> "0.343.0") for user-facing hints. "" when none can be read.
func MinRuntime(rng string) string {
	for _, tok := range strings.FieldsFunc(rng, func(r rune) bool { return r == ' ' || r == ',' || r == '|' }) {
		for _, p := range []string{">=", ">", "^", "~", "="} {
			if strings.HasPrefix(tok, p) {
				v := strings.TrimPrefix(strings.TrimPrefix(tok, p), "v")
				if _, err := semver.NewVersion(v); err == nil {
					return v
				}
			}
		}
	}
	return ""
}

// CheckRuntime verifies, from the catalog record alone, that `version` of the
// addon runs on host. version "" means the Hub's latest. nil = installable
// (or unknown version: the download will 404 on its own).
func CheckRuntime(d *AddonDetail, version, host string) error {
	if d == nil {
		return nil
	}
	version = strings.TrimSpace(version)
	if version == "" {
		version = d.LatestVersion
	}
	for _, v := range d.Versions {
		if v.Version != version || v.Yanked {
			continue
		}
		if !RuntimeSatisfied(v.RuntimeRange, host) {
			return &RequiresNewerKernelError{Addon: d.Key, Version: v.Version, Requires: v.RuntimeRange, Host: normalizeRuntime(host)}
		}
		return nil
	}
	return nil
}

// CheckUpgradeCompat fetches the addon record (sent with this client's
// runtime) and returns *RequiresNewerKernelError when the target version needs
// a newer kernel than the host's. Call it before DownloadBundle.
func (c *Client) CheckUpgradeCompat(ctx context.Context, key, version string) error {
	d, err := c.FetchAddon(ctx, key)
	if err != nil {
		return err
	}
	return CheckRuntime(d, version, c.hostRuntime)
}
