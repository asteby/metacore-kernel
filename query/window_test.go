package query

import (
	"errors"
	"testing"
	"time"
	_ "time/tzdata" // zonas IANA disponibles tambien en Windows/CI minimo

	"github.com/google/uuid"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("zona %s: %v", name, err)
	}
	return l
}

func z(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestResolveWindow_Table(t *testing.T) {
	mx := mustLoc(t, "America/Mexico_City")
	ny := mustLoc(t, "America/New_York")
	utc := time.UTC

	cases := []struct {
		name   string
		f      DashboardFilter
		loc    *time.Location
		now    string
		start  string
		end    string
		days   int
		prevS  string // vacio = sin previa
		prevE  string
		wantOK bool
	}{
		// --- zona del negocio: el dia local manda, no el UTC.
		{name: "today MX at 23:30 local still is local day Mar 9", f: DashboardFilter{Preset: "today"}, loc: mx,
			now: "2026-03-10T05:30:00Z", start: "2026-03-09T06:00:00Z", end: "2026-03-10T06:00:00Z", days: 1},
		{name: "same instant in UTC is Mar 10", f: DashboardFilter{Preset: "today"}, loc: utc,
			now: "2026-03-10T05:30:00Z", start: "2026-03-10T00:00:00Z", end: "2026-03-11T00:00:00Z", days: 1},
		{name: "today NY 23:30 EDT", f: DashboardFilter{Preset: "today"}, loc: ny,
			now: "2026-03-10T03:30:00Z", start: "2026-03-09T04:00:00Z", end: "2026-03-10T04:00:00Z", days: 1},
		// --- DST: dias de 23 y 25 horas, la frontera no se corre.
		{name: "NY spring-forward day is 23h", f: DashboardFilter{Preset: "today"}, loc: ny,
			now: "2026-03-08T17:00:00Z", start: "2026-03-08T05:00:00Z", end: "2026-03-09T04:00:00Z", days: 1},
		{name: "NY fall-back day is 25h", f: DashboardFilter{Preset: "today"}, loc: ny,
			now: "2026-11-01T12:00:00Z", start: "2026-11-01T04:00:00Z", end: "2026-11-02T05:00:00Z", days: 1},
		{name: "custom across DST + previous_period (3 days)", f: DashboardFilter{Preset: "custom", From: "2026-03-07", To: "2026-03-09", Compare: "previous_period"}, loc: ny,
			now: "2026-06-01T00:00:00Z", start: "2026-03-07T05:00:00Z", end: "2026-03-10T04:00:00Z", days: 3,
			prevS: "2026-03-04T05:00:00Z", prevE: "2026-03-07T05:00:00Z"},
		// --- rodantes
		{name: "last_7_days MX + previous_period contiguous", f: DashboardFilter{Preset: "last_7_days", Compare: "previous_period"}, loc: mx,
			now: "2026-03-10T18:00:00Z", start: "2026-03-04T06:00:00Z", end: "2026-03-11T06:00:00Z", days: 7,
			prevS: "2026-02-25T06:00:00Z", prevE: "2026-03-04T06:00:00Z"},
		{name: "last_30_days UTC", f: DashboardFilter{Preset: "last_30_days"}, loc: utc,
			now: "2026-03-10T18:00:00Z", start: "2026-02-09T00:00:00Z", end: "2026-03-11T00:00:00Z", days: 30},
		// --- meses 28/29/30/31 y bisiesto
		{name: "this_month Feb 2026 = 28 days", f: DashboardFilter{Preset: "this_month"}, loc: utc,
			now: "2026-02-15T10:00:00Z", start: "2026-02-01T00:00:00Z", end: "2026-03-01T00:00:00Z", days: 28},
		{name: "this_month Feb 2028 (leap) = 29 days", f: DashboardFilter{Preset: "this_month"}, loc: utc,
			now: "2028-02-15T10:00:00Z", start: "2028-02-01T00:00:00Z", end: "2028-03-01T00:00:00Z", days: 29},
		{name: "this_month Apr = 30 days", f: DashboardFilter{Preset: "this_month"}, loc: utc,
			now: "2026-04-30T23:59:59Z", start: "2026-04-01T00:00:00Z", end: "2026-05-01T00:00:00Z", days: 30},
		{name: "this_month May = 31 days", f: DashboardFilter{Preset: "this_month"}, loc: utc,
			now: "2026-05-01T00:00:00Z", start: "2026-05-01T00:00:00Z", end: "2026-06-01T00:00:00Z", days: 31},
		{name: "this_month Mar previous_period = previous calendar month (Feb)", f: DashboardFilter{Preset: "this_month", Compare: "previous_period"}, loc: utc,
			now: "2026-03-15T00:00:00Z", start: "2026-03-01T00:00:00Z", end: "2026-04-01T00:00:00Z", days: 31,
			prevS: "2026-02-01T00:00:00Z", prevE: "2026-03-01T00:00:00Z"},
		{name: "last_month from Mar 2028 = full leap Feb", f: DashboardFilter{Preset: "last_month"}, loc: utc,
			now: "2028-03-31T23:00:00Z", start: "2028-02-01T00:00:00Z", end: "2028-03-01T00:00:00Z", days: 29},
		{name: "last_month from Jan crosses the year", f: DashboardFilter{Preset: "last_month"}, loc: utc,
			now: "2026-01-15T00:00:00Z", start: "2025-12-01T00:00:00Z", end: "2026-01-01T00:00:00Z", days: 31},
		{name: "last_month MX uses the local month (UTC already Apr 1)", f: DashboardFilter{Preset: "last_month"}, loc: mx,
			now: "2026-04-01T03:00:00Z", start: "2026-02-01T06:00:00Z", end: "2026-03-01T06:00:00Z", days: 28},
		{name: "this_year", f: DashboardFilter{Preset: "this_year"}, loc: utc,
			now: "2026-07-04T00:00:00Z", start: "2026-01-01T00:00:00Z", end: "2027-01-01T00:00:00Z", days: 365},
		{name: "this_year leap", f: DashboardFilter{Preset: "this_year"}, loc: utc,
			now: "2028-07-04T00:00:00Z", start: "2028-01-01T00:00:00Z", end: "2029-01-01T00:00:00Z", days: 366},
		// --- semanas (2026-03-11 es miercoles)
		{name: "this_week monday start", f: DashboardFilter{Preset: "this_week"}, loc: utc,
			now: "2026-03-11T12:00:00Z", start: "2026-03-09T00:00:00Z", end: "2026-03-16T00:00:00Z", days: 7},
		{name: "this_week sunday start", f: DashboardFilter{Preset: "this_week", WeekStart: "sunday"}, loc: utc,
			now: "2026-03-11T12:00:00Z", start: "2026-03-08T00:00:00Z", end: "2026-03-15T00:00:00Z", days: 7},
		{name: "last_week monday start", f: DashboardFilter{Preset: "last_week"}, loc: utc,
			now: "2026-03-11T12:00:00Z", start: "2026-03-02T00:00:00Z", end: "2026-03-09T00:00:00Z", days: 7},
		{name: "this_week on the start weekday itself", f: DashboardFilter{Preset: "this_week"}, loc: utc,
			now: "2026-03-09T00:00:00Z", start: "2026-03-09T00:00:00Z", end: "2026-03-16T00:00:00Z", days: 7},
		// --- personalizado
		{name: "custom MX whole March", f: DashboardFilter{Preset: "custom", From: "2026-03-01", To: "2026-03-31"}, loc: mx,
			now: "2026-06-01T00:00:00Z", start: "2026-03-01T06:00:00Z", end: "2026-04-01T06:00:00Z", days: 31},
		{name: "from/to without preset is custom", f: DashboardFilter{From: "2026-03-01", To: "2026-03-01"}, loc: utc,
			now: "2026-06-01T00:00:00Z", start: "2026-03-01T00:00:00Z", end: "2026-03-02T00:00:00Z", days: 1},
		{name: "custom at the 400-day cap", f: DashboardFilter{Preset: "custom", From: "2025-01-01", To: "2026-02-04"}, loc: utc,
			now: "2026-06-01T00:00:00Z", start: "2025-01-01T00:00:00Z", end: "2026-02-05T00:00:00Z", days: 400},
		// --- mismo periodo del anio anterior
		{name: "same_period_last_year this_month Feb 2028 -> Feb 2027", f: DashboardFilter{Preset: "this_month", Compare: "same_period_last_year"}, loc: utc,
			now: "2028-02-15T00:00:00Z", start: "2028-02-01T00:00:00Z", end: "2028-03-01T00:00:00Z", days: 29,
			prevS: "2027-02-01T00:00:00Z", prevE: "2027-03-01T00:00:00Z"},
		{name: "same_period_last_year of Feb 29 is Feb 28", f: DashboardFilter{Preset: "custom", From: "2028-02-29", To: "2028-02-29", Compare: "same_period_last_year"}, loc: utc,
			now: "2028-06-01T00:00:00Z", start: "2028-02-29T00:00:00Z", end: "2028-03-01T00:00:00Z", days: 1,
			prevS: "2027-02-28T00:00:00Z", prevE: "2027-03-01T00:00:00Z"},
		{name: "same_period_last_year across Feb of a leap year keeps the dates", f: DashboardFilter{Preset: "custom", From: "2028-02-20", To: "2028-03-05", Compare: "same_period_last_year"}, loc: utc,
			now: "2028-06-01T00:00:00Z", start: "2028-02-20T00:00:00Z", end: "2028-03-06T00:00:00Z", days: 15,
			prevS: "2027-02-20T00:00:00Z", prevE: "2027-03-06T00:00:00Z"},
		{name: "same_period_last_year NY follows the DST of last year", f: DashboardFilter{Preset: "this_month", Compare: "same_period_last_year"}, loc: ny,
			now: "2026-03-15T12:00:00Z", start: "2026-03-01T05:00:00Z", end: "2026-04-01T04:00:00Z", days: 31,
			prevS: "2025-03-01T05:00:00Z", prevE: "2025-04-01T04:00:00Z"},
		{name: "compare none gives no previous", f: DashboardFilter{Preset: "today", Compare: "none"}, loc: utc,
			now: "2026-03-10T05:30:00Z", start: "2026-03-10T00:00:00Z", end: "2026-03-11T00:00:00Z", days: 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, err := ResolveWindow(c.f, c.loc, z(c.now))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !w.Bounded {
				t.Fatal("window not bounded")
			}
			if !w.Start.Equal(z(c.start)) || !w.End.Equal(z(c.end)) {
				t.Errorf("window = [%s, %s), want [%s, %s)", w.Start.Format(time.RFC3339), w.End.Format(time.RFC3339), c.start, c.end)
			}
			if w.Days != c.days {
				t.Errorf("days = %d, want %d", w.Days, c.days)
			}
			if c.prevS == "" {
				if w.HasPrev {
					t.Errorf("unexpected previous window %s..%s", w.PrevStart, w.PrevEnd)
				}
				return
			}
			if !w.HasPrev || !w.PrevStart.Equal(z(c.prevS)) || !w.PrevEnd.Equal(z(c.prevE)) {
				t.Errorf("previous = [%s, %s) has=%v, want [%s, %s)", w.PrevStart.Format(time.RFC3339), w.PrevEnd.Format(time.RFC3339), w.HasPrev, c.prevS, c.prevE)
			}
		})
	}
}

