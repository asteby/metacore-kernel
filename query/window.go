package query

import (
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
)

// Filtro global de tablero: periodo, comparativo y sucursales.
//
// QUIEN MANDA. Los tokens de TimeRange (last_7_days, this_month, ...) son el
// ATAJO que el widget declara en su query.range y se resuelven en UTC
// (resolveRange); existen tal cual para que un manifest o un host viejo sigan
// dando los mismos numeros. El DashboardFilter es lo que el usuario elige en
// la pantalla: cuando llega (y el widget no lo excluye con
// params.period_override=false) MANDA sobre query.range, se resuelve en la
// ZONA HORARIA DEL NEGOCIO y se entrega al motor como AggregateSpec.From/To.
// El motor nunca decide por su cuenta entre uno y otro: el host resuelve la
// ventana con ResolveWindow y la pasa explicita.

// Presets de DashboardFilter.Preset.
const (
	PresetToday      = "today"
	PresetLast7Days  = "last_7_days"
	PresetLast30Days = "last_30_days"
	PresetThisWeek   = "this_week"
	PresetLastWeek   = "last_week"
	PresetThisMonth  = "this_month"
	PresetLastMonth  = "last_month"
	PresetThisYear   = "this_year"
	PresetCustom     = "custom"
)

// Modos de DashboardFilter.Compare.
const (
	CompareNone               = "none"
	ComparePreviousPeriod     = "previous_period"
	CompareSamePeriodLastYear = "same_period_last_year"
)

const (
	// MaxFilterDays es el tope de un rango personalizado, en dias de calendario.
	MaxFilterDays = 400
	// MaxFilterBranches acota la lista de sucursales de un filtro.
	MaxFilterBranches = 200
)

// Errores de validacion del filtro. Se devuelven envueltos (errors.Is).
var (
	ErrFilterPreset   = errors.New("dashboard filter: unknown preset")
	ErrFilterCompare  = errors.New("dashboard filter: unknown compare mode")
	ErrFilterDate     = errors.New("dashboard filter: invalid date (want YYYY-MM-DD)")
	ErrFilterMissing  = errors.New("dashboard filter: a period is required")
	ErrFilterConflict = errors.New("dashboard filter: from/to are only valid with preset custom")
	ErrFilterOrder    = errors.New("dashboard filter: from is after to")
	ErrFilterTooLong  = errors.New("dashboard filter: range exceeds the maximum")
	ErrFilterBranch   = errors.New("dashboard filter: invalid branch id")
	ErrFilterTZ       = errors.New("dashboard filter: unknown time zone")
	ErrFilterWeek     = errors.New("dashboard filter: unknown week_start")
)

// DashboardFilter es el filtro global que el usuario aplica al tablero. Todo
// es opcional; el valor cero significa "sin filtro" (cada widget usa su
// query.range). Es contrato de transporte entre SDK, Ops y el motor: el kernel
// lo valida y lo resuelve, no lo almacena.
type DashboardFilter struct {
	// Preset: today|last_7_days|last_30_days|this_week|last_week|this_month|
	// last_month|this_year|custom. Vacio con From/To = custom; vacio sin
	// fechas = sin periodo.
	Preset string `json:"preset,omitempty"`
	// From y To son fechas ISO INCLUSIVAS (YYYY-MM-DD) en la zona del negocio;
	// solo con preset custom.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// Compare: none|previous_period|same_period_last_year. Vacio = none.
	Compare string `json:"compare,omitempty"`
	// Branches son los uuid de sucursal a incluir; vacia = todas. El kernel
	// solo valida el formato: el alcance real lo aplica el host.
	Branches []string `json:"branches,omitempty"`
	// TZ es la zona IANA, solo si el llamador no entrega una (ver
	// ResolveWindow: la del negocio gana).
	TZ string `json:"tz,omitempty"`
	// WeekStart (monday..sunday, defecto monday) para this_week/last_week.
	WeekStart string `json:"week_start,omitempty"`
}

// IsZero indica que el filtro no pide nada.
func (f DashboardFilter) IsZero() bool {
	return f.Preset == "" && f.From == "" && f.To == "" &&
		(f.Compare == "" || f.Compare == CompareNone) && len(f.Branches) == 0
}

