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
	if !tzNameRe.MatchString(name) {
		return nil, fmt.Errorf("%w %q", ErrFilterTZ, name)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("%w %q", ErrFilterTZ, name)
	}
	return loc, nil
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
func instant(c civil, loc *time.Location) time.Time {
	return time.Date(c.Year(), c.Month(), c.Day(), 0, 0, 0, 0, loc).UTC()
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

// Window es la ventana resuelta de un filtro: intervalos [inicio, fin) en UTC.
type Window struct {
	// Bounded es false cuando el filtro no pide periodo (cada widget conserva
	// su query.range); Start/End no significan nada entonces.
	Bounded    bool
	Start, End time.Time
	// HasPrev indica que el filtro pidio comparativo; PrevStart/PrevEnd es la
	// ventana a comparar, tambien [inicio, fin) en UTC.
	HasPrev            bool
	PrevStart, PrevEnd time.Time
	// Location es la zona con la que se calcularon los dias (para que el motor
	// agrupe series por dia local).
	Location *time.Location
	// Days es el largo de la ventana en dias de calendario locales.
	Days int
}

// ResolveWindow resuelve el periodo y el comparativo del filtro.
//
// loc es la zona del NEGOCIO y manda; si es nil se usa f.TZ y, sin ella, UTC.
// Los dias, semanas, meses y anios se calculan en esa zona (un pedido de las
// 23:30 locales cae en su dia local) y los limites se convierten a UTC, de modo
// que un cambio de horario da dias de 23 o 25 horas sin correr la frontera.
//
// Comparativo: previous_period = los mismos dias de calendario inmediatamente
// anteriores y contiguos (para this_month de marzo: 31 dias terminando el 28 de
// febrero; para «el mes calendario anterior completo» el preset es last_month).
// same_period_last_year = las mismas fechas un anio atras; un 29 de febrero cae
// en 28 de febrero. Compare none/vacio no devuelve ventana previa; pedir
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
	case PresetThisMonth:
		s = civilOf(today.Year(), today.Month(), 1)
		e = s.AddDate(0, 1, 0)
	case PresetLastMonth:
		e = civilOf(today.Year(), today.Month(), 1)
		s = e.AddDate(0, -1, 0)
	case PresetThisYear:
		s = civilOf(today.Year(), 1, 1)
		e = s.AddDate(1, 0, 0)
	case PresetCustom:
		from, to, _ := f.parseCustom()
		s, e = from, addDays(to, 1)
	}
	w.Bounded = true
	w.Start, w.End = instant(s, loc), instant(e, loc)
	w.Days = int(e.Sub(s).Hours() / 24)

	switch f.Compare {
	case ComparePreviousPeriod:
		w.HasPrev = true
		w.PrevStart, w.PrevEnd = instant(addDays(s, -w.Days), loc), w.Start
	case CompareSamePeriodLastYear:
		w.HasPrev = true
		last := shiftYear(addDays(e, -1), -1)
		w.PrevStart, w.PrevEnd = instant(shiftYear(s, -1), loc), instant(addDays(last, 1), loc)
	}
	return w, nil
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

// Apply escribe la ventana actual en el spec (From/To y la zona de agrupado).
// Sin periodo (Bounded=false) no toca el spec: el widget conserva su Range.
func (w Window) Apply(spec *AggregateSpec) {
	if !w.Bounded {
		return
	}
	spec.From, spec.To, spec.Location = w.Start, w.End, w.Location
}

// ApplyPrevious escribe la ventana comparativa en el spec. Devuelve false (y no
// toca nada) si el filtro no pidio comparativo.
func (w Window) ApplyPrevious(spec *AggregateSpec) bool {
	if !w.Bounded || !w.HasPrev {
		return false
	}
	spec.From, spec.To, spec.Location = w.PrevStart, w.PrevEnd, w.Location
	return true
}
