# Filtro global de tablero

Contrato generico (periodo, comparativo, sucursales) para que cualquier tablero de la plataforma tenga el mismo filtro global, no solo uno por producto. Todo es ADITIVO y opcional: un manifest, un Ops o un SDK que no lo conocen siguen dando exactamente los mismos numeros.

Piezas: `query.DashboardFilter` (lo que el usuario elige), `query.ResolveWindow` (lo resuelve en la zona del negocio), `AggregateSpec.From/To` (lo ejecuta el motor) y `DashboardWidget.params` (lo que cada widget declara soportar).

## Quien manda: filtro vs `query.range`

- Los tokens `query.range` (`last_7_days`, `this_month`, `this_year`, `this_day`, ...) son el **atajo del widget**. Se resuelven en **UTC** (`resolveRange`) y se conservan tal cual por compatibilidad.
- El `DashboardFilter` es lo que el usuario elige en pantalla. Cuando llega **manda** sobre `query.range`, salvo en los widgets con `params.period_override: false`.
- El motor no elige entre uno y otro. El host resuelve la ventana con `ResolveWindow`, la escribe con `Window.Apply(&spec)` y el motor ve `From/To`. `From/To` explicitos tienen prioridad sobre `Range`. Sin `From/To` el motor se comporta identico a antes.

## DashboardFilter

| Campo | Valores |
|-------|---------|
| `preset` | `today`, `last_7_days`, `last_30_days`, `this_week`, `last_week`, `this_month`, `last_month`, `this_year`, `custom` |
| `from`, `to` | fechas ISO **inclusivas** `YYYY-MM-DD`, solo con `custom` (con `from/to` y sin preset se toma como `custom`) |
| `compare` | `none` (defecto), `previous_period`, `same_period_last_year` |
| `branches` | uuids de sucursal; vacia = todas (maximo 200). El kernel valida el formato; **el alcance real lo aplica el host** |
| `tz` | zona IANA, solo si el llamador no entrega la del negocio |
| `week_start` | `monday` (defecto) ... `sunday`, para `this_week`/`last_week` |

`this_week` y `last_week` y `week_start` son un anadido sobre la lista minima: sin ellos `week_start` no tendria efecto.

`Validate()` no corrige nada en silencio: preset o comparativo desconocido, fechas mal formadas, `from > to`, `from/to` con un preset que no es `custom`, `custom` sin las dos fechas, comparativo sin periodo, zona o sucursal invalidas, y un rango de mas de **400 dias** son error (`errors.Is` con `ErrFilter*`). Los presets nunca exceden 366 dias.

## ResolveWindow

```go
w, err := query.ResolveWindow(filter, businessLoc, time.Now())
spec := query.AggregateSpec{Table: t, OrgID: org, DateField: "created_at", Interval: query.IntervalDay}
w.Apply(&spec)               // From/To (UTC) + Location (agrupado por dia local)
// comparativo:
prev := spec
if w.ApplyPrevious(&prev) { /* ejecutar tambien prev */ }
```

- La zona del **negocio** (`loc`) manda; si es `nil` se usa `filter.TZ`; sin ninguna, UTC.
- Dias, semanas, meses y anios se calculan en esa zona y se convierten a UTC. Un pedido a las 23:30 locales cae en su dia local. Con cambio de horario los dias miden 23 o 25 horas y la frontera no se corre.
- `previous_period`: los **mismos dias de calendario inmediatamente anteriores y contiguos**. Para `this_month` de marzo son 31 dias terminando el 28 de febrero. Si se quiere "el mes calendario anterior completo" el preset es `last_month` (para el 15 de marzo: del 1 al 28 de febrero).
- `same_period_last_year`: las mismas fechas un anio atras; el 29 de febrero cae en el 28.
- Filtro vacio: `Window.Bounded == false` y `Apply` no toca el spec (el widget conserva su `query.range`).
- Los presets son el periodo calendario **completo** (`this_month` es del 1 al ultimo dia), igual que los tokens.

