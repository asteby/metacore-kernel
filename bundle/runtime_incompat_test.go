package bundle

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/asteby/metacore-kernel/manifest"
)

// A manifest using a property the host schema does not know, but declaring a
// kernel range that excludes the host, must fail with the incompatibility —
// not the jsonschema dump.
func TestRead_NewerKernelManifestReportsRuntimeIncompat(t *testing.T) {
	mf := `{"apiVersion":"asteby.com/v3","kind":"Addon",
	"metadata":{"key":"products","name":"P","version":"0.49.0"},
	"compatibility":{"requires":[{"key":"metacore-kernel","version":">=0.344.0"}]},
	"bogus_future_property":true}`
	raw := packManifest(t, []byte(mf)).Bytes()
	_, err := ReadWithOptions(bytes.NewReader(raw), 0, ReadOptions{HostRuntimeVersion: "0.333.0"})
	var ri *manifest.RuntimeIncompatibleError
	if !errors.As(err, &ri) {
		t.Fatalf("want RuntimeIncompatibleError, got %v", err)
	}
	for _, w := range []string{"products 0.49.0", ">=0.344.0", "0.333.0"} {
		if !strings.Contains(err.Error(), w) {
			t.Fatalf("message %q lacks %q", err, w)
		}
	}
	if strings.Contains(err.Error(), "jsonschema") {
		t.Fatalf("schema dump leaked: %v", err)
	}
}

// Same invalid manifest, host satisfies the range: the schema error stays.
func TestRead_InvalidManifestHostSatisfiesKeepsSchemaError(t *testing.T) {
	mf := `{"apiVersion":"asteby.com/v3","kind":"Addon",
	"metadata":{"key":"products","name":"P","version":"0.49.0"},
	"compatibility":{"requires":[{"key":"metacore-kernel","version":">=0.344.0"}]},
	"bogus_future_property":true}`
	raw := packManifest(t, []byte(mf)).Bytes()
	_, err := ReadWithOptions(bytes.NewReader(raw), 0, ReadOptions{HostRuntimeVersion: "0.354.0"})
	var ri *manifest.RuntimeIncompatibleError
	if err == nil || errors.As(err, &ri) {
		t.Fatalf("want plain schema error, got %v", err)
	}
}