// Un pedido a las 23:30 hora de Mexico cae en el dia local, no en el de UTC.
func TestResolveWindow_OrderAt2330LocalLandsInLocalDay(t *testing.T) {
	mx := mustLoc(t, "America/Mexico_City")
	order := z("2026-03-10T05:30:00Z") // 9 mar 23:30 en CDMX
	in := func(w Window) bool { return !order.Before(w.Start) && order.Before(w.End) }

	mar9, _ := ResolveWindow(DashboardFilter{Preset: "custom", From: "2026-03-09", To: "2026-03-09"}, mx, z("2026-06-01T00:00:00Z"))
	mar10, _ := ResolveWindow(DashboardFilter{Preset: "custom", From: "2026-03-10", To: "2026-03-10"}, mx, z("2026-06-01T00:00:00Z"))
	if !in(mar9) || in(mar10) {
		t.Fatalf("23:30 local must belong to Mar 9 only: in9=%v in10=%v", in(mar9), in(mar10))
	}
	// y en UTC (comportamiento de los tokens) cae en el 10: por eso el filtro manda.
	utc10, _ := ResolveWindow(DashboardFilter{Preset: "custom", From: "2026-03-10", To: "2026-03-10"}, time.UTC, z("2026-06-01T00:00:00Z"))
	if !in(utc10) {
		t.Fatal("control: in UTC the same order is on Mar 10")
	}
}

