package dynamic

// relation_summary.go - the list column that summarizes a one_to_many relation
// (modelbase.RelationDef.Summary, manifest/v3 ModelRelation.summary, package
// relsummary): the products of an order, the lines of a quote.
//
// List serves, under the summary key of each parent row, a relsummary.Value
// ({items, total, more, text}). It is resolved with ONE batched query per summary
// per page (per chunk of relsummary.MaxParents parents), never one per row:
//
//	SELECT <fk>, <template columns>, rn, total FROM (
//	  SELECT ..., ROW_NUMBER() OVER (PARTITION BY fk ORDER BY ...) AS rn,
//	              COUNT(*)     OVER (PARTITION BY fk)              AS total
//	  FROM <child> WHERE <child scope> AND fk IN (<page ids>)
//	) WHERE rn <= limit
//
// so the response holds at most limit rows per parent however many children a
// parent has, and the total comes from the same scan.
//
// The children are read as the caller would LIST the child model, through the
// same gates the child's own list applies: the model must resolve, the caller
// must hold its list access and permission, the organization / branch / data
// owner scope (Service.scopeRead) and the soft-delete filter are part of the
// query, and a column the caller may not read (ReadMask) can be neither
// rendered nor used for ordering. Anything that cannot be established - child
// model not installed, no access, a placeholder over an unknown or unreadable
// column, an unsafe identifier, a query error - yields NO summary for the page:
// the key is omitted from every row, never partially filled.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/asteby/metacore-kernel/modelbase"
	"github.com/asteby/metacore-kernel/query"
	"github.com/asteby/metacore-kernel/relsummary"
)

const (
	rsRowNumber = "_rs_rn"
	rsTotal     = "_rs_total"
	rsParentKey = "_rs_parent"
)

// mergeRelationSummaries fills the summary columns of items (the page of a
// list of model). meta is the parent's served metadata; mask is the caller's
// read mask over the parent (a summary column with a read_permission is denied
// through it like any column). Never fails the list: a summary that cannot be
// resolved is omitted (see the file comment).
func (s *Service) mergeRelationSummaries(ctx context.Context, model string, meta *modelbase.TableMetadata, mask *ReadMask, user modelbase.AuthUser, params query.Params, items []map[string]any) {
	if meta == nil || len(items) == 0 || len(meta.Relations) == 0 || ctx.Value(ctxSkipSummaries{}) != nil {
		return
	}
	for _, rel := range meta.Relations {
		sum := rel.Summary
		if sum == nil || !strings.EqualFold(rel.Kind, "one_to_many") || sum.Key == "" {
			continue
		}
		if mask.Denied(sum.Key) || !projectsKey(params.Fields, sum.Key) {
			continue
		}
		if summaryShadowsColumn(meta, items, sum.Key) {
			s.logSummaryOmitted(model, sum.Key, fmt.Errorf("key %q is also a physical column: the summary would overwrite it", sum.Key))
			continue
		}
		if err := s.checkSummaryReadPermission(ctx, user, sum); err != nil {
			s.logSummaryOmitted(model, sum.Key, err)
			continue
		}
		if err := s.fillRelationSummary(ctx, rel, user, items); err != nil {
			s.logSummaryOmitted(model, sum.Key, err)
		}
	}
}

// summaryShadowsColumn reports whether the summary key names a physical column of
// the parent (served as such, or already in the rows): the summary is skipped, a
// physical column always wins.
func summaryShadowsColumn(meta *modelbase.TableMetadata, items []map[string]any, key string) bool {
	for _, c := range meta.Columns {
		if c.Key == key && c.Type != relsummary.ColumnType {
			return true
		}
	}
	for _, it := range items {
		if _, ok := it[key]; ok {
			return true
		}
	}
	return false
}

// checkSummaryReadPermission enforces the summary's OWN read_permission without
// depending on the column being present in the served metadata (a host with its
// own metadata may not add it). Under host authorization the decision needs the
// host's ColumnReadChecker: without it the default would let everybody in, so
// the summary fails closed.
func (s *Service) checkSummaryReadPermission(ctx context.Context, user modelbase.AuthUser, sum *modelbase.RelationSummary) error {
	perm := strings.TrimSpace(sum.ReadPermission)
	if perm == "" {
		return nil
	}
	if _, ok := user.(systemPrincipal); ok {
		return nil
	}
	if s.hostEnforced && s.columnReadChecker == nil {
		return fmt.Errorf("summary %q declares read_permission and Config.ColumnReadChecker is not set", sum.Key)
	}
	if !s.holdsColumnPermission(ctx, user, perm) {
		return errSummaryDenied
	}
	return nil
}

