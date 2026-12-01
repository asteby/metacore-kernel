package query

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type tsRow struct {
	ID             uint      `gorm:"primaryKey"`
	OrganizationID string    `gorm:"column:organization_id"`
	DeletedAt      *string   `gorm:"column:deleted_at"`
	Amount         float64   `gorm:"column:amount"`
	Kind           string    `gorm:"column:kind"`
	PlacedAt       time.Time `gorm:"column:placed_at"`
}

func (tsRow) TableName() string { return "ts_rows" }

func openTSDB(t *testing.T, rows ...tsRow) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&tsRow{}); err != nil {
		t.Fatal(err)
	}
	if len(rows) > 0 {
		if err := db.Create(&rows).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func scalarOf(t *testing.T, db *gorm.DB, spec AggregateSpec) float64 {
	t.Helper()
	spec.Table, spec.OrgID = "ts_rows", orgA
	res, err := Aggregate(context.Background(), db, spec)
	if err != nil {
		t.Fatalf("aggregate: %v", err)
	}
	if res.Scalar == nil {
		t.Fatalf("no scalar: %+v", res)
	}
	return *res.Scalar
}

// El pedido de las 23:30 hora de CDMX cuenta en su dia local, de punta a punta
// (filtro -> ventana -> SQL).
func TestAggregate_ExplicitWindow_LocalDayEndToEnd(t *testing.T) {
	db := openTSDB(t,
		tsRow{OrganizationID: orgA, Amount: 100, PlacedAt: z("2026-03-10T05:30:00Z")}, // 9 mar 23:30 local
		tsRow{OrganizationID: orgA, Amount: 7, PlacedAt: z("2026-03-10T06:30:00Z")},   // 10 mar 00:30 local
		tsRow{OrganizationID: orgA, Amount: 3, PlacedAt: z("2026-03-09T05:59:59Z")},   // 8 mar 23:59:59 local
	)
	mx := mustLoc(t, "America/Mexico_City")
	day := func(d string) float64 {
		w, err := ResolveWindow(DashboardFilter{Preset: "custom", From: d, To: d}, mx, z("2026-06-01T00:00:00Z"))
		if err != nil {
			t.Fatal(err)
		}
		spec := AggregateSpec{Aggregate: "sum", Field: "amount", WindowField: "placed_at"}
		w.Apply(&spec)
		return scalarOf(t, db, spec)
	}
	if got := day("2026-03-09"); got != 100 {
		t.Errorf("Mar 9 local = %v, want 100", got)
	}
	if got := day("2026-03-10"); got != 7 {
		t.Errorf("Mar 10 local = %v, want 7", got)
	}
	if got := day("2026-03-08"); got != 3 {
		t.Errorf("Mar 8 local = %v, want 3", got)
	}
}

func TestAggregate_ExplicitWindow_HalfOpenAndPriorityOverRange(t *testing.T) {
	db := openTSDB(t,
		tsRow{OrganizationID: orgA, Amount: 1, PlacedAt: z("2026-03-01T00:00:00Z")},
		tsRow{OrganizationID: orgA, Amount: 2, PlacedAt: z("2026-03-31T23:59:59Z")},
		tsRow{OrganizationID: orgA, Amount: 4, PlacedAt: z("2026-04-01T00:00:00Z")}, // fin exclusivo
	)
	spec := AggregateSpec{Aggregate: "sum", Field: "amount", WindowField: "placed_at",
		From: z("2026-03-01T00:00:00Z"), To: z("2026-04-01T00:00:00Z"),
		Range: RangeLast7Days, Now: z("2030-01-01T00:00:00Z")} // Range apuntaria a otro lado
	if got := scalarOf(t, db, spec); got != 3 {
		t.Errorf("sum = %v, want 3 (end exclusive, Range ignored)", got)
	}
	// group_by con ventana.
	spec.GroupBy = "kind"
	res, err := Aggregate(context.Background(), db, withTable(spec))
	if err != nil || len(res.Buckets) != 1 || res.Buckets[0].Value != 3 {
		t.Errorf("group = %+v %v", res, err)
	}
}

func withTable(s AggregateSpec) AggregateSpec { s.Table, s.OrgID = "ts_rows", orgA; return s }

func TestAggregate_ExplicitWindow_SeriesPriorityOverRange(t *testing.T) {
	db := openTSDB(t,
		tsRow{OrganizationID: orgA, Amount: 1, PlacedAt: z("2026-03-02T10:00:00Z")},
		tsRow{OrganizationID: orgA, Amount: 1, PlacedAt: z("2026-03-03T10:00:00Z")},
		tsRow{OrganizationID: orgA, Amount: 1, PlacedAt: z("2026-03-20T10:00:00Z")},
	)
	res, err := Aggregate(context.Background(), db, withTable(AggregateSpec{
		DateField: "placed_at", Interval: IntervalDay,
		From: z("2026-03-02T00:00:00Z"), To: z("2026-03-05T00:00:00Z"),
		Range: RangeThisYear, Now: z("2026-03-10T00:00:00Z"),
	}))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range res.Buckets {
		got = append(got, fmt.Sprintf("%s=%v", b.Key, b.Value))
	}
	want := "2026-03-02=1,2026-03-03=1,2026-03-04=0"
	if strings.Join(got, ",") != want {
		t.Errorf("series = %v, want %s", got, want)
	}
}

// Un spec sin From/To se comporta IDENTICO a antes de este cambio: los mismos
// resultados con la misma ventana expresada como Range o como From/To, y sin
// ventana en los caminos escalar/grupo (que nunca la aplicaron).
func TestAggregate_NoFromTo_BehavesAsBefore(t *testing.T) {
	db := openTSDB(t,
		tsRow{OrganizationID: orgA, Amount: 5, Kind: "a", PlacedAt: z("2026-02-10T10:00:00Z")},
		tsRow{OrganizationID: orgA, Amount: 6, Kind: "b", PlacedAt: z("2026-03-05T10:00:00Z")},
	)
	now := z("2026-03-15T10:00:00Z")
	byRange, err := Aggregate(context.Background(), db, withTable(AggregateSpec{
		DateField: "placed_at", Interval: IntervalDay, Range: RangeThisMonth, Now: now}))
	if err != nil {
		t.Fatal(err)
	}
	s, e, _ := resolveRange(RangeThisMonth, now)
	byWindow, err := Aggregate(context.Background(), db, withTable(AggregateSpec{
		DateField: "placed_at", Interval: IntervalDay, From: s, To: e, Range: RangeAll, Now: now}))
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(byRange.Buckets) != fmt.Sprint(byWindow.Buckets) || len(byRange.Buckets) != 31 {
		t.Errorf("Range vs From/To differ: %d vs %d buckets", len(byRange.Buckets), len(byWindow.Buckets))
	}
	// Escalar y grupo con Range puesto: Range NO acota (comportamiento previo).
	if got := scalarOf(t, db, AggregateSpec{Aggregate: "sum", Field: "amount", Range: RangeThisMonth, Now: now}); got != 11 {
		t.Errorf("scalar with Range only = %v, want 11 (unbounded as before)", got)
	}
	g, err := Aggregate(context.Background(), db, withTable(AggregateSpec{Aggregate: "sum", Field: "amount", GroupBy: "kind", Range: RangeThisMonth, Now: now}))
	if err != nil || len(g.Buckets) != 2 || g.Truncated {
		t.Errorf("group with Range only: %+v %v", g, err)
	}
	// WindowField sin From/To no hace nada.
	if got := scalarOf(t, db, AggregateSpec{Aggregate: "sum", Field: "amount", WindowField: "placed_at"}); got != 11 {
		t.Errorf("WindowField alone must be inert, got %v", got)
	}
}

func TestAggregate_ExplicitWindow_Errors(t *testing.T) {
	db := openTSDB(t)
	a, b := z("2026-03-01T00:00:00Z"), z("2026-04-01T00:00:00Z")
	cases := []struct {
		name string
		spec AggregateSpec
		want string
	}{
		{"only from", AggregateSpec{From: a, WindowField: "placed_at"}, "together"},
		{"only to", AggregateSpec{To: b, WindowField: "placed_at"}, "together"},
		{"to == from", AggregateSpec{From: a, To: a, WindowField: "placed_at"}, "after"},
		{"to before from", AggregateSpec{From: b, To: a, WindowField: "placed_at"}, "after"},
		{"scalar without window_field", AggregateSpec{From: a, To: b}, "window_field"},
		{"unsafe window_field", AggregateSpec{From: a, To: b, WindowField: "x; drop table"}, "window_field"},
		{"group without window_field", AggregateSpec{From: a, To: b, GroupBy: "kind"}, "window_field"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Aggregate(context.Background(), db, withTable(c.spec))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want containing %q", err, c.want)
			}
		})
	}
}

