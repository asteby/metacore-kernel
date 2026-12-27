package v3

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/asteby/metacore-kernel/capability"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/asteby/metacore-kernel/manifest/computeexpr"
	"github.com/asteby/metacore-kernel/manifest/rulesexpr"
	"github.com/asteby/metacore-kernel/modelalias"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// validFns is the rollup aggregate-function allowlist, shared with the legacy
// validator via the schema enum. count ignores from/expr.
var validFns = map[string]struct{}{
	"sum": {}, "count": {}, "avg": {}, "min": {}, "max": {},
}

// validateArithExpr parses a Tier-2 formula / Tier-1 rollup expression under
// the strict arithmetic allowlist and verifies every identifier is a column in
// `cols`. Returns nil on success.
func validateArithExpr(expr string, cols map[string]struct{}) error {
	return computeexpr.Validate(expr, cols)
}

// seqPlaceholderRe matches a {seq} or {seq:0N} folio placeholder. Mirrors
// dynamic.seqPlaceholderRe so validation and rendering agree on the grammar.
var seqPlaceholderRe = regexp.MustCompile(`\{seq(?::0(\d+))?\}`)

// validateSequenceFormat enforces that a folio Format is non-empty and carries
// exactly one {seq}/{seq:0N} placeholder (zero placeholders would make every
// folio identical; more than one is almost certainly an authoring mistake).
func validateSequenceFormat(format string) error {
	if strings.TrimSpace(format) == "" {
		return fmt.Errorf("is empty")
	}
	n := len(seqPlaceholderRe.FindAllString(format, -1))
	if n != 1 {
		return fmt.Errorf("must contain exactly one {seq} or {seq:0N} placeholder (found %d)", n)
	}
	return nil
}

// constraintComparisonOps are the operators a declarative guard predicate may
// use, longest-match first so ">=" is not mis-split as ">". Mirrors
// dynamic.constraintOps (the runtime evaluator) so validation and evaluation
// agree on the grammar.
var constraintComparisonOps = []string{">=", "<=", "!=", "==", ">", "<", "="}

// validateConstraintExpr checks a guard predicate `<arith> <op> <arith>`: it
// must carry exactly one comparison operator, and BOTH sides must pass the
// strict arithmetic allowlist against `cols`. This keeps the manifest planes in
// lock-step with the runtime evaluator (dynamic.evalConstraintExpr).
func validateConstraintExpr(expr string, cols map[string]struct{}) error {
	op, idx := "", -1
	for i := 0; i < len(expr) && op == ""; i++ {
		c := expr[i]
		if c != '>' && c != '<' && c != '=' && c != '!' {
			continue
		}
		for _, o := range constraintComparisonOps {
			if strings.HasPrefix(expr[i:], o) {
				op, idx = o, i
				break
			}
		}
	}
	if op == "" {
		return fmt.Errorf("must contain a comparison operator (>= <= > < == !=)")
	}
	lhs := strings.TrimSpace(expr[:idx])
	rhs := strings.TrimSpace(expr[idx+len(op):])
	if lhs == "" || rhs == "" {
		return fmt.Errorf("comparison is missing an operand")
	}
	if err := validateArithExpr(lhs, cols); err != nil {
		return fmt.Errorf("left side %q: %v", lhs, err)
	}
	if err := validateArithExpr(rhs, cols); err != nil {
		return fmt.Errorf("right side %q: %v", rhs, err)
	}
	return nil
}

// validateConstraintApproval enforces the approval contract of one column
// guard: on_violation is ""|"reject"|"request_approval"; request_approval
// REQUIRES an approval block (the kernel must know who may approve); an
// approval block without request_approval is an authoring mistake (it would
// silently be ignored); and `when` is an action-only knob.
func validateConstraintApproval(where string, con Constraint) []string {
	var errs []string
	switch con.OnViolation {
	case "", "reject":
		if con.Approval != nil {
			errs = append(errs, fmt.Sprintf("%s.approval is set but on_violation is not \"request_approval\"", where))
		}
	case "request_approval":
		if con.Approval == nil {
			errs = append(errs, fmt.Sprintf("%s.on_violation=request_approval requires an approval block (roles)", where))
		}
	default:
		errs = append(errs, fmt.Sprintf("%s.on_violation %q is not one of \"reject\"|\"request_approval\"", where, con.OnViolation))
	}
	if con.Approval != nil {
		errs = append(errs, validateApprovalPolicy(where+".approval", con.Approval)...)
		if strings.TrimSpace(con.Approval.When) != "" {
			errs = append(errs, fmt.Sprintf("%s.approval.when is only valid on contributions.actions[].approval", where))
		}
	}
	return errs
}

// validateApprovalPolicy checks the role list (non-empty, no blank entries)
// and the expiry of an approval block. Shared by column guards and actions.
func validateApprovalPolicy(where string, p *ApprovalPolicy) []string {
	var errs []string
	if p == nil {
		return nil
	}
	if len(p.Roles) == 0 {
		errs = append(errs, fmt.Sprintf("%s.roles is empty (declare at least one approver role)", where))
	}
	for i, r := range p.Roles {
		if strings.TrimSpace(r) == "" {
			errs = append(errs, fmt.Sprintf("%s.roles[%d] is empty", where, i))
		}
	}
	if p.ExpiresHours < 0 {
		errs = append(errs, fmt.Sprintf("%s.expires_hours must be >= 0", where))
	}
	return errs
}

// validateRollupSpec checks one Tier-1 rollup: target on the PARENT (ownCols),
// fn in the enum, from on the CHILD (childCols), exactly one of from/expr
// (count may omit both), expr under the arithmetic allowlist against childCols.
// Returns a slice of human-readable errors prefixed with `where`.
func validateRollupSpec(where string, r Rollup, ownCols, childCols map[string]struct{}) []string {
	var errs []string
	if r.Target == "" {
		errs = append(errs, fmt.Sprintf("%s.target is empty", where))
	} else if _, ok := ownCols[r.Target]; !ok {
		errs = append(errs, fmt.Sprintf("%s.target %q is not a declared column on the parent model", where, r.Target))
	}
	fn := strings.ToLower(strings.TrimSpace(r.Fn))
	if fn == "" {
		fn = "sum"
	}
	if _, ok := validFns[fn]; !ok {
		errs = append(errs, fmt.Sprintf("%s.fn %q is not one of sum|count|avg|min|max", where, r.Fn))
	}
	hasFrom := strings.TrimSpace(r.From) != ""
	hasExpr := strings.TrimSpace(r.Expr) != ""
	if hasFrom && hasExpr {
		errs = append(errs, fmt.Sprintf("%s declares both from and expr (use exactly one)", where))
	}
	if fn != "count" && !hasFrom && !hasExpr {
		errs = append(errs, fmt.Sprintf("%s.fn=%s requires either from or expr", where, fn))
	}
	if hasFrom {
		if !computeexpr.IdentRe.MatchString(r.From) {
			errs = append(errs, fmt.Sprintf("%s.from %q is not a valid column identifier", where, r.From))
		} else if _, ok := childCols[r.From]; !ok {
			errs = append(errs, fmt.Sprintf("%s.from %q is not a declared column on the child model", where, r.From))
		}
	}
	if hasExpr {
		if err := validateArithExpr(r.Expr, childCols); err != nil {
			errs = append(errs, fmt.Sprintf("%s.expr %q: %v", where, r.Expr, err))
		}
	}
	return errs
}

// Dashboard widget enums, shared with the JSON schema so the struct-level
// checks and the schema agree byte-for-byte (the "dual validation" contract).
var (
	dashKinds = map[string]struct{}{
		"stat": {}, "bar": {}, "line": {}, "area": {}, "pie": {},
		"donut": {}, "list": {}, "progress": {}, "block": {}, "custom": {},
	}
	dashAggregates = map[string]struct{}{
		"count": {}, "sum": {}, "avg": {}, "min": {}, "max": {},
	}
	dashSizes   = map[string]struct{}{"sm": {}, "md": {}, "lg": {}, "full": {}}
	dashFormats = map[string]struct{}{
		"number": {}, "currency": {}, "percent": {}, "compact": {},
	}
)

var helpGuideTriggers = map[string]struct{}{"manual": {}, "first_visit": {}}

// validateGuides enforces the cross-field rules of contributions.guides[]
// that the JSON schema cannot express: unique keys, unique step ids per
// guide, and a route for first_visit guides (the host needs to know where the
// guide starts). Every error is prefixed with the guide key.
func validateGuides(m *Manifest) []string {
	if m.Contributions == nil || len(m.Contributions.Guides) == 0 {
		return nil
	}
	var errs []string
	seen := make(map[string]struct{}, len(m.Contributions.Guides))
	for i, g := range m.Contributions.Guides {
		id := g.Key
		if id == "" {
			id = fmt.Sprintf("#%d", i)
		}
		where := fmt.Sprintf("contributions.guides[%s]", id)
		if g.Key == "" {
			errs = append(errs, fmt.Sprintf("%s.key is required", where))
		} else if _, dup := seen[g.Key]; dup {
			errs = append(errs, fmt.Sprintf("%s.key %q is duplicated within the addon", where, g.Key))
		} else {
			seen[g.Key] = struct{}{}
		}
		if g.Title == "" {
			errs = append(errs, fmt.Sprintf("%s.title is required", where))
		}
		if len(g.Steps) == 0 {
			errs = append(errs, fmt.Sprintf("%s.steps needs at least one step", where))
		}
		if g.Trigger != "" {
			if _, ok := helpGuideTriggers[g.Trigger]; !ok {
				errs = append(errs, fmt.Sprintf("%s.trigger %q is not one of manual|first_visit", where, g.Trigger))
			}
		}
		if g.Trigger == "first_visit" && g.Route == "" {
			errs = append(errs, fmt.Sprintf("%s.route is required when trigger is first_visit", where))
		}
		if g.Route != "" && !strings.HasPrefix(g.Route, "/") {
			errs = append(errs, fmt.Sprintf("%s.route %q must start with \"/\"", where, g.Route))
		}
		steps := make(map[string]struct{}, len(g.Steps))
		for _, st := range g.Steps {
			if _, dup := steps[st.ID]; dup {
				errs = append(errs, fmt.Sprintf("%s.steps id %q is duplicated", where, st.ID))
			}
			steps[st.ID] = struct{}{}
			if st.Kind != "concept" && st.Target == "" {
				errs = append(errs, fmt.Sprintf("%s.steps[%s].target is required unless kind is concept", where, st.ID))
			}
		}
	}
	return errs
}

// validateDashboard enforces the §1 cross-field rules of the dashboard-widget
// contract that the JSON schema cannot express (kind-conditional requirements).
// Each error is prefixed with the offending widget's key so an author can find
// it immediately. Returns a slice (possibly empty) so the caller can append.
func validateDashboard(m *Manifest) []string {
	if m.Contributions == nil || len(m.Contributions.Dashboard) == 0 {
		return nil
	}
	var errs []string
	seen := make(map[string]struct{}, len(m.Contributions.Dashboard))
	for i, w := range m.Contributions.Dashboard {
		id := w.Key
		if id == "" {
			id = fmt.Sprintf("#%d", i)
		}
		where := fmt.Sprintf("contributions.dashboard[%s]", id)

		if w.Key == "" {
			errs = append(errs, fmt.Sprintf("%s.key is required", where))
		} else if _, dup := seen[w.Key]; dup {
			errs = append(errs, fmt.Sprintf("%s.key %q is duplicated within the addon", where, w.Key))
		} else {
			seen[w.Key] = struct{}{}
		}
		if w.Title == "" {
			errs = append(errs, fmt.Sprintf("%s.title is required", where))
		}
		if w.Kind == "" {
			errs = append(errs, fmt.Sprintf("%s.kind is required", where))
			// Without a kind the conditional rules below are meaningless.
			continue
		}
		if _, ok := dashKinds[w.Kind]; !ok {
			errs = append(errs, fmt.Sprintf("%s.kind %q is not one of stat|bar|line|area|pie|donut|list|progress|block|custom", where, w.Kind))
		}
		if w.Size != "" {
			if _, ok := dashSizes[w.Size]; !ok {
				errs = append(errs, fmt.Sprintf("%s.size %q is not one of sm|md|lg|full", where, w.Size))
			}
		}
		if w.Format != "" {
			if _, ok := dashFormats[w.Format]; !ok {
				errs = append(errs, fmt.Sprintf("%s.format %q is not one of number|currency|percent|compact", where, w.Format))
			}
		}

		if w.RefreshS != 0 && w.RefreshS < MinWidgetRefreshS {
			errs = append(errs, fmt.Sprintf("%s.refresh_s %d must be an integer >= %d (seconds)", where, w.RefreshS, MinWidgetRefreshS))
		}
		errs = append(errs, validateWidgetParams(where, w)...)
		if p := w.Presentation; p != nil {
			if w.Query == nil || w.Query.GroupBy == "" || (w.Kind != "list" && w.Kind != "donut" && w.Kind != "bar") {
				errs = append(errs, where+".presentation requires a grouped list, donut or bar query")
			}
			if len(p.StageOrder) > 0 && p.Variant != "funnel" {
				errs = append(errs, where+".presentation.stage_order requires the funnel variant")
			}
		}
		if w.Kind != "block" && hasJSON(w.UI) {
			errs = append(errs, fmt.Sprintf("%s.ui is only allowed for kind=block (got kind=%s)", where, w.Kind))
		}

		if w.Kind == "block" {
			// Documented kind: the body is a genui/v2 document (inline, or the
			// expansion of a named block), validated exactly like a page body.
			// The one-origin rule (ui XOR block) lives in validateBlockRefs.
			if hasJSON(w.UI) {
				errs = append(errs, validateUIDoc(where, w.UI, MaxWidgetUIBytes)...)
			}
			if w.Query != nil {
				errs = append(errs, fmt.Sprintf("%s.query is not allowed for kind=block (its data lives in the ui document)", where))
			}
			if w.Expose != "" {
				errs = append(errs, fmt.Sprintf("%s.expose is not allowed for kind=block (use kind=custom for a federated component)", where))
			}
			continue
		}

		if w.Kind == "custom" {
			// Federated escape hatch: needs an expose + a frontend bundle.
			if w.Expose == "" {
				errs = append(errs, fmt.Sprintf("%s is kind=custom and must declare expose", where))
			}
			if m.Frontend == nil {
				errs = append(errs, fmt.Sprintf("%s is kind=custom and requires a top-level frontend block (federation)", where))
			}
			continue
		}

		// Declarative kinds: a query (with a model) is mandatory.
		if w.Query == nil {
			errs = append(errs, fmt.Sprintf("%s.query is required for kind=%s", where, w.Kind))
			continue
		}
		q := w.Query
		errs = append(errs, validateWidgetQuery(where, w.Kind, q)...)
		if w.Compare != nil && (q.DateField == "" || q.Range == "") {
			errs = append(errs, fmt.Sprintf("%s.compare requires query.date_field and query.range", where))
		}
	}
	return errs
}

// validateWidgetParams enforces the coherence of DashboardWidget.params with
// the rest of the widget (the schema already closed the enums). Widgets
// without params are never touched, so old manifests validate exactly as
// before.
func validateWidgetParams(where string, w DashboardWidget) []string {
	p := w.Params
	if p == nil {
		return nil
	}
	var errs []string
	if p.Currency != "" && p.Currency != WidgetCurrencyAuto && p.Currency != WidgetCurrencyByRow {
		errs = append(errs, fmt.Sprintf("%s.params.currency %q is not one of auto|by_row", where, p.Currency))
	}
	seen := map[string]struct{}{}
	for _, c := range p.Compare {
		if c != WidgetComparePreviousPeriod && c != WidgetCompareSamePeriodLastYear {
			errs = append(errs, fmt.Sprintf("%s.params.compare %q is not one of previous_period|same_period_last_year", where, c))
		}
		if _, dup := seen[c]; dup {
			errs = append(errs, fmt.Sprintf("%s.params.compare %q is duplicated", where, c))
		}
		seen[c] = struct{}{}
	}
	declarative := w.Kind != "block" && w.Kind != "custom" && w.Kind != ""
	if len(p.Compare) > 0 {
		switch {
		case !declarative:
			errs = append(errs, fmt.Sprintf("%s.params.compare is only allowed for declarative kinds (got kind=%s)", where, w.Kind))
		case !p.AllowsPeriodOverride():
			errs = append(errs, fmt.Sprintf("%s.params.compare cannot be set with params.period_override=false (a fixed window has nothing to compare to)", where))
		case w.Query != nil && w.Query.DateField == "":
			// query.range is NOT required: with the global filter the period comes
			// from the filter, the widget only needs a column to bound.
			errs = append(errs, fmt.Sprintf("%s.params.compare requires query.date_field", where))
		}
		if w.Compare != nil && len(seen) > 0 {
			if _, ok := seen[w.Compare.To]; !ok {
				errs = append(errs, fmt.Sprintf("%s.compare.to %q must be one of params.compare", where, w.Compare.To))
			}
		}
	}
	if p.Currency != "" && !declarative {
		errs = append(errs, fmt.Sprintf("%s.params.currency is only allowed for declarative kinds (got kind=%s)", where, w.Kind))
	}
	return errs
}

