package v3

import (
	"encoding/json"
	"strings"
	"testing"
)

func statWidget(extra map[string]interface{}) map[string]interface{} {
	w := map[string]interface{}{
		"key": "sales", "title": "t", "kind": "stat",
		"query": map[string]interface{}{"model": "S", "aggregate": "sum", "field": "total", "date_field": "created_at", "range": "this_month"},
	}
	for k, v := range extra {
		w[k] = v
	}
	return w
}

func validateWidgets(t *testing.T, ws ...interface{}) ([]string, error) {
	t.Helper()
	return ValidateWithOptions(mustJSON(t, withDashboard(ws, false)), Options{})
}

func TestWidgetParams_ValidAndDefaults(t *testing.T) {
	_, err := validateWidgets(t, statWidget(map[string]interface{}{
		"params": map[string]interface{}{
			"period_override": true, "branch_scope": false, "currency": "by_row",
			"compare": []interface{}{"previous_period", "same_period_last_year"},
		},
		"compare": map[string]interface{}{"to": "same_period_last_year"},
	}))
	if err != nil {
		t.Fatalf("valid params rejected: %v", err)
	}

	var nilParams *WidgetParams
	if !nilParams.AllowsPeriodOverride() || !nilParams.AllowsBranchScope() {
		t.Error("nil params must default to true/true")
	}
	f := false
	if (&WidgetParams{PeriodOverride: &f}).AllowsPeriodOverride() || (&WidgetParams{BranchScope: &f}).AllowsBranchScope() {
		t.Error("explicit false must be honoured")
	}
	if !(&WidgetParams{}).AllowsPeriodOverride() || !(&WidgetParams{}).AllowsBranchScope() {
		t.Error("empty params default to true")
	}
}

