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
}

func (tzPGRow) TableName() string { return "query_tz_rows" }

// TestPostgres_AggregateSeriesLocalDays: la serie por dia agrupa por dia LOCAL
// del negocio (date_trunc sobre `col AT TIME ZONE`), no por dia UTC. El job
// postgres del CI la ejecuta y exige que no se salte.
func TestPostgres_AggregateSeriesLocalDays(t *testing.T) {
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
	rows := []tzPGRow{
		{OrganizationID: orgA, Amount: 100, PlacedAt: z("2026-03-10T05:30:00Z")}, // 9 mar 23:30 CDMX
		{OrganizationID: orgA, Amount: 7, PlacedAt: z("2026-03-10T06:30:00Z")},   // 10 mar 00:30 CDMX
		{OrganizationID: orgA, Amount: 1, PlacedAt: z("2026-03-11T05:59:00Z")},   // 10 mar 23:59 CDMX
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	mx := mustLoc(t, "America/Mexico_City")
	w, err := ResolveWindow(DashboardFilter{Preset: "custom", From: "2026-03-09", To: "2026-03-10"}, mx, z("2026-06-01T00:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	spec := AggregateSpec{Table: "query_tz_rows", OrgID: orgA, Aggregate: "sum", Field: "amount",
		DateField: "placed_at", Interval: IntervalDay}
	w.Apply(&spec)
	res, err := Aggregate(context.Background(), db, spec)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range res.Buckets {
		got = append(got, fmt.Sprintf("%s=%v", b.Key, b.Value))
	}
	if want := "2026-03-09=100,2026-03-10=8"; strings.Join(got, ",") != want {
		t.Errorf("local-day series = %v, want %s", got, want)
	}

	// Control: sin Location el mismo dato se agrupa por dia UTC (comportamiento previo).
	spec.Location = nil
	spec.From, spec.To = z("2026-03-09T00:00:00Z"), z("2026-03-12T00:00:00Z")
	res, err = Aggregate(context.Background(), db, spec)
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	for _, b := range res.Buckets {
		got = append(got, fmt.Sprintf("%s=%v", b.Key, b.Value))
	}
	if want := "2026-03-09=0,2026-03-10=107,2026-03-11=1"; strings.Join(got, ",") != want {
		t.Errorf("UTC series = %v, want %s", got, want)
	}
}