// dashboardParamsWarnings reports non-fatal incoherences of the global-filter
// declarations: authoring slips that still produce a working widget.
func dashboardParamsWarnings(m *Manifest) []string {
	if m.Contributions == nil {
		return nil
	}
	var warns []string
	for i, w := range m.Contributions.Dashboard {
		id := w.Key
		if id == "" {
			id = fmt.Sprintf("#%d", i)
		}
		where := fmt.Sprintf("contributions.dashboard[%s]", id)
		if w.Compare != nil && w.Compare.To != WidgetComparePreviousPeriod && w.Compare.To != WidgetCompareSamePeriodLastYear {
			warns = append(warns, fmt.Sprintf("[widget_compare_unknown] %s.compare.to %q is not previous_period|same_period_last_year; hosts that know no other value will not draw the delta", where, w.Compare.To))
		}
		p := w.Params
		if p == nil || w.Query == nil {
			continue
		}
		if p.PeriodOverride != nil && *p.PeriodOverride && w.Query.DateField == "" {
			warns = append(warns, fmt.Sprintf("[widget_period_without_date_field] %s.params.period_override is true but query.date_field is empty: the global period has no column to bound; set period_override=false or declare query.date_field", where))
		}
	}
	return warns
}

// validateWidgetQuery enforces the kind-conditional rules of a declarative
// aggregate (dashboard widgets and chart views share the engine). where is the
// owner path; errors name "<where>.query.<field>".
func validateWidgetQuery(where, kind string, q *WidgetQuery) []string {
	var errs []string
	if q.Model == "" {
		errs = append(errs, fmt.Sprintf("%s.query.model is required", where))
	}
	agg := q.Aggregate
	if agg == "" {
		agg = "count"
	}
	if _, ok := dashAggregates[agg]; !ok {
		errs = append(errs, fmt.Sprintf("%s.query.aggregate %q is not one of count|sum|avg|min|max", where, q.Aggregate))
	}
	if agg != "count" && q.Field == "" {
		errs = append(errs, fmt.Sprintf("%s.query.field is required when aggregate=%s", where, agg))
	}
	switch kind {
	case "bar", "pie", "donut", "list":
		if q.GroupBy == "" {
			errs = append(errs, fmt.Sprintf("%s.query.group_by is required for kind=%s", where, kind))
		}
	case "line", "area":
		if q.DateField == "" {
			errs = append(errs, fmt.Sprintf("%s.query.date_field is required for kind=%s", where, kind))
		}
		if q.Interval == "" {
			errs = append(errs, fmt.Sprintf("%s.query.interval is required for kind=%s", where, kind))
		}
	}
	return errs
}

// docPapers is the page-geometry enum for printable documents, shared with the
// JSON schema so the struct-level checks and the schema agree byte-for-byte
// (the "dual validation" contract).
var docPapers = map[string]struct{}{"A4": {}, "letter": {}, "ticket80": {}}

// validateDocuments enforces the cross-field rules of the printable-document
// contract (contributions.documents[]) the JSON schema cannot express: unique
// keys, a model that exists among the addon's own models or its model
// extensions, a paper size in the enum, and a non-empty .html template path.
// colsByModel is the manifest's own-model index (keyed by model key); model
// extensions target models owned by OTHER addons, so their target names are
// added to the resolvable set. Returns a slice (possibly empty) so the caller
// can append.
func validateDocuments(m *Manifest, colsByModel map[string]map[string]struct{}) []string {
	if m.Contributions == nil || len(m.Contributions.Documents) == 0 {
		return nil
	}
	// Models the addon may bind a document to: its own models plus the models
	// it extends (columns attached to another addon's model).
	known := make(map[string]struct{}, len(colsByModel))
	for k := range colsByModel {
		known[k] = struct{}{}
	}
	for _, mod := range m.Models {
		for _, ext := range mod.Extensions {
			if ext.TargetModel != "" {
				known[ext.TargetModel] = struct{}{}
			}
		}
	}
	var errs []string
	seen := make(map[string]struct{}, len(m.Contributions.Documents))
	for i, d := range m.Contributions.Documents {
		id := d.Key
		if id == "" {
			id = fmt.Sprintf("#%d", i)
		}
		where := fmt.Sprintf("contributions.documents[%s]", id)

		if d.Key == "" {
			errs = append(errs, fmt.Sprintf("%s.key is required", where))
		} else if _, dup := seen[d.Key]; dup {
			errs = append(errs, fmt.Sprintf("%s.key %q is duplicated within the addon", where, d.Key))
		} else {
			seen[d.Key] = struct{}{}
		}
		if d.Model == "" {
			errs = append(errs, fmt.Sprintf("%s.model is required", where))
		} else if _, ok := known[d.Model]; !ok {
			errs = append(errs, fmt.Sprintf("%s.model %q is not a model of this addon (nor a model it extends)", where, d.Model))
		}
		errs = append(errs, d.FileProblems(where)...)
		if d.Paper == "" {
			errs = append(errs, fmt.Sprintf("%s.paper is required", where))
		} else if _, ok := docPapers[d.Paper]; !ok {
			errs = append(errs, fmt.Sprintf("%s.paper %q is not one of A4|letter|ticket80", where, d.Paper))
		}
		if d.Kind != "" && !documentKindRe.MatchString(d.Kind) {
			errs = append(errs, fmt.Sprintf("%s.kind %q must be snake_case (^[a-z][a-z0-9_]*$)", where, d.Kind))
		}
		if d.Condition != nil {
			if row := d.Condition.Row(); row == nil {
				errs = append(errs, fmt.Sprintf("%s.condition.field is required", where))
			} else {
				errs = append(errs, row.Validate(where+".condition", nil)...)
			}
		}
	}
	return errs
}

// documentKindRe mirrors the DocumentDef.kind pattern of the JSON schema
// (dual validation).
var documentKindRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// documentContextRe mirrors the DocumentDef.context pattern of the JSON schema
// (dual validation).
var documentContextRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// documentLocaleRe mirrors the DocumentDef.locales[] pattern of the JSON schema.
var documentLocaleRe = regexp.MustCompile(`^[A-Za-z]{2,3}([-_][A-Za-z0-9]{2,8})*$`)

// documentVarTypes is the DocumentDef.variables[].type enum, shared with the
// JSON schema.
var documentVarTypes = map[string]struct{}{
	DocumentVarMoney: {}, DocumentVarDate: {}, DocumentVarText: {}, DocumentVarImage: {}, DocumentVarList: {},
}

// FileProblems checks how a document is defined: exactly one of template
// (.html) or blocks (.tpl.json) is set, and the additive fields (context,
// channel, variables, locales) are well formed. A document that sets none of
// the additive fields is validated exactly as before: the stricter
// bundle-path hygiene applies to blocks always, and to template only when the
// document also uses one of the new fields, so existing manifests keep
// validating. It is exported so the legacy manifest.Manifest validator shares
// the rules instead of copying them. where prefixes every message.
func (d DocumentDef) FileProblems(where string) []string {
	var errs []string
	switch {
	case d.Template != "" && d.Blocks != "":
		errs = append(errs, fmt.Sprintf("%s.template and %s.blocks are mutually exclusive: set one", where, where))
	case d.Template == "" && d.Blocks == "":
		errs = append(errs, fmt.Sprintf("%s.template is required (or set blocks)", where))
	case d.Template != "" && !strings.HasSuffix(d.Template, ".html"):
		errs = append(errs, fmt.Sprintf("%s.template %q must be a bundle-relative .html path", where, d.Template))
	}
	usesNew := d.Blocks != "" || d.Context != "" || d.Channel != "" || len(d.Variables) > 0 || len(d.Locales) > 0 || d.Storefront
	if d.Blocks != "" {
		if !strings.HasSuffix(d.Blocks, DocumentBlocksSuffix) {
			errs = append(errs, fmt.Sprintf("%s.blocks %q must be a bundle-relative %s path", where, d.Blocks, DocumentBlocksSuffix))
		}
		errs = append(errs, documentPathProblems(where+".blocks", d.Blocks)...)
	}
	if usesNew && d.Template != "" {
		errs = append(errs, documentPathProblems(where+".template", d.Template)...)
	}
	if d.Context != "" && !documentContextRe.MatchString(d.Context) {
		errs = append(errs, fmt.Sprintf("%s.context %q must be snake_case (^[a-z][a-z0-9_]*$)", where, d.Context))
	}
	if d.Channel != "" && d.Channel != DocumentChannelPrint && d.Channel != DocumentChannelEmail {
		errs = append(errs, fmt.Sprintf("%s.channel %q is not one of print|email", where, d.Channel))
	}
	seenVar := make(map[string]struct{}, len(d.Variables))
	for vi, v := range d.Variables {
		vw := fmt.Sprintf("%s.variables[%d]", where, vi)
		switch {
		case v.Name == "":
			errs = append(errs, vw+".name is required")
		case !documentContextRe.MatchString(v.Name):
			errs = append(errs, fmt.Sprintf("%s.name %q must be snake_case (^[a-z][a-z0-9_]*$)", vw, v.Name))
		default:
			if _, dup := seenVar[v.Name]; dup {
				errs = append(errs, fmt.Sprintf("%s.name %q is duplicated within the document", vw, v.Name))
			}
			seenVar[v.Name] = struct{}{}
		}
		if _, ok := documentVarTypes[v.Type]; !ok {
			errs = append(errs, fmt.Sprintf("%s.type %q is not one of money|date|text|image|list", vw, v.Type))
		}
	}
	seenLoc := make(map[string]struct{}, len(d.Locales))
	for li, l := range d.Locales {
		if !documentLocaleRe.MatchString(l) {
			errs = append(errs, fmt.Sprintf("%s.locales[%d] %q is not a language tag", where, li, l))
			continue
		}
		k := strings.ToLower(strings.ReplaceAll(l, "_", "-"))
		if _, dup := seenLoc[k]; dup {
			errs = append(errs, fmt.Sprintf("%s.locales[%d] %q is duplicated", where, li, l))
		}
		seenLoc[k] = struct{}{}
	}
	return errs
}

// documentPathProblems enforces that a document file path stays inside the
// package: relative, clean, no "..", no backslashes, no scheme.
func documentPathProblems(where, p string) []string {
	switch {
	case strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.Contains(p, ":"):
		return []string{fmt.Sprintf("%s %q must be a relative path inside the package", where, p)}
	case path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") || strings.Contains(p, "/../"):
		return []string{fmt.Sprintf("%s %q must be a clean relative path without \"..\"", where, p)}
	}
	return nil
}

// publicRouteKinds is the rendering enum for public routes, shared with the
// JSON schema (dual validation).
var publicRouteKinds = map[string]struct{}{"document": {}, "json": {}, "html": {}}

// isTextColumnType reports whether a v3 column type can hold a public-route
// token (text or a bounded varchar).
func isTextColumnType(t string) bool {
	t = strings.ToLower(strings.TrimSpace(t))
	return t == "text" || strings.HasPrefix(t, "varchar(")
}

// isTemporalColumnType reports whether a v3 column type can carry a
// public-route expiry (date / timestamp / timestamptz).
func isTemporalColumnType(t string) bool {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "date", "timestamp", "timestamptz":
		return true
	}
	return false
}

var ruleThenKinds = map[string]struct{}{"flag": {}, "notify": {}, "request_approval": {}}
var ruleSeverities = map[string]struct{}{"info": {}, "warning": {}, "error": {}}
var ruleEventTypes = map[string]struct{}{"created": {}, "updated": {}, "transitioned": {}}

// validateRules enforces contributions.rules[]: unique keys; a model this
// addon owns or extends; a `when` that parses under rulesexpr AND whose
// identifiers all resolve to columns of Model (column checks skipped for
// EXTENDED models, same reasoning as validatePublicRoutes — the owning
// addon's manifest is not in scope here); then.kind in the enum; a message;
// notify_roles required (non-empty) when kind is notify; event_types values
// in the enum. Returns a slice (possibly empty) so the caller can append.
func validateRules(m *Manifest, colsByModel map[string]map[string]struct{}) []string {
	if m.Contributions == nil || len(m.Contributions.Rules) == 0 {
		return nil
	}
	extended := map[string]struct{}{}
	for _, mod := range m.Models {
		for _, ext := range mod.Extensions {
			if ext.TargetModel != "" {
				extended[ext.TargetModel] = struct{}{}
			}
		}
	}

	var errs []string
	seen := make(map[string]struct{}, len(m.Contributions.Rules))
	for i, r := range m.Contributions.Rules {
		id := r.Key
		if id == "" {
			id = fmt.Sprintf("#%d", i)
		}
		where := fmt.Sprintf("contributions.rules[%s]", id)

		if r.Key == "" {
			errs = append(errs, fmt.Sprintf("%s.key is required", where))
		} else if _, dup := seen[r.Key]; dup {
			errs = append(errs, fmt.Sprintf("%s.key %q is duplicated within the addon", where, r.Key))
		} else {
			seen[r.Key] = struct{}{}
		}

		cols, isOwn := colsByModel[r.Model]
		extCols := extensionReadableColumns(m)[r.Model]
		_, isExt := extended[r.Model]
		switch {
		case r.Model == "":
			errs = append(errs, fmt.Sprintf("%s.model is required", where))
		case !isOwn && !isExt:
			errs = append(errs, fmt.Sprintf("%s.model %q is not a model of this addon (nor a model it extends)", where, r.Model))
		}

		if r.When == "" {
			errs = append(errs, fmt.Sprintf("%s.when is required", where))
		} else if parsed, err := rulesexpr.Parse(r.When); err != nil {
			errs = append(errs, fmt.Sprintf("%s.when %q: %v", where, r.When, err))
		} else if isOwn {
			for _, f := range parsed.Fields() {
				if _, ok := cols[f]; !ok {
					if _, ext := extCols[f]; !ext {
						errs = append(errs, fmt.Sprintf("%s.when references unknown column %q of model %q", where, f, r.Model))
					}
				}
			}
		}

		for _, et := range r.EventTypes {
			if _, ok := ruleEventTypes[et]; !ok {
				errs = append(errs, fmt.Sprintf("%s.event_types contains %q, want one of created|updated|transitioned", where, et))
			}
		}

		if r.Then.Kind == "" {
			errs = append(errs, fmt.Sprintf("%s.then.kind is required", where))
		} else if _, ok := ruleThenKinds[r.Then.Kind]; !ok {
			errs = append(errs, fmt.Sprintf("%s.then.kind %q is not one of flag|notify|request_approval", where, r.Then.Kind))
		} else if r.Then.Kind == "notify" && len(r.Then.NotifyRoles) == 0 {
			errs = append(errs, fmt.Sprintf("%s.then.notify_roles is required when then.kind is notify", where))
		}
		if r.Then.Kind == "request_approval" {
			if r.Then.Approval == nil {
				errs = append(errs, fmt.Sprintf("%s.then.approval is required when then.kind is request_approval", where))
			} else {
				errs = append(errs, validateApprovalPolicy(where+".then.approval", r.Then.Approval)...)
				if strings.TrimSpace(r.Then.Approval.When) != "" {
					errs = append(errs, fmt.Sprintf("%s.then.approval.when is not allowed on a rule (the rule's own `when` is the predicate)", where))
				}
			}
			if len(r.EventTypes) > 0 {
				errs = append(errs, fmt.Sprintf("%s.event_types is not allowed with then.kind request_approval (the guard checks every create/update)", where))
			}
			if !isOwn {
				errs = append(errs, fmt.Sprintf("%s.model %q must be a model this addon owns for then.kind request_approval", where, r.Model))
			}
		} else if r.Then.Approval != nil {
			errs = append(errs, fmt.Sprintf("%s.then.approval is only valid when then.kind is request_approval", where))
		}
		if r.EnabledSetting != "" {
			if r.Then.Kind != "request_approval" {
				errs = append(errs, fmt.Sprintf("%s.enabled_setting is only supported with then.kind request_approval (the pre-write guard)", where))
			}
			var found *Setting
			for si := range m.Settings {
				if m.Settings[si].Key == r.EnabledSetting {
					found = &m.Settings[si]
					break
				}
			}
			switch {
			case found == nil:
				errs = append(errs, fmt.Sprintf("%s.enabled_setting %q is not a key of this addon's settings[]", where, r.EnabledSetting))
			case found.Type != "boolean":
				errs = append(errs, fmt.Sprintf("%s.enabled_setting %q must reference a boolean setting (is %q)", where, r.EnabledSetting, found.Type))
			case found.Scope != "" && found.Scope != "org":
				errs = append(errs, fmt.Sprintf("%s.enabled_setting %q must reference an org-scoped setting (scope %q)", where, r.EnabledSetting, found.Scope))
			case found.Default != nil && found.Default != false:
				errs = append(errs, fmt.Sprintf("%s.enabled_setting %q: the setting's default must be false or absent (an opt-in rule is OFF by default; default %v would show the toggle on while the rule is skipped)", where, r.EnabledSetting, found.Default))
			}
		}
		if r.Then.Severity != "" {
			if _, ok := ruleSeverities[r.Then.Severity]; !ok {
				errs = append(errs, fmt.Sprintf("%s.then.severity %q is not one of info|warning|error", where, r.Then.Severity))
			}
		}
		if strings.TrimSpace(r.Then.Message) == "" {
			errs = append(errs, fmt.Sprintf("%s.then.message is required", where))
		}
	}
	return errs
}