var weekdays = map[string]time.Weekday{
	"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday,
	"wednesday": time.Wednesday, "thursday": time.Thursday,
	"friday": time.Friday, "saturday": time.Saturday,
}

func isPreset(p string) bool {
	switch p {
	case PresetToday, PresetLast7Days, PresetLast30Days, PresetThisWeek, PresetLastWeek,
		PresetThisMonth, PresetLastMonth, PresetThisYear, PresetCustom:
		return true
	}
	return false
}

// IsCompareMode dice si s es un modo de comparativo conocido (incluye none).
func IsCompareMode(s string) bool {
	switch s {
	case CompareNone, ComparePreviousPeriod, CompareSamePeriodLastYear:
		return true
	}
	return false
}

var tzNameRe = regexp.MustCompile(`^[A-Za-z0-9_+\-/]{1,64}$`)

// Validate comprueba el filtro sin resolver ventanas. Nunca corrige en
// silencio: un valor desconocido es error.
func (f DashboardFilter) Validate() error {
	if f.Preset != "" && !isPreset(f.Preset) {
		return fmt.Errorf("%w %q", ErrFilterPreset, f.Preset)
	}
	if _, _, err := f.parseCustom(); err != nil {
		return err
	}
	if f.Compare != "" && !IsCompareMode(f.Compare) {
		return fmt.Errorf("%w %q", ErrFilterCompare, f.Compare)
	}
	if f.Compare != "" && f.Compare != CompareNone && f.Preset == "" && f.From == "" && f.To == "" {
		return fmt.Errorf("%w: compare %q has nothing to compare", ErrFilterMissing, f.Compare)
	}
	if f.WeekStart != "" {
		if _, ok := weekdays[f.WeekStart]; !ok {
			return fmt.Errorf("%w %q", ErrFilterWeek, f.WeekStart)
		}
	}
	if f.TZ != "" {
		if _, err := loadZone(f.TZ); err != nil {
			return err
		}
	}
	if len(f.Branches) > MaxFilterBranches {
		return fmt.Errorf("%w: more than %d branches", ErrFilterBranch, MaxFilterBranches)
	}
	for _, b := range f.Branches {
		if _, err := uuid.Parse(b); err != nil {
			return fmt.Errorf("%w %q", ErrFilterBranch, b)
		}
	}
	return nil
}

func loadZone(name string) (*time.Location, error) {
	// "Local" (time.Local = zona del SERVIDOR), rutas y alias raros fuera: solo
	// nombres IANA que LoadLocation resuelve a una zona que se llama igual.
	if name == "" || name == "Local" || !tzNameRe.MatchString(name) || name[0] == '/' {
		return nil, fmt.Errorf("%w %q", ErrFilterTZ, name)
	}
	loc, err := time.LoadLocation(name)
	if err != nil || loc.String() != name {
		return nil, fmt.Errorf("%w %q", ErrFilterTZ, name)
	}
	return loc, nil
}

// ValidateLocation exige que loc sea una zona IANA de verdad: nunca time.Local
// (la del servidor), ni una zona fija (time.FixedZone: Postgres lee 'UTC-6'
// como POSIX invertido), ni nada que time.LoadLocation no devuelva con ese
// mismo nombre. Es lo que el motor y ResolveWindow aplican a la zona del host.
func ValidateLocation(loc *time.Location) error {
	if loc == nil {
		return fmt.Errorf("%w: nil", ErrFilterTZ)
	}
	real, err := loadZone(loc.String())
	if err != nil {
		return err
	}
	// Una zona fija que se hace pasar por una IANA (FixedZone("America/X", ...))
	// tiene el nombre bien y los desfases mal: se comparan en invierno y verano
	// de dos epocas.
	for _, t := range []time.Time{
		time.Date(2000, 1, 15, 12, 0, 0, 0, time.UTC), time.Date(2000, 7, 15, 12, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC), time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC),
	} {
		_, a := t.In(loc).Zone()
		_, b := t.In(real).Zone()
		if a != b {
			return fmt.Errorf("%w %q: not the IANA zone of that name", ErrFilterTZ, loc.String())
		}
	}
	return nil
}

