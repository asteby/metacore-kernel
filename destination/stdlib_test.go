package destination

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestStdlibOnly fails if any non-test file imports something outside the
// standard library, other than the sibling packages money and region (which
// are themselves copied to WASM guests).
func TestStdlibOnly(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no Go files: %v", err)
	}
	allowed := map[string]bool{
		"github.com/asteby/metacore-kernel/money":  true,
		"github.com/asteby/metacore-kernel/region": true,
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			first, _, _ := strings.Cut(path, "/")
			if (strings.Contains(first, ".") || path == "C") && !allowed[path] {
				t.Errorf("%s imports %q: only the standard library, money and region are allowed", name, path)
			}
		}
	}
}
