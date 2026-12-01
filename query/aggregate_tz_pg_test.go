package query

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type tzPGRow struct {
	ID             uint      `gorm:"primaryKey"`
	OrganizationID string    `gorm:"column:organization_id"`
	DeletedAt      *string   `gorm:"column:deleted_at"`
	Amount         float64   `gorm:"column:amount"`
	PlacedAt       time.Time `gorm:"column:placed_at"`
	Day            *string   `gorm:"column:day;type:date"`
}

func (tzPGRow) TableName() string { return "query_tz_rows" }

// pgTZDB abre el Postgres del CI (TEST_POSTGRES_DSN) con una tabla limpia. Sin
// DSN se salta; el job postgres exige que estas pruebas NO se salten.
func pgTZDB(t *testing.T, rows ...tzPGRow) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Migrator().DropTable(&tzPGRow{})
	if err := db.AutoMigrate(&tzPGRow{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Migrator().DropTable(&tzPGRow{}) })
	if len(rows) > 0 {
		if err := db.Create(&rows).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func ts(amount float64, at string) tzPGRow {
	return tzPGRow{OrganizationID: orgA, Amount: amount, PlacedAt: z(at)}
}

func dayRowPG(amount float64, day string) tzPGRow {
	return tzPGRow{OrganizationID: orgA, Amount: amount, PlacedAt: z("2000-01-01T00:00:00Z"), Day: &day}
}

func pgSeries(t *testing.T, db *gorm.DB, f DashboardFilter, zone string, interval Interval, dateOnly bool) string {
	t.Helper()
	w, err := ResolveWindow(f, mustLoc(t, zone), z("2026-06-01T00:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	col := "placed_at"
	if dateOnly {
		col = "day"
	}
	spec := AggregateSpec{Table: "query_tz_rows", OrgID: orgA, Aggregate: "sum", Field: "amount",
		DateField: col, Interval: interval, DateOnly: dateOnly}
	w.Apply(&spec)
	res, err := Aggregate(context.Background(), db, spec)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range res.Buckets {
		got = append(got, fmt.Sprintf("%s=%v", b.Key, b.Value))
	}
	return strings.Join(got, ",")
}

func custom(from, to string) DashboardFilter {
	return DashboardFilter{Preset: "custom", From: from, To: to}
}

// La serie por dia agrupa por dia LOCAL del negocio, no por dia UTC.
func TestPostgres_AggregateSeriesLocalDays(t *testing.T) {
	db := pgTZDB(t,
		ts(100, "2026-03-10T05:30:00Z"), // 9 mar 23:30 CDMX
		ts(7, "2026-03-10T06:30:00Z"),   // 10 mar 00:30 CDMX
		ts(1, "2026-03-11T05:59:00Z"),   // 10 mar 23:59 CDMX
	)
	if got, want := pgSeries(t, db, custom("2026-03-09", "2026-03-10"), "America/Mexico_City", IntervalDay, false), "2026-03-09=100,2026-03-10=8"; got != want {
		t.Errorf("local-day series = %s, want %s", got, want)
	}
	// Control: sin Location el mismo dato se agrupa por dia UTC (comportamiento previo).
	spec := AggregateSpec{Table: "query_tz_rows", OrgID: orgA, Aggregate: "sum", Field: "amount", DateField: "placed_at", Interval: IntervalDay,
		From: z("2026-03-09T00:00:00Z"), To: z("2026-03-12T00:00:00Z")}
	res, err := Aggregate(context.Background(), db, spec)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range res.Buckets {
		got = append(got, fmt.Sprintf("%s=%v", b.Key, b.Value))
	}
	if want := "2026-03-09=0,2026-03-10=107,2026-03-11=1"; strings.Join(got, ",") != want {
		t.Errorf("UTC series = %v, want %s", got, want)
	}
}

// Serie en Nueva York a traves del cambio de horario (8 mar 2026, 02:00 -> 03:00).
func TestPostgres_AggregateSeriesNewYorkAcrossDST(t *testing.T) {
	db := pgTZDB(t,
		ts(1, "2026-03-08T04:30:00Z"), // 7 mar 23:30 EST
		ts(2, "2026-03-08T05:30:00Z"), // 8 mar 00:30 EST
		ts(4, "2026-03-09T03:30:00Z"), // 8 mar 23:30 EDT
		ts(8, "2026-03-09T04:30:00Z"), // 9 mar 00:30 EDT
	)
	if got, want := pgSeries(t, db, custom("2026-03-07", "2026-03-10"), "America/New_York", IntervalDay, false), "2026-03-07=1,2026-03-08=6,2026-03-09=8,2026-03-10=0"; got != want {
		t.Errorf("NY series = %s, want %s", got, want)
	}
}

// Semana local (lunes) y no semana UTC.
func TestPostgres_AggregateSeriesLocalWeek(t *testing.T) {
	db := pgTZDB(t,
		ts(1, "2026-03-09T05:30:00Z"), // domingo 8 mar 23:30 CDMX -> semana del 2
		ts(2, "2026-03-09T06:30:00Z"), // lunes 9 mar 00:30 CDMX -> semana del 9
	)
	if got, want := pgSeries(t, db, custom("2026-03-02", "2026-03-15"), "America/Mexico_City", IntervalWeek, false), "2026-03-02=1,2026-03-09=2"; got != want {
		t.Errorf("local weeks = %s, want %s", got, want)
	}
}

// Zonas con desfase de media hora y de 45 minutos.
func TestPostgres_AggregateSeriesFractionalOffsets(t *testing.T) {
	db := pgTZDB(t,
		ts(1, "2026-03-09T18:10:00Z"), // 9 mar 23:55 NPT / 10 mar 23:40 -> 9 mar 23:40 IST
		ts(2, "2026-03-09T18:30:00Z"), // 10 mar 00:15 NPT / 10 mar 00:00 IST
	)
	if got, want := pgSeries(t, db, custom("2026-03-09", "2026-03-10"), "Asia/Kathmandu", IntervalDay, false), "2026-03-09=1,2026-03-10=2"; got != want {
		t.Errorf("Kathmandu = %s, want %s", got, want)
	}
	if got, want := pgSeries(t, db, custom("2026-03-09", "2026-03-10"), "Asia/Kolkata", IntervalDay, false), "2026-03-09=1,2026-03-10=2"; got != want {
		t.Errorf("Kolkata = %s, want %s", got, want)
	}
}

// Una ventana cuyo fin NO cae en medianoche local incluye el dia parcial.
func TestPostgres_AggregateSeriesEndInsideLocalDay(t *testing.T) {
	db := pgTZDB(t,
		ts(1, "2026-03-09T07:00:00Z"), // 9 mar 01:00 CDMX
		ts(5, "2026-03-10T16:00:00Z"), // 10 mar 10:00 CDMX (dentro)
		ts(9, "2026-03-10T19:00:00Z"), // 10 mar 13:00 CDMX (fuera)
	)
	mx := mustLoc(t, "America/Mexico_City")
	spec := AggregateSpec{Table: "query_tz_rows", OrgID: orgA, Aggregate: "sum", Field: "amount", DateField: "placed_at", Interval: IntervalDay,
		From: z("2026-03-09T06:00:00Z"), To: z("2026-03-10T18:00:00Z"), Location: mx} // 9 mar 00:00 .. 10 mar 12:00 locales
	res, err := Aggregate(context.Background(), db, spec)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range res.Buckets {
		got = append(got, fmt.Sprintf("%s=%v", b.Key, b.Value))
	}
	if want := "2026-03-09=1,2026-03-10=5"; strings.Join(got, ",") != want {
		t.Errorf("partial last day = %v, want %s", got, want)
	}
}

// Columnas de tipo date: el dia civil manda, con cualquier zona (CDMX negativa,
// Kolkata +5:30). Comparar el date contra un instante lo correria un dia.
func TestPostgres_AggregateDateColumnDateOnly(t *testing.T) {
	db := pgTZDB(t,
		dayRowPG(100, "2026-03-09"),
		dayRowPG(7, "2026-03-10"),
		dayRowPG(3, "2026-03-11"),
	)
	for _, zone := range []string{"America/Mexico_City", "Asia/Kolkata", "UTC"} {
		t.Run(zone, func(t *testing.T) {
			w, err := ResolveWindow(custom("2026-03-09", "2026-03-10"), mustLoc(t, zone), z("2026-06-01T00:00:00Z"))
			if err != nil {
				t.Fatal(err)
			}
			scalar := AggregateSpec{Table: "query_tz_rows", OrgID: orgA, Aggregate: "sum", Field: "amount", WindowField: "day", DateOnly: true}
			w.Apply(&scalar)
			res, err := Aggregate(context.Background(), db, scalar)
			if err != nil || res.Scalar == nil || *res.Scalar != 107 {
				t.Errorf("scalar = %+v %v, want 107", res, err)
			}
			group := scalar
			group.GroupBy = "day"
			gr, err := Aggregate(context.Background(), db, group)
			if err != nil || len(gr.Buckets) != 2 {
				t.Errorf("group = %+v %v", gr, err)
			}
			if got, want := pgSeries(t, db, custom("2026-03-09", "2026-03-10"), zone, IntervalDay, true), "2026-03-09=100,2026-03-10=7"; got != want {
				t.Errorf("date series = %s, want %s", got, want)
			}
		})
	}
	// Semana sobre una columna date: por la fecha guardada, sin zona.
	if got, want := pgSeries(t, db, custom("2026-03-09", "2026-03-15"), "Asia/Kolkata", IntervalWeek, true), "2026-03-09=110"; got != want {
		t.Errorf("date week series = %s, want %s", got, want)
	}
}

// Una columna timestamptz con el mismo filtro: instantes, no fechas.
func TestPostgres_AggregateTimestamptzScalarKolkata(t *testing.T) {
	db := pgTZDB(t,
		ts(1, "2026-03-08T18:29:00Z"), // 8 mar 23:59 IST
		ts(2, "2026-03-08T18:30:00Z"), // 9 mar 00:00 IST
		ts(4, "2026-03-09T18:29:00Z"), // 9 mar 23:59 IST
		ts(8, "2026-03-09T18:30:00Z"), // 10 mar 00:00 IST
	)
	w, err := ResolveWindow(custom("2026-03-09", "2026-03-09"), mustLoc(t, "Asia/Kolkata"), z("2026-06-01T00:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	spec := AggregateSpec{Table: "query_tz_rows", OrgID: orgA, Aggregate: "sum", Field: "amount", WindowField: "placed_at"}
	w.Apply(&spec)
	res, err := Aggregate(context.Background(), db, spec)
	if err != nil || res.Scalar == nil || *res.Scalar != 6 {
		t.Errorf("scalar = %+v %v, want 6", res, err)
	}
}