// validatePublicRoutes enforces the cross-field rules of the public-route
// contract (contributions.public_routes[]) the JSON schema cannot express:
// unique keys; a model the addon owns or extends; a token column that exists
// on an OWN model and is text-typed; a kind in the enum; a document that
// exists in contributions.documents[] and binds the same model (required for
// kind document); columns/relations/expires_column/enabled_when fields that
// resolve on the model; the token column never listed in columns. Column-level
// checks are skipped for EXTENDED models (their columns live in another
// addon's manifest) — the host re-checks at serve time. Returns a slice
// (possibly empty) so the caller can append.
func validatePublicRoutes(m *Manifest) []string {
	if m.Contributions == nil || len(m.Contributions.PublicRoutes) == 0 {
		return nil
	}
	own := make(map[string]map[string]string, len(m.Models)) // model → column → type
	rels := make(map[string]map[string]struct{}, len(m.Models))
	extended := map[string]struct{}{}
	for _, mod := range m.Models {
		cols := make(map[string]string, len(mod.Columns))
		for _, c := range mod.Columns {
			cols[c.Name] = c.Type
		}
		own[mod.Key] = cols
		rs := make(map[string]struct{}, len(mod.Relations))
		for _, r := range mod.Relations {
			rs[r.Name] = struct{}{}
		}
		rels[mod.Key] = rs
		for _, ext := range mod.Extensions {
			if ext.TargetModel != "" {
				extended[ext.TargetModel] = struct{}{}
			}
		}
	}
	docs := make(map[string]string, len(m.Contributions.Documents)) // key → model
	for _, d := range m.Contributions.Documents {
		docs[d.Key] = d.Model
	}
	actions := make(map[string]Action, len(m.Contributions.Actions))
	for _, a := range m.Contributions.Actions {
		actions[a.Key] = a
	}

	var errs []string
	seen := make(map[string]struct{}, len(m.Contributions.PublicRoutes))
	for i, r := range m.Contributions.PublicRoutes {
		id := r.Key
		if id == "" {
			id = fmt.Sprintf("#%d", i)
		}
		where := fmt.Sprintf("contributions.public_routes[%s]", id)

		if r.Key == "" {
			errs = append(errs, fmt.Sprintf("%s.key is required", where))
		} else if _, dup := seen[r.Key]; dup {
			errs = append(errs, fmt.Sprintf("%s.key %q is duplicated within the addon", where, r.Key))
		} else {
			seen[r.Key] = struct{}{}
		}

		cols, isOwn := own[r.Model]
		extCols := extensionReadableColumns(m)[r.Model]
		_, isExt := extended[r.Model]
		switch {
		case r.Model == "":
			errs = append(errs, fmt.Sprintf("%s.model is required", where))
		case !isOwn && !isExt:
			errs = append(errs, fmt.Sprintf("%s.model %q is not a model of this addon (nor a model it extends)", where, r.Model))
		}

		if r.TokenColumn == "" {
			errs = append(errs, fmt.Sprintf("%s.token_column is required", where))
		} else if isOwn {
			if typ, ok := cols[r.TokenColumn]; !ok {
				errs = append(errs, fmt.Sprintf("%s.token_column %q is not a column of model %q", where, r.TokenColumn, r.Model))
			} else if !isTextColumnType(typ) {
				errs = append(errs, fmt.Sprintf("%s.token_column %q must be a text column (got %q)", where, r.TokenColumn, typ))
			}
		}

		if r.Kind == "" {
			errs = append(errs, fmt.Sprintf("%s.kind is required", where))
		} else if _, ok := publicRouteKinds[r.Kind]; !ok {
			errs = append(errs, fmt.Sprintf("%s.kind %q is not one of document|json|html", where, r.Kind))
		}

		if r.Document == "" {
			if r.Kind == "document" {
				errs = append(errs, fmt.Sprintf("%s.document is required when kind is document", where))
			}
		} else if docModel, ok := docs[r.Document]; !ok {
			errs = append(errs, fmt.Sprintf("%s.document %q is not a contributions.documents[] key of this addon", where, r.Document))
		} else if docModel != r.Model {
			errs = append(errs, fmt.Sprintf("%s.document %q binds model %q, not %q", where, r.Document, docModel, r.Model))
		}

		switch r.Kind {
		case "json":
			if len(r.Columns) == 0 {
				errs = append(errs, fmt.Sprintf("%s.columns must list at least one column for kind json", where))
			}
		case "html":
			if len(r.Columns) == 0 && r.Document == "" {
				errs = append(errs, fmt.Sprintf("%s.columns must list at least one column for kind html (or set document)", where))
			}
		}
		seenCols := make(map[string]struct{}, len(r.Columns))
		for _, c := range r.Columns {
			if c == "" {
				errs = append(errs, fmt.Sprintf("%s.columns contains an empty name", where))
				continue
			}
			if _, dup := seenCols[c]; dup {
				errs = append(errs, fmt.Sprintf("%s.columns lists %q twice", where, c))
				continue
			}
			seenCols[c] = struct{}{}
			if r.TokenColumn != "" && c == r.TokenColumn {
				errs = append(errs, fmt.Sprintf("%s.columns must not expose the token column %q", where, c))
				continue
			}
			if isOwn {
				if _, ok := cols[c]; !ok {
					if _, ext := extCols[c]; !ext {
						errs = append(errs, fmt.Sprintf("%s.columns[%s] is not a column of model %q", where, c, r.Model))
					}
				}
			}
		}
		if isOwn {
			for _, rel := range r.Relations {
				if rel == "" {
					errs = append(errs, fmt.Sprintf("%s.relations contains an empty name", where))
					continue
				}
				if _, ok := rels[r.Model][rel]; ok {
					continue
				}
				// A ref column (customer_id) resolves to a sibling named after
				// its stem (customer); accept either spelling.
				if _, ok := cols[rel]; ok {
					continue
				}
				if _, ok := cols[rel+"_id"]; ok {
					continue
				}
				errs = append(errs, fmt.Sprintf("%s.relations[%s] is neither a relation nor a ref column of model %q", where, rel, r.Model))
			}
		}
		if r.ExpiresColumn != "" && isOwn {
			if typ, ok := cols[r.ExpiresColumn]; !ok {
				errs = append(errs, fmt.Sprintf("%s.expires_column %q is not a column of model %q", where, r.ExpiresColumn, r.Model))
			} else if !isTemporalColumnType(typ) {
				errs = append(errs, fmt.Sprintf("%s.expires_column %q must be a date/timestamp column (got %q)", where, r.ExpiresColumn, typ))
			}
		}
		if strings.TrimSpace(r.EnabledWhen) != "" {
			expr, err := ParseRecordExpr(r.EnabledWhen)
			if err != nil {
				errs = append(errs, fmt.Sprintf("%s.enabled_when: %v", where, err))
			} else if isOwn {
				for _, f := range expr.Fields() {
					if _, ok := cols[f]; !ok {
						if _, ext := extCols[f]; !ext {
							errs = append(errs, fmt.Sprintf("%s.enabled_when references %q, not a column of model %q", where, f, r.Model))
						}
					}
				}
			}
		}
		errs = append(errs, validatePublicRouteActions(where, r, actions)...)
	}
	return errs
}

// validatePublicRouteActions enforces the rules of PublicRoute.Actions: only on
// kind html; every entry names a contributions.actions[] row action of the
// route's model that declares requires_state (a public link must never fire an
// action outside its window) and declares only free-text or static-select fields (the public
// page renders an input / dropdown per field); no action twice.
func validatePublicRouteActions(where string, r PublicRoute, actions map[string]Action) []string {
	if len(r.Actions) == 0 {
		return nil
	}
	var errs []string
	if r.Kind != "html" {
		errs = append(errs, fmt.Sprintf("%s.actions is only valid for kind html (got %q)", where, r.Kind))
	}
	seen := make(map[string]struct{}, len(r.Actions))
	for i, pa := range r.Actions {
		aw := fmt.Sprintf("%s.actions[%d]", where, i)
		if pa.Action == "" {
			errs = append(errs, fmt.Sprintf("%s.action is required", aw))
			continue
		}
		if _, dup := seen[pa.Action]; dup {
			errs = append(errs, fmt.Sprintf("%s.action %q is listed twice", aw, pa.Action))
			continue
		}
		seen[pa.Action] = struct{}{}
		a, ok := actions[pa.Action]
		if !ok {
			errs = append(errs, fmt.Sprintf("%s.action %q is not a contributions.actions[] key of this addon", aw, pa.Action))
			continue
		}
		if a.TargetModel != r.Model {
			errs = append(errs, fmt.Sprintf("%s.action %q targets model %q, not %q", aw, pa.Action, a.TargetModel, r.Model))
		}
		if a.Placement != "" && a.Placement != "row" {
			errs = append(errs, fmt.Sprintf("%s.action %q has placement %q; only row actions can be public", aw, pa.Action, a.Placement))
		}
		if len(a.RequiresState) == 0 {
			errs = append(errs, fmt.Sprintf("%s.action %q must declare requires_state so the public link cannot fire it in any state", aw, pa.Action))
		}
		for _, f := range a.Fields {
			// The public page renders a plain text input per declared field (a
			// customer's reason / comment) or a dropdown for a select over a
			// STATIC option list (a fiscal régimen); anything richer (pickers,
			// dynamic sources, numbers) has no public form.
			if f.Ref != "" || f.Options.Dynamic != nil || f.OptionsSource != "" {
				errs = append(errs, fmt.Sprintf("%s.action %q has field %q that is not free text or a static select; a public action only collects those", aw, pa.Action, f.Key))
				continue
			}
			switch f.Type {
			case "", "string", "text":
				if f.Options.Len() > 0 {
					errs = append(errs, fmt.Sprintf("%s.action %q has field %q with options but type %q; declare it as type select", aw, pa.Action, f.Key, f.Type))
				}
			case "select":
				if f.Options.Len() == 0 {
					errs = append(errs, fmt.Sprintf("%s.action %q has select field %q without static options", aw, pa.Action, f.Key))
				}
			default:
				errs = append(errs, fmt.Sprintf("%s.action %q has field %q of type %q; a public action only collects free text or a static select", aw, pa.Action, f.Key, f.Type))
			}
		}
		if len(a.Steps) > 0 || a.Modal != "" {
			errs = append(errs, fmt.Sprintf("%s.action %q uses steps/modal; a public action is a one-click action", aw, pa.Action))
		}
		switch pa.Style {
		case "", "primary", "danger":
		default:
			errs = append(errs, fmt.Sprintf("%s.style %q is not one of primary|danger", aw, pa.Style))
		}
	}
	return errs
}

// validHookPrefixes is the allowlist of TransitionHook.Do dispatch targets,
// shared with the JSON schema pattern so the struct-level checks and the schema
// agree (the "dual validation" contract).
var validHookPrefixes = map[string]struct{}{
	"wasm": {}, "webhook": {}, "compiled": {},
}

// validateStageMachine enforces the cross-field invariants of a model's stage
// machine that the JSON schema cannot express: stage_field names a real column,
// stage keys are unique, transitions reference declared stages, and each
// on_transition hook matches declared stages (or "*") and carries a valid
// wasm:/webhook:/compiled: `do`. Returns a slice (possibly empty) prefixed with
// the offending model's index so the caller can append. Empty stages is a
// no-op (the model has no stage machine).
func validateStageMachine(mi int, mod Model, ownCols map[string]struct{}) []string {
	if len(mod.Stages) == 0 && mod.StageField == "" && len(mod.Transitions) == 0 && len(mod.OnTransition) == 0 && !mod.StageCheck {
		return nil
	}
	var errs []string
	where := fmt.Sprintf("models[%d]", mi)

	// stage_field is mandatory once any stage-machine field is declared, and
	// must name a declared column.
	if mod.StageField == "" {
		errs = append(errs, fmt.Sprintf("%s declares stages/transitions/on_transition but no stage_field", where))
	} else if _, ok := ownCols[mod.StageField]; !ok {
		errs = append(errs, fmt.Sprintf("%s.stage_field %q is not a declared column on the model", where, mod.StageField))
	}

	// Stage keys: non-empty and unique.
	stageKeys := make(map[string]struct{}, len(mod.Stages))
	for si, st := range mod.Stages {
		if st.Key == "" {
			errs = append(errs, fmt.Sprintf("%s.stages[%d].key is empty", where, si))
			continue
		}
		if _, dup := stageKeys[st.Key]; dup {
			errs = append(errs, fmt.Sprintf("%s.stages[%d].key %q is duplicated", where, si, st.Key))
		}
		stageKeys[st.Key] = struct{}{}
	}
	if mod.StageCheck && (mod.StageField == "" || len(mod.Stages) == 0) {
		errs = append(errs, fmt.Sprintf("%s.stage_check needs stage_field and stages", where))
	}
	if len(mod.Stages) == 0 && mod.StageField != "" {
		errs = append(errs, fmt.Sprintf("%s declares stage_field %q but no stages", where, mod.StageField))
	}

	// Transitions: from/to must reference declared stage keys.
	for ti, t := range mod.Transitions {
		if _, ok := stageKeys[t.From]; !ok {
			errs = append(errs, fmt.Sprintf("%s.transitions[%d].from %q is not a declared stage key", where, ti, t.From))
		}
		if _, ok := stageKeys[t.To]; !ok {
			errs = append(errs, fmt.Sprintf("%s.transitions[%d].to %q is not a declared stage key", where, ti, t.To))
		}
		tw := fmt.Sprintf("%s.transitions[%d]", where, ti)
		if g := strings.TrimSpace(t.Guard); g != "" {
			if err := validateConstraintExpr(g, ownCols); err != nil {
				errs = append(errs, fmt.Sprintf("%s.guard %q: %v", tw, t.Guard, err))
			}
		}
		for ri, r := range t.Roles {
			if strings.TrimSpace(r) == "" {
				errs = append(errs, fmt.Sprintf("%s.roles[%d] is empty", tw, ri))
			}
		}
		for fi, f := range t.RequiresFields {
			if _, ok := ownCols[f]; !ok {
				errs = append(errs, fmt.Sprintf("%s.requires_fields[%d] %q is not a declared column on the model", tw, fi, f))
			}
		}
		if t.Approval != nil {
			errs = append(errs, validateApprovalPolicy(tw+".approval", t.Approval)...)
			if strings.TrimSpace(t.Approval.When) != "" {
				errs = append(errs, fmt.Sprintf("%s.approval.when is only valid on contributions.actions[].approval", tw))
			}
		}
		if t.SLA != nil && t.SLA.Hours < 1 {
			errs = append(errs, fmt.Sprintf("%s.sla.hours must be >= 1", tw))
		}
		if t.SLA != nil && t.SLA.OnBreach != "" && t.SLA.OnBreach != "notify" && t.SLA.OnBreach != "escalate" {
			errs = append(errs, fmt.Sprintf("%s.sla.on_breach %q is not one of notify|escalate", tw, t.SLA.OnBreach))
		}
	}
	for si, st := range mod.Stages {
		if len(st.EditableWhenLocked) > 0 && !st.Locked {
			errs = append(errs, fmt.Sprintf("%s.stages[%d].editable_when_locked requires locked: true", where, si))
		}
		for ci, c := range st.EditableWhenLocked {
			if _, ok := ownCols[c]; !ok {
				errs = append(errs, fmt.Sprintf("%s.stages[%d].editable_when_locked[%d] %q is not a declared column on the model", where, si, ci, c))
			}
		}
	}

	// Hooks: from/to must be "*" or a declared stage key. A hook must carry `set`,
	// `do`, or both. When `do` is present it must carry a known wasm:/webhook:/
	// compiled: prefix (the schema pattern enforces the shape, this enforces the
	// set). When `set` is present every key must name a declared column.
	for hi, h := range mod.OnTransition {
		if h.From != "*" && h.From != "" {
			if _, ok := stageKeys[h.From]; !ok {
				errs = append(errs, fmt.Sprintf("%s.on_transition[%d].from %q is not a declared stage key (or \"*\")", where, hi, h.From))
			}
		}
		if h.To != "*" {
			if _, ok := stageKeys[h.To]; !ok {
				errs = append(errs, fmt.Sprintf("%s.on_transition[%d].to %q is not a declared stage key (or \"*\")", where, hi, h.To))
			}
		}
		if h.Do == "" && len(h.Set) == 0 {
			errs = append(errs, fmt.Sprintf("%s.on_transition[%d] must declare `set`, `do`, or both", where, hi))
		}
		for col := range h.Set {
			if _, ok := ownCols[col]; !ok {
				errs = append(errs, fmt.Sprintf("%s.on_transition[%d].set key %q is not a declared column on the model", where, hi, col))
			}
		}
		if h.Do != "" {
			prefix, _, found := strings.Cut(h.Do, ":")
			if !found {
				errs = append(errs, fmt.Sprintf("%s.on_transition[%d].do %q must be wasm:<export> | webhook:<key> | compiled:<fn>", where, hi, h.Do))
			} else if _, ok := validHookPrefixes[prefix]; !ok {
				errs = append(errs, fmt.Sprintf("%s.on_transition[%d].do %q has an unknown prefix (want wasm|webhook|compiled)", where, hi, prefix))
			}
		}
	}
	return errs
}

// validateNavViewTypes enforces that a kanban nav entry declares the group_by
// column it groups its board by. The view_type set itself is closed by the
// schema; the declarative views (map, timeline…) are checked by validateUI.
// Walks the nested NavItem tree.
func validateNavViewTypes(m *Manifest) []string {
	if m.Contributions == nil {
		return nil
	}
	var errs []string
	var walk func(items []NavItem, path string)
	walk = func(items []NavItem, path string) {
		for i, it := range items {
			where := fmt.Sprintf("%s[%d]", path, i)
			if it.ViewType == "kanban" && it.GroupBy == "" {
				errs = append(errs, fmt.Sprintf("%s declares view_type=kanban but no group_by", where))
			}
			if len(it.Items) > 0 {
				walk(it.Items, where+".items")
			}
		}
	}
	for gi, g := range m.Contributions.Navigation {
		walk(g.Items, fmt.Sprintf("contributions.navigation[%d].items", gi))
	}
	return errs
}

