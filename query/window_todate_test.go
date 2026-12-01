package query

import (
	"errors"
	"testing"
	"time"
)

// Modo «a la fecha»: el delta compara la MISMA duracion transcurrida.
func TestResolveWindow_ToDateComparable(t *testing.T) {
	utc := time.UTC
	mx := mustLoc(t, "America/Mexico_City")
	cases := []struct {
		name   string
		f      DashboardFilter
		loc    *time.Location
		now    string
		toDate bool
		curEnd string
		compS  string
		compE  string
		prevS  string // ventana previa completa
		prevE  string
	}{
		{"5 mar this_month previous_period = 1-5 feb (not 29 jan-28 feb)", DashboardFilter{Preset: "this_month", Compare: "previous_period"}, utc, "2026-03-05T10:00:00Z",
			true, "2026-03-06T00:00:00Z", "2026-02-01T00:00:00Z", "2026-02-06T00:00:00Z", "2026-02-01T00:00:00Z", "2026-03-01T00:00:00Z"},
		{"5 mar this_month same_period_last_year = 1-5 mar 2025", DashboardFilter{Preset: "this_month", Compare: "same_period_last_year"}, utc, "2026-03-05T10:00:00Z",
			true, "2026-03-06T00:00:00Z", "2025-03-01T00:00:00Z", "2025-03-06T00:00:00Z", "2025-03-01T00:00:00Z", "2025-04-01T00:00:00Z"},
		{"1 dic this_month previous_period = 1 nov only", DashboardFilter{Preset: "this_month", Compare: "previous_period"}, mx, "2026-12-01T20:00:00Z",
			true, "2026-12-02T06:00:00Z", "2026-11-01T06:00:00Z", "2026-11-02T06:00:00Z", "2026-11-01T06:00:00Z", "2026-12-01T06:00:00Z"},
		{"30 mar previous_period clamps to the 28 days of Feb", DashboardFilter{Preset: "this_month", Compare: "previous_period"}, utc, "2026-03-30T10:00:00Z",
			true, "2026-03-31T00:00:00Z", "2026-02-01T00:00:00Z", "2026-03-01T00:00:00Z", "2026-02-01T00:00:00Z", "2026-03-01T00:00:00Z"},
		{"29 feb 2028 same_period_last_year -> 28 feb 2027", DashboardFilter{Preset: "this_month", Compare: "same_period_last_year"}, utc, "2028-02-29T10:00:00Z",
			false, "2028-03-01T00:00:00Z", "2027-02-01T00:00:00Z", "2027-03-01T00:00:00Z", "2027-02-01T00:00:00Z", "2027-03-01T00:00:00Z"},
		{"28 feb 2028 same_period_last_year", DashboardFilter{Preset: "this_month", Compare: "same_period_last_year"}, utc, "2028-02-28T10:00:00Z",
			true, "2028-02-29T00:00:00Z", "2027-02-01T00:00:00Z", "2027-03-01T00:00:00Z", "2027-02-01T00:00:00Z", "2027-03-01T00:00:00Z"},
		{"this_week (wed) previous_period = same 3 days of last week", DashboardFilter{Preset: "this_week", Compare: "previous_period"}, utc, "2026-03-11T12:00:00Z",
			true, "2026-03-12T00:00:00Z", "2026-03-02T00:00:00Z", "2026-03-05T00:00:00Z", "2026-03-02T00:00:00Z", "2026-03-09T00:00:00Z"},
		{"this_year 5 mar previous_period = 1 jan..5 mar 2025", DashboardFilter{Preset: "this_year", Compare: "previous_period"}, utc, "2026-03-05T10:00:00Z",
			true, "2026-03-06T00:00:00Z", "2025-01-01T00:00:00Z", "2025-03-06T00:00:00Z", "2025-01-01T00:00:00Z", "2026-01-01T00:00:00Z"},
		{"this_year 29 feb 2028 same_period_last_year ends 28 feb 2027", DashboardFilter{Preset: "this_year", Compare: "same_period_last_year"}, utc, "2028-02-29T10:00:00Z",
			true, "2028-03-01T00:00:00Z", "2027-01-01T00:00:00Z", "2027-03-01T00:00:00Z", "2027-01-01T00:00:00Z", "2028-01-01T00:00:00Z"},
		// last_month es completo y se compara contra el mes anterior completo.
		{"last_month stays complete vs previous full month", DashboardFilter{Preset: "last_month", Compare: "previous_period"}, utc, "2026-03-05T10:00:00Z",
			false, "2026-03-01T00:00:00Z", "2026-01-01T00:00:00Z", "2026-02-01T00:00:00Z", "2026-01-01T00:00:00Z", "2026-02-01T00:00:00Z"},
		// rodantes: sin recorte
		{"last_7_days no cut", DashboardFilter{Preset: "last_7_days", Compare: "previous_period"}, utc, "2026-03-10T18:00:00Z",
			false, "2026-03-11T00:00:00Z", "2026-02-25T00:00:00Z", "2026-03-04T00:00:00Z", "2026-02-25T00:00:00Z", "2026-03-04T00:00:00Z"},
		// today: por hora (12:00 locales de CDMX contra ayer hasta las 12:00)
		{"today by hour", DashboardFilter{Preset: "today", Compare: "previous_period"}, mx, "2026-03-10T18:00:00Z",
			true, "2026-03-10T18:00:00Z", "2026-03-09T06:00:00Z", "2026-03-09T18:00:00Z", "2026-03-09T06:00:00Z", "2026-03-10T06:00:00Z"},
		// previous_period del 1-mar-2028 con today -> 29-feb
		{"1 mar 2028 today previous_period is 29 feb", DashboardFilter{Preset: "today", Compare: "previous_period"}, utc, "2028-03-01T00:00:00Z",
			false, "2028-03-02T00:00:00Z", "2028-02-29T00:00:00Z", "2028-03-01T00:00:00Z", "2028-02-29T00:00:00Z", "2028-03-01T00:00:00Z"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, err := ResolveWindow(c.f, c.loc, z(c.now))
			if err != nil {
				t.Fatal(err)
			}
			if c.name == "29 feb 2028 same_period_last_year -> 28 feb 2027" {
				// ultimo dia del mes: no hay recorte (hoy + 1 == fin)
				if w.ToDate {
					t.Error("last day of the month has nothing to cut")
				}
			} else if w.ToDate != c.toDate {
				t.Errorf("ToDate = %v, want %v", w.ToDate, c.toDate)
			}
			if !w.CurrentToDateEnd.Equal(z(c.curEnd)) {
				t.Errorf("CurrentToDateEnd = %s, want %s", w.CurrentToDateEnd.Format(time.RFC3339), c.curEnd)
			}
			if !w.ComparableStart.Equal(z(c.compS)) || !w.ComparableEnd.Equal(z(c.compE)) {
				t.Errorf("comparable = [%s, %s), want [%s, %s)", w.ComparableStart.Format(time.RFC3339), w.ComparableEnd.Format(time.RFC3339), c.compS, c.compE)
			}
			if !w.PrevStart.Equal(z(c.prevS)) || !w.PrevEnd.Equal(z(c.prevE)) {
				t.Errorf("prev = [%s, %s), want [%s, %s)", w.PrevStart.Format(time.RFC3339), w.PrevEnd.Format(time.RFC3339), c.prevS, c.prevE)
			}
			// Invariante: el tramo comparable nunca es mas largo que el actual.
			if w.ToDate && w.ComparableEnd.Sub(w.ComparableStart) > w.CurrentToDateEnd.Sub(w.Start)+time.Hour {
				t.Errorf("comparable longer than current to-date")
			}
		})
	}
}

