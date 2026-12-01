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

- La zona del **negocio** (`loc`) manda; si es `nil` se usa `filter.TZ`; sin ninguna, UTC. Debe ser una zona IANA real: `time.Local` (la del SERVIDOR), `"Local"`, rutas (`/etc/localtime`, `../x`), `time.FixedZone` y cualquier zona cuyo nombre no cargue con `time.LoadLocation` se rechazan con `ErrFilterTZ` (`query.ValidateLocation`). Los alias de UTC (`Etc/UTC`, `GMT`, `Zulu`...) cuentan como UTC en el motor.
- **tzdata**: el host debe traer la base de zonas (`import _ "time/tzdata"`; Ops ya lo hace) o `LoadLocation` falla en imagenes minimas. El Postgres tambien usa su propia tzdata: con una version vieja una frontera de horario recien cambiada puede agrupar un bucket corrido en el borde; mantener Postgres y Go con tzdata reciente.
- Dias, semanas, meses y anios se calculan en esa zona y se convierten a UTC. Un pedido a las 23:30 locales cae en su dia local. Con cambio de horario los dias miden 23 o 25 horas y la frontera no se corre.
- `previous_period`: en los presets de calendario es el **periodo de calendario anterior** (`this_month`/`last_month` -> el mes anterior, `this_year` -> el anio anterior, semanas -> los 7 dias previos); en `today`, `last_7_days`, `last_30_days` y `custom`, los **mismos dias de calendario inmediatamente anteriores y contiguos**. El mes calendario anterior completo como PERIODO ACTUAL es el preset `last_month`.
- `same_period_last_year`: las mismas fechas un anio atras; el 29 de febrero cae en el 28.
- Filtro vacio: `Window.Bounded == false` y `Apply` no toca el spec (el widget conserva su `query.range`).
- Los presets son el periodo calendario **completo** (`this_month` es del 1 al ultimo dia), igual que los tokens: `Window.Start/End` es el eje (la serie muestra el mes entero).

### Modo «a la fecha» (el delta compara la misma duracion)

Comparar 5 dias de marzo contra los 28 de febrero da un delta de -80% siempre (el «-100%» del 1 de diciembre contra noviembre completo). Por eso `Window` lleva, ademas del eje completo, el tramo comparable:

| Campo | Significado |
|-------|-------------|
| `ToDate` | el periodo esta en curso y ya transcurrio algo (con `now == Start` exacto no hay recorte: duracion cero) |
| `CurrentToDateEnd` | fin del tramo actual comparable: AHORA en `today` y en `this_week/this_month/this_year` en curso; `End` en el resto |
| `CurrentToDateEndDate` | fecha civil de DIA COMPLETO (fin de hoy en `this_*`) para columnas `date` |
| `ComparableStart/End` | el tramo previo con la MISMA hora transcurrida del dia civil comparable: `ComparableEnd = inicio local del ultimo dia comparable + (ahora - inicio local de hoy)`. previous_period: el dia numero N del previo (cuenta DIAS); same_period_last_year: la misma fecha un anio atras. Tope en el fin del comparable por dias (mes corto -> previo completo) |
| `ComparableStartDate/EndDate` | lo mismo como fechas civiles, siempre de DIA COMPLETO (columnas `date`) |
| `PrevStart/PrevEnd` (+ `...Date`) | la ventana previa COMPLETA (eje o serie previa) |

El 5 de marzo con `this_month`: actual comparable = 1-5 mar; `previous_period` -> 1-5 feb (no 29 ene-28 feb); `same_period_last_year` -> 1-5 mar del anio anterior. El 1 de diciembre -> `previous_period` = 1 de noviembre (hasta la misma hora). El 29 de febrero de un bisiesto con `this_*` + `same_period_last_year` -> el comparable es el 28-feb del anio anterior COMPLETO (la fecha cae en 1-mar y el tope del comparable por dias lo deja en el fin de febrero; con `today` es el 28-feb a la misma hora); `same_period_last_year` el 5-mar-2029 -> 5-mar-2028 aunque 2028 sea bisiesto (misma fecha), mientras `previous_period` de `this_year` cuenta dias (64 dias: 4-mar-2028). Al anclar por dia civil, un cambio de horario no arrastra una hora al resto del mes; la duracion es absoluta (reloj corrido) solo dentro del dia, asi que unicamente el dia del cambio mide desde el inicio real del dia local. si el dia comparable no existe en un mes corto (31-mar contra febrero) el comparable es el previo completo. `today` se compara con ayer hasta la misma hora, y desde esta correccion `this_week/this_month/this_year` hacen lo mismo dentro del dia: el 1 de diciembre a las 10:00 el comparable es el 1 de noviembre de 00:00 a 10:00 (antes era el 1-nov completo y el delta salia sesgado a la baja todo el dia, y -100% antes de la primera venta). El periodo en curso incluye su ultimo dia (`ToDate` es true mientras hoy cae dentro del periodo; el 28-feb a las 10:00 se compara contra enero hasta el 28-ene 10:00). La duracion es absoluta: en un cambio de horario el comparable puede caer una hora de reloj distinta, igual que en `today`. `last_month`, rodantes y `custom` no se recortan: `ComparableStart/End == PrevStart/PrevEnd`, asi que el host SIEMPRE puede usar `ApplyCurrentToDate` y `ApplyComparable` para el delta y `Apply`/`ApplyPrevious` para el eje. Limite: una columna `date` no se puede recortar por hora ni en `today` ni en `this_*` (se compara el dia entero) y el ultimo dia del comparable puede diferir del instante (p. ej. el 30 de noviembre contra octubre: el comparable `date` es 1-30 oct, el ultimo dia del tramo cambia respecto a octubre completo).

