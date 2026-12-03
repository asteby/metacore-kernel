package feeds

import (
	"math"

	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

// GuardMetrics holds the raw counts and computed percentages evaluated by
// EvaluateGuards.
type GuardMetrics struct {
	TotalRows      int     `json:"total_rows"`
	ChangedRows    int     `json:"changed_rows"`
	UnknownSKURows int     `json:"unknown_sku_rows"`
	ErrorCellRows  int     `json:"error_cell_rows"`
	ChangedPct     float64 `json:"changed_pct"`
	UnknownSKUPct  float64 `json:"unknown_sku_pct"`
	ErrorCellPct   float64 `json:"error_cell_pct"`
}

// Breach describes a single guard threshold violation with a stable Code.
type Breach struct {
	Code    Code    `json:"code"`
	Guard   string  `json:"guard"` // max_changed_pct | max_unknown_sku_pct | max_error_cell_pct
	Actual  float64 `json:"actual"`
	Limit   float64 `json:"limit"`
	Message string  `json:"message,omitempty"`
}

// GuardResult summarizes whether all configured guards passed and what action
// the Runner should take.
type GuardResult struct {
	Passed   bool         `json:"passed"`
	Action   string       `json:"action"` // apply | review | stop
	Metrics  GuardMetrics `json:"metrics"`
	Breaches []Breach     `json:"breaches,omitempty"`
}

// ComputeMetrics populates the percentage fields of GuardMetrics from counts,
// rounded to 2 decimal places.
func ComputeMetrics(totalRows, changedRows, unknownSKUs, errorCellRows int) GuardMetrics {
	m := GuardMetrics{
		TotalRows:      totalRows,
		ChangedRows:    changedRows,
		UnknownSKURows: unknownSKUs,
		ErrorCellRows:  errorCellRows,
	}
	if totalRows > 0 {
		m.ChangedPct = round2(float64(changedRows) * 100 / float64(totalRows))
		m.UnknownSKUPct = round2(float64(unknownSKUs) * 100 / float64(totalRows))
		m.ErrorCellPct = round2(float64(errorCellRows) * 100 / float64(totalRows))
	}
	return m
}

// EvaluateGuards checks metrics against the configured FeedGuards thresholds
// and returns the GuardResult (Passed, Action, Breaches).
func EvaluateGuards(guards *v3.FeedGuards, metrics GuardMetrics) GuardResult {
	res := GuardResult{
		Passed:  true,
		Action:  v3.FeedGuardApply,
		Metrics: metrics,
	}
	if guards == nil {
		return res
	}

	if guards.MaxChangedPct != nil && metrics.ChangedPct > *guards.MaxChangedPct {
		res.Breaches = append(res.Breaches, Breach{
			Code:    CodeGuardMaxChangedPct,
			Guard:   "max_changed_pct",
			Actual:  metrics.ChangedPct,
			Limit:   *guards.MaxChangedPct,
			Message: msg(CodeGuardMaxChangedPct, "actual", metrics.ChangedPct, "limit", *guards.MaxChangedPct).String(),
		})
	}
	if guards.MaxUnknownSKUPct != nil && metrics.UnknownSKUPct > *guards.MaxUnknownSKUPct {
		res.Breaches = append(res.Breaches, Breach{
			Code:    CodeGuardMaxUnknownSKUPct,
			Guard:   "max_unknown_sku_pct",
			Actual:  metrics.UnknownSKUPct,
			Limit:   *guards.MaxUnknownSKUPct,
			Message: msg(CodeGuardMaxUnknownSKUPct, "actual", metrics.UnknownSKUPct, "limit", *guards.MaxUnknownSKUPct).String(),
		})
	}
	if guards.MaxErrorCellPct != nil && metrics.ErrorCellPct > *guards.MaxErrorCellPct {
		res.Breaches = append(res.Breaches, Breach{
			Code:    CodeGuardMaxErrorCellPct,
			Guard:   "max_error_cell_pct",
			Actual:  metrics.ErrorCellPct,
			Limit:   *guards.MaxErrorCellPct,
			Message: msg(CodeGuardMaxErrorCellPct, "actual", metrics.ErrorCellPct, "limit", *guards.MaxErrorCellPct).String(),
		})
	}

	if len(res.Breaches) > 0 {
		res.Passed = false
		action := guards.OnBreach
		if action == "" {
			action = v3.FeedGuardReview
		}
		res.Action = action
	}
	return res
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