// isUTCName dice si la zona es UTC bajo cualquiera de sus alias, para que el
// motor use el agrupado UTC de siempre en vez de AT TIME ZONE.
func isUTCName(name string) bool {
	switch name {
	case "UTC", "Etc/UTC", "Etc/UCT", "UCT", "Etc/Universal", "Universal", "Etc/Zulu", "Zulu",
		"GMT", "Etc/GMT", "Etc/Greenwich", "Greenwich", "Etc/GMT0", "GMT0", "Etc/GMT+0", "Etc/GMT-0", "GMT+0", "GMT-0":
		return true
	}
	return false
}

// civil es una fecha de calendario (sin zona) guardada como medianoche UTC; la
// aritmetica de dias sobre ella no sufre cambios de horario.
type civil = time.Time

func civilOf(y int, m time.Month, d int) civil { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func civilNow(now time.Time, loc *time.Location) civil {
	n := now.In(loc)
	return civilOf(n.Year(), n.Month(), n.Day())
}

// instant convierte una fecha civil a la medianoche local en esa zona (en UTC).
//
// Si la medianoche local no existe (el reloj salta de 23:59 a 01:00, p. ej.
// America/Santiago) Go puede devolver el instante de la hora ANTERIOR, que cae
// en el dia previo: se avanza hasta el primer instante que ya es de ese dia.
func instant(c civil, loc *time.Location) time.Time {
	t := time.Date(c.Year(), c.Month(), c.Day(), 0, 0, 0, 0, loc)
	for i := 0; i < 3; i++ {
		if civilOf(t.Year(), t.Month(), t.Day()).Before(c) {
			t = t.Add(time.Hour)
		}
	}
	return t.UTC()
}

func addDays(c civil, n int) civil { return c.AddDate(0, 0, n) }

// parseCustom valida from/to contra el preset y devuelve las fechas civiles
// (inclusivas). Para un preset que no es custom devuelve ceros.
func (f DashboardFilter) parseCustom() (from, to civil, err error) {
	custom := f.Preset == PresetCustom || (f.Preset == "" && (f.From != "" || f.To != ""))
	if !custom {
		if f.From != "" || f.To != "" {
			return from, to, ErrFilterConflict
		}
		return from, to, nil
	}
	if f.From == "" || f.To == "" {
		return from, to, fmt.Errorf("%w: custom needs from and to", ErrFilterMissing)
	}
	from, err = time.Parse("2006-01-02", f.From)
	if err != nil {
		return from, to, fmt.Errorf("%w: from=%q", ErrFilterDate, f.From)
	}
	to, err = time.Parse("2006-01-02", f.To)
	if err != nil {
		return from, to, fmt.Errorf("%w: to=%q", ErrFilterDate, f.To)
	}
	if from.After(to) {
		return from, to, fmt.Errorf("%w (%s > %s)", ErrFilterOrder, f.From, f.To)
	}
	if days := int(to.Sub(from).Hours()/24) + 1; days > MaxFilterDays {
		return from, to, fmt.Errorf("%w: %d days (max %d)", ErrFilterTooLong, days, MaxFilterDays)
	}
	return from, to, nil
}

// Window es la ventana resuelta de un filtro: intervalos [inicio, fin) en UTC
// y, para columnas de tipo date, las mismas ventanas como fechas civiles.
//
// MODO «A LA FECHA». Los presets this_week/this_month/this_year cubren el
// periodo COMPLETO (la serie muestra el mes entero), pero el valor comparable
// y el delta NO deben medir 5 dias de marzo contra los 28 de febrero. Por eso
// el delta se calcula con CurrentToDate* contra Comparable*, que siempre tienen
// la MISMA duracion transcurrida: el 5 de marzo, actual = 1-5 de marzo y
// comparable = 1-5 de febrero (previous_period) o 1-5 de marzo del anio
// anterior (same_period_last_year). Dentro del dia el recorte es por TIEMPO
// TRANSCURRIDO, anclado al DIA CIVIL comparable (ComparableEnd = inicio local
// del ultimo dia comparable + lo transcurrido de hoy, con tope en el fin del
// comparable por dias; la duracion es absoluta solo dentro del dia, asi el
// 29-feb y los cambios de horario no desplazan la hora): en today, hoy hasta ahora contra ayer hasta la misma
// hora; en this_*, el 1-dic a las 10:00 contra el 1-nov a las 10:00, no contra
// todo el 1-nov. Las fechas civiles (ComparableEndDate, columnas date) siguen
// siendo de dia completo. En cualquier otro preset (last_*,
// custom, rodantes) no hay recorte: CurrentToDateEnd == End y Comparable* ==
// Prev*, de modo que el host siempre puede usar CurrentToDate*/Comparable*.
type Window struct {
	// Bounded es false cuando el filtro no pide periodo (cada widget conserva
	// su query.range); el resto no significa nada entonces.
	Bounded    bool
	Start, End time.Time
	// StartDate y EndDate (fin EXCLUSIVO) son la misma ventana como fechas
	// civiles (medianoche UTC como contenedor) para columnas tipo date: ahi no
	// hay zona que convertir y comparar contra un instante corre el dia.
	StartDate, EndDate time.Time
	// HasPrev indica que el filtro pidio comparativo; Prev* es la ventana
	// previa COMPLETA (para pintar el eje o la serie previa).
	HasPrev                    bool
	PrevStart, PrevEnd         time.Time
	PrevStartDate, PrevEndDate time.Time
	// ToDate indica que se aplico el recorte «a la fecha» (ver arriba): el periodo
	// esta en curso (this_*/today con ahora dentro y ya transcurrido algo).
	ToDate bool
	// CurrentToDateEnd es el fin exclusivo del tramo actual comparable (el
	// inicio es Start): AHORA en today y this_* en curso (CurrentToDateEndDate = fin
	// de hoy, dia completo, para columnas date), End en el resto.
	CurrentToDateEnd     time.Time
	CurrentToDateEndDate time.Time
	// ComparableStart/End (y sus fechas civiles) es el tramo previo de la MISMA
	// duracion transcurrida que [Start, CurrentToDateEnd). Solo con HasPrev.
	ComparableStart, ComparableEnd         time.Time
	ComparableStartDate, ComparableEndDate time.Time
	// Location es la zona con la que se calcularon los dias (para que el motor
	// agrupe series por dia local).
	Location *time.Location
	// Days es el largo de la ventana en dias de calendario locales.
	Days int
}

// ResolveWindow resuelve el periodo y el comparativo del filtro.
//
// loc es la zona del NEGOCIO y manda; si es nil se usa f.TZ y, sin ella, UTC.
// Debe ser una zona IANA cargada con time.LoadLocation: time.Local (la zona del
// SERVIDOR) y las zonas fijas (time.FixedZone) se rechazan con ErrFilterTZ.
// Los dias, semanas, meses y anios se calculan en esa zona (un pedido de las
// 23:30 locales cae en su dia local) y los limites se convierten a UTC, de modo
// que un cambio de horario da dias de 23 o 25 horas sin correr la frontera.
// Si la medianoche local no existe (p. ej. America/Santiago), el dia empieza en
// el primer instante que ya es de ese dia (instant()); el dia sigue siendo el correcto.
//
// previous_period: en los presets de calendario es el periodo de calendario
// anterior (this_month/last_month -> el mes anterior; this_year -> el anio
// anterior; semanas -> los 7 dias previos); en today, last_7_days, last_30_days
// y custom son los mismos dias de calendario inmediatamente anteriores y
// contiguos. same_period_last_year = las mismas fechas un anio atras; un 29 de
// febrero cae en 28. Compare none/vacio no devuelve ventana previa; pedir
// comparativo sin periodo es error (no hay contra que comparar).
func ResolveWindow(f DashboardFilter, loc *time.Location, now time.Time) (Window, error) {
	if err := f.Validate(); err != nil {
		return Window{}, err
	}
	if loc == nil {
		loc = time.UTC
		if f.TZ != "" {
			loc, _ = loadZone(f.TZ) // ya validada
		}
	} else if err := ValidateLocation(loc); err != nil {
		return Window{}, err
	}
	if now.IsZero() {
		now = time.Now()
	}
	preset := f.Preset
	if preset == "" && (f.From != "" || f.To != "") {
		preset = PresetCustom
	}
	w := Window{Location: loc}
	if preset == "" {
		return w, nil // sin periodo (Validate ya rechazo un comparativo huerfano)
	}

	today := civilNow(now, loc)
	var s, e civil // [s, e) en fechas civiles
	kind := "" // month|week|year: presets de calendario
	switch preset {
	case PresetToday:
		s, e = today, addDays(today, 1)
	case PresetLast7Days:
		s, e = addDays(today, -6), addDays(today, 1)
	case PresetLast30Days:
		s, e = addDays(today, -29), addDays(today, 1)
	case PresetThisWeek, PresetLastWeek:
		ws := time.Monday
		if f.WeekStart != "" {
			ws = weekdays[f.WeekStart]
		}
		back := (int(today.Weekday()) - int(ws) + 7) % 7
		s = addDays(today, -back)
		e = addDays(s, 7)
		if preset == PresetLastWeek {
			s, e = addDays(s, -7), s
		}
		kind = "week"
	case PresetThisMonth:
		s = civilOf(today.Year(), today.Month(), 1)
		e = s.AddDate(0, 1, 0)
		kind = "month"
	case PresetLastMonth:
		e = civilOf(today.Year(), today.Month(), 1)
		s = e.AddDate(0, -1, 0)
		kind = "month"
	case PresetThisYear:
		s = civilOf(today.Year(), 1, 1)
		e = s.AddDate(1, 0, 0)
		kind = "year"
	case PresetCustom:
		from, to, _ := f.parseCustom()
		s, e = from, addDays(to, 1)
	}
	w.Bounded = true
	w.Start, w.End = instant(s, loc), instant(e, loc)
	w.StartDate, w.EndDate = s, e
	w.Days = int(e.Sub(s).Hours() / 24)
	w.CurrentToDateEnd, w.CurrentToDateEndDate = w.End, e

	// Recorte «a la fecha»: solo this_* (y today por hora) con hoy dentro.
	cutDate := e // fin civil exclusivo del tramo actual comparable
	cutByHour := false
	switch preset {
	case PresetThisWeek, PresetThisMonth, PresetThisYear:
		// El periodo esta en curso (hoy cae dentro y ya transcurrio algo, igual
		// que today): el comparable se recorta por tiempo transcurrido, tambien
		// el ultimo dia. Con now == Start exacto no hay recorte (duracion cero).
		if now.After(w.Start) && now.Before(w.End) {
			cutByHour = true
			w.ToDate = true
			w.CurrentToDateEnd = now.UTC()
			if c := addDays(today, 1); c.Before(e) {
				cutDate = c
				w.CurrentToDateEndDate = c
			}
		}
	case PresetToday:
		if now.Before(w.End) && now.After(w.Start) {
			cutByHour = true
			w.ToDate = true
			w.CurrentToDateEnd = now.UTC()
		}
	}
	elapsedDays := int(cutDate.Sub(s).Hours() / 24)

	switch f.Compare {
	case ComparePreviousPeriod:
		var ps, pe civil
		switch kind {
		case "month":
			ps, pe = s.AddDate(0, -1, 0), s
		case "year":
			ps, pe = s.AddDate(-1, 0, 0), s
		default: // semana y rodantes: los mismos dias contiguos anteriores
			ps, pe = addDays(s, -w.Days), s
		}
		ce := pe // sin recorte: el previo completo
		if w.ToDate {
			ce = addDays(ps, elapsedDays)
			if ce.After(pe) {
				ce = pe
			}
		}
		w.setPrev(loc, ps, pe, ps, ce)
	case CompareSamePeriodLastYear:
		last := shiftYear(addDays(e, -1), -1)
		ps, pe := shiftYear(s, -1), addDays(last, 1)
		ce := pe
		if w.ToDate {
			ce = addDays(shiftYear(addDays(cutDate, -1), -1), 1)
			if ce.After(pe) {
				ce = pe
			}
		}
		w.setPrev(loc, ps, pe, ps, ce)
	}
	if w.HasPrev && cutByHour {
		// today y this_*: el comparable termina a la MISMA hora del dia civil
		// comparable que hoy lleva transcurrida (anclado al inicio de ese dia
		// local, no a ComparableStart + duracion absoluta: asi 29-feb y los
		// cambios de horario no desplazan el reloj). previous_period: el dia
		// numero elapsedDays del previo; same_period_last_year: la misma fecha
		// un anio atras (today: 29-feb -> 28-feb; this_*: 29-feb -> 1-mar y el tope lo deja en el
		// 28-feb completo). Sin acotar el dia: si cae fuera del
		// previo (mes corto) el tope es el fin del comparable por dias.
		var lastCmp civil
		if f.Compare == CompareSamePeriodLastYear {
			lastCmp = shiftYear(today, -1)
			if preset != PresetToday {
				// this_*: el 29-feb cae en el 1-mar (AddDate), no en el 28-feb: el 28-feb
				// ya es un dia entero del comparable y colapsaria el tramo (vacio con
				// transcurrido cero); el tope lo deja en el 28-feb-2027 completo.
				lastCmp = today.AddDate(-1, 0, 0)
			}
		} else {
			lastCmp = addDays(w.ComparableStartDate, elapsedDays-1)
		}
		end := instant(lastCmp, loc).Add(now.Sub(instant(today, loc)))
		if end.After(w.ComparableEnd) {
			end = w.ComparableEnd
		}
		w.ComparableEnd = end.UTC()
	}
	return w, nil
}

// setPrev rellena la ventana previa completa [ps,pe) y el tramo comparable
// [cs,ce) (fechas civiles) en instantes y fechas.
func (w *Window) setPrev(loc *time.Location, ps, pe, cs, ce civil) {
	w.HasPrev = true
	w.PrevStart, w.PrevEnd = instant(ps, loc), instant(pe, loc)
	w.PrevStartDate, w.PrevEndDate = ps, pe
	w.ComparableStart, w.ComparableEnd = instant(cs, loc), instant(ce, loc)
	w.ComparableStartDate, w.ComparableEndDate = cs, ce
}

// shiftYear mueve una fecha civil n anios conservando mes y dia; si el dia no
// existe en el mes destino (29 de febrero) se queda en el ultimo dia del mes.
func shiftYear(c civil, n int) civil {
	y := c.Year() + n
	last := civilOf(y, c.Month()+1, 0).Day()
	d := c.Day()
	if d > last {
		d = last
	}
	return civilOf(y, c.Month(), d)
}

func (w Window) set(spec *AggregateSpec, from, to, fromD, toD time.Time) {
	spec.From, spec.To, spec.FromDate, spec.ToDate, spec.Location = from, to, fromD, toD, w.Location
}

// Apply escribe la ventana ACTUAL COMPLETA en el spec (el eje o la serie).
// Sin periodo (Bounded=false) no toca el spec: el widget conserva su Range.
// DateOnly lo decide el host segun el tipo de la columna.
func (w Window) Apply(spec *AggregateSpec) {
	if !w.Bounded {
		return
	}
	w.set(spec, w.Start, w.End, w.StartDate, w.EndDate)
}

// ApplyCurrentToDate escribe el tramo actual comparable [Start, CurrentToDateEnd):
// el valor que se compara en el delta. Sin periodo no toca el spec.
func (w Window) ApplyCurrentToDate(spec *AggregateSpec) {
	if !w.Bounded {
		return
	}
	w.set(spec, w.Start, w.CurrentToDateEnd, w.StartDate, w.CurrentToDateEndDate)
}

// ApplyPrevious escribe la ventana previa COMPLETA. Devuelve false (y no toca
// nada) si el filtro no pidio comparativo.
func (w Window) ApplyPrevious(spec *AggregateSpec) bool {
	if !w.Bounded || !w.HasPrev {
		return false
	}
	w.set(spec, w.PrevStart, w.PrevEnd, w.PrevStartDate, w.PrevEndDate)
	return true
}

// ApplyComparable escribe el tramo previo de la misma duracion transcurrida que
// ApplyCurrentToDate: el valor contra el que se calcula el delta. Devuelve
// false si el filtro no pidio comparativo.
func (w Window) ApplyComparable(spec *AggregateSpec) bool {
	if !w.Bounded || !w.HasPrev {
		return false
	}
	w.set(spec, w.ComparableStart, w.ComparableEnd, w.ComparableStartDate, w.ComparableEndDate)
	return true
}
