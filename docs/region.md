# region: paises y perfil de sucursal

Paquete `region` (solo stdlib mas `money`, copiable a WASM como `money`).
Cada sucursal tiene un PAIS; el pais define las monedas y los idiomas
permitidos; la sucursal puede acotarlos con overrides ordenados (el elemento
`[0]` es el de omision / fuente). Es la base para reemplazar el contrato de «mercado»
(`org_markets`) y no depende de ninguna industria. La migracion pendiente en Ops
(retirar `system.Countries` y `MarketLanguage` de `backend/core/system/countries.go`
y usar este paquete) es el trabajo que elimina la copia duplicada; hasta entonces
Ops conserva su catalogo.

## Contrato

- `Lookup(code) (Country, bool)`: ISO 3166-1 alfa-2, insensible a mayusculas y
  espacios. `All() []Country`: catalogo ordenado por codigo (copias).
- `Country{Code, Name, Flag, TaxIDName, Currencies, Languages}`: `Currencies` y
  `Languages` son los conjuntos PERMITIDOS; el primero es el de omision.
- `ResolveProfile(country, currencyOverrides, languageOverrides) (Profile, error)`:
  override `nil`/vacio hereda del pais; si se da debe ser un subconjunto sin
  duplicados de lo permitido y conserva el orden dado. Errores tipados (usar
  `errors.Is`): `ErrUnknownCountry`, `ErrCurrencyNotAllowed` (tambien si no es
  ISO 4217, validado con `money.ISO`), `ErrLanguageNotAllowed`, `ErrDuplicate`.
- `Profile{Country, Currencies, Languages}`: `DefaultCurrency()`,
  `SourceLanguage()`, `TranslationsEnabled()` (= mas de un idioma).
- `NormalizeLanguage(tag)`: `es-MX` -> `es`, `pt_BR` -> `pt`; `""` si no es una
  lengua valida. Los idiomas del catalogo y de los overrides son solo la
  lengua en minuscula. (`i18n.normalizeLang` es privado y solo pasa a
  minusculas, no recorta la region: no hay equivalente reutilizable en el
  kernel. `MarketLanguage` de Ops queda para migrar a esta funcion.)

## Ejemplo

```go
p, err := region.ResolveProfile("US", nil, []string{"en"})
// p = {Country:"US", Currencies:["USD"], Languages:["en"]}; p.TranslationsEnabled() == false

p, _ = region.ResolveProfile("us", nil, nil)
// Languages ["en","es"]: TranslationsEnabled() == true, SourceLanguage() == "en"

_, err = region.ResolveProfile("MX", []string{"USD"}, nil)
// errors.Is(err, region.ErrCurrencyNotAllowed)
```

## Datos

El catalogo (`countries.json`, embebido con `go:embed` desde `countries_data.go`; es un dato, no codigo) traslada los 130 paises de
`backend/core/system/countries.go` de Ops (una moneda por pais) y anade
idiomas. El criterio es «idiomas comerciales soportados» (no solo oficiales);
**US = [en, es] es una EXCEPCION COMERCIAL explicita** (Gods vende en ingles y
espanol; una sucursal que quiera solo ingles lo acota con un override). Donde no
hay un dato fiable de varios idiomas el pais lleva uno solo. Un test comprueba
que toda moneda existe en `money.ISO`.

## Excepciones (gancho, sin implementar)

Monedas fuera del pais (p. ej. USD en MX) NO van por omision. El gancho
previsto es una lista explicita que aporte el host y que `ResolveProfile`
consulte ademas del conjunto del pais; hoy no existe.
