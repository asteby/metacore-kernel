package query

import (
	"testing"
	"time"
)

// this_*: el comparable termina a la misma hora del dia civil comparable que
// hoy lleva transcurrida (no el ultimo dia completo). Relojes fijos.
func TestResolveWindow_ComparableElapsed(t *testing.T) {
	utc := time.UTC
	mx := mustLoc(t, "America/Mexico_City")
	ny := mustLoc(t, "America/New_York")
	cases := []struct {
		name   string
		f      DashboardFilter
		loc    *time.Location
		now    string
		compS  string
		compE  string
		prevE  string
		toDate bool
	}{
		{"1 dic 00:00:01 MX this_month: 1 s del 1-nov, no el dia completo",
			DashboardFilter{Preset: "this_month", Compare: "previous_period"}, mx, "2026-12-01T06:00:01Z",
			"2026-11-01T06:00:00Z", "2026-11-01T06:00:01Z", "2026-12-01T06:00:00Z", true},
		{"1 dic 10:00 MX this_month: 1-nov hasta las 10:00",
			DashboardFilter{Preset: "this_month", Compare: "previous_period"}, mx, "2026-12-01T16:00:00Z",
			"2026-11-01T06:00:00Z", "2026-11-01T16:00:00Z", "2026-12-01T06:00:00Z", true},
		{"1 dic 10:00 MX this_year previous_period",
			DashboardFilter{Preset: "this_year", Compare: "previous_period"}, mx, "2026-12-01T16:00:00Z",
			"2025-01-01T06:00:00Z", "2025-12-01T16:00:00Z", "2026-01-01T06:00:00Z", true},
		{"1 dic 10:00 MX this_year same_period_last_year",
			DashboardFilter{Preset: "this_year", Compare: "same_period_last_year"}, mx, "2026-12-01T16:00:00Z",
			"2025-01-01T06:00:00Z", "2025-12-01T16:00:00Z", "2026-01-01T06:00:00Z", true},
		{"1 dic 10:00 MX this_month same_period_last_year",
			DashboardFilter{Preset: "this_month", Compare: "same_period_last_year"}, mx, "2026-12-01T16:00:00Z",
			"2025-12-01T06:00:00Z", "2025-12-01T16:00:00Z", "2026-01-01T06:00:00Z", true},
		// 31-mar (ultimo dia) contra febrero de 28 dias: tope en el fin de febrero.
		{"31 mar 10:00 this_month vs feb (tope)",
			DashboardFilter{Preset: "this_month", Compare: "previous_period"}, utc, "2026-03-31T10:00:00Z",
			"2026-02-01T00:00:00Z", "2026-03-01T00:00:00Z", "2026-03-01T00:00:00Z", true},
		{"30 mar 10:00 this_month vs feb (tope)",
			DashboardFilter{Preset: "this_month", Compare: "previous_period"}, utc, "2026-03-30T10:00:00Z",
			"2026-02-01T00:00:00Z", "2026-03-01T00:00:00Z", "2026-03-01T00:00:00Z", true},
		{"28 mar 10:00 this_month vs feb: 27 d 10 h, dentro de feb",
			DashboardFilter{Preset: "this_month", Compare: "previous_period"}, utc, "2026-03-28T10:00:00Z",
			"2026-02-01T00:00:00Z", "2026-02-28T10:00:00Z", "2026-03-01T00:00:00Z", true},
		// ultimo dia de un mes corto contra uno largo: no es el previo completo.
		{"28 feb 10:00 this_month vs ene (ultimo dia, recorta)",
			DashboardFilter{Preset: "this_month", Compare: "previous_period"}, utc, "2026-02-28T10:00:00Z",
			"2026-01-01T00:00:00Z", "2026-01-28T10:00:00Z", "2026-02-01T00:00:00Z", true},
		// bisiesto
		{"29 feb 2028 10:00 same_period_last_year: 29-feb -> 28-feb-2027 completo (tope)",
			DashboardFilter{Preset: "this_month", Compare: "same_period_last_year"}, utc, "2028-02-29T10:00:00Z",
			"2027-02-01T00:00:00Z", "2027-03-01T00:00:00Z", "2027-03-01T00:00:00Z", true},
		{"29 feb 2028 10:00 this_month previous_period vs ene",
			DashboardFilter{Preset: "this_month", Compare: "previous_period"}, utc, "2028-02-29T10:00:00Z",
			"2028-01-01T00:00:00Z", "2028-01-29T10:00:00Z", "2028-02-01T00:00:00Z", true},
		{"1 mar 2028 10:00 this_month previous_period vs feb bisiesto",
			DashboardFilter{Preset: "this_month", Compare: "previous_period"}, utc, "2028-03-01T10:00:00Z",
			"2028-02-01T00:00:00Z", "2028-02-01T10:00:00Z", "2028-03-01T00:00:00Z", true},
		// semanas con week_start
		{"this_week lunes miercoles 12:00",
			DashboardFilter{Preset: "this_week", Compare: "previous_period"}, utc, "2026-03-11T12:00:00Z",
			"2026-03-02T00:00:00Z", "2026-03-04T12:00:00Z", "2026-03-09T00:00:00Z", true},
		{"this_week week_start=sunday, miercoles 12:00",
			DashboardFilter{Preset: "this_week", WeekStart: "sunday", Compare: "previous_period"}, utc, "2026-03-11T12:00:00Z",
			"2026-03-01T00:00:00Z", "2026-03-04T12:00:00Z", "2026-03-08T00:00:00Z", true},
		{"this_week domingo (ultimo dia de la semana lunes) 10:00 recorta",
			DashboardFilter{Preset: "this_week", Compare: "previous_period"}, utc, "2026-03-15T10:00:00Z",
			"2026-03-02T00:00:00Z", "2026-03-08T10:00:00Z", "2026-03-09T00:00:00Z", true},
		// DST: la duracion transcurrida es absoluta (igual que today por hora).
		{"NY primavera: domingo 8-mar 12:00 EDT (11 h desde las 00:00 EST)",
			DashboardFilter{Preset: "this_week", WeekStart: "sunday", Compare: "previous_period"}, ny, "2026-03-08T16:00:00Z",
			"2026-03-01T05:00:00Z", "2026-03-01T16:00:00Z", "2026-03-08T05:00:00Z", true},
		{"NY otono: 1-nov 12:00 EST (13 h desde las 00:00 EDT)",
			DashboardFilter{Preset: "this_month", Compare: "previous_period"}, ny, "2026-11-01T17:00:00Z",
			"2026-10-01T04:00:00Z", "2026-10-01T17:00:00Z", "2026-11-01T04:00:00Z", true},
		// Semana que empieza el lunes 28-feb-2028 y now = 29-feb 00:00:00: yoy no queda vacio.
		{"this_week lunes 28-feb-2028, yoy a las 29-feb 00:00:00 no es vacio",
			DashboardFilter{Preset: "this_week", Compare: "same_period_last_year"}, utc, "2028-02-29T00:00:00Z",
			"2027-02-28T00:00:00Z", "2027-03-01T00:00:00Z", "2027-03-06T00:00:00Z", true},
		// yoy anclado al dia civil: misma fecha, misma hora (bisiesto).
		{"yoy this_year 2028-03-05 10:00 -> 2027-03-05 10:00 (no el dia completo)",
			DashboardFilter{Preset: "this_year", Compare: "same_period_last_year"}, utc, "2028-03-05T10:00:00Z",
			"2027-01-01T00:00:00Z", "2027-03-05T10:00:00Z", "2028-01-01T00:00:00Z", true},
		{"yoy this_year 2029-03-05 10:00 -> 2028-03-05 10:00 (mismas fechas)",
			DashboardFilter{Preset: "this_year", Compare: "same_period_last_year"}, utc, "2029-03-05T10:00:00Z",
			"2028-01-01T00:00:00Z", "2028-03-05T10:00:00Z", "2029-01-01T00:00:00Z", true},
		// previous_period de this_year cuenta DIAS (64), no fechas: 4-mar-2028.
		{"previous_period this_year 2029-03-05 10:00 cuenta dias: 2028-03-04 10:00",
			DashboardFilter{Preset: "this_year", Compare: "previous_period"}, utc, "2029-03-05T10:00:00Z",
			"2028-01-01T00:00:00Z", "2028-03-04T10:00:00Z", "2029-01-01T00:00:00Z", true},
		{"31 dic this_year previous_period: 31-dic-2025 10:00",
			DashboardFilter{Preset: "this_year", Compare: "previous_period"}, utc, "2026-12-31T10:00:00Z",
			"2025-01-01T00:00:00Z", "2025-12-31T10:00:00Z", "2026-01-01T00:00:00Z", true},
		{"31 dic this_year yoy: 31-dic-2025 10:00",
			DashboardFilter{Preset: "this_year", Compare: "same_period_last_year"}, utc, "2026-12-31T10:00:00Z",
			"2025-01-01T00:00:00Z", "2025-12-31T10:00:00Z", "2026-01-01T00:00:00Z", true},
		{"semana que cruza el anio: viernes 1-ene-2027 10:00",
			DashboardFilter{Preset: "this_week", Compare: "previous_period"}, utc, "2027-01-01T10:00:00Z",
			"2026-12-21T00:00:00Z", "2026-12-25T10:00:00Z", "2026-12-28T00:00:00Z", true},
		// DST a mitad de mes: el comparable conserva la hora de reloj (10:00).
		{"NY 20-mar 10:00 EDT vs 20-feb 10:00 EST (1 h de DST no se arrastra)",
			DashboardFilter{Preset: "this_month", Compare: "previous_period"}, ny, "2026-03-20T14:00:00Z",
			"2026-02-01T05:00:00Z", "2026-02-20T15:00:00Z", "2026-03-01T05:00:00Z", true},
		// Santiago: 6-sep-2026 la medianoche local no existe; el dia empieza a las 01:00.
		{"Santiago dia de cambio de horario",
			DashboardFilter{Preset: "this_month", Compare: "previous_period"}, mustLoc(t, "America/Santiago"), "2026-09-06T15:00:00Z",
			"2026-08-01T04:00:00Z", "2026-08-06T15:00:00Z", "2026-09-01T04:00:00Z", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, err := ResolveWindow(c.f, c.loc, z(c.now))
			if err != nil {
				t.Fatal(err)
			}
			if w.ToDate != c.toDate {
				t.Errorf("ToDate = %v, want %v", w.ToDate, c.toDate)
			}
			if !w.ComparableStart.Equal(z(c.compS)) || !w.ComparableEnd.Equal(z(c.compE)) {
				t.Errorf("comparable = [%s, %s), want [%s, %s)", w.ComparableStart.Format(time.RFC3339), w.ComparableEnd.Format(time.RFC3339), c.compS, c.compE)
			}
			// El actual llega hasta AHORA; la fecha civil (columnas date) es de dia completo.
			if !w.CurrentToDateEnd.Equal(z(c.now)) {
				t.Errorf("CurrentToDateEnd = %s, want now %s", w.CurrentToDateEnd.Format(time.RFC3339), c.now)
			}
			if !w.CurrentToDateEndDate.After(w.StartDate) || w.CurrentToDateEndDate.After(w.EndDate) {
				t.Errorf("CurrentToDateEndDate = %s must stay a whole-day civil date", w.CurrentToDateEndDate)
			}
			if !w.PrevEnd.Equal(z(c.prevE)) {
				t.Errorf("PrevEnd = %s, want %s", w.PrevEnd.Format(time.RFC3339), c.prevE)
			}
			if w.ComparableEnd.After(w.PrevEnd) || w.ComparableEnd.Before(w.ComparableStart) {
				t.Errorf("comparable end outside [ComparableStart, PrevEnd]")
			}
			// Las fechas civiles (columnas date) siguen siendo de dia completo.
			if !w.ComparableEndDate.After(w.ComparableStartDate) {
				t.Errorf("ComparableEndDate must stay a whole-day civil date")
			}
		})
	}
}