## Motor (`AggregateSpec`)

- `From`, `To`: ventana `[From, To)` en UTC. Poner solo uno, o `To <= From`, es error (nunca se vuelve a `Range` en silencio).
- Serie (`DateField`): `From/To` acotan `DateField`.
- Escalar y `group_by` (no tienen `DateField`): `From/To` acotan **`WindowField`**, que pasa a ser obligatorio. Sin `From/To`, esos caminos siguen sin aplicar `Range`, como siempre.
- `Location`: con una zona distinta de UTC la serie agrupa por dia/semana/mes **local** (`date_trunc` sobre `col AT TIME ZONE`). Solo PostgreSQL; sqlite devuelve error en vez de agrupar en UTC sin avisar. La semana de la serie sigue siendo ISO (lunes); `week_start` solo afecta a las ventanas `this_week`/`last_week`.
- `AggregateResult.Truncated`: `true` cuando un `group_by` tenia mas grupos que el `Limit` (acotado a 1..24) y se recortaron. Antes el recorte era silencioso. Un cliente debe mostrar "top N".

## DashboardWidget.params

```json
"params": {
  "period_override": false,
  "compare": ["previous_period", "same_period_last_year"],
  "branch_scope": true,
  "currency": "by_row"
}
```

| Campo | Defecto | Significado |
|-------|---------|-------------|
| `period_override` | `true` | `false` = fijo a su `query.range` (p. ej. "Total de clientes"); el host no le aplica la ventana global y lo muestra como fijo |
| `compare` | vacio | comparativos que el widget sabe mostrar. Vacio = solo lo que declare `compare.to`, o ninguno |
| `branch_scope` | `true` | `false` = siempre toda la organizacion |
| `currency` | `auto` | `auto` = decide el host sin sumar monedas distintas; `by_row` = una cifra por moneda con el `currency_field` del modelo |

`WidgetCompare.to` admite `previous_period` y `same_period_last_year`. Es la comparacion por defecto del widget; la que elige el usuario en el filtro manda si el widget la soporta (`DashboardWidget.SupportsCompare(mode)`; un widget fijo nunca compara). Los helpers `Params.AllowsPeriodOverride()` y `AllowsBranchScope()` son nil-safe.

### Validador

Errores: `params.currency` / `params.compare` fuera de enum o duplicados; `params.compare` en un widget `block`/`custom`, con `period_override: false`, o sin `query.date_field` y `query.range`; `compare.to` que no esta en `params.compare`; `params.currency` en `block`/`custom`.

Avisos (no fallan): `[widget_compare_unknown]` (`compare.to` con un valor distinto de los dos conocidos), `[widget_period_without_date_field]` (`period_override: true` explicito sin `query.date_field`: la ventana global no tiene columna que acotar). Un widget sin `params` no genera ningun aviso nuevo.

## Contrato para el host (Ops)

1. Leer el filtro del request, `Validate()` (400 con el error si falla) y resolver con la zona del negocio.
2. Por widget: si `!Params.AllowsPeriodOverride()` usar su `query.range` como siempre; si no, `w.Apply(&spec)` (y `WindowField = query.date_field` en los widgets escalares y de grupo).
3. Sucursales: `filter.Branches` vacia = todas; si `!Params.AllowsBranchScope()` ignorarla. Aplicarla con el alcance de sucursal del host (el kernel no sabe de sucursales).
4. Comparativo: usar `SupportsCompare(filter.Compare)`; si no lo soporta, no pintar delta.
5. Si `Truncated`, indicarlo en la tarjeta.

## Fuera de alcance de este cambio

- No hay conversion de moneda ni suma entre monedas.
- `last_hour` / `last_24_hours` (enum del schema de `query.range`) siguen sin resolverse en `resolveRange`; no se tocan.
- La serie con `Location` agrupa semanas por lunes ISO.
- SDK: regenerar `manifest-v3.ts` (tygo); el tipo `DashboardFilter` vive en `query`, no en el manifest, y el SDK lo declara a mano.