// errSummaryDenied marks an omission that is the normal outcome for a caller
// without access (no list permission on the child, an unreadable column): it is
// not logged, a legitimate role would otherwise fill the log on every page.
var errSummaryDenied = errors.New("relation summary: not readable by the caller")

// logSummaryOmitted logs a misconfiguration (unknown column, missing child
// model, query error, host without authorizer) ONCE per model and key.
func (s *Service) logSummaryOmitted(model, key string, err error) {
	if errors.Is(err, errSummaryDenied) || errors.Is(err, ErrForbidden) {
		return
	}
	if _, seen := s.rsLogged.LoadOrStore(model+"."+key, struct{}{}); seen {
		return
	}
	log.Printf("dynamic: relation summary %s.%s omitted (logged once): %v", model, key, err)
}

// FillRelationSummaries fills the relation-summary columns of items, the rows of
// a list of model that the HOST built itself (its own list route or metadata).
// It is what Service.List runs, with the same authorization and the same
// fail-closed rules: one batched query per summary, the child read as the
// caller would list it, nothing partial. fields is the ?fields= projection of
// the request (nil = all). The caller must already have authorized the list of
// model itself; a summary that cannot be served is simply left out of the rows.
func (s *Service) FillRelationSummaries(ctx context.Context, model string, user modelbase.AuthUser, fields []string, items []map[string]any) {
	_, meta, err := s.resolveModel(ctx, model)
	if err != nil || meta == nil {
		return
	}
	mask := s.readMask(ctx, model, meta, user, 0)
	s.mergeRelationSummaries(ctx, model, meta, mask, user, query.Params{Fields: fields}, items)
}

// callRelatedRead runs the host hook; a panic is an error (the summary is not served).
func (s *Service) callRelatedRead(ctx context.Context, user modelbase.AuthUser, model string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("RelatedReadAuthorizer panicked: %v", r)
		}
	}()
	return s.relatedRead(ctx, user, model)
}

// ctxSkipSummaries marks a list whose rows are not served as JSON for a UI (the export).
type ctxSkipSummaries struct{}

// authorizeRelated decides whether the caller may read the child model of a
// summary: the kernel's own list authorization, narrowed by the host hook; under
// PermissionsEnforcedByHost (the host authorizes outside the kernel) the hook is
// mandatory, otherwise the child would be read with no authorization at all.
func (s *Service) authorizeRelated(ctx context.Context, user modelbase.AuthUser, model string, instance any) error {
	if err := s.authorize(ctx, user, model, instance, modelbase.AccessList); err != nil {
		return fmt.Errorf("%w: %v", errSummaryDenied, err)
	}
	if _, ok := user.(systemPrincipal); ok {
		return nil
	}
	if s.relatedRead != nil {
		if err := s.callRelatedRead(ctx, user, model); err != nil {
			if errors.Is(err, ErrForbidden) {
				return fmt.Errorf("%w: %v", errSummaryDenied, err)
			}
			// Not a denial (a host timeout, a panic): closed, but visible in the log.
			return fmt.Errorf("RelatedReadAuthorizer failed for %s: %v", model, err)
		}
		return nil
	}
	if s.hostEnforced {
		return fmt.Errorf("authorization is delegated to the host and Config.RelatedReadAuthorizer is not set: refusing to read %s", model)
	}
	return nil
}

// projectsKey reports whether a ?fields= projection keeps key (no projection =
// everything), so the child query is not run for a column the client dropped.
func projectsKey(fields []string, key string) bool {
	if len(fields) == 0 {
		return true
	}
	for _, f := range fields {
		if f == key {
			return true
		}
	}
	return false
}