func TestWidgetParams_OldManifestIsUntouched(t *testing.T) {
	warns, err := validateWidgets(t, statWidget(map[string]interface{}{
		"compare": map[string]interface{}{"to": "previous_period"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range warns {
		if strings.Contains(w, "widget_") {
			t.Errorf("a widget without params must raise no new warning: %s", w)
		}
	}
	var w DashboardWidget
	if err := json.Unmarshal(mustJSON(t, statWidget(nil)), &w); err != nil || w.Params != nil {
		t.Fatalf("absent params must decode to nil: %v %+v", err, w.Params)
	}
	out, _ := json.Marshal(w)
	if strings.Contains(string(out), "params") {
		t.Errorf("nil params must not serialise: %s", out)
	}
}

func TestWidgetParams_Rejections(t *testing.T) {
	cases := []struct {
		name  string
		extra map[string]interface{}
		want  string
	}{
		{"unknown currency", map[string]interface{}{"params": map[string]interface{}{"currency": "usd"}}, "currency"},
		{"unknown compare", map[string]interface{}{"params": map[string]interface{}{"compare": []interface{}{"last_quarter"}}}, "compare"},
		{"duplicate compare", map[string]interface{}{"params": map[string]interface{}{"compare": []interface{}{"previous_period", "previous_period"}}}, "compare"},
		{"unknown param", map[string]interface{}{"params": map[string]interface{}{"period": true}}, "period"},
		{"compare with fixed period", map[string]interface{}{"params": map[string]interface{}{"period_override": false, "compare": []interface{}{"previous_period"}}}, "period_override=false"},
		{"compare.to outside params.compare", map[string]interface{}{
			"compare": map[string]interface{}{"to": "previous_period"},
			"params":  map[string]interface{}{"compare": []interface{}{"same_period_last_year"}}}, "must be one of params.compare"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := validateWidgets(t, statWidget(c.extra))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want containing %q", err, c.want)
			}
		})
	}
	// params.compare needs the same date_field+range as compare.
	_, err := validateWidgets(t, map[string]interface{}{
		"key": "x", "title": "t", "kind": "stat",
		"query":  map[string]interface{}{"model": "S", "aggregate": "count"},
		"params": map[string]interface{}{"compare": []interface{}{"previous_period"}}})
	if err == nil || !strings.Contains(err.Error(), "params.compare requires") {
		t.Fatalf("err = %v", err)
	}
}

func TestWidgetParams_CompareToSamePeriodLastYearAndUnknownWarns(t *testing.T) {
	if _, err := validateWidgets(t, statWidget(map[string]interface{}{
		"compare": map[string]interface{}{"to": "same_period_last_year"}})); err != nil {
		t.Fatalf("same_period_last_year rejected: %v", err)
	}
	warns, err := validateWidgets(t, statWidget(map[string]interface{}{
		"compare": map[string]interface{}{"to": "last_quarter"}}))
	if err != nil {
		t.Fatalf("an unknown compare.to must stay valid (compat): %v", err)
	}
	if !hasWarn(warns, "widget_compare_unknown") {
		t.Errorf("want widget_compare_unknown warning, got %v", warns)
	}
}

func TestWidgetParams_PeriodWithoutDateFieldWarns(t *testing.T) {
	w := map[string]interface{}{
		"key": "x", "title": "t", "kind": "stat",
		"query":  map[string]interface{}{"model": "S", "aggregate": "count"},
		"params": map[string]interface{}{"period_override": true}}
	warns, err := validateWidgets(t, w)
	if err != nil {
		t.Fatal(err)
	}
	if !hasWarn(warns, "widget_period_without_date_field") {
		t.Errorf("want warning, got %v", warns)
	}
	w["params"] = map[string]interface{}{"period_override": false}
	warns, _ = validateWidgets(t, w)
	if hasWarn(warns, "widget_period_without_date_field") {
		t.Errorf("a pinned widget needs no date_field: %v", warns)
	}
}

func TestWidgetParams_ParamsOnBlockKinds(t *testing.T) {
	// compare/currency make no sense on a custom widget; the filter flags do.
	m := withDashboard([]interface{}{map[string]interface{}{
		"key": "c", "title": "t", "kind": "custom", "expose": "./X",
		"params": map[string]interface{}{"currency": "by_row"}}}, true)
	if _, err := ValidateWithOptions(mustJSON(t, m), Options{}); err == nil || !strings.Contains(err.Error(), "params.currency") {
		t.Fatalf("err = %v", err)
	}
	m = withDashboard([]interface{}{map[string]interface{}{
		"key": "c", "title": "t", "kind": "custom", "expose": "./X",
		"params": map[string]interface{}{"period_override": false, "branch_scope": false}}}, true)
	if _, err := ValidateWithOptions(mustJSON(t, m), Options{}); err != nil {
		t.Fatalf("custom widget may pin its period: %v", err)
	}
}

func TestDashboardWidget_SupportsCompare(t *testing.T) {
	f := false
	cases := []struct {
		name string
		w    DashboardWidget
		mode string
		want bool
	}{
		{"legacy compare.to", DashboardWidget{Compare: &WidgetCompare{To: "previous_period"}}, "previous_period", true},
		{"legacy other mode", DashboardWidget{Compare: &WidgetCompare{To: "previous_period"}}, "same_period_last_year", false},
		{"no compare at all", DashboardWidget{}, "previous_period", false},
		{"params list wins", DashboardWidget{Compare: &WidgetCompare{To: "previous_period"}, Params: &WidgetParams{Compare: []string{"same_period_last_year"}}}, "previous_period", false},
		{"params list allows", DashboardWidget{Params: &WidgetParams{Compare: []string{"same_period_last_year"}}}, "same_period_last_year", true},
		{"fixed period never compares", DashboardWidget{Compare: &WidgetCompare{To: "previous_period"}, Params: &WidgetParams{PeriodOverride: &f}}, "previous_period", false},
	}
	for _, c := range cases {
		if got := c.w.SupportsCompare(c.mode); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func hasWarn(ws []string, rule string) bool {
	for _, w := range ws {
		if strings.Contains(w, "["+rule+"]") {
			return true
		}
	}
	return false
}

// params.compare solo exige date_field: el periodo lo pone el filtro global.
func TestWidgetParams_CompareNeedsNoRange(t *testing.T) {
	w := map[string]interface{}{
		"key": "x", "title": "t", "kind": "stat",
		"query":  map[string]interface{}{"model": "S", "aggregate": "count", "date_field": "created_at"},
		"params": map[string]interface{}{"compare": []interface{}{"previous_period"}}}
	if _, err := validateWidgets(t, w); err != nil {
		t.Fatalf("params.compare with date_field and no range must be valid: %v", err)
	}
	// El compare heredado (WidgetCompare) sigue exigiendo date_field + range.
	w["params"] = nil
	delete(w, "params")
	w["compare"] = map[string]interface{}{"to": "previous_period"}
	if _, err := validateWidgets(t, w); err == nil || !strings.Contains(err.Error(), "compare requires") {
		t.Fatalf("legacy compare must still need range: %v", err)
	}
}

func TestDashboardWidget_HonoursPeriod(t *testing.T) {
	f := false
	q := &WidgetQuery{Model: "S", DateField: "created_at"}
	cases := []struct {
		name string
		w    DashboardWidget
		want bool
	}{
		{"date_field, no params", DashboardWidget{Query: q}, true},
		{"date_field, override true", DashboardWidget{Query: q, Params: &WidgetParams{}}, true},
		{"pinned", DashboardWidget{Query: q, Params: &WidgetParams{PeriodOverride: &f}}, false},
		{"no date_field", DashboardWidget{Query: &WidgetQuery{Model: "S"}}, false},
		{"no query (block/custom)", DashboardWidget{}, false},
	}
	for _, c := range cases {
		if got := c.w.HonoursPeriod(); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}
