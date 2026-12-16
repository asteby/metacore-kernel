package hub

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A host simulating kernel 0.333.0 must send runtime=0.333.0 on catalog,
// addon and bundle requests, and must never be offered a version needing more.
func TestClientSendsHostRuntimeEverywhere(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path+"?"+r.URL.Query().Get("runtime"))
		switch {
		case strings.HasSuffix(r.URL.Path, "/bundle"):
			_, _ = io.WriteString(w, "x")
		case r.URL.Path == "/v1/catalog":
			_, _ = io.WriteString(w, `{"items":[]}`)
		default:
			_, _ = io.WriteString(w, `{"key":"customers","versions":[]}`)
		}
	}))
	defer srv.Close()

	c, err := NewClient(srv.URL, "", WithHostRuntime("v0.333.0"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := c.FetchCatalog(ctx, CatalogParams{Limit: 5}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.FetchAddon(ctx, "customers"); err != nil {
		t.Fatal(err)
	}
	rc, err := c.DownloadBundle(ctx, "customers", "")
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
	rc, err = c.DownloadBundle(ctx, "customers", "0.105.0")
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
	want := []string{"/v1/catalog?0.333.0", "/v1/addons/customers?0.333.0", "/v1/addons/customers/bundle?0.333.0", "/v1/addons/customers/bundle?0.333.0"}
	if strings.Join(seen, "|") != strings.Join(want, "|") {
		t.Fatalf("requests = %v, want %v", seen, want)
	}
}

func TestClientDefaultsRuntimeFromBuildAndOmitsWhenUnknown(t *testing.T) {
	old := detectHostRuntime
	defer func() { detectHostRuntime = old }()

	detectHostRuntime = func() string { return "0.333.0" }
	c, _ := NewClient("http://x", "")
	if c.HostRuntime() != "0.333.0" {
		t.Fatalf("default runtime = %q", c.HostRuntime())
	}
	if got := c.runtimeQuery(); got != "runtime=0.333.0" {
		t.Fatalf("query = %q", got)
	}
	c, _ = NewClient("http://x", "", WithHostRuntime(""))
	if c.runtimeQuery() != "" {
		t.Fatalf("unknown runtime must be omitted, got %q", c.runtimeQuery())
	}
}

func TestCheckRuntimeRejectsBeforeDownload(t *testing.T) {
	d := &AddonDetail{
		AddonSummary: AddonSummary{Key: "customers", LatestVersion: "0.110.0"},
		Versions: []AddonVersion{
			{Version: "0.110.0", RuntimeRange: ">=0.343.0"},
			{Version: "0.105.0"},
		},
	}
	err := CheckRuntime(d, "", "0.333.0")
	var rn *RequiresNewerKernelError
	if !errors.As(err, &rn) || !errors.Is(err, ErrRequiresNewerKernel) {
		t.Fatalf("want RequiresNewerKernelError, got %v", err)
	}
	if rn.Code() != "requires_newer_kernel" || rn.Requires != ">=0.343.0" || MinRuntime(rn.Requires) != "0.343.0" {
		t.Fatalf("bad error: %+v", rn)
	}
	if err := CheckRuntime(d, "0.105.0", "0.333.0"); err != nil {
		t.Fatalf("0.105.0 has no requirement: %v", err)
	}
	if err := CheckRuntime(d, "", "0.353.2"); err != nil {
		t.Fatalf("newer host must pass: %v", err)
	}
	if err := CheckRuntime(d, "", ""); err != nil {
		t.Fatalf("unknown host cannot be proven: %v", err)
	}
}

func TestCheckUpgradeCompatUsesCatalog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"key":"inventory","latest_version":"1.51.0","versions":[{"version":"1.51.0","runtime_range":">=0.343.0"}]}`)
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "", WithHostRuntime("0.333.0"))
	if err := c.CheckUpgradeCompat(context.Background(), "inventory", ""); !errors.Is(err, ErrRequiresNewerKernel) {
		t.Fatalf("got %v", err)
	}
}

func TestMinRuntime(t *testing.T) {
	for in, want := range map[string]string{">=0.343.0": "0.343.0", ">=0.344.0 <1.0.0": "0.344.0", "^0.340.0": "0.340.0", "": "", "<1.0.0": ""} {
		if got := MinRuntime(in); got != want {
			t.Errorf("MinRuntime(%q)=%q want %q", in, got, want)
		}
	}
}
