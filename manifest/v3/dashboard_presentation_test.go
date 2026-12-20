package v3

import (
	"encoding/json"
	"testing"
)

func TestDashboardPresentationRoundTrip(t *testing.T) {
	widget := map[string]any{
		"key": "visits", "kind": "list", "title": "traffic.visits",
		"query":        map[string]any{"model": "Traffic", "aggregate": "count", "group_by": "country"},
		"presentation": map[string]any{"variant": "world-map", "series_labels": map[string]string{"MX": "traffic.mexico"}},
	}
	raw, err := json.Marshal(withBlocks(nil, []any{widget}, nil))
	if err != nil {
		t.Fatal(err)
	}
	m, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	p := m.Contributions.Dashboard[0].Presentation
	if p == nil || p.Variant != "world-map" || p.SeriesLabels["MX"] != "traffic.mexico" {
		t.Fatalf("unexpected presentation: %#v", p)
	}
	delete(widget["query"].(map[string]any), "group_by")
	raw, err = json.Marshal(withBlocks(nil, []any{widget}, nil))
	if err != nil {
		t.Fatal(err)
	}
	_, err = Parse(raw)
	expectErr(t, err, "presentation requires a grouped")
}