func (s *Service) fillRelationSummary(ctx context.Context, rel modelbase.RelationMeta, user modelbase.AuthUser, items []map[string]any) error {
	sum := rel.Summary
	if !isSafeIdent(rel.ForeignKey) || rel.Through == "" {
		return fmt.Errorf("unsafe or missing foreign key / through")
	}
	fields, err := relsummary.Placeholders(sum.Template)
	if err != nil {
		return err
	}
	orderBy := sum.OrderBy
	if orderBy != "" && !isSafeIdent(orderBy) {
		return fmt.Errorf("unsafe order_by %q", orderBy)
	}
	for k := range rel.Scope {
		if !isSafeIdent(k) {
			return fmt.Errorf("unsafe scope key %q", k)
		}
	}

	// The qualified form (addon.Model) resolves like a ref does.
	childModel, instance, childMeta := s.resolveRefModel(ctx, rel.Through)
	if instance == nil {
		return fmt.Errorf("child model %s: %w", rel.Through, ErrModelNotFound)
	}
	if err := s.authorizeRelated(ctx, user, childModel, instance); err != nil {
		return fmt.Errorf("child model %s: %w", childModel, err)
	}

	// Every column the query reads must be a declared child column the caller
	// may read: the rendering must not become a side channel to a gated value.
	childMask := s.readMask(ctx, childModel, childMeta, user, 0)
	kinds := map[string]string{}
	gated := map[string]bool{}
	if childMeta != nil {
		for _, c := range childMeta.Columns {
			kinds[c.Key] = strings.ToLower(c.Type)
			gated[c.Key] = strings.TrimSpace(c.ReadPermission) != ""
		}
	}
	used := append([]string(nil), fields...)
	if orderBy != "" {
		used = append(used, orderBy)
	}
	for _, c := range used {
		if _, ok := kinds[c]; !ok {
			return fmt.Errorf("column %q is not a column of %s", c, rel.Through)
		}
		if childMask.Denied(c) {
			return fmt.Errorf("%w: column %q of %s", errSummaryDenied, c, childModel)
		}
		// Under host authorization a gated column needs the host's checker: the
		// default (no permission service) would let everybody read it.
		if gated[c] && s.hostEnforced && s.columnReadChecker == nil {
			return fmt.Errorf("column %q of %s declares read_permission and Config.ColumnReadChecker is not set", c, childModel)
		}
	}
	if _, ok := structColumnSet(instance)["id"]; !ok {
		return fmt.Errorf("child model %s has no id", childModel)
	}

	tableName, err := s.tableNameFor(ctx, childModel, instance)
	if err != nil {
		return err
	}
	limit := relsummary.ClampLimit(sum.Limit)
	sep := relsummary.Separator(sum.Separator)

	// Parent ids of the page, de-duplicated, in order.
	ids := make([]string, 0, len(items))
	seen := map[string]struct{}{}
	for _, it := range items {
		id := fmt.Sprint(it["id"])
		if id == "" || id == "<nil>" {
			continue
		}
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}

	byParent := map[string]*relsummary.Value{}
	fetched := map[string]int{} // rows read per parent (shown or blank)
	for start := 0; start < len(ids); start += relsummary.MaxParents {
		end := start + relsummary.MaxParents
		if end > len(ids) {
			end = len(ids)
		}
		rows, err := s.queryRelationSummary(ctx, tableName, instance, user, rel, fields, orderBy, sum.Order, limit, ids[start:end])
		if err != nil {
			return err
		}
		for _, row := range rows {
			parent := scanString(row[rsParentKey])
			v := byParent[parent]
			if v == nil {
				v = &relsummary.Value{Items: []string{}}
				byParent[parent] = v
			}
			if t, ok := scanInt(row[rsTotal]); ok {
				v.Total = t
			}
			fetched[parent]++
			values := make(map[string]string, len(fields))
			for _, f := range fields {
				values[f] = formatSummaryValue(row[f], kinds[f])
			}
			if text := relsummary.Render(sum.Template, values); text != "" && len(v.Items) < limit {
				v.Items = append(v.Items, text)
			}
		}
	}

	// Only now does the page change: a failure above leaves every row untouched.
	for _, it := range items {
		id := fmt.Sprint(it["id"])
		v := byParent[id]
		if v == nil {
			it[sum.Key] = relsummary.Value{Items: []string{}}
			continue
		}
		if v.Total < fetched[id] {
			v.Total = fetched[id]
		}
		// «More» counts the children NOT read (beyond the limit); a child that
		// was read but renders empty is neither an item nor a «+N».
		v.More = v.Total - fetched[id]
		v.Text = strings.Join(v.Items, sep)
		it[sum.Key] = *v
	}
	return nil
}