func TestResolveWindow_CivilDates(t *testing.T) {
	w, err := ResolveWindow(DashboardFilter{Preset: "this_month", Compare: "previous_period"}, mustLoc(t, "Asia/Kolkata"), z("2026-03-05T10:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	d := func(y int, m time.Month, dd int) time.Time { return time.Date(y, m, dd, 0, 0, 0, 0, time.UTC) }
	if !w.StartDate.Equal(d(2026, 3, 1)) || !w.EndDate.Equal(d(2026, 4, 1)) ||
		!w.CurrentToDateEndDate.Equal(d(2026, 3, 6)) ||
		!w.ComparableStartDate.Equal(d(2026, 2, 1)) || !w.ComparableEndDate.Equal(d(2026, 2, 6)) ||
		!w.PrevStartDate.Equal(d(2026, 2, 1)) || !w.PrevEndDate.Equal(d(2026, 3, 1)) {
		t.Fatalf("civil dates: %+v", w)
	}
	// Apply* escriben tambien las fechas civiles.
	var s AggregateSpec
	w.ApplyComparable(&s)
	if !s.FromDate.Equal(d(2026, 2, 1)) || !s.ToDate.Equal(d(2026, 2, 6)) || !s.From.Equal(w.ComparableStart) {
		t.Fatalf("ApplyComparable: %+v", s)
	}
	w.ApplyCurrentToDate(&s)
	if !s.To.Equal(w.CurrentToDateEnd) || !s.ToDate.Equal(d(2026, 3, 6)) {
		t.Fatalf("ApplyCurrentToDate: %+v", s)
	}
}

func TestResolveWindow_MoreZones(t *testing.T) {
	cases := []struct {
		name, zone, now string
		f               DashboardFilter
		start, end      string
	}{
		{"CDMX julio 2026 sin DST: 06:00Z", "America/Mexico_City", "2026-07-10T12:00:00Z", DashboardFilter{Preset: "today"}, "2026-07-10T06:00:00Z", "2026-07-11T06:00:00Z"},
		{"Kolkata +5:30", "Asia/Kolkata", "2026-03-10T20:00:00Z", DashboardFilter{Preset: "today"}, "2026-03-10T18:30:00Z", "2026-03-11T18:30:00Z"},
		{"Kathmandu +5:45", "Asia/Kathmandu", "2026-03-10T20:00:00Z", DashboardFilter{Preset: "today"}, "2026-03-10T18:15:00Z", "2026-03-11T18:15:00Z"},
		{"last_week con week_start domingo", "UTC", "2026-03-11T12:00:00Z", DashboardFilter{Preset: "last_week", WeekStart: "sunday"}, "2026-03-01T00:00:00Z", "2026-03-08T00:00:00Z"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, err := ResolveWindow(c.f, mustLoc(t, c.zone), z(c.now))
			if err != nil || !w.Start.Equal(z(c.start)) || !w.End.Equal(z(c.end)) {
				t.Fatalf("[%s, %s) err=%v, want [%s, %s)", w.Start.Format(time.RFC3339), w.End.Format(time.RFC3339), err, c.start, c.end)
			}
		})
	}
}

// America/Santiago salta de 23:59 a 01:00 el 6 sep 2026: la medianoche no existe.
func TestResolveWindow_SantiagoNonexistentMidnight(t *testing.T) {
	cl := mustLoc(t, "America/Santiago")
	w, err := ResolveWindow(DashboardFilter{Preset: "today"}, cl, z("2026-09-06T15:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	ls, le := w.Start.In(cl), w.End.In(cl)
	if ls.Day() != 6 || ls.Month() != time.September || ls.Hour() > 1 {
		t.Errorf("start %s must be the first instant of Sep 6 local", ls)
	}
	if le.Day() != 7 || le.Hour() != 0 {
		t.Errorf("end %s must be Sep 7 00:00 local", le)
	}
	if !w.End.After(w.Start) || w.End.Sub(w.Start) > 24*time.Hour || w.End.Sub(w.Start) < 22*time.Hour {
		t.Errorf("day length = %s", w.End.Sub(w.Start))
	}
	// el dia siguiente arranca donde termina este (sin hueco ni solape)
	next, _ := ResolveWindow(DashboardFilter{Preset: "today"}, cl, z("2026-09-07T15:00:00Z"))
	if !next.Start.Equal(w.End) {
		t.Errorf("days not contiguous: %s vs %s", next.Start, w.End)
	}
}

func TestZoneValidation(t *testing.T) {
	now := z("2026-03-10T12:00:00Z")
	bad := []string{"Local", "/etc/localtime", "../../x", "UTC-6", "America/Mexico_City ", "", "utc", "mexico_city"}
	for _, name := range bad {
		if _, err := ResolveWindow(DashboardFilter{Preset: "today", TZ: name}, nil, now); name != "" && !errors.Is(err, ErrFilterTZ) {
			t.Errorf("tz %q accepted: %v", name, err)
		}
	}
	// zonas que el host entrega: la del servidor y las fijas se rechazan.
	for name, loc := range map[string]*time.Location{"time.Local": time.Local, "FixedZone": time.FixedZone("UTC-6", -6*3600), "FixedZone IANA name": time.FixedZone("America/Mexico_City", -6*3600)} {
		if _, err := ResolveWindow(DashboardFilter{Preset: "today"}, loc, now); !errors.Is(err, ErrFilterTZ) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
	for _, ok := range []string{"UTC", "America/Mexico_City", "Asia/Kolkata", "Etc/GMT+6"} {
		if _, err := ResolveWindow(DashboardFilter{Preset: "today", TZ: ok}, nil, now); err != nil {
			t.Errorf("tz %q rejected: %v", ok, err)
		}
	}
	for _, alias := range []string{"UTC", "Etc/UTC", "GMT", "Zulu"} {
		if !isUTCName(alias) {
			t.Errorf("%s must count as UTC", alias)
		}
	}
	if isUTCName("America/Mexico_City") {
		t.Error("CDMX is not UTC")
	}
}