## Motor (`AggregateSpec`)

- `From`, `To`: ventana `[From, To)` en UTC. Poner solo uno, o `To <= From`, es error (nunca se vuelve a `Range` en silencio). Una serie con ventana explicita admite como maximo 405 dias (tope de buckets); un escalar o `group_by` no tiene tope.
- **`DateOnly` + `FromDate`/`ToDate`** (columnas de tipo `date`, no timestamp): la ventana son las fechas civiles `[FromDate, ToDate)` (`Window.Apply` ya las llena) y se compara como fecha (`col >= CAST(? AS date)`), y la serie agrupa por la fecha guardada SIN `AT TIME ZONE`. Sin esto, comparar un `date` contra un instante lo convierte con la zona de sesion (UTC) y da numeros corridos un dia con cualquier zona distinta de UTC, sin error. El host conoce el tipo de la columna por el manifest y fija `DateOnly`; con `DateOnly` se ignoran `From/To` y `Location`, y `FromDate/ToDate` son obligatorios.
- Serie (`DateField`): `From/To` acotan `DateField`.
- Escalar y `group_by` (no tienen `DateField`): `From/To` acotan **`WindowField`**, que pasa a ser obligatorio. Sin `From/To`, esos caminos siguen sin aplicar `Range`, como siempre.
- `Location`: con una zona distinta de UTC la serie agrupa por dia/semana/mes **local** (`date_trunc` sobre `col AT TIME ZONE`). Solo PostgreSQL; sqlite devuelve error en vez de agrupar en UTC sin avisar. La semana de la serie sigue siendo ISO (lunes); `week_start` solo afecta a las ventanas `this_week`/`last_week`.
- `group_by` ordena por valor y desempata por la clave (`bucket_key ASC`): el top-N con empates es estable.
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

Avisos (no fallan): `[widget_compare_unknown]` (`compare.to` con un valor distinto de los dos conocidos), `[widget_period_without_date_field]` (`period_override: true` explicito sin `query.date_field`: la ventana global no tiene columna que acotar). `[widget_compare_unknown]` se evalua tambien en widgets SIN `params` si su `compare.to` es un valor desconocido (solo avisa); `[widget_period_without_date_field]` exige `params` explicito, asi que un widget sin `params` no genera ese aviso. `params.compare` exige `query.date_field` pero NO `query.range` (el periodo lo pone el filtro global); el `compare` heredado de `WidgetCompare` sigue exigiendo `date_field` y `range`.

## Contrato para el host (Ops)

1. Leer el filtro del request, `Validate()` (400 con el error si falla) y resolver con la zona del negocio.
2. Por widget: **`DashboardWidget.HonoursPeriod()`** (= acepta el override Y tiene `query.date_field`). Si es `false` el widget conserva su `query.range` y se muestra como fijo; NO se le aplica la ventana (sin `date_field` el motor responde error por falta de `WindowField`, y un host que lo traga hace desaparecer el widget). Si es `true`: `w.Apply(&spec)` para el eje, `WindowField = query.date_field` en escalares y `group_by`, y `spec.DateOnly = true` si la columna es de tipo `date`.
3. Sucursales: `filter.Branches` vacia = todas; si `!Params.AllowsBranchScope()` ignorarla. Aplicarla con el alcance de sucursal del host (el kernel no sabe de sucursales).
4. Comparativo: usar `SupportsCompare(filter.Compare)`; si no lo soporta, no pintar delta. El delta se calcula con `ApplyCurrentToDate` contra `ApplyComparable` (misma duracion), nunca con la ventana completa.
5. Si `Truncated`, indicarlo en la tarjeta.

## Fuera de alcance de este cambio

- No hay conversion de moneda ni suma entre monedas.
- `last_hour` / `last_24_hours` (enum del schema de `query.range`) siguen sin resolverse en `resolveRange`; no se tocan.
- La serie con `Location` agrupa semanas por lunes ISO.
- Las ventanas de calendario con medianoche inexistente (America/Santiago) arrancan en el primer instante del dia local (01:00).
- SDK: regenerar `manifest-v3.ts` (tygo); el tipo `DashboardFilter` vive en `query`, no en el manifest, y el SDK lo declara a mano.