// validateDoRef checks a Schedule/InboundWebhook `do` carries a known
// wasm:/webhook:/compiled: dispatch prefix (the schema pattern enforces the
// shape; this enforces the set, mirroring validateStageMachine). Returns an
// error string suffix or "" when valid.
// WebhookHeaderProblem checks one webhooks[].headers entry: a lowercase header
// name (letters, digits, '-'), optionally ending in "*" to match a prefix,
// never a bare "*" and never a header the receiver always withholds (cookie,
// set-cookie, proxy-authorization). Returns "" when valid, else the reason.
func WebhookHeaderProblem(h string) string {
	name := strings.TrimSuffix(h, "*")
	if name == "" {
		return "must name a header (a bare \"*\" is not allowed)"
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return "must be a lowercase header name (a-z, 0-9, '-'), optionally ending in \"*\""
		}
	}
	switch name {
	case "cookie", "set-cookie", "proxy-authorization":
		return "is never forwarded to handlers"
	}
	return ""
}

func validateDoRef(do string) string {
	prefix, _, found := strings.Cut(do, ":")
	if !found {
		return fmt.Sprintf("%q must be wasm:<export> | webhook:<key> | compiled:<fn>", do)
	}
	if _, ok := validHookPrefixes[prefix]; !ok {
		return fmt.Sprintf("%q has an unknown prefix (want wasm|webhook|compiled)", do)
	}
	return ""
}

// validateProvidesOptions enforces the invariants of the published option
// catalogs the JSON schema cannot express: keys are unique WITHIN the manifest
// (cross-addon collisions are the host's to resolve — see OptionCatalog.Key),
// the referenced model belongs to this manifest, and every column the
// declaration names (value / label / order_by / extras / the where keys)
// actually exists on that model. A catalog whose columns are wrong would fail
// at metadata-serving time with a SQL error on a request that has nothing to
// do with the producer addon, so it is rejected at publish time instead.
func validateProvidesOptions(m *Manifest, colsByModel map[string]map[string]struct{}) []string {
	if len(m.ProvidesOptions) == 0 {
		return nil
	}
	var errs []string
	seen := make(map[string]struct{}, len(m.ProvidesOptions))
	for i, pc := range m.ProvidesOptions {
		w := fmt.Sprintf("provides_options[%d]", i)
		if pc.Key == "" {
			errs = append(errs, w+".key is empty")
		} else {
			if _, dup := seen[pc.Key]; dup {
				errs = append(errs, fmt.Sprintf("%s.key %q is duplicated", w, pc.Key))
			}
			seen[pc.Key] = struct{}{}
		}
		cols, ok := colsByModel[pc.Model]
		if !ok {
			errs = append(errs, fmt.Sprintf("%s.model %q is not a model of this addon", w, pc.Model))
			// Without the column set nothing below can be checked.
			continue
		}
		requireCol := func(field, name string) {
			if name == "" {
				errs = append(errs, fmt.Sprintf("%s.%s is empty", w, field))
				return
			}
			if _, ok := cols[name]; !ok {
				errs = append(errs, fmt.Sprintf("%s.%s %q is not a column of model %q", w, field, name, pc.Model))
			}
		}
		requireCol("value", pc.Value)
		requireCol("label", pc.Label)
		if pc.OrderBy != "" {
			if _, ok := cols[pc.OrderBy]; !ok {
				errs = append(errs, fmt.Sprintf("%s.order_by %q is not a column of model %q", w, pc.OrderBy, pc.Model))
			}
		}
		for ei, ex := range pc.Extras {
			if _, ok := cols[ex]; !ok {
				errs = append(errs, fmt.Sprintf("%s.extras[%d] %q is not a column of model %q", w, ei, ex, pc.Model))
			}
		}
		// Sorted so a manifest with several bad where-columns reports them in
		// a stable order (map iteration is random).
		whereCols := make([]string, 0, len(pc.Where))
		for col := range pc.Where {
			whereCols = append(whereCols, col)
		}
		sort.Strings(whereCols)
		for _, col := range whereCols {
			if _, ok := cols[col]; !ok {
				errs = append(errs, fmt.Sprintf("%s.where names %q, which is not a column of model %q", w, col, pc.Model))
			}
		}
	}
	return errs
}

// validatePipelineRuntime enforces the cross-field invariants of the addon-level
// pipeline-runtime primitives (connectors / schedules / webhooks / edge
// devices) that the JSON schema cannot express: connector keys are unique; a
// schedule's `every` parses as a Go duration and its `do` carries a known
// prefix; a webhook's `do` carries a known prefix and, when it declares a
// `verify`, it supplies a `secret_ref` that resolves to a declared connector
// credential; an edge device's `kind`/`transport` come from the closed v1
// sets and its events/commands carry non-empty, unique types (an event's `do`
// is validated exactly like a webhook's). Empty blocks are a no-op (the addon
// has no runtime primitives — the back-compat default).
func validatePipelineRuntime(m *Manifest) []string {
	if len(m.Connectors) == 0 && len(m.Schedules) == 0 && len(m.Webhooks) == 0 && len(m.EdgeDevices) == 0 && len(m.Backfills) == 0 {
		return nil
	}
	var errs []string

	// Connectors: unique keys; index their credential keys for secret_ref checks.
	connectorCreds := make(map[string]map[string]struct{}, len(m.Connectors))
	seenConn := make(map[string]struct{}, len(m.Connectors))
	for ci, c := range m.Connectors {
		if c.Key == "" {
			errs = append(errs, fmt.Sprintf("connectors[%d].key is empty", ci))
			continue
		}
		if _, dup := seenConn[c.Key]; dup {
			errs = append(errs, fmt.Sprintf("connectors[%d].key %q is duplicated", ci, c.Key))
		}
		seenConn[c.Key] = struct{}{}
		creds := make(map[string]struct{}, len(c.Credentials))
		for _, cr := range c.Credentials {
			creds[cr.Key] = struct{}{}
		}
		connectorCreds[c.Key] = creds
	}

	// Schedules: unique keys; every parses; do prefix known.
	seenSched := make(map[string]struct{}, len(m.Schedules))
	for si, s := range m.Schedules {
		if s.Key == "" {
			errs = append(errs, fmt.Sprintf("schedules[%d].key is empty", si))
		} else {
			if _, dup := seenSched[s.Key]; dup {
				errs = append(errs, fmt.Sprintf("schedules[%d].key %q is duplicated", si, s.Key))
			}
			seenSched[s.Key] = struct{}{}
		}
		if d, err := time.ParseDuration(s.Every); err != nil || d <= 0 {
			errs = append(errs, fmt.Sprintf("schedules[%d].every %q is not a positive Go duration (e.g. \"30s\", \"5m\")", si, s.Every))
		}
		if msg := validateDoRef(s.Do); msg != "" {
			errs = append(errs, fmt.Sprintf("schedules[%d].do %s", si, msg))
		}
	}

	// Backfills: unique keys; source table/column present; `on` from the
	// closed set; `do` prefix known; `with` cannot shadow the value field.
	seenBF := make(map[string]struct{}, len(m.Backfills))
	for bi, b := range m.Backfills {
		if b.Key == "" {
			errs = append(errs, fmt.Sprintf("backfills[%d].key is empty", bi))
		} else {
			if _, dup := seenBF[b.Key]; dup {
				errs = append(errs, fmt.Sprintf("backfills[%d].key %q is duplicated", bi, b.Key))
			}
			seenBF[b.Key] = struct{}{}
		}
		if b.Source.Table == "" {
			errs = append(errs, fmt.Sprintf("backfills[%d].source.table is empty", bi))
		}
		if b.Source.Distinct == "" {
			errs = append(errs, fmt.Sprintf("backfills[%d].source.distinct is empty", bi))
		}
		for oi, on := range b.On {
			if on != BackfillOnInstall && on != BackfillOnUpgrade {
				errs = append(errs, fmt.Sprintf("backfills[%d].on[%d] %q is not install|upgrade", bi, oi, on))
			}
		}
		if msg := validateDoRef(b.Do); msg != "" {
			errs = append(errs, fmt.Sprintf("backfills[%d].do %s", bi, msg))
		}
		// A `with` constant that lands on the same key as the enumerated
		// value (or on the reserved "backfill" marker) would silently win or
		// lose depending on merge order — reject it instead of picking one.
		arg := b.Arg
		if arg == "" {
			arg = "id"
		}
		if _, clash := b.With[arg]; clash {
			errs = append(errs, fmt.Sprintf("backfills[%d].with sets %q, which is the arg the enumerated value is passed as", bi, arg))
		}
		if _, clash := b.With["backfill"]; clash {
			errs = append(errs, fmt.Sprintf("backfills[%d].with sets \"backfill\", which is reserved for the sweep key", bi))
		}
	}

	// Webhooks: unique keys + paths; do prefix known; verify ⇒ secret_ref → a
	// declared connector credential.
	modelsByKey := make(map[string]Model, len(m.Models))
	for _, mod := range m.Models {
		modelsByKey[mod.Key] = mod
	}
	seenHook := make(map[string]struct{}, len(m.Webhooks))
	seenPath := make(map[string]struct{}, len(m.Webhooks))
	for wi, w := range m.Webhooks {
		if w.Key == "" {
			errs = append(errs, fmt.Sprintf("webhooks[%d].key is empty", wi))
		} else {
			if _, dup := seenHook[w.Key]; dup {
				errs = append(errs, fmt.Sprintf("webhooks[%d].key %q is duplicated", wi, w.Key))
			}
			seenHook[w.Key] = struct{}{}
		}
		if w.Path == "" {
			errs = append(errs, fmt.Sprintf("webhooks[%d].path is empty", wi))
		} else {
			if _, dup := seenPath[w.Path]; dup {
				errs = append(errs, fmt.Sprintf("webhooks[%d].path %q is duplicated", wi, w.Path))
			}
			seenPath[w.Path] = struct{}{}
		}
		if msg := validateWebhookDo(w, modelsByKey); msg != "" {
			errs = append(errs, fmt.Sprintf("webhooks[%d].do %s", wi, msg))
		}
		for hi, h := range w.Headers {
			if msg := WebhookHeaderProblem(h); msg != "" {
				errs = append(errs, fmt.Sprintf("webhooks[%d].headers[%d] %q %s", wi, hi, h, msg))
			}
		}
		if w.Verify != "" {
			if w.SecretRef == "" {
				if w.Verify != "addon" {
					errs = append(errs, fmt.Sprintf("webhooks[%d] declares verify=%q but no secret_ref", wi, w.Verify))
				}
			} else {
				conn, cred, ok := strings.Cut(w.SecretRef, ".")
				if !ok {
					errs = append(errs, fmt.Sprintf("webhooks[%d].secret_ref %q must be \"<connector>.<credential>\"", wi, w.SecretRef))
				} else if creds, ok := connectorCreds[conn]; !ok {
					errs = append(errs, fmt.Sprintf("webhooks[%d].secret_ref %q references undeclared connector %q", wi, w.SecretRef, conn))
				} else if _, ok := creds[cred]; !ok {
					errs = append(errs, fmt.Sprintf("webhooks[%d].secret_ref %q references undeclared credential %q on connector %q", wi, w.SecretRef, cred, conn))
				}
			}
		}
	}

	// EdgeDevices: unique keys; kind and transport from the closed v1 sets;
	// events/commands need a non-empty type, events need a valid `do` ref.
	seenDevice := make(map[string]struct{}, len(m.EdgeDevices))
	for di, d := range m.EdgeDevices {
		if d.Key == "" {
			errs = append(errs, fmt.Sprintf("edge_devices[%d].key is empty", di))
		} else {
			if _, dup := seenDevice[d.Key]; dup {
				errs = append(errs, fmt.Sprintf("edge_devices[%d].key %q is duplicated", di, d.Key))
			}
			seenDevice[d.Key] = struct{}{}
		}
		// Kind is optional legacy/UI metadata, not a discriminator: any value
		// (including one outside the v1 closed set, or empty) is accepted.
		// Capabilities is the field that MUST be declared and is what the
		// host actually dispatches on.
		if len(d.Capabilities) == 0 {
			errs = append(errs, fmt.Sprintf("edge_devices[%d].capabilities is empty: at least one capability is required", di))
		} else {
			seenCap := make(map[string]struct{}, len(d.Capabilities))
			for ci, cap := range d.Capabilities {
				if cap == "" {
					errs = append(errs, fmt.Sprintf("edge_devices[%d].capabilities[%d] is empty", di, ci))
					continue
				}
				if _, dup := seenCap[cap]; dup {
					errs = append(errs, fmt.Sprintf("edge_devices[%d].capabilities[%d] %q is duplicated", di, ci, cap))
				}
				seenCap[cap] = struct{}{}
			}
		}
		if _, ok := edgeDeviceTransports[d.Transport]; !ok {
			errs = append(errs, fmt.Sprintf("edge_devices[%d].transport %q is not one of: ws", di, d.Transport))
		}
		seenEvent := make(map[string]struct{}, len(d.Events))
		for ei, ev := range d.Events {
			if ev.Type == "" {
				errs = append(errs, fmt.Sprintf("edge_devices[%d].events[%d].type is empty", di, ei))
			} else {
				if _, dup := seenEvent[ev.Type]; dup {
					errs = append(errs, fmt.Sprintf("edge_devices[%d].events[%d].type %q is duplicated", di, ei, ev.Type))
				}
				seenEvent[ev.Type] = struct{}{}
			}
			if ev.Do == "" {
				errs = append(errs, fmt.Sprintf("edge_devices[%d].events[%d].do is empty", di, ei))
			} else if msg := validateDoRef(ev.Do); msg != "" {
				errs = append(errs, fmt.Sprintf("edge_devices[%d].events[%d].do %s", di, ei, msg))
			}
		}
		seenCommand := make(map[string]struct{}, len(d.Commands))
		for ci, cmd := range d.Commands {
			if cmd.Type == "" {
				errs = append(errs, fmt.Sprintf("edge_devices[%d].commands[%d].type is empty", di, ci))
			} else {
				if _, dup := seenCommand[cmd.Type]; dup {
					errs = append(errs, fmt.Sprintf("edge_devices[%d].commands[%d].type %q is duplicated", di, ci, cmd.Type))
				}
				seenCommand[cmd.Type] = struct{}{}
			}
		}
	}
	// edge:command <device_key>.<command_kind>: the device class must be one
	// of this addon's edge_devices (the host only lets an addon drive its own
	// devices) and the kind a command name or a glob.
	for ci, c := range m.Capabilities {
		if c.Kind != "edge:command" {
			continue
		}
		dev, kind, ok := strings.Cut(c.Target, ".")
		switch {
		case !ok || dev == "" || kind == "" || !edgeCommandKindRe.MatchString(kind):
			errs = append(errs, fmt.Sprintf("capabilities[%d].target %q must be \"<device_key>.<command_kind>\" (kind may be *)", ci, c.Target))
		default:
			if _, declared := seenDevice[dev]; !declared {
				errs = append(errs, fmt.Sprintf("capabilities[%d].target %q names device %q, which is not one of this addon's edge_devices", ci, c.Target, dev))
			}
		}
	}
	return errs
}

var edgeCommandKindRe = regexp.MustCompile(`^(\*|[a-z][a-z0-9_]*(\.\*)?)$`)