// queryRelationSummary runs the windowed query for one chunk of parent ids and
// returns its rows (at most limit per parent), ordered by parent and position.
func (s *Service) queryRelationSummary(ctx context.Context, table string, instance any, user modelbase.AuthUser, rel modelbase.RelationMeta, fields []string, orderBy, order string, limit int, ids []string) ([]map[string]any, error) {
	inner := s.tableDB(ctx, s.db.WithContext(ctx), table, instance)
	inner, err := s.scopeRead(inner, instance, user)
	if err != nil {
		return nil, err
	}
	inner = scopeSoftDelete(inner, instance)

	fk := quoteIdent(rel.ForeignKey)
	inner = inner.Where(fk+" IN ?", ids)
	scopeKeys := make([]string, 0, len(rel.Scope))
	for k := range rel.Scope {
		scopeKeys = append(scopeKeys, k)
	}
	sort.Strings(scopeKeys)
	for _, k := range scopeKeys {
		inner = inner.Where(quoteIdent(k)+" = ?", rel.Scope[k])
	}

	dir := "ASC"
	if strings.EqualFold(order, "desc") {
		dir = "DESC"
	}
	var orderParts []string
	if orderBy != "" {
		orderParts = append(orderParts, quoteIdent(orderBy)+" "+dir)
	}
	orderParts = append(orderParts, quoteIdent("id")+" "+dir)

	cols := []string{fk + " AS " + rsParentKey}
	seen := map[string]struct{}{}
	for _, f := range fields {
		if _, dup := seen[f]; !dup {
			seen[f] = struct{}{}
			cols = append(cols, quoteIdent(f))
		}
	}
	cols = append(cols,
		"ROW_NUMBER() OVER (PARTITION BY "+fk+" ORDER BY "+strings.Join(orderParts, ", ")+") AS "+rsRowNumber,
		"COUNT(*) OVER (PARTITION BY "+fk+") AS "+rsTotal,
	)
	inner = inner.Select(strings.Join(cols, ", "))

	var rows []map[string]any
	err = s.db.WithContext(ctx).Table("(?) AS rs", inner).
		Where(rsRowNumber+" <= ?", limit).
		Order(rsParentKey + ", " + rsRowNumber).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	// gorm hands expression columns (no declared type) back as *any.
	for _, row := range rows {
		for k, v := range row {
			for {
				p, ok := v.(*any)
				if !ok {
					break
				}
				if p == nil {
					v = nil
					break
				}
				v = *p
			}
			row[k] = v
		}
	}
	return rows, nil
}

func scanString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case []byte:
		return string(t)
	}
	return fmt.Sprint(v)
}

func scanInt(v any) (int, bool) {
	switch t := v.(type) {
	case int64:
		return int(t), true
	case int:
		return t, true
	case int32:
		return int(t), true
	case float64:
		return int(t), true
	case []byte:
		n, err := strconv.Atoi(string(t))
		return n, err == nil
	case string:
		n, err := strconv.Atoi(t)
		return n, err == nil
	}
	return 0, false
}

// formatSummaryValue renders one scanned child value as text for the template.
// Numeric columns drop their trailing zeros (2.0000 becomes 2); structured
// values (json, arrays) render empty rather than dumping their encoding.
func formatSummaryValue(v any, colType string) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return numericText(t, colType)
	case []byte:
		return numericText(string(t), colType)
	case bool:
		return strconv.FormatBool(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case int:
		return strconv.Itoa(t)
	case int32:
		return strconv.FormatInt(int64(t), 10)
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) {
			return ""
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(t), 'f', -1, 32)
	case time.Time:
		if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
			return t.Format("2006-01-02")
		}
		return t.Format("2006-01-02 15:04")
	}
	return ""
}

func isNumericType(colType string) bool {
	for _, k := range []string{"numeric", "decimal", "number", "float", "double", "real", "money", "integer", "int"} {
		if strings.Contains(colType, k) {
			return true
		}
	}
	return false
}

// numericText trims the zeros of a decimal rendered as text ("2.5000" -> "2.5",
// "3.000" -> "3") when the column is numeric; other text is returned as is.
func numericText(s, colType string) string {
	if !isNumericType(colType) || !strings.Contains(s, ".") {
		return s
	}
	if _, err := strconv.ParseFloat(s, 64); err != nil {
		return s
	}
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}