func TestResolveWindow_Errors(t *testing.T) {
	now := z("2026-03-10T12:00:00Z")
	u1 := uuid.NewString()
	cases := []struct {
		name string
		f    DashboardFilter
		want error
	}{
		{"from after to", DashboardFilter{Preset: "custom", From: "2026-03-10", To: "2026-03-09"}, ErrFilterOrder},
		{"401 days", DashboardFilter{Preset: "custom", From: "2025-01-01", To: "2026-02-05"}, ErrFilterTooLong},
		{"unknown preset", DashboardFilter{Preset: "yesterday"}, ErrFilterPreset},
		{"custom without dates", DashboardFilter{Preset: "custom"}, ErrFilterMissing},
		{"custom with only from", DashboardFilter{Preset: "custom", From: "2026-03-01"}, ErrFilterMissing},
		{"dates with a non custom preset", DashboardFilter{Preset: "today", From: "2026-03-01", To: "2026-03-02"}, ErrFilterConflict},
		{"month 13", DashboardFilter{Preset: "custom", From: "2026-13-01", To: "2026-13-02"}, ErrFilterDate},
		{"datetime not date", DashboardFilter{Preset: "custom", From: "2026-03-01T00:00:00Z", To: "2026-03-02"}, ErrFilterDate},
		{"unknown compare", DashboardFilter{Preset: "today", Compare: "last_quarter"}, ErrFilterCompare},
		{"compare without period", DashboardFilter{Compare: "previous_period"}, ErrFilterMissing},
		{"unknown tz", DashboardFilter{Preset: "today", TZ: "Mars/Olympus"}, ErrFilterTZ},
		{"tz with sql", DashboardFilter{Preset: "today", TZ: "UTC'; DROP"}, ErrFilterTZ},
		{"bad branch", DashboardFilter{Preset: "today", Branches: []string{u1, "nope"}}, ErrFilterBranch},
		{"bad week_start", DashboardFilter{Preset: "this_week", WeekStart: "lunes"}, ErrFilterWeek},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := c.f.Validate(); !errors.Is(err, c.want) {
				t.Errorf("Validate = %v, want %v", err, c.want)
			}
			if _, err := ResolveWindow(c.f, time.UTC, now); !errors.Is(err, c.want) {
				t.Errorf("ResolveWindow = %v, want %v", err, c.want)
			}
		})
	}
	tooMany := make([]string, MaxFilterBranches+1)
	for i := range tooMany {
		tooMany[i] = uuid.NewString()
	}
	if err := (DashboardFilter{Preset: "today", Branches: tooMany}).Validate(); !errors.Is(err, ErrFilterBranch) {
		t.Errorf("too many branches = %v", err)
	}
	if err := (DashboardFilter{Preset: "today", Branches: []string{u1}}).Validate(); err != nil {
		t.Errorf("valid branch rejected: %v", err)
	}
}