// validateDesktopClients enforces unique keys, closed auth set, https
// download_url, and bare installer filenames. Empty is a no-op. Allowed on
// Addon and Preset (a vertical may advertise its bundled agent's download).
func validateDesktopClients(m *Manifest) []string {
	if len(m.DesktopClients) == 0 {
		return nil
	}
	var errs []string
	seen := make(map[string]struct{}, len(m.DesktopClients))
	for i, c := range m.DesktopClients {
		if c.Key == "" {
			errs = append(errs, fmt.Sprintf("desktop_clients[%d].key is empty", i))
		} else {
			if _, dup := seen[c.Key]; dup {
				errs = append(errs, fmt.Sprintf("desktop_clients[%d].key %q is duplicated", i, c.Key))
			}
			seen[c.Key] = struct{}{}
		}
		if _, ok := desktopClientAuths[c.Auth]; !ok {
			errs = append(errs, fmt.Sprintf("desktop_clients[%d].auth %q is not one of: ops_user", i, c.Auth))
		}
		u := strings.TrimSpace(c.DownloadURL)
		if u == "" {
			errs = append(errs, fmt.Sprintf("desktop_clients[%d].download_url is empty", i))
		} else if !strings.HasPrefix(u, "https://") {
			errs = append(errs, fmt.Sprintf("desktop_clients[%d].download_url must be an https URL", i))
		}
		if c.Brand != "" && !strings.HasPrefix(c.Brand, "#") {
			errs = append(errs, fmt.Sprintf("desktop_clients[%d].brand must be a #hex color when set", i))
		}
		if c.Files != nil {
			for _, pair := range []struct {
				name, val string
			}{
				{"mac", c.Files.Mac},
				{"windows", c.Files.Windows},
				{"linux", c.Files.Linux},
			} {
				if pair.val == "" {
					continue
				}
				if strings.ContainsAny(pair.val, `/\`) || pair.val == "." || pair.val == ".." {
					errs = append(errs, fmt.Sprintf("desktop_clients[%d].files.%s must be a bare filename", i, pair.name))
				}
			}
		}
	}
	return errs
}

//go:embed schema/manifest-v3.schema.json
var schemaBytes []byte

var compiledSchema *jsonschema.Schema

func init() {
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	// jsonschema/v6 takes a PARSED document (any) for AddResource, not an
	// io.Reader — and its own UnmarshalJSON decodes numbers as json.Number so
	// integer/number keywords validate correctly.
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(schemaBytes)))
	if err != nil {
		panic(fmt.Errorf("v3: parse embedded schema: %w", err))
	}
	if err := c.AddResource("manifest-v3.schema.json", doc); err != nil {
		panic(fmt.Errorf("v3: embed schema add resource: %w", err))
	}
	s, err := c.Compile("manifest-v3.schema.json")
	if err != nil {
		panic(fmt.Errorf("v3: compile embedded schema: %w", err))
	}
	compiledSchema = s
}

// SchemaJSON returns the embedded JSON schema bytes. Useful for tools that
// want to surface the schema (CLI, docs site, IDE plugins).
func SchemaJSON() []byte {
	out := make([]byte, len(schemaBytes))
	copy(out, schemaBytes)
	return out
}

// Validate parses raw as a v3 manifest, runs it through the JSON schema and
// then enforces the cross-field invariants the schema cannot express:
//
//   - apiVersion must equal APIVersion
//   - every compatibility.requires[].version must be a valid semver range
//   - every lifecycle.upgrade[].from must be a valid semver range
//   - kind=Preset must not declare models or own lifecycle
//   - kind=Addon must not declare a preset block
//
// On failure the returned error wraps a list of all violations so authors
// get the full picture in a single round trip.
// validateOptionWhen enforces the static-option cascade guard contract: an
// option's `when` block must resolve a governing sibling field (its own `field`
// or the container column/field's `depends_on`) and must scope the value with a
// non-empty `in` or `not_in`. `when` only exists on the static array form, so no
// coexistence check against the dynamic object form is structurally possible.
func validateOptionWhen(where, containerDependsOn string, opts []FieldOption) []string {
	var errs []string
	for oi, o := range opts {
		if o.When == nil {
			continue
		}
		ow := fmt.Sprintf("%s.options[%d].when", where, oi)
		if o.When.Field == "" && containerDependsOn == "" {
			errs = append(errs, fmt.Sprintf("%s requires `field`, or the container's `depends_on`, to name the governing sibling field", ow))
		}
		if len(o.When.In) == 0 && len(o.When.NotIn) == 0 {
			errs = append(errs, fmt.Sprintf("%s requires a non-empty `in` or `not_in`", ow))
		}
	}
	return errs
}

func Validate(raw []byte) error {
	_, err := ValidateWithOptions(raw, Options{Strict: true})
	return err
}

// ValidateWithOptions is Validate with a compatibility window. With
// Options.Strict every rule is a hard error (what Validate does; publish-time
// callers such as the hub use it). Without Strict, rules registered in
// legacyTolerated are downgraded to warnings — returned, not fatal — so a
// manifest published before the rule existed still installs / upgrades.
// Structural and schema errors are never downgraded.
func ValidateWithOptions(raw []byte, opts Options) ([]string, error) {
	var warnings []string
	if err := validateDoc(raw, opts, &warnings); err != nil {
		return warnings, err
	}
	return warnings, nil
}

// ParseWithOptions is Parse with a compatibility window (see
// ValidateWithOptions). Warnings are returned alongside the typed manifest.
func ParseWithOptions(raw []byte, opts Options) (*Manifest, []string, error) {
	warnings, err := ValidateWithOptions(raw, opts)
	if err != nil {
		return nil, warnings, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, warnings, fmt.Errorf("v3: decode: %w", err)
	}
	return &m, warnings, nil
}

func validateDoc(raw []byte, opts Options, warnings *[]string) error {
	if len(raw) == 0 {
		return errors.New("v3: manifest is empty")
	}

	// Schema check first; if the doc is structurally broken the rest is
	// pointless.
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
	if err != nil {
		return fmt.Errorf("v3: invalid JSON: %w", err)
	}
	if err := compiledSchema.Validate(inst); err != nil {
		return fmt.Errorf("v3: schema validation failed: %w", err)
	}

	// Decode into the typed shape for cross-field checks.
	var m Manifest
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return fmt.Errorf("v3: decode into typed manifest: %w", err)
	}

	var errs []string
	// tolerate files a finding of a legacy-tolerated rule: a hard error in
	// strict mode, a warning otherwise (see compat.go).
	tolerate := func(rule, msg string) {
		if opts.Strict {
			errs = append(errs, msg)
			return
		}
		*warnings = append(*warnings, fmt.Sprintf("[%s] %s", rule, msg))
	}

	if m.APIVersion != APIVersion {
		errs = append(errs, fmt.Sprintf("apiVersion must be %q, got %q", APIVersion, m.APIVersion))
	}

	switch m.Kind {
	case KindAddon, KindPreset, KindTheme, KindConnectorPack:
		// known
	default:
		errs = append(errs, fmt.Sprintf("kind %q is not one of Addon|Preset|Theme|ConnectorPack", m.Kind))
	}

	for i, r := range m.Compatibility.Requires {
		if _, err := semver.NewConstraint(r.Version); err != nil {
			errs = append(errs, fmt.Sprintf("compatibility.requires[%d].version %q is not a valid semver range: %v", i, r.Version, err))
		}
		switch {
		case r.Key != "" && r.Contract != "":
			errs = append(errs, fmt.Sprintf("compatibility.requires[%d]: key and contract are exclusive (depend on an addon OR on a contract)", i))
		case r.Contract != "":
			if !contractKeyRe.MatchString(r.Contract) {
				errs = append(errs, fmt.Sprintf("compatibility.requires[%d].contract %q must be \"<family>.<name>\" in lower snake case", i, r.Contract))
			}
		case r.Key == "":
			errs = append(errs, fmt.Sprintf("compatibility.requires[%d].key is empty", i))
		}
	}
	errs = append(errs, validateRequiresEnables(&m)...)

	if m.Lifecycle != nil {
		for i, step := range m.Lifecycle.Upgrade {
			if _, err := semver.NewConstraint(step.From); err != nil {
				errs = append(errs, fmt.Sprintf("lifecycle.upgrade[%d].from %q is not a valid semver range: %v", i, step.From, err))
			}
		}
	}

	// When metadata.icon.type is "svg", the slug is a path RELATIVE to an
	// asset bundled inside the addon. The kernel never sees the bundle, so it
	// cannot check the file exists or its size (the hub does that on publish);
	// here we only guarantee the path is clean and cannot escape the bundle.
	if m.Metadata.Icon != nil && m.Metadata.Icon.Type == "svg" {
		slug := m.Metadata.Icon.Slug
		switch {
		case strings.TrimSpace(slug) == "":
			errs = append(errs, "metadata.icon.slug is empty (type=svg requires a relative path to a bundled asset)")
		case len(slug) > 256:
			errs = append(errs, fmt.Sprintf("metadata.icon.slug is too long (%d chars, max 256)", len(slug)))
		case strings.HasPrefix(slug, "/"):
			errs = append(errs, fmt.Sprintf("metadata.icon.slug %q must be a relative path, not absolute", slug))
		case strings.Contains(slug, ".."), strings.Contains(path.Clean(slug), ".."), path.Clean(slug) != strings.TrimPrefix(slug, "./"):
			errs = append(errs, fmt.Sprintf("metadata.icon.slug %q must not contain path traversal (\"..\") and must be a clean relative path", slug))
		case !strings.HasSuffix(strings.ToLower(slug), ".svg"):
			errs = append(errs, fmt.Sprintf("metadata.icon.slug %q must reference an .svg asset", slug))
		}
	}

	if m.Runtime != nil && m.Runtime.NativeService != nil {
		if m.Kind != KindAddon {
			errs = append(errs, "runtime.native_service is only valid for kind=Addon")
		}
		if err := m.Runtime.NativeService.Validate(); err != nil {
			errs = append(errs, err.Error())
		}
	}

	switch m.Kind {
	case KindAddon:
		if m.Preset != nil {
			errs = append(errs, "kind=Addon must not declare a preset block")
		}
	case KindPreset:
		if m.Preset == nil {
			errs = append(errs, "kind=Preset requires a preset block")
		}
		if len(m.Models) > 0 {
			errs = append(errs, "kind=Preset must not declare models[]")
		}
		if m.Lifecycle != nil {
			errs = append(errs, "kind=Preset must not declare a lifecycle block")
		}
		errs = append(errs, validatePresetBlock(&m)...)
	case KindTheme:
		if m.Theme == nil {
			errs = append(errs, "kind=Theme requires a theme block")
		}
	case KindConnectorPack:
		if m.ConnectorPack == nil {
			errs = append(errs, "kind=ConnectorPack requires a connector_pack block")
		}
	}

	errs = append(errs, validatePermissionModels(&m)...)
	errs = append(errs, validateMetadataVisibility(&m)...)
	errs = append(errs, validateOverlayKernelGate(&m)...)

	// Index every model's declared columns by model KEY so rollup/formula
	// cross-field checks can resolve targets/identifiers on the PARENT (the
	// model owning the relation) and on the CHILD (relation.Through). Built
	// once for the whole manifest.
	// requiredAddons: the addons this manifest requires — a relation's `addon`
	// (the owner of a child model that lives in another manifest) must be one.
	requiredAddons := make(map[string]struct{}, len(m.Compatibility.Requires))
	for _, r := range m.Compatibility.Requires {
		if r.Key != "" {
			requiredAddons[r.Key] = struct{}{}
		}
	}
	colsByModel := make(map[string]map[string]struct{}, len(m.Models))
	for _, mod := range m.Models {
		set := make(map[string]struct{}, len(mod.Columns))
		for _, c := range mod.Columns {
			set[c.Name] = struct{}{}
		}
		colsByModel[mod.Key] = set
	}

	// Shared tenancy (default): every owned model MUST declare the RLS column
	// (default organization_id). The schema already documents this; enforcing it
	// at Validate blocks hub publish of addons that would otherwise install with
	// OrgScoped=false and unscoped /api/data lists (cross-org leak).
	rls := "organization_id"
	if m.Tenancy != nil && m.Tenancy.RLSColumn != "" {
		rls = m.Tenancy.RLSColumn
	}
	if m.Kind == KindAddon {
		iso := "shared"
		if m.Tenancy != nil {
			if m.Tenancy.Isolation != "" {
				iso = m.Tenancy.Isolation
			}
		}
		if iso == "shared" {
			for mi, mod := range m.Models {
				// An extension table gets the tenancy column from the
				// installer (validateExtends forbids declaring it).
				if isExtends(mod) {
					continue
				}
				if _, ok := colsByModel[mod.Key][rls]; !ok {
					errs = append(errs, fmt.Sprintf(
						"models[%d] (%s): tenancy.isolation=shared requires column %q on every model (host scopes list/read/write by it; omitting it unscopes /api/data across organizations)",
						mi, mod.Key, rls))
				}
			}
		}
	}

	for mi, mod := range m.Models {
		ownCols := colsByModel[mod.Key]
		for ii, idx := range mod.Indices {
			where := fmt.Sprintf("models[%d].indices[%d]", mi, ii)
			for _, c := range idx.Columns {
				if _, ok := ownCols[c]; !ok && idx.Where != "" {
					errs = append(errs, fmt.Sprintf("%s.columns: %q is not a declared column on the model", where, c))
				}
			}
			if idx.Where == "" {
				continue
			}
			if idx.Method != "" && idx.Method != "btree" {
				errs = append(errs, fmt.Sprintf("%s.where is only supported on btree indices", where))
			}
			if _, err := ParseIndexWhere(idx.Where, ownCols); err != nil {
				errs = append(errs, fmt.Sprintf("%s.where: %v", where, err))
			}
		}
		// Formulas: target must be a column on THIS model. Tier-2 (default)
		// exprs pass the strict arithmetic allowlist; Tier-3 swaps the expr for
		// a "wasm:<export>" handler.
		for fi, f := range mod.Formulas {
			where := fmt.Sprintf("models[%d].formulas[%d]", mi, fi)
			if f.Target == "" {
				errs = append(errs, fmt.Sprintf("%s.target is empty", where))
			} else if _, ok := ownCols[f.Target]; !ok {
				errs = append(errs, fmt.Sprintf("%s.target %q is not a declared column on the model", where, f.Target))
			}
			switch f.Tier {
			case 0, 2: // arithmetic Tier-2 (the default)
				if f.Handler != "" {
					errs = append(errs, fmt.Sprintf("%s.handler is only allowed when tier is 3", where))
				}
				if strings.TrimSpace(f.Expr) == "" {
					errs = append(errs, fmt.Sprintf("%s.expr is empty", where))
				} else if err := validateArithExpr(f.Expr, ownCols); err != nil {
					errs = append(errs, fmt.Sprintf("%s.expr %q: %v", where, f.Expr, err))
				}
			case 3: // wasm-backed Tier-3
				if strings.TrimSpace(f.Expr) != "" {
					errs = append(errs, fmt.Sprintf("%s.expr must be empty when tier is 3 (the handler replaces it)", where))
				}
				if !ValidFormulaHandler(f.Handler) {
					errs = append(errs, fmt.Sprintf("%s.handler %q must be \"wasm:<export>\" or \"compiled:<fn>\" when tier is 3", where, f.Handler))
				}
			default:
				errs = append(errs, fmt.Sprintf("%s.tier %d is not one of 2|3", where, f.Tier))
			}
		}
		if mod.Seed != nil {
			where := fmt.Sprintf("models[%d].seed", mi)
			if mod.Seed.Key == "" {
				errs = append(errs, fmt.Sprintf("%s.key is empty", where))
			} else {
				known := false
				for _, c := range mod.Columns {
					if c.Name == mod.Seed.Key {
						known = true
						break
					}
				}
				if !known {
					errs = append(errs, fmt.Sprintf("%s.key %q is not a declared column on the model", where, mod.Seed.Key))
				}
			}
			if len(mod.Seed.Rows) == 0 {
				errs = append(errs, fmt.Sprintf("%s.rows is empty", where))
			}
			for rri, row := range mod.Seed.Rows {
				if len(row) == 0 {
					errs = append(errs, fmt.Sprintf("%s.rows[%d] is an empty object", where, rri))
				}
			}
		}
		// Stage machine: stage_field must name a declared column; stage keys
		// unique; transitions/hooks must reference declared stage keys (or "*"
		// for hooks); a hook's `do` carries a wasm:/webhook:/compiled: prefix
		// (the schema pattern already enforces the shape). Mirrors the legacy
		// validator so a manifest fails identically on both surfaces.
		errs = append(errs, validateStageMachine(mi, mod, ownCols)...)
		errs = append(errs, validateAliases(mi, mod, m.Models)...)
		// A final stage has no way out unless the reopen is an approved,
		// explicit transition (P3). Legacy manifests declared exits freely, so
		// the rule is a warning for one release (see compat.go).
		for _, msg := range finalStageExits(mod) {
			*warnings = append(*warnings, fmt.Sprintf("[%s] models[%d] (%s): %s", RuleFinalStageOutgoing, mi, mod.Key, msg)) // warning-only in both modes
		}
		// Record presentation vocabulary (display_for, card_role, title_field,
		// subtitle_field): references must resolve against the model's columns.
		errs = append(errs, validateRecordPresentation(mi, mod, ownCols)...)
		// Guided document create flow (document_forms): types, fields and lines.
		errs = append(errs, validateDocumentForms(fmt.Sprintf("models[%d].document_forms", mi), mod.DocumentForms, ownCols, colsByModel)...)
		// Row-locking strategy (guards): only ""/"row" are understood.
		if mod.Locking != "" && mod.Locking != "row" {
			errs = append(errs, fmt.Sprintf("models[%d].locking %q is not one of \"\"|\"row\"", mi, mod.Locking))
		}
		// Append-only ledger: a stage is a mutation, so the two cannot coexist.
		if mod.AppendOnly && (mod.StageField != "" || len(mod.Stages) > 0 || len(mod.Transitions) > 0 || len(mod.OnTransition) > 0) {
			errs = append(errs, fmt.Sprintf("models[%d]: append_only cannot be combined with a stage machine (stage_field/stages/transitions/on_transition)", mi))
		}
		errs = append(errs, validateModelView(mi, mod)...)
		errs = append(errs, validateModelView(mi, mod)...)
		// Row conditions (update/delete gates): shape, operators and that every
		// leaf reads a column of the model (or a kernel-owned standard column).
		if mod.RowConditions != nil {
			known := map[string]struct{}{"id": {}, "organization_id": {}, "created_at": {}, "updated_at": {}, "deleted_at": {}, "created_by_id": {}, "updated_by_id": {}, "deleted_by_id": {}}
			for c := range ownCols {
				known[c] = struct{}{}
			}
			errs = append(errs, mod.RowConditions.Validate(fmt.Sprintf("models[%d].row_conditions", mi), known)...)
			if mod.AppendOnly {
				errs = append(errs, fmt.Sprintf("models[%d].row_conditions is meaningless with append_only (the model is never updated or deleted)", mi))
			}
		}
		// Audit-column standard: a declared standard column must carry the
		// standard type (the kernel adds the missing ones itself). A clash
		// (e.g. deleted_at as text) would make the kernel's soft-delete and
		// actor stamping write the wrong type, so it is flagged — as a warning
		// first (compat window), an error for manifests being published.
		for _, c := range mod.Columns {
			if msg := auditColumnTypeProblem(c.Name, c.Type); msg != "" {
				tolerate(RuleAuditColumnType, fmt.Sprintf("models[%d] (%s): column %q %s", mi, mod.Key, c.Name, msg))
			}
		}
		// Cross-record rules (see CrossRule): shape per kind, columns declared.
		for ri, r := range mod.Rules {
			if r.Kind == "unique" {
				if err := ValidateUniqueRule(r.ErrorKey, r.Columns, r.Field, r.Where, r.Ref, r.Parent, r.Require, r.Sum, r.Max, r.OnMissingParent, r.Enforce, ownCols); err != nil {
					errs = append(errs, fmt.Sprintf("models[%d].rules[%d]: %v", mi, ri, err))
				}
			} else if err := ValidateCrossRule(r.Kind, r.ErrorKey, r.Ref, r.Parent, r.Require, r.Sum, r.Max, r.Where, ownCols); err != nil {
				errs = append(errs, fmt.Sprintf("models[%d].rules[%d]: %v", mi, ri, err))
			} else if err := ValidateOnMissingParent(r.OnMissingParent); err != nil {
				errs = append(errs, fmt.Sprintf("models[%d].rules[%d]: %v", mi, ri, err))
			} else if err := ValidateCrossRuleEnforce(r.Kind, r.Enforce); err != nil {
				errs = append(errs, fmt.Sprintf("models[%d].rules[%d]: %v", mi, ri, err))
			}
		}
		// Folio sequences: unique keys, scope enum, a well-formed format with
		// exactly one {seq}/{seq:0N} placeholder.
		seqKeys := make(map[string]struct{}, len(mod.Sequences))
		for si, sq := range mod.Sequences {
			where := fmt.Sprintf("models[%d].sequences[%d]", mi, si)
			if strings.TrimSpace(sq.Key) == "" {
				errs = append(errs, fmt.Sprintf("%s.key is empty", where))
			} else if _, dup := seqKeys[sq.Key]; dup {
				errs = append(errs, fmt.Sprintf("%s.key %q is duplicated on the model", where, sq.Key))
			} else {
				seqKeys[sq.Key] = struct{}{}
			}
			if sq.Scope != "" && sq.Scope != "org" && sq.Scope != "branch" && sq.Scope != "column" {
				errs = append(errs, fmt.Sprintf("%s.scope %q is not one of \"\"|\"org\"|\"branch\"|\"column\"", where, sq.Scope))
			}
			stageSet := map[string]struct{}{}
			for _, st := range mod.Stages {
				stageSet[st.Key] = struct{}{}
			}
			for _, msg := range ValidateSequenceShape(sq.Scope, sq.ScopeColumn, sq.Period, sq.AssignOn, sq.Format, ownCols, stageSet) {
				errs = append(errs, fmt.Sprintf("%s.%s", where, msg))
			}
			if err := validateSequenceFormat(sq.Format); err != nil {
				errs = append(errs, fmt.Sprintf("%s.format %q: %v", where, sq.Format, err))
			}
		}
		errs = append(errs, validateSnapshots(mi, mod, ownCols)...)
		errs = append(errs, validateReasonRequired(&m, mi, mod)...)
		// Static-option cascade guards + declarative Constraints on model columns.
		for ci, c := range mod.Columns {
			if c.Sequence != "" {
				if _, ok := seqKeys[c.Sequence]; !ok {
					errs = append(errs, fmt.Sprintf("models[%d].columns[%d].sequence %q is not a declared sequence key on the model", mi, ci, c.Sequence))
				}
			}
			if c.Grant != nil {
				errs = append(errs, validateGrant(fmt.Sprintf("models[%d].columns[%d].grant", mi, ci), c.Grant, mod, ownCols)...)
			}
			for cci, con := range c.Constraints {
				cw := fmt.Sprintf("models[%d].columns[%d].constraints[%d]", mi, ci, cci)
				if strings.TrimSpace(con.Expr) == "" {
					errs = append(errs, fmt.Sprintf("%s.expr is empty", cw))
				} else if err := validateConstraintExpr(con.Expr, ownCols); err != nil {
					errs = append(errs, fmt.Sprintf("%s.expr %q: %v", cw, con.Expr, err))
				}
				if strings.TrimSpace(con.ErrorKey) == "" {
					errs = append(errs, fmt.Sprintf("%s.error_key is empty", cw))
				}
				errs = append(errs, validateConstraintApproval(cw, con)...)
			}
			cwhere := fmt.Sprintf("models[%d].columns[%d]", mi, ci)
			errs = append(errs, validateReadPermission(&m, cwhere, c.ReadPermission)...)
			errs = append(errs, validateColumnPermission(&m, cwhere, "write_permission", c.WritePermission)...)
			if c.ShowInTable {
				switch c.Name {
				case "id", "created_at", "updated_at":
				default:
					errs = append(errs, fmt.Sprintf("%s.show_in_table is only valid on a kernel-managed column (id|created_at|updated_at); %q already shows in the table unless visibility hides it", cwhere, c.Name))
				}
				if c.Visibility == "modal" || c.Visibility == "list" {
					errs = append(errs, fmt.Sprintf("%s.show_in_table conflicts with visibility %q (the column would never reach the table)", cwhere, c.Visibility))
				}
			}
			if c.WritePermission != "" && c.Protected {
				errs = append(errs, fmt.Sprintf("%s.write_permission conflicts with protected (a protected column is writable by nobody through generic writes)", cwhere))
			}
			if c.WritePermission != "" && c.Generated != "" {
				errs = append(errs, fmt.Sprintf("%s.write_permission is meaningless on a generated column (never writable)", cwhere))
			}
			errs = append(errs, validateOptionFilter(cwhere, c.OptionFilter)...)
			errs = append(errs, validateOptionFitment(cwhere, c, mod, &m, ownCols, colsByModel, warnings)...)
			errs = append(errs, validateExtraColumns(cwhere, c.Options.Dynamic, colsByModel[c.Options.Dynamic.sourceOrEmpty()])...)
			if c.Options.Len() == 0 {
				continue
			}
			where := fmt.Sprintf("models[%d].columns[%d]", mi, ci)
			errs = append(errs, validateOptionWhen(where, c.DependsOn, c.Options.Static)...)
		}
		summaryKeys := map[string]struct{}{}
		for ri, rel := range mod.Relations {
			where := fmt.Sprintf("models[%d].relations[%d]", mi, ri)
			switch rel.Kind {
			case "one_to_many", "many_to_many":
				// known
			default:
				errs = append(errs, fmt.Sprintf("%s.kind %q is not one of one_to_many|many_to_many", where, rel.Kind))
			}
			if rel.Name == "" {
				errs = append(errs, fmt.Sprintf("%s.name is empty", where))
			}
			if rel.Through == "" {
				errs = append(errs, fmt.Sprintf("%s.through is empty", where))
			}
			if rel.ForeignKey == "" {
				errs = append(errs, fmt.Sprintf("%s.foreign_key is empty", where))
			}
			errs = append(errs, validateInlineRelation(where, rel, colsByModel, requiredAddons)...)
			errs = append(errs, validateRelationSummary(&m, where, rel, ownCols, summaryKeys, colsByModel, warnings)...)
			// Tier-1 rollups: target must be a column on the PARENT (this
			// model); from (if present) must be a column on the CHILD
			// (relation.Through); fn must be in the enum; exactly one of
			// from/expr (count may omit both); expr must pass the strict
			// arithmetic allowlist against the CHILD's columns.
			childCols := colsByModel[rel.Through]
			for ki, rl := range rel.Rollups {
				rw := fmt.Sprintf("%s.rollups[%d]", where, ki)
				errs = append(errs, validateRollupSpec(rw, rl, ownCols, childCols)...)
			}
		}
	}

	if m.Contributions != nil {
		// Named blocks: validate the definitions and expand every ref FIRST;
		// dashboard widgets and pages are then validated on the expansion,
		// i.e. on exactly what the host serves.
		expanded, blockErrs := validateBlockRefs(&m)
		errs = append(errs, blockErrs...)
		errs = append(errs, validateDashboard(expanded)...)
		errs = append(errs, validateGuides(&m)...)
		errs = append(errs, validateNavViewTypes(&m)...)
		errs = append(errs, validatePages(expanded)...)
		errs = append(errs, validateDocuments(&m, colsByModel)...)
		errs = append(errs, validatePublicRoutes(&m)...)
		errs = append(errs, validateAPIRoutes(&m)...)
		errs = append(errs, validateConditions(&m)...)
		errs = append(errs, validateRoutes(&m)...)
		errs = append(errs, validateRules(&m, colsByModel)...)
		// contributions.config: exactly one target (model XOR url); a model
		// target must reference one of the addon's own models.
		if cfg := m.Contributions.Config; cfg != nil {
			switch {
			case cfg.Model == "" && cfg.URL == "":
				errs = append(errs, "contributions.config: one of model or url is required")
			case cfg.Model != "" && cfg.URL != "":
				errs = append(errs, "contributions.config: model and url are mutually exclusive")
			case cfg.Model != "":
				if _, ok := colsByModel[cfg.Model]; !ok {
					errs = append(errs, fmt.Sprintf("contributions.config.model %q is not a model of this addon", cfg.Model))
				}
			}
		}
	}

	// Guided setup flows, health probe and setting visibility (setup.go).
	errs = append(errs, validateSetup(&m)...)

	// Addon-level pipeline-runtime primitives (connectors / schedules / webhooks).
	errs = append(errs, validatePipelineRuntime(&m)...)
	// Connector setup blocks (webhook_url / instructions / action).
	errs = append(errs, validateFormBlocks(&m)...)
	// Per-user desktop agents (distinct from edge_devices hardware pairing).
	errs = append(errs, validateDesktopClients(&m)...)

	// Published option catalogs (provides_options[]).
	errs = append(errs, validateProvidesOptions(&m, colsByModel)...)
	// Picker presentation (models[].option_display) and contributed metrics
	// (option_metrics[]).
	errs = append(errs, validateOptionDisplays(&m, colsByModel)...)
	errs = append(errs, validateOptionMetrics(&m, colsByModel)...)
	// Provided capability contracts + capability-typed handlers.
	errs = append(errs, validateCapabilities(&m)...)
	// Federated pages, declarative views and detail panels (ui_validate.go).
	errs = append(errs, validateUI(&m, colsByModel)...)
	// Item-master primitives: 1:1 extension tables, searchable columns and
	// normalized search keys (extends_validate.go).
	errs = append(errs, validateExtends(&m, rls)...)
	errs = append(errs, validateSearchable(&m)...)
	errs = append(errs, validateSearchKeys(&m)...)
	errs = append(errs, validateDerivedReadPermissions(&m)...)
	errs = append(errs, validateAttributeClasses(&m)...)
	// Declared organizational scope (scope_validate.go, RFC 0006).
	errs = append(errs, validateScope(&m)...)
	errs = append(errs, validateSharedDatasets(&m)...)

	modelByKey := make(map[string]Model, len(m.Models))
	for _, mod := range m.Models {
		modelByKey[mod.Key] = mod
	}

	if m.Contributions != nil {
		for ai, a := range m.Contributions.Actions {
			// One declaration: when the target model has a stage machine, every
			// requires_state value must be one of its stages. A model without
			// stages keeps free-form requires_state (status/state fallback).
			if len(a.RequiresState) > 0 {
				if mod, ok := modelByKey[a.TargetModel]; ok && len(mod.Stages) > 0 {
					known := make(map[string]struct{}, len(mod.Stages))
					for _, st := range mod.Stages {
						known[st.Key] = struct{}{}
					}
					for _, s := range a.RequiresState {
						if _, ok := known[s]; !ok {
							tolerate(RuleRequiresStateInStages, fmt.Sprintf("contributions.actions[%d].requires_state %q is not a stage of model %q", ai, s, a.TargetModel))
						}
					}
				}
			}
			if a.SupervisorPolicy != "" && !supervisorPolicyRe.MatchString(a.SupervisorPolicy) {
				errs = append(errs, fmt.Sprintf("contributions.actions[%d].supervisor_policy %q must match ^[a-z][a-z0-9_]*$", ai, a.SupervisorPolicy))
			}
			if a.Ingest {
				errs = append(errs, validateActionIngest(ai, a)...)
			}
			if a.StageAuthority != nil {
				errs = append(errs, validateStageAuthority(ai, a, modelByKey)...)
			}
			if a.Idempotency != nil && strings.TrimSpace(a.Idempotency.KeyField) == "" {
				errs = append(errs, fmt.Sprintf("contributions.actions[%d].idempotency requires a non-empty key_field", ai))
			}
			// Supervised actions: roles non-empty; `when` (optional) is a guard
			// predicate over the target model's columns ∪ the action's own
			// field keys (the merged record ∪ payload environment it is
			// evaluated against at dispatch).
			if a.Approval != nil {
				aw := fmt.Sprintf("contributions.actions[%d].approval", ai)
				errs = append(errs, validateApprovalPolicy(aw, a.Approval)...)
				if strings.TrimSpace(a.Approval.When) != "" {
					env := map[string]struct{}{}
					for k := range colsByModel[a.TargetModel] {
						env[k] = struct{}{}
					}
					for k := range extensionReadableColumns(&m)[a.TargetModel] {
						env[k] = struct{}{}
					}
					for _, f := range a.Fields {
						env[f.Key] = struct{}{}
					}
					for _, st := range a.Steps {
						for _, f := range st.Fields {
							env[f.Key] = struct{}{}
						}
					}
					// A target model this manifest does not own (an extension or a
					// cross-addon action) has no column index here: fall back to a
					// syntax-only check so a legitimate foreign column is not refused.
					if _, own := colsByModel[a.TargetModel]; !own {
						env = nil
					}
					if err := validateConstraintExpr(a.Approval.When, env); err != nil {
						errs = append(errs, fmt.Sprintf("%s.when %q: %v", aw, a.Approval.When, err))
					}
				}
			}
			// Wizard steps: a step needs a title and at least one field, and a
			// wizard replaces the flat form (steps ⊕ fields is ambiguous).
			if len(a.Steps) > 0 && len(a.Fields) > 0 {
				errs = append(errs, fmt.Sprintf("contributions.actions[%d] declares both steps and fields — a wizard replaces the flat form, declare one or the other", ai))
			}
			for si, st := range a.Steps {
				sw := fmt.Sprintf("contributions.actions[%d].steps[%d]", ai, si)
				if strings.TrimSpace(st.Title) == "" {
					errs = append(errs, fmt.Sprintf("%s.title is empty", sw))
				}
				if len(st.Fields) == 0 {
					errs = append(errs, fmt.Sprintf("%s.fields is empty (a wizard page must render something)", sw))
				}
			}
			for fi, f := range a.Fields {
				// Static-option cascade guards on action fields and their
				// nested item_fields (line-items cells).
				fw := fmt.Sprintf("contributions.actions[%d].fields[%d]", ai, fi)
				errs = append(errs, validateActionFieldPickerMeta(fw, f, colsByModel)...)
				if f.Options.Len() > 0 {
					errs = append(errs, validateOptionWhen(fw, f.DependsOn, f.Options.Static)...)
				}
				for ii, it := range f.ItemFields {
					if it.Options.Len() == 0 {
						continue
					}
					iw := fmt.Sprintf("%s.item_fields[%d]", fw, ii)
					errs = append(errs, validateOptionWhen(iw, it.DependsOn, it.Options.Static)...)
				}
				if f.Balance == nil {
					continue
				}
				where := fmt.Sprintf("contributions.actions[%d].fields[%d]", ai, fi)
				if len(f.ItemFields) == 0 {
					errs = append(errs, fmt.Sprintf("%s declares a balance rule but has no item_fields (balance only applies to a line-items array field)", where))
					continue
				}
				cols := map[string]struct{}{}
				for _, it := range f.ItemFields {
					cols[it.Key] = struct{}{}
				}
				if f.Balance.DebitColumn == "" || f.Balance.CreditColumn == "" {
					errs = append(errs, fmt.Sprintf("%s.balance requires both debit_column and credit_column", where))
				}
				if f.Balance.DebitColumn != "" {
					if _, ok := cols[f.Balance.DebitColumn]; !ok {
						errs = append(errs, fmt.Sprintf("%s.balance.debit_column %q is not one of the field's item_fields", where, f.Balance.DebitColumn))
					}
				}
				if f.Balance.CreditColumn != "" {
					if _, ok := cols[f.Balance.CreditColumn]; !ok {
						errs = append(errs, fmt.Sprintf("%s.balance.credit_column %q is not one of the field's item_fields", where, f.Balance.CreditColumn))
					}
				}
			}
		}
	}

	// Hub-primitives contract (RFC-01/02/04/06/08): webhook + set_fields action
	// handlers, confirm_typed, ingest sinks, $now tokens / links on dashboard
	// widgets. Its two tolerated rules (webhook_action_signing,
	// rbac_permission_resolves) are warning-only in both modes for their first
	// minor (compat.go: warnOnlyWindow).
	warnOnly := func(rule, msg string) {
		if _, ok := warnOnlyWindow[rule]; !ok {
			tolerate(rule, msg)
			return
		}
		*warnings = append(*warnings, fmt.Sprintf("[%s] %s", rule, msg))
	}
	errs = append(errs, validateHubActions(&m, warnOnly)...)
	errs = append(errs, validateIngest(&m, rls)...)
	errs = append(errs, validateFeeds(&m)...)
	errs = append(errs, validateDashboardHub(&m)...)
	errs = append(errs, validateEvents(&m, warnOnly)...)
	validateRBACPermissionResolves(&m, warnOnly)
	validateSlotsAndPrivate(&m, warnOnly)
	validateNotificationKeys(&m, warnOnly)
	errs = append(errs, validateNavAnchors(&m, func(msg string) { *warnings = append(*warnings, msg) })...)
	*warnings = append(*warnings, contractConformanceWarnings(m.Contracts)...)
	*warnings = append(*warnings, scopeLegacyWarnings(&m)...)
	*warnings = append(*warnings, dashboardParamsWarnings(&m)...)
	errs = append(errs, validateLoom(&m, warnOnly)...)
	*warnings = append(*warnings, RoleMissingWarnings(m.RoleFacts())...)
	roleErrs, roleWarns := CheckRoles(m.RoleFacts(), opts.RoleCatalog)
	errs = append(errs, roleErrs...)
	*warnings = append(*warnings, roleWarns...)
	*warnings = append(*warnings, UnknownCapabilityWarnings(m.CapabilityUses(), m.DeclaredContracts(), opts.CapabilityCatalog)...)

	if len(errs) > 0 {
		return fmt.Errorf("v3: manifest validation failed:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}

// Parse runs Validate and, on success, returns the typed manifest.
func Parse(raw []byte) (*Manifest, error) {
	if err := Validate(raw); err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("v3: decode: %w", err)
	}
	return &m, nil
}

// addonKeyRe is the shape an addon key must have to be referenced by a
// contribution condition — the same lowercase snake/kebab vocabulary the hub
// enforces on publish.
var addonKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// validateConditions checks every contribution-level `condition` block: a
// declared condition must carry a predicate (an empty object is an authoring
// mistake, not a no-op) and its addon_installed key must look like an addon
// key. A condition may reference an addon this manifest does NOT declare in
// compatibility.requires — that is the whole point: it is a SOFT dependency
// resolved per organization at serve time.
func validateConditions(m *Manifest) []string {
	var errs []string
	// A connector gate may only name a connector this manifest declares: the
	// host resolves connection state from the addon's own integration rows, so
	// a foreign key would gate on something that can never become connected.
	declaredConnectors := make(map[string]struct{}, len(m.Connectors))
	for _, c := range m.Connectors {
		declaredConnectors[strings.TrimSpace(c.Key)] = struct{}{}
	}
	check := func(where string, c *Condition) {
		if c == nil {
			return
		}
		key := strings.TrimSpace(c.AddonInstalled)
		conn := strings.TrimSpace(c.ConnectorConnected)
		row := c.Row()
		if key == "" && conn == "" && row == nil {
			errs = append(errs, fmt.Sprintf("%s.condition declares no predicate (set addon_installed, connector_connected or field)", where))
			return
		}
		if key != "" && !addonKeyRe.MatchString(key) {
			errs = append(errs, fmt.Sprintf("%s.condition.addon_installed %q is not a valid addon key", where, key))
		}
		if conn != "" {
			if _, ok := declaredConnectors[conn]; !ok {
				errs = append(errs, fmt.Sprintf("%s.condition.connector_connected %q is not a connector declared by this addon", where, conn))
			}
		}
		errs = append(errs, row.Validate(where+".condition", nil)...)
		switch strings.TrimSpace(c.Unmet) {
		case "", UnmetHide, UnmetDisable:
		default:
			errs = append(errs, fmt.Sprintf("%s.condition.unmet %q is not one of hide|disable", where, c.Unmet))
		}
		// "disable" is a UI affordance: the host still serves the contribution
		// and the SDK renders it inert with a reason. A record-only condition
		// has no org-level predicate to report a reason for.
		if strings.TrimSpace(c.Unmet) == UnmetDisable && key == "" && conn == "" {
			errs = append(errs, fmt.Sprintf("%s.condition.unmet %q needs an org-level predicate (addon_installed or connector_connected)", where, UnmetDisable))
		}
	}
	var walkNav func(items []NavItem, where string)
	walkNav = func(items []NavItem, where string) {
		for i, it := range items {
			w := fmt.Sprintf("%s[%d]", where, i)
			check(w, it.Condition)
			if len(it.Items) > 0 {
				walkNav(it.Items, w+".items")
			}
		}
	}
	for gi, g := range m.Contributions.Navigation {
		w := fmt.Sprintf("contributions.navigation[%d]", gi)
		check(w, g.Condition)
		walkNav(g.Items, w+".items")
	}
	for i, a := range m.Contributions.Actions {
		check(fmt.Sprintf("contributions.actions[%d]", i), a.Condition)
	}
	for i, s := range m.Contributions.Slots {
		check(fmt.Sprintf("contributions.slots[%d]", i), s.Condition)
	}
	for i, w := range m.Contributions.Dashboard {
		check(fmt.Sprintf("contributions.dashboard[%d]", i), w.Condition)
	}
	for i, r := range m.Contributions.Routes {
		check(fmt.Sprintf("contributions.routes[%d]", i), r.Condition)
	}
	return errs
}

// validateRoutes enforces the invariants of contributions.routes[] the JSON
// schema cannot express: domain and handler are present, and no two routes of
// the SAME domain declare the same match at the same priority — that pair would
// make the winner depend on declaration order within one manifest, which is
// exactly the ambiguity the priority field exists to remove.
func validateRoutes(m *Manifest) []string {
	var errs []string
	seen := make(map[string]int, len(m.Contributions.Routes))
	for i, r := range m.Contributions.Routes {
		where := fmt.Sprintf("contributions.routes[%d]", i)
		if strings.TrimSpace(r.Domain) == "" {
			errs = append(errs, where+".domain is empty")
		}
		if strings.TrimSpace(r.Handler) == "" {
			errs = append(errs, where+".handler is empty")
		}
		keys := make([]string, 0, len(r.Match))
		for k, v := range r.Match {
			if strings.TrimSpace(k) == "" {
				errs = append(errs, where+".match has an empty attribute name")
				continue
			}
			keys = append(keys, k+"="+v)
		}
		sort.Strings(keys)
		sig := fmt.Sprintf("%s|%d|%s", r.Domain, r.Priority, strings.Join(keys, ","))
		if prev, dup := seen[sig]; dup {
			errs = append(errs, fmt.Sprintf("%s duplicates the match of contributions.routes[%d] at the same priority (%d) — give one of them a higher priority", where, prev, r.Priority))
			continue
		}
		seen[sig] = i
	}
	return errs
}

// permissionActionRe is a data-gate action: a builtin (index/show/create/
// update/delete/export/import) or a custom action key.
var permissionActionRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// PermissionKeyRe is the shape of a dotted permission key — the same pattern
// the schema enforces on rbac.permissions[].key and columns[].read_permission
// ("inventory.product.view_cost").
var PermissionKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_:]*)+$`)

// validateReadPermission checks a column's read_permission: a dotted permission
// key, and — when it lives under THIS addon's own prefix — one declared in
// rbac.permissions, so a typo cannot hide the column from every role. A key of
// another addon or of the host is only shape-checked: it is resolved by the
// permission service at runtime.
func validateReadPermission(m *Manifest, where, perm string) []string {
	return validateColumnPermission(m, where, "read_permission", perm)
}

// validateColumnPermission is the shared body of validateReadPermission and the
// write_permission check: field names the key in messages.
func validateColumnPermission(m *Manifest, where, field, perm string) []string {
	if perm == "" {
		return nil
	}
	if !PermissionKeyRe.MatchString(perm) {
		return []string{fmt.Sprintf("%s.%s %q is not a valid permission key (want e.g. \"<addon>.<resource>.<action>\")", where, field, perm)}
	}
	own := m.Metadata.Key
	if own == "" || !strings.HasPrefix(perm, own+".") {
		return nil
	}
	if m.RBAC != nil {
		for _, p := range m.RBAC.Permissions {
			if p.Key == perm {
				return nil
			}
		}
	}
	return []string{fmt.Sprintf("%s.%s %q is not declared in rbac.permissions", where, field, perm)}
}

// validatePermissionModels checks rbac.permissions[].models: every entry names
// a model and at least one action. A bare model, or one qualified with THIS
// addon's key, must exist in the manifest; a model qualified with another
// addon's key is a cross-addon grant the host resolves against that addon at
// runtime (it may not be installed yet), so only its shape is checked.
func validatePermissionModels(m *Manifest) []string {
	if m.RBAC == nil {
		return nil
	}
	own := map[string]struct{}{}
	for _, mod := range m.Models {
		own[mod.Key] = struct{}{}
		if mod.Table != "" {
			own[mod.Table] = struct{}{}
		}
	}
	var errs []string
	for pi, p := range m.RBAC.Permissions {
		for mi, pm := range p.Models {
			where := fmt.Sprintf("rbac.permissions[%d] (%s).models[%d]", pi, p.Key, mi)
			model := strings.TrimSpace(pm.Model)
			if model == "" {
				errs = append(errs, where+".model is empty")
				continue
			}
			addon, name := "", model
			if i := strings.Index(model, "."); i >= 0 {
				addon, name = model[:i], model[i+1:]
				if addon == "" || name == "" {
					errs = append(errs, fmt.Sprintf("%s.model %q must be \"Model\" or \"addon.Model\"", where, model))
					continue
				}
			}
			if addon == "" || addon == m.Metadata.Key {
				if _, ok := own[name]; !ok {
					errs = append(errs, fmt.Sprintf("%s.model %q is not a model of this addon (qualify it as \"<addon>.<Model>\" for a cross-addon grant)", where, model))
				}
			}
			if len(pm.Actions) == 0 {
				errs = append(errs, where+".actions is empty")
			}
			for _, a := range pm.Actions {
				if !permissionActionRe.MatchString(a) {
					errs = append(errs, fmt.Sprintf("%s.actions: %q is not a valid action key", where, a))
				}
			}
		}
	}
	return errs
}

// ValidateCrossRule checks one cross-record rule's shape. ownCols are the
// owning model's declared columns; the parent's columns are not visible here
// (a bad parent column surfaces at first evaluation as an invalid-input error).
// Shared by the v3 and legacy validators so both surfaces reject identically.
func ValidateCrossRule(kind, errorKey, ref, parent string, require map[string]any, sum, max string, where map[string]any, ownCols map[string]struct{}) error {
	if strings.TrimSpace(errorKey) == "" {
		return fmt.Errorf("error_key required")
	}
	if strings.TrimSpace(parent) == "" {
		return fmt.Errorf("parent required")
	}
	if _, ok := ownCols[ref]; !ok {
		return fmt.Errorf("ref %q is not a declared column", ref)
	}
	for _, m := range []map[string]any{require, where} {
		for col := range m {
			if !crossIdentRe.MatchString(col) {
				return fmt.Errorf("column %q is not a valid identifier", col)
			}
		}
	}
	switch kind {
	case "ref_state":
		if len(require) == 0 {
			return fmt.Errorf("ref_state requires a non-empty require")
		}
		if sum != "" || max != "" || len(where) > 0 {
			return fmt.Errorf("ref_state does not accept sum/max/where")
		}
	case "sum_lte":
		if _, ok := ownCols[sum]; !ok {
			return fmt.Errorf("sum %q is not a declared column", sum)
		}
		if !crossIdentRe.MatchString(max) {
			return fmt.Errorf("max %q is not a valid identifier", max)
		}
		if len(require) > 0 {
			return fmt.Errorf("sum_lte does not accept require")
		}
		for col := range where {
			if _, ok := ownCols[col]; !ok {
				return fmt.Errorf("where column %q is not a declared column", col)
			}
		}
	default:
		return fmt.Errorf("kind %q is not one of ref_state|sum_lte|unique", kind)
	}
	return nil
}

// ValidateUniqueRule checks a unique rule's shape: a non-empty error_key,
// declared and distinct Columns, a Field among them, Where over declared
// columns, and none of the parent-rule fields. Shared by the v3 and legacy
// validators so both surfaces reject identically.
func ValidateUniqueRule(errorKey string, columns []string, field string, where map[string]any, ref, parent string, require map[string]any, sum, max, onMissingParent, enforce string, ownCols map[string]struct{}) error {
	if strings.TrimSpace(errorKey) == "" {
		return fmt.Errorf("error_key required")
	}
	if len(columns) == 0 {
		return fmt.Errorf("unique requires a non-empty columns")
	}
	seen := make(map[string]struct{}, len(columns))
	for _, c := range columns {
		if _, ok := ownCols[c]; !ok {
			return fmt.Errorf("columns: %q is not a declared column", c)
		}
		if _, dup := seen[c]; dup {
			return fmt.Errorf("columns: %q is listed twice", c)
		}
		seen[c] = struct{}{}
	}
	if _, ok := seen[field]; field != "" && !ok {
		return fmt.Errorf("field %q is not one of columns", field)
	}
	for col := range where {
		if _, ok := ownCols[col]; !ok {
			return fmt.Errorf("where column %q is not a declared column", col)
		}
	}
	if ref != "" || parent != "" || len(require) > 0 || sum != "" || max != "" || onMissingParent != "" || enforce != "" {
		return fmt.Errorf("unique does not accept ref/parent/require/sum/max/on_missing_parent/enforce")
	}
	return nil
}

// ValidateOnMissingParent checks a cross-record rule's on_missing_parent value.
func ValidateOnMissingParent(v string) error {
	switch v {
	case "", "reject", "skip":
		return nil
	}
	return fmt.Errorf("on_missing_parent %q is not one of reject|skip", v)
}

// ValidateCrossRuleEnforce checks a cross-record rule's enforce value: empty
// (default) or "always", and "always" only on ref_state (a sum_lte cap is
// already re-checked whenever its inputs change).
func ValidateCrossRuleEnforce(kind, v string) error {
	switch v {
	case "":
		return nil
	case "always":
		if kind != "ref_state" {
			return fmt.Errorf("enforce \"always\" is only valid on ref_state, not %q", kind)
		}
		return nil
	}
	return fmt.Errorf("enforce %q is not one of always", v)
}

var crossIdentRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// validateCapabilities enforces provides_capabilities[] (unique well-formed
// keys, a wasm/native handler of this addon, sound input mappings) and every
// handler.type "capability" on actions/tools/subscriptions (a well-formed key
// and, for a well-known contract, input keys that are contract fields).
func validateCapabilities(m *Manifest) []string {
	var errs []string
	seen := map[string]struct{}{}
	for i, pc := range m.ProvidesCapabilities {
		w := fmt.Sprintf("provides_capabilities[%d]", i)
		if !capability.ValidKey(pc.Key) {
			errs = append(errs, fmt.Sprintf("%s.key %q must be a dotted lowercase capability key (e.g. messaging.whatsapp.send)", w, pc.Key))
		}
		if _, dup := seen[pc.Key]; dup {
			errs = append(errs, fmt.Sprintf("%s.key %q is duplicated", w, pc.Key))
		}
		seen[pc.Key] = struct{}{}
		switch pc.Handler.Type {
		case "wasm":
			if strings.TrimSpace(pc.Handler.Function) == "" {
				errs = append(errs, fmt.Sprintf("%s.handler.function is required when type=wasm", w))
			}
		case "native":
			if strings.TrimSpace(pc.Handler.Operation) == "" {
				errs = append(errs, fmt.Sprintf("%s.handler.operation is required when type=native", w))
			}
		default:
			errs = append(errs, fmt.Sprintf("%s.handler.type %q not allowed (want wasm|native)", w, pc.Handler.Type))
		}
		for _, e := range capability.ValidateInput(pc.Input, nil) {
			errs = append(errs, w+"."+e)
		}
		seenCountry := map[string]struct{}{}
		for j, cc := range pc.Countries {
			if !capability.ValidCountry(cc) {
				errs = append(errs, fmt.Sprintf("%s.countries[%d] %q must be an upper-case ISO 3166-1 alpha-2 code (e.g. MX)", w, j, cc))
			}
			if _, dup := seenCountry[cc]; dup {
				errs = append(errs, fmt.Sprintf("%s.countries[%d] %q is duplicated", w, j, cc))
			}
			seenCountry[cc] = struct{}{}
		}
		if c, known := capability.Lookup(pc.Key); known {
			for target, expr := range pc.Input {
				if f, ok := strings.CutPrefix(expr, "payload."); ok && !c.Has(f) {
					errs = append(errs, fmt.Sprintf("%s.input[%q] reads %q, which is not a field of capability %q", w, target, f, c.Key))
				}
			}
		}
	}
	for i, pc := range m.ProvidesCapabilities {
		errs = append(errs, serverDerivedPaymentInputs(fmt.Sprintf("provides_capabilities[%d]", i), pc.Key, pc.Input)...)
	}
	check := func(where string, h Handler) {
		if h.Type != "capability" {
			if h.Capability != "" || len(h.Input) > 0 {
				errs = append(errs, where+".handler: capability/input are only allowed when type=capability")
			}
			return
		}
		if !capability.ValidKey(h.Capability) {
			errs = append(errs, fmt.Sprintf("%s.handler.capability %q must be a dotted lowercase capability key", where, h.Capability))
		}
		if h.Function != "" || h.Operation != "" || h.Connector != "" || h.Export != "" || h.URL != "" {
			errs = append(errs, where+".handler: type=capability cannot declare function, operation, connector, export or url")
		}
		var contract *capability.Contract
		if c, known := capability.Lookup(h.Capability); known {
			contract = &c
		}
		for _, e := range capability.ValidateInput(h.Input, contract) {
			errs = append(errs, where+".handler."+e)
		}
		errs = append(errs, serverDerivedPaymentInputs(where+".handler", h.Capability, h.Input)...)
	}
	if m.Contributions != nil {
		for i, a := range m.Contributions.Actions {
			check(fmt.Sprintf("contributions.actions[%d]", i), a.Handler)
		}
		for i, t := range m.Contributions.Tools {
			check(fmt.Sprintf("contributions.tools[%d]", i), t.Handler)
		}
		for i, s := range m.Contributions.Subscriptions {
			check(fmt.Sprintf("contributions.subscriptions[%d]", i), s.Handler)
		}
	}
	return errs
}

// validateReasonRequired checks Model.reason_required (PER-4): it must demand
// something (delete and/or actions), every listed action must be declared with
// this model as its target, and min_length must be positive.
func validateReasonRequired(m *Manifest, mi int, mod Model) []string {
	rr := mod.ReasonRequired
	if rr == nil {
		return nil
	}
	where := fmt.Sprintf("models[%d].reason_required", mi)
	var errs []string
	if !rr.Delete && len(rr.Actions) == 0 {
		errs = append(errs, fmt.Sprintf("%s requires delete=true and/or a non-empty actions list", where))
	}
	if rr.MinLength < 0 {
		errs = append(errs, fmt.Sprintf("%s.min_length must be >= 1", where))
	}
	declared := map[string]struct{}{}
	if m.Contributions != nil {
		for _, a := range m.Contributions.Actions {
			if a.TargetModel == mod.Key {
				declared[a.Key] = struct{}{}
			}
		}
	}
	for _, k := range rr.Actions {
		if _, ok := declared[k]; !ok {
			errs = append(errs, fmt.Sprintf("%s.actions: %q is not an action targeting this model", where, k))
		}
	}
	return errs
}

// validateActionIngest checks the combinations an `ingest: true` action may not
// have: anything that needs a human (approval, supervisor PIN, typed
// confirmation) or has no record to act on (table / create placement).
func validateActionIngest(ai int, a Action) []string {
	var errs []string
	w := fmt.Sprintf("contributions.actions[%d].ingest", ai)
	if a.Approval != nil {
		errs = append(errs, w+" cannot be combined with approval (an inbound event cannot approve)")
	}
	if a.SupervisorPolicy != "" {
		errs = append(errs, w+" cannot be combined with supervisor_policy (an inbound event cannot hold a PIN)")
	}
	if a.ConfirmTyped != nil {
		errs = append(errs, w+" cannot be combined with confirm_typed (an inbound event cannot type a confirmation)")
	}
	if a.Placement == "table" || a.Placement == "create" {
		errs = append(errs, fmt.Sprintf("%s requires a record action (placement %q has no record)", w, a.Placement))
	}
	return errs
}

// validateStageAuthority checks an action's stage_authority block: the only
// authority is action_permission, every transition is a declared `from->to` of
// the target model's stage machine, and an inbound-event action cannot carry it
// (an event has no caller permission to be the authority).
func validateStageAuthority(ai int, a Action, models map[string]Model) []string {
	var errs []string
	w := fmt.Sprintf("contributions.actions[%d].stage_authority", ai)
	sa := a.StageAuthority
	if sa.Authority != StageAuthorityActionPermission {
		errs = append(errs, fmt.Sprintf("%s.authority %q must be %q", w, sa.Authority, StageAuthorityActionPermission))
	}
	if len(sa.Transitions) == 0 {
		errs = append(errs, w+".transitions must list at least one \"from->to\" pair")
	}
	if a.Ingest {
		errs = append(errs, w+" cannot be combined with ingest (an inbound event holds no action permission)")
	}
	mod, ok := models[a.TargetModel]
	if !ok {
		errs = append(errs, fmt.Sprintf("%s requires target_model to be a model of this manifest (got %q)", w, a.TargetModel))
		return errs
	}
	declared := make(map[string]struct{}, len(mod.Transitions))
	for _, t := range mod.Transitions {
		declared[t.From+"->"+t.To] = struct{}{}
	}
	for _, pair := range sa.Transitions {
		if _, ok := declared[pair]; !ok {
			errs = append(errs, fmt.Sprintf("%s.transitions %q is not a transition of model %q", w, pair, a.TargetModel))
		}
	}
	return errs
}

var supervisorPolicyRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// auditColumnTypeProblem reports why a column named like one of the kernel's
// standard audit columns has an unusable type, or "" when the name is not an
// audit column or the type is the expected one. created_at/updated_at/
// deleted_at must be timestamp or timestamptz; the *_by_id columns must be uuid.
func auditColumnTypeProblem(name, typ string) string {
	t := strings.ToLower(strings.TrimSpace(typ))
	switch name {
	case "created_at", "updated_at", "deleted_at":
		if t != "timestamp" && t != "timestamptz" && t != "timestamp with time zone" && t != "datetime" {
			return fmt.Sprintf("is a kernel audit column and must be timestamp or timestamptz, got %q (omit it to let the kernel add it)", typ)
		}
	case "created_by_id", "updated_by_id", "deleted_by_id":
		if t != "uuid" {
			return fmt.Sprintf("is a kernel audit column and must be uuid, got %q (omit it to let the kernel add it)", typ)
		}
	}
	return ""
}

// paymentServerDerived are payment inputs the host derives (marketplace
// routing and commission): mapping them from a payload would let whoever
// fills the payload (a buyer, a channel) set the platform's commission or
// the seller's account.
var paymentServerDerived = map[string]bool{"seller": true, "refund_application_fee": true}

func serverDerivedPaymentInputs(where, key string, input map[string]string) []string {
	if !strings.HasPrefix(key, "commerce.payments.") {
		return nil
	}
	var errs []string
	for target, src := range input {
		root := strings.SplitN(target, ".", 2)[0]
		if paymentServerDerived[root] && strings.HasPrefix(src, "payload.") {
			errs = append(errs, fmt.Sprintf("%s.input[%q] maps %s from %q: it is server-derived (marketplace configuration), never taken from a payload", where, target, root, src))
		}
	}
	sort.Strings(errs)
	return errs
}

// CardRoles is the closed set of Column.card_role values.
var CardRoles = map[string]struct{}{
	"title": {}, "subtitle": {}, "metric": {}, "status": {}, "hidden": {},
}

// ActionPriorities is the closed set of Action.priority values ("" = auto).
var ActionPriorities = map[string]struct{}{
	"primary": {}, "secondary": {}, "overflow": {},
}

// validateRecordPresentation checks the pure-UI record vocabulary of a model:
// display_for must name ANOTHER column of the model that carries a ref,
// card_role is a closed enum, and title_field / subtitle_field must name
// declared columns. Models that declare none of them are untouched.
func validateRecordPresentation(mi int, mod Model, ownCols map[string]struct{}) []string {
	var errs []string
	byName := make(map[string]Column, len(mod.Columns))
	for _, c := range mod.Columns {
		byName[c.Name] = c
	}
	for ci, c := range mod.Columns {
		where := fmt.Sprintf("models[%d].columns[%d]", mi, ci)
		if c.DisplayFor != "" {
			target, ok := byName[c.DisplayFor]
			switch {
			case c.DisplayFor == c.Name:
				errs = append(errs, fmt.Sprintf("%s.display_for %q cannot point at the column itself", where, c.DisplayFor))
			case !ok:
				errs = append(errs, fmt.Sprintf("%s.display_for %q is not a declared column of the model", where, c.DisplayFor))
			case target.Ref == "":
				errs = append(errs, fmt.Sprintf("%s.display_for %q must name a column that declares a ref (a relation)", where, c.DisplayFor))
			}
		}
		if c.CardRole != "" {
			if _, ok := CardRoles[c.CardRole]; !ok {
				errs = append(errs, fmt.Sprintf("%s.card_role %q is not one of title|subtitle|metric|status|hidden", where, c.CardRole))
			}
		}
	}
	for field, v := range map[string]string{"title_field": mod.TitleField, "subtitle_field": mod.SubtitleField} {
		if v == "" {
			continue
		}
		if _, ok := ownCols[v]; !ok {
			errs = append(errs, fmt.Sprintf("models[%d].%s %q is not a declared column of the model", mi, field, v))
		}
	}
	errs = append(errs, validateCurrencyField(mi, mod, byName)...)
	sort.Strings(errs)
	return errs
}

// validateCurrencyField checks Model.currency_field: when declared it must
// name a declared column of the model whose type is text, since it carries an
// ISO currency code. Models that do not declare it are untouched.
func validateCurrencyField(mi int, mod Model, byName map[string]Column) []string {
	if mod.CurrencyField == "" {
		return nil
	}
	col, ok := byName[mod.CurrencyField]
	switch {
	case !ok:
		return []string{fmt.Sprintf("models[%d].currency_field %q is not a declared column of the model", mi, mod.CurrencyField)}
	case !isTextColumnType(col.Type):
		return []string{fmt.Sprintf("models[%d].currency_field %q must be a text column (type %q)", mi, mod.CurrencyField, col.Type)}
	}
	return nil
}

// HostSlotCatalogOpsV1 is the closed catalog of slot kinds the Ops host
// publishes (`ops.host/v1`, documented in docs/spec/v3/slots.md). It is a
// KNOWN LIST only: the kernel carries no host code. A contributions.slots[]
// slot_kind outside this list and outside the manifest's own
// extension_points.slot_kinds is reported as the tolerated rule
// slot_kind_unknown (it may be published by another addon, which a single
// manifest cannot see).
var HostSlotCatalogOpsV1 = []string{
	"dashboard.widget",
	"record.panel",
	"record.action",
	"list.toolbar",
	"settings.section",
	"topbar.item",
	"page.header",
}

// validateSlotsAndPrivate runs the C1 rules that are warnings in both modes:
// slot_kind_unknown, private_frontend_integrity, private_explicit_capabilities.
// The hard checks on the new slot fields (timeout_ms range, fallback enum) are
// in the JSON schema.
func validateSlotsAndPrivate(m *Manifest, warn func(rule, msg string)) {
	if m.Contributions != nil && len(m.Contributions.Slots) > 0 {
		known := make(map[string]struct{}, len(HostSlotCatalogOpsV1))
		for _, k := range HostSlotCatalogOpsV1 {
			known[k] = struct{}{}
		}
		if m.ExtensionPoints != nil {
			for _, s := range m.ExtensionPoints.SlotKinds {
				// The schema requires the published name to be the fully
				// qualified '<addon_key>.<slot_name>'.
				known[s.Name] = struct{}{}
			}
		}
		for i, s := range m.Contributions.Slots {
			if _, ok := known[s.SlotKind]; !ok {
				warn(RuleSlotKindUnknown, fmt.Sprintf("contributions.slots[%d].slot_kind %q is not in the ops.host/v1 catalog nor published by this manifest's extension_points.slot_kinds; the host ignores a slot kind it does not publish", i, s.SlotKind))
			}
		}
	}

	if m.Metadata.Visibility != VisibilityPrivate {
		return
	}
	if m.Frontend != nil && strings.TrimSpace(m.Frontend.Integrity) == "" {
		warn(RulePrivateFrontendIntegrity, "a private addon with a frontend must declare frontend.integrity (SRI hash of the remote entry)")
	}
	if !hasExplicitCapabilities(m) && declaresWasmHandler(m) {
		warn(RulePrivateExplicitCapabilities, "a private addon with a wasm handler must declare capabilities[] explicitly (least privilege)")
	}
}

// declaresWasmHandler reports whether any handler of the manifest runs wasm.
func declaresWasmHandler(m *Manifest) bool {
	for _, mod := range m.Models {
		for _, h := range mod.OnTransition {
			if strings.HasPrefix(h.Do, "wasm:") {
				return true
			}
		}
		for _, f := range mod.Formulas {
			if f.Tier == 3 || strings.HasPrefix(f.Handler, "wasm:") {
				return true
			}
		}
	}
	for _, d := range m.EdgeDevices {
		for _, e := range d.Events {
			if strings.HasPrefix(e.Do, "wasm:") {
				return true
			}
		}
	}
	for _, pc := range m.ProvidesCapabilities {
		if pc.Handler.Type == "wasm" {
			return true
		}
	}
	for _, w := range m.Webhooks {
		if strings.HasPrefix(w.Do, "wasm:") {
			return true
		}
	}
	for _, s := range m.Schedules {
		if strings.HasPrefix(s.Do, "wasm:") {
			return true
		}
	}
	if m.Contributions == nil {
		return false
	}
	for _, r := range m.Contributions.API {
		if strings.HasPrefix(r.Do, "wasm:") {
			return true
		}
	}
	for _, a := range m.Contributions.Actions {
		if a.Handler.Type == "wasm" {
			return true
		}
	}
	for _, s := range m.Contributions.Subscriptions {
		if s.Handler.Type == "wasm" {
			return true
		}
	}
	for _, t := range m.Contributions.Tools {
		if t.Handler.Type == "wasm" {
			return true
		}
	}
	return false
}

// hasExplicitCapabilities reports whether the manifest declares at least one
// capability with a concrete target. A bare wildcard target ("*" or empty) is a
// blanket grant, not the least-privilege declaration the rule asks for.
func hasExplicitCapabilities(m *Manifest) bool {
	for _, c := range m.Capabilities {
		t := strings.TrimSpace(c.Target)
		if t != "" && t != "*" {
			return true
		}
	}
	return false
}

// finalStageExits reports the transitions that leave an is_final stage
// that is neither an approved move nor flagged `reopen: true`. A way out of a
// terminal stage must be explicit (P3: "is_final sin salidas salvo reopen").
func finalStageExits(mod Model) []string {
	final := map[string]struct{}{}
	for _, st := range mod.Stages {
		if st.IsFinal {
			final[st.Key] = struct{}{}
		}
	}
	var out []string
	for ti, t := range mod.Transitions {
		if _, ok := final[t.From]; ok && t.Approval == nil && !t.Reopen {
			out = append(out, fmt.Sprintf("transitions[%d] leaves the final stage %q (-> %q) without `reopen: true` or an approval block", ti, t.From, t.To))
		}
	}
	return out
}

// sequenceTokenRe matches every `{token}` of a folio format; the allowed set is
// seq (handled separately), the period date tokens and scope.
var sequenceTokenRe = regexp.MustCompile(`\{([a-z]+)(?::0\d+)?\}`)

// ValidateSequenceShape checks the P4 (sequences v2) fields of one sequence:
// scope/scope_column agreement, period enum, assign_on shape and stage, and the
// format tokens against period/scope. Messages are prefixed with the field
// name. Shared by the v3 and legacy validators (via the manifest package).
func ValidateSequenceShape(scope, scopeColumn, period, assignOn, format string, cols, stages map[string]struct{}) []string {
	var errs []string
	if scope == "column" {
		if scopeColumn == "" {
			errs = append(errs, "scope_column is required when scope is \"column\"")
		} else if _, ok := cols[scopeColumn]; !ok {
			errs = append(errs, fmt.Sprintf("scope_column %q is not a declared column on the model", scopeColumn))
		}
	} else if scopeColumn != "" {
		errs = append(errs, "scope_column is only valid with scope \"column\"")
	}
	rank := map[string]int{"": 0, "none": 0, "year": 1, "month": 2, "day": 3}
	pr, ok := rank[period]
	if !ok {
		errs = append(errs, fmt.Sprintf("period %q is not one of none|year|month|day", period))
	}
	if assignOn != "" && assignOn != "create" {
		stage, found := strings.CutPrefix(assignOn, "transition:")
		switch {
		case !found || stage == "":
			errs = append(errs, fmt.Sprintf("assign_on %q is not \"create\" or \"transition:<stage>\"", assignOn))
		default:
			if _, ok := stages[stage]; !ok {
				errs = append(errs, fmt.Sprintf("assign_on %q names a stage the model does not declare", assignOn))
			}
		}
	}
	for _, m := range sequenceTokenRe.FindAllStringSubmatch(format, -1) {
		switch m[1] {
		case "seq":
		case "yyyy", "yy":
			if ok && pr < 1 {
				errs = append(errs, fmt.Sprintf("format token {%s} needs period year|month|day", m[1]))
			}
		case "mm":
			if ok && pr < 2 {
				errs = append(errs, "format token {mm} needs period month|day")
			}
		case "dd":
			if ok && pr < 3 {
				errs = append(errs, "format token {dd} needs period day")
			}
		case "scope":
			if scope != "column" && scope != "branch" {
				errs = append(errs, "format token {scope} needs scope column|branch")
			}
		}
	}
	return errs
}

// ValidFormulaHandler reports whether h is a Tier-3 formula handler reference:
// "wasm:<export>" or "compiled:<fn>" (a Go export of a compiled-in module,
// dispatched through the same seam). The symbol alphabet matches the JSON
// schema pattern.
func ValidFormulaHandler(h string) bool {
	prefix, sym, found := strings.Cut(h, ":")
	if !found || (prefix != "wasm" && prefix != "compiled") || sym == "" {
		return false
	}
	for i, r := range sym {
		switch {
		case r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z':
		case i > 0 && r >= '0' && r <= '9':
		default:
			return false
		}
	}
	return true
}

// validateAliases enforces models[].aliases: each alias is a slug that, once
// normalized (case and separators ignored), differs from the key and table of
// every model in the manifest and from every other alias. A collision between
// models of DIFFERENT manifests is checked when the host registers the model in
// its modelalias.Index at install time.
func validateAliases(mi int, mod Model, all []Model) []string {
	if len(mod.Aliases) == 0 {
		return nil
	}
	var errs []string
	norm := func(s string) string { return modelalias.Normalize(s) }
	taken := map[string]string{}
	for oi, other := range all {
		if oi == mi {
			continue
		}
		taken[norm(other.Key)] = "the key of " + other.Key
		taken[norm(other.Table)] = "the table of " + other.Key
		for _, a := range other.Aliases {
			taken[norm(a)] = "an alias of " + other.Key
		}
	}
	own := map[string]string{norm(mod.Key): "its own key", norm(mod.Table): "its own table"}
	for ai, a := range mod.Aliases {
		n := norm(a)
		where := fmt.Sprintf("models[%d].aliases[%d] %q", mi, ai, a)
		if n == "" {
			errs = append(errs, where+" is empty")
			continue
		}
		if what, ok := own[n]; ok {
			errs = append(errs, fmt.Sprintf("%s repeats %s", where, what))
		} else if what, ok := taken[n]; ok {
			errs = append(errs, fmt.Sprintf("%s collides with %s", where, what))
		}
		own[n] = "another alias of the same model"
	}
	return errs
}
