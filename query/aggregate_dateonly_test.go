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

type dayRow struct {
	ID             uint    `gorm:"primaryKey"`
	OrganizationID string  `gorm:"column:organization_id"`
	DeletedAt      *string `gorm:"column:deleted_at"`
	Amount         float64 `gorm:"column:amount"`
	Kind           string  `gorm:"column:kind"`
	Day            string  `gorm:"column:day"` // columna de tipo date: 'YYYY-MM-DD'
}

func (dayRow) TableName() string { return "day_rows" }

func openDayDB(t *testing.T, rows ...dayRow) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&dayRow{}); err != nil {
		t.Fatal(err)
	}
	if len(rows) > 0 {
		if err := db.Create(&rows).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func civ(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func TestAggregate_DateOnly_ScalarAndSeriesUseCivilDates(t *testing.T) {
	db := openDayDB(t,
		dayRow{OrganizationID: orgA, Amount: 1, Day: "2026-03-01"},
		dayRow{OrganizationID: orgA, Amount: 2, Day: "2026-03-05"},
		dayRow{OrganizationID: orgA, Amount: 4, Day: "2026-03-06"}, // fin exclusivo
		dayRow{OrganizationID: orgA, Amount: 8, Day: "2026-02-28"},
	)
	// Las zonas no importan: From/To (instantes de Kolkata) se ignoran con DateOnly.
	kol := mustLoc(t, "Asia/Kolkata")
	w, err := ResolveWindow(DashboardFilter{Preset: "custom", From: "2026-03-01", To: "2026-03-05"}, kol, z("2026-06-01T00:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	spec := AggregateSpec{Table: "day_rows", OrgID: orgA, Aggregate: "sum", Field: "amount", WindowField: "day", DateOnly: true}
	w.Apply(&spec)
	res, err := Aggregate(context.Background(), db, spec)
	if err != nil || res.Scalar == nil || *res.Scalar != 3 {
		t.Fatalf("scalar = %+v %v, want 3", res, err)
	}

	series := AggregateSpec{Table: "day_rows", OrgID: orgA, Aggregate: "sum", Field: "amount", DateField: "day", Interval: IntervalDay, DateOnly: true}
	w.Apply(&series)
	sr, err := Aggregate(context.Background(), db, series)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range sr.Buckets {
		got = append(got, fmt.Sprintf("%s=%v", b.Key, b.Value))
	}
	if want := "2026-03-01=1,2026-03-02=0,2026-03-03=0,2026-03-04=0,2026-03-05=2"; strings.Join(got, ",") != want {
		t.Errorf("series = %v, want %s", got, want)
	}
}

func TestAggregate_DateOnly_Errors(t *testing.T) {
	db := openDayDB(t)
	base := AggregateSpec{Table: "day_rows", OrgID: orgA, WindowField: "day", DateOnly: true}
	cases := map[string]AggregateSpec{
		"no dates":      base,
		"only from":     {Table: "day_rows", OrgID: orgA, WindowField: "day", DateOnly: true, FromDate: civ(2026, 3, 1)},
		"to <= from":    {Table: "day_rows", OrgID: orgA, WindowField: "day", DateOnly: true, FromDate: civ(2026, 3, 1), ToDate: civ(2026, 3, 1)},
		"instants only": {Table: "day_rows", OrgID: orgA, WindowField: "day", DateOnly: true, From: z("2026-03-01T00:00:00Z"), To: z("2026-03-02T00:00:00Z")},
	}
	for name, spec := range cases {
		if _, err := Aggregate(context.Background(), db, spec); err == nil || !strings.Contains(err.Error(), "date") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestAggregate_SeriesSpanCap(t *testing.T) {
	db := openTSDB(t)
	mk := func(days int) AggregateSpec {
		f := z("2026-01-01T00:00:00Z")
		return withTable(AggregateSpec{DateField: "placed_at", Interval: IntervalDay, From: f, To: f.AddDate(0, 0, days)})
	}
	if _, err := Aggregate(context.Background(), db, mk(400)); err != nil {
		t.Errorf("400 days: %v", err)
	}
	if _, err := Aggregate(context.Background(), db, mk(406)); err == nil || !strings.Contains(err.Error(), "maximum") {
		t.Errorf("406 days: err = %v", err)
	}
	// El tope es de series: un escalar sobre un rango largo sigue valido.
	f := z("2000-01-01T00:00:00Z")
	if _, err := Aggregate(context.Background(), db, withTable(AggregateSpec{WindowField: "placed_at", From: f, To: f.AddDate(20, 0, 0)})); err != nil {
		t.Errorf("scalar over 20 years: %v", err)
	}
}

func TestAggregate_LocationMustBeARealIANAZone(t *testing.T) {
	db := openTSDB(t)
	run := func(loc *time.Location) error {
		_, err := Aggregate(context.Background(), db, withTable(AggregateSpec{
			DateField: "placed_at", Interval: IntervalDay, Location: loc,
			From: z("2026-03-01T00:00:00Z"), To: z("2026-03-03T00:00:00Z")}))
		return err
	}
	for name, loc := range map[string]*time.Location{"Local": time.Local, "fixed": time.FixedZone("UTC-6", -6*3600)} {
		if err := run(loc); err == nil || !strings.Contains(err.Error(), "location") {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
	for _, alias := range []string{"Etc/UTC", "GMT", "Zulu", "UTC"} {
		if err := run(mustLoc(t, alias)); err != nil {
			t.Errorf("UTC alias %s must be the legacy UTC path: %v", alias, err)
		}
	}
}

// Con empates el top-N debe ser estable: desempate por la clave.
func TestAggregate_GroupBy_TieBreakIsStable(t *testing.T) {
	var rows []tsRow
	for _, k := range []string{"d", "b", "a", "c"} {
		rows = append(rows, tsRow{OrganizationID: orgA, Amount: 5, Kind: k, PlacedAt: z("2026-03-01T00:00:00Z")})
	}
	db := openTSDB(t, rows...)
	for i := 0; i < 5; i++ {
		res, err := Aggregate(context.Background(), db, withTable(AggregateSpec{Aggregate: "sum", Field: "amount", GroupBy: "kind", Limit: 2}))
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Buckets) != 2 || res.Buckets[0].Key != "a" || res.Buckets[1].Key != "b" || !res.Truncated {
			t.Fatalf("top-2 of ties = %+v", res)
		}
	}
}