func TestAggregate_SeriesLocationRequiresPostgres(t *testing.T) {
	db := openTSDB(t)
	_, err := Aggregate(context.Background(), db, withTable(AggregateSpec{
		DateField: "placed_at", Interval: IntervalDay, Location: mustLoc(t, "America/Mexico_City"),
		From: z("2026-03-01T00:00:00Z"), To: z("2026-03-03T00:00:00Z")}))
	if err == nil || !strings.Contains(err.Error(), "PostgreSQL") {
		t.Errorf("err = %v, want PostgreSQL requirement", err)
	}
	// UTC / nil conservan el agrupado de siempre.
	for _, loc := range []*time.Location{nil, time.UTC} {
		if _, err := Aggregate(context.Background(), db, withTable(AggregateSpec{
			DateField: "placed_at", Interval: IntervalDay, Location: loc,
			From: z("2026-03-01T00:00:00Z"), To: z("2026-03-03T00:00:00Z")})); err != nil {
			t.Errorf("loc %v: %v", loc, err)
		}
	}
}

func TestAggregate_GroupBy_TruncatedFlag(t *testing.T) {
	mk := func(n int) *gorm.DB {
		var rows []tsRow
		for i := 0; i < n; i++ {
			rows = append(rows, tsRow{OrganizationID: orgA, Amount: float64(i + 1), Kind: fmt.Sprintf("k%02d", i), PlacedAt: z("2026-03-01T00:00:00Z")})
		}
		return openTSDB(t, rows...)
	}
	run := func(n, limit int) AggregateResult {
		res, err := Aggregate(context.Background(), mk(n), withTable(AggregateSpec{Aggregate: "sum", Field: "amount", GroupBy: "kind", Limit: limit}))
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if r := run(24, 0); r.Truncated || len(r.Buckets) != 24 {
		t.Errorf("exactly 24 groups: truncated=%v len=%d", r.Truncated, len(r.Buckets))
	}
	if r := run(25, 0); !r.Truncated || len(r.Buckets) != 24 {
		t.Errorf("25 groups: truncated=%v len=%d (want true, 24)", r.Truncated, len(r.Buckets))
	}
	if r := run(30, 100); !r.Truncated || len(r.Buckets) != 24 {
		t.Errorf("limit 100 is clamped to 24 and must say so: truncated=%v len=%d", r.Truncated, len(r.Buckets))
	}
	if r := run(3, 2); !r.Truncated || len(r.Buckets) != 2 || r.Buckets[0].Value != 3 {
		t.Errorf("limit 2 of 3: %+v", r)
	}
	if r := run(3, 3); r.Truncated || len(r.Buckets) != 3 {
		t.Errorf("limit 3 of 3: %+v", r)
	}
}
