# destination: snapshot inmutable del destino de una operacion

Paquete `destination` (solo stdlib mas `money` y `region`, copiable a WASM
como ellos). Toda comunicacion de una operacion (correos, recibos, pie legal,
datos fiscales) se renderiza desde un `Destination` guardado al crear la
operacion, nunca desde el perfil vivo de la sucursal ni desde un idioma
global. Un destino que no se pudo resolver NO se envia (el host registra
`skipped: destination_unresolved` y alerta).

## Contrato

- `Fields`: entrada mutable y forma de cable (JSON estable): `version`, `org_id`,
  `branch_id`, `country`, `currency`, `language` (elegido), `languages`
  (permitidos), `source_language`, `time_zone` (IANA), `legal{name, tax_id,
  tax_id_name, address, privacy_url, terms_url}`, `storefront{origin,
  path_prefix, routes_lang}`, `contact{email, phone, whatsapp}`, `brand_ref`,
  `captured_at` (UTC), `profile_revision`.
- `New(Fields) (Destination, error)`: normaliza (pais/moneda en mayusculas,
  idiomas a la lengua base en minuscula, hora UTC, `version` 0 -> 1), copia las
  listas y valida. `Destination` no tiene setters; `Fields()` y los accesores
  devuelven copias. El valor cero es invalido. **Copialo a la orden/venta**
  (`json.Marshal`) al crearla; `UnmarshalJSON` valida (version desconocida o
  datos invalidos = error y el destino queda intacto).
- `Validate()` falla cerrado con errores tipados (`errors.Is`): `ErrVersion`,
  `ErrIncomplete` (org, sucursal, razon social, `captured_at`), `ErrCountry`
  (catalogo `region`), `ErrCurrency` (ISO 4217 con `money.ISO`), `ErrLanguage`
  (lista no vacia, sin duplicados y permitida por el pais con
  `region.ResolveProfile`; `language` y `source_language` dentro de `languages`),
  `ErrTimeZone` (`time.LoadLocation`; `""` y `Local` se rechazan),
  `ErrLegalURL` (`legal.privacy_url` y `legal.terms_url`, si vienen, http(s) absoluta
  sin credenciales como el origen; rechaza `javascript:`) y
  `ErrStorefront` (origen http(s) absoluto sin credenciales, prefijo con `/`,
  `routes_lang` permitido). La moneda no se acota al conjunto del pais: queda el
  gancho de excepciones de `docs/region.md`.
- `PickLanguage(dest, candidatos...)`: por candidato, se reduce a idioma base
  (`es-MX`, `pt_BR` -> `es`, `pt`; con `region.NormalizeLanguage`, el destino solo
  guarda idiomas base), aceptando solo lo permitido por el destino; si ninguno, `SourceLanguage` del
  destino. Nunca un idioma global ni uno no permitido; con destino invalido
  devuelve `""` (no enviar). Pasa `dest.Language()` primero para respetar el
  idioma de la sesion de compra guardado en el snapshot.
- `FormatMoney(amount money.Decimal, currency, locale) (string, error)`: redondea
  (mitad lejos de cero) a los decimales ISO de la moneda (JPY 0, USD 2, KWD 3).
  El simbolo propio (`$`, `¥`...) solo se usa en el locale del pais donde esa
  moneda es la de omision (`es-MX`+MXN, `en-US`/`es-US`+USD); `EUR` y `GBP` son
  inequivocos; en cualquier otro caso va el codigo ISO con espacio duro
  (`USD 1,234.50` en `es-MX`). Moneda desconocida = `ErrCurrency`.
- `dest.Locale(lang)`, `dest.FormatMoney(amount, lang)`, `dest.FormatTime(t, lang)`:
  primitivos para los addons. `Locale` elige el idioma con `PickLanguage` y le une
  el pais del destino (`es-MX`); nadie arma `lang+"-"+pais` a mano (con solo `es`,
  MXN saldria `1.234,50 MXN` en vez de `$1,234.50`). Destino invalido: `Locale`
  devuelve `""` y los formateadores devuelven error.
- `FormatTime(t, tz, locale) (string, error)`: fecha y hora largas en la zona del
  destino (el dia lo decide la zona: `2026-01-01T03:00Z` es 31 de diciembre en
  `America/Mexico_City`). Zona invalida = `ErrTimeZone`; nunca la zona local del
  servidor.
- Locales: tablas extensibles `numStyles` (separadores y posicion del simbolo) y
  `timeStyles` (meses y patron) en `format.go`, con base `es`, `en`, `pt`, `de`,
  `fr`, `it` (numeros) y `es`, `en`, `pt` (fechas). Busqueda: etiqueta completa
  (`es-mx`), idioma base, y **fallback documentado a `en`**. Agregar un idioma es
  agregar una fila.

La zona horaria **no se ata al pais** (un pais abarca varias zonas, p. ej. US con
`Asia/Tokyo` valida): esa coherencia es del host.

## Integracion en el host

Embebe el snapshot como **`*destination.Destination` con `json:"destination,omitempty"`**.
`nil` (registro previo o destino no resuelto) significa `skipped:
destination_unresolved`: no se envia. Un campo por valor rompe: el valor cero no
serializa y `null` no deserializa. Ver `TestHostEmbedsPointerOmitempty`.

El host debe poder resolver zonas IANA (en Windows o imagenes minimas, importa
`time/tzdata`); sin ello `Validate` falla cerrado.

## Ejemplo

```go
d, err := destination.New(destination.Fields{
    OrgID: "org1", BranchID: "br-us", Country: "US", Currency: "USD",
    Language: "en", Languages: []string{"en", "es"}, SourceLanguage: "en",
    TimeZone: "America/New_York",
    Legal:      destination.Legal{Name: "Acme US LLC", TaxID: "12-3456789", TaxIDName: "EIN"},
    Storefront: destination.Storefront{Origin: "https://shop.example", PathPrefix: "/us", RoutesLang: "en"},
    CapturedAt: time.Now(), ProfileRevision: 7,
})
if err != nil { /* skipped: destination_unresolved */ }

lang := destination.PickLanguage(d, d.Language(), customerPref) // nunca "es" de MX por omision
total, _ := d.FormatMoney(money.MustDecimal("1234.5"), lang)
// "$1,234.50"
when, _ := d.FormatTime(time.Now(), lang)
```

## Que NO cubre

Resolver el destino desde la peticion, guardarlo en la sesion/venta, ni
migrar `storefront_notifications`, `connector_email` o `fiscal_mexico`: este
paquete es solo el tipo y los formateadores. Plantillas y traducciones de
textos viven en cada addon.