// last_* (y rodantes/custom) no se recortan: el comparable es el previo completo
// aunque el reloj este a media manana.
func TestResolveWindow_LastPresetsStayComplete(t *testing.T) {
	mx := mustLoc(t, "America/Mexico_City")
	for _, p := range []string{"last_week", "last_month", "last_7_days", "last_30_days"} {
		t.Run(p, func(t *testing.T) {
			w, err := ResolveWindow(DashboardFilter{Preset: p, Compare: "previous_period"}, mx, z("2026-12-01T16:00:00Z"))
			if err != nil {
				t.Fatal(err)
			}
			if w.ToDate {
				t.Error("ToDate must be false")
			}
			if !w.ComparableStart.Equal(w.PrevStart) || !w.ComparableEnd.Equal(w.PrevEnd) {
				t.Errorf("comparable != prev: [%s,%s) vs [%s,%s)", w.ComparableStart, w.ComparableEnd, w.PrevStart, w.PrevEnd)
			}
		})
	}
}

// today no cambia: ayer hasta la misma hora.
func TestResolveWindow_TodayUnchangedByElapsed(t *testing.T) {
	mx := mustLoc(t, "America/Mexico_City")
	w, err := ResolveWindow(DashboardFilter{Preset: "today", Compare: "previous_period"}, mx, z("2026-12-01T16:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	if !w.ComparableEnd.Equal(z("2026-11-30T16:00:00Z")) || !w.CurrentToDateEnd.Equal(z("2026-12-01T16:00:00Z")) {
		t.Errorf("today: comparableEnd=%s currentEnd=%s", w.ComparableEnd, w.CurrentToDateEnd)
	}
}

// Duracion cero (now == Start exacto): sin recorte, como today; el actual y el
// comparable son los periodos completos y Aggregate no ve una ventana vacia.
func TestResolveWindow_ZeroElapsedNoCut(t *testing.T) {
	mx := mustLoc(t, "America/Mexico_City")
	for _, p := range []string{"this_week", "this_month", "this_year", "today"} {
		for _, cmp := range []string{"previous_period", "same_period_last_year"} {
			t.Run(p+"/"+cmp, func(t *testing.T) {
				w0, _ := ResolveWindow(DashboardFilter{Preset: p}, mx, z("2026-12-01T06:00:00Z"))
				w, err := ResolveWindow(DashboardFilter{Preset: p, Compare: cmp}, mx, w0.Start.Add(0))
				if err != nil {
					t.Fatal(err)
				}
				if w.ToDate || !w.CurrentToDateEnd.Equal(w.End) {
					t.Errorf("ToDate=%v CurrentToDateEnd=%s End=%s", w.ToDate, w.CurrentToDateEnd, w.End)
				}
				if !w.ComparableEnd.After(w.ComparableStart) || !w.ComparableEnd.Equal(w.PrevEnd) {
					t.Errorf("comparable [%s,%s) prevEnd %s", w.ComparableStart, w.ComparableEnd, w.PrevEnd)
				}
			})
		}
	}
}
