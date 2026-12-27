// Command opsgolden regenerates the golden files of the doctemplate parity
// suite by running Ops' CURRENT HydrateTemplate/FilenameFor (document_render.go,
// verbatim) over the fixtures. Run from this directory:
//
//	go run . ..
//
// (the argument is the testdata directory). See README.md.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type variant struct {
	Name     string                      `json:"name"`
	Now      string                      `json:"now"`
	Record   map[string]any              `json:"record"`
	Branding map[string]string           `json:"branding"`
	Lines    []map[string]any            `json:"line_items"`
	Blocks   map[string][]map[string]any `json:"blocks"`
}

type ctxFile struct {
	Variants  []variant `json:"variants"`
	Filenames []struct {
		Key      string         `json:"key"`
		Filename string         `json:"filename"`
		ID       string         `json:"id"`
		Record   map[string]any `json:"record"`
	} `json:"filenames"`
}

type valueCase struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	V    any    `json:"v"`
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func main() {
	dir := os.Args[1]
	var cf ctxFile
	b, err := os.ReadFile(filepath.Join(dir, "context.json"))
	must(err)
	must(json.Unmarshal(b, &cf))

	files, err := filepath.Glob(filepath.Join(dir, "legacy", "*.html"))
	must(err)
	edge, err := filepath.Glob(filepath.Join(dir, "legacy_edge", "*.html"))
	must(err)
	files = append(files, edge...)
	out := filepath.Join(dir, "golden")
	must(os.MkdirAll(out, 0o755))
	for _, f := range files {
		src, err := os.ReadFile(f)
		must(err)
		for _, v := range cf.Variants {
			now, err := time.Parse(time.RFC3339, v.Now)
			must(err)
			res, err := HydrateTemplate(string(src), DocumentData{
				Record: v.Record, Branding: v.Branding, LineItems: v.Lines, Blocks: v.Blocks, Now: now,
			})
			must(err)
			name := filepath.Base(f)
			name = name[:len(name)-len(".html")] + "." + v.Name + ".html"
			must(os.WriteFile(filepath.Join(out, name), []byte(res), 0o644))
		}
	}

	fn := map[string]string{}
	for i, c := range cf.Filenames {
		fn[fmt.Sprintf("%02d", i)] = FilenameFor(DocumentDef{Key: c.Key, Filename: c.Filename}, c.Record, c.ID)
	}
	writeJSON(filepath.Join(dir, "golden", "filenames.json"), fn)

	var vcs []valueCase
	vb, err := os.ReadFile(filepath.Join(dir, "values.json"))
	must(err)
	must(json.Unmarshal(vb, &vcs))
	vo := map[string]string{}
	for _, c := range vcs {
		vo[c.Name] = valueToString(build(c))
	}
	writeJSON(filepath.Join(dir, "golden", "values.json"), vo)
	fmt.Println("golden files:", len(files)*len(cf.Variants), "+ filenames + values")
}

func build(c valueCase) any {
	switch c.Kind {
	case "nil":
		return nil
	case "bool":
		return c.V.(bool)
	case "float64":
		return c.V.(float64)
	case "float32":
		return float32(c.V.(float64))
	case "int":
		return int(c.V.(float64))
	case "int64":
		return int64(c.V.(float64))
	case "uint":
		return uint(c.V.(float64))
	case "time":
		t, err := time.Parse(time.RFC3339, c.V.(string))
		must(err)
		return t
	case "map":
		return c.V.(map[string]any)
	case "slice":
		return c.V.([]any)
	default:
		return c.V
	}
}

func writeJSON(path string, v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	must(err)
	must(os.WriteFile(path, append(b, '\n'), 0o644))
}