func TestResolveWindow_ZonePrecedenceAndEmpty(t *testing.T) {
	now := z("2026-03-10T05:30:00Z")
	// Sin zona del negocio: usa f.TZ.
	w, err := ResolveWindow(DashboardFilter{Preset: "today", TZ: "America/Mexico_City"}, nil, now)
	if err != nil || !w.Start.Equal(z("2026-03-09T06:00:00Z")) {
		t.Fatalf("tz fallback: %v %v", w.Start, err)
	}
	// La del negocio gana sobre la del cliente.
	w, _ = ResolveWindow(DashboardFilter{Preset: "today", TZ: "America/Mexico_City"}, time.UTC, now)
	if !w.Start.Equal(z("2026-03-10T00:00:00Z")) {
		t.Fatalf("business zone must win: %v", w.Start)
	}
	// Sin nada: UTC.
	w, _ = ResolveWindow(DashboardFilter{Preset: "today"}, nil, now)
	if !w.Start.Equal(z("2026-03-10T00:00:00Z")) {
		t.Fatalf("default UTC: %v", w.Start)
	}
	// Filtro vacio: sin periodo, Apply no toca el spec (regresion).
	w, err = ResolveWindow(DashboardFilter{}, nil, now)
	if err != nil || w.Bounded || !(DashboardFilter{}).IsZero() {
		t.Fatalf("empty filter must be unbounded: %+v %v", w, err)
	}
	spec := AggregateSpec{Range: RangeThisMonth}
	w.Apply(&spec)
	if !spec.From.IsZero() || !spec.To.IsZero() || spec.Range != RangeThisMonth || spec.Location != nil {
		t.Fatalf("Apply on an unbounded window mutated the spec: %+v", spec)
	}
	if w.ApplyPrevious(&spec) {
		t.Fatal("ApplyPrevious must be false without a window")
	}
}

func TestWindow_ApplyAndApplyPrevious(t *testing.T) {
	mx := mustLoc(t, "America/Mexico_City")
	w, err := ResolveWindow(DashboardFilter{Preset: "today", Compare: "previous_period"}, mx, z("2026-03-10T18:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	var s AggregateSpec
	w.Apply(&s)
	if !s.From.Equal(w.Start) || !s.To.Equal(w.End) || s.Location != mx {
		t.Fatalf("Apply: %+v", s)
	}
	if !w.ApplyPrevious(&s) || !s.From.Equal(w.PrevStart) || !s.To.Equal(w.PrevEnd) {
		t.Fatalf("ApplyPrevious: %+v", s)
	}
	w2, _ := ResolveWindow(DashboardFilter{Preset: "today"}, mx, z("2026-03-10T18:00:00Z"))
	if w2.ApplyPrevious(&s) {
		t.Fatal("ApplyPrevious without compare must be false")
	}
}
