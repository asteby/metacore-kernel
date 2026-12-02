# mediavariant - variantes de imagen bajo demanda

Paquete `github.com/asteby/metacore-kernel/mediavariant`. Fase 1: el primitivo
(sin cableado en Ops; Ops lo adaptara con un adaptador de Fiber en otra fase).
Estrictamente aditivo: nada existente cambia de comportamiento.

## Problema

`/storage` ignora `?width=`/`&height=` y devuelve el PNG original (1.7 MB en
Gods) para una miniatura de 96 px. El precedente de una sola tienda
(`store-protekauto/server/image-variants.mjs`, PR #181) funciona, pero esta
hecho a mano en Node. Este paquete es ese mismo diseno como primitivo del
kernel: puro Go, sin cgo, sin depender de Ops.

## Contrato de URL

| Peticion | Resultado |
|---|---|
| sin `w`, `fm` ni `width` (p. ej. `?v=3`) | el paquete NO interviene: el host sirve el original como hoy |
| `?w=<ancho>&fm=webp` | forma canonica; `<ancho>` debe estar en `Widths` |
| `?width=<n>` (+ `height=<n>` ignorado) | alias transitorio: `n` se redondea HACIA ARRIBA al ancho permitido (tope 1600); formato WebP; `Cache-Control` corto aun para nombres por contenido. **Permisivo**: cualquier parametro extra o invalido en esta forma (`&v=2`, `&quality=`, `&fit=`, `width=0`, `width=abc`, repetidos) la vuelve una peticion SIN variante y el host sirve el original como hoy (Gods ya emite `?width=480&height=480`). Solo la forma canonica es estricta |
| extension que no es jpg/jpeg/png/webp (`.svg`, `.xml`, `.html`, `.gif`, `.pdf`, video, sin extension) con cualquier query de variante | NO es nuestra: va a `Next` como si no llevara query, de modo que las protecciones del host para contenido activo (CSP sandbox, `Content-Disposition: attachment`) siguen aplicando. Si no hay `Next`, el handler sirve el archivo con `nosniff` y `Content-Security-Policy: sandbox; default-src 'none'` |
| cualquier otra cosa con `w`/`fm`/`width` | 400 `no-store` (ancho fuera de lista, parametros repetidos o extra, `fm` distinto de `webp`, `w` sin `fm`, `w=480abc`, `w=0`, `w=-1`, query de mas de 512 bytes) |

`Widths` = 64, 96, 128, 160, 192, 240, 320, 384, 480, 640, 768, 960, 1024,
1280, 1600. Vive en UN solo lugar (`params.go`); `testdata/mediavariant/widths.json`
la refleja para que el SDK la compare por test y `TestWidthsFixtureMatches`
falla si alguien toca una sin la otra.

La imagen se contiene en un cuadro de `w`x`w` (`fit=inside`): una foto alta de
600x1800 con `w=480` sale de 160x480. Nunca se recorta ni se agranda: si ya
cabe (o si la re-codificacion no pesa menos que el original) la variante ES el
original, bajo la politica de cache de la variante («entrada orig»).

## Cabeceras

- `Cache-Control`: nombre por contenido (sha256 de 64 hex o `YYYYMMDD_uuid`) =
  `public, max-age=31536000, immutable`; resto y alias =
  `public, max-age=86400, stale-while-revalidate=604800`.
- `ETag` fuerte (derivado de la clave de cache), `Last-Modified` (mtime del
  original), `Accept-Ranges`, Range/304/HEAD via `http.ServeContent`.
- `Content-Security-Policy: sandbox; default-src 'none'` y `nosniff` en TODA respuesta que el handler sirve por si mismo.
- Las variantes NO llevan `Last-Modified` (el ETag fuerte basta). Si algun dia hay AVIF habra que anadir `Vary: Accept` y negociar por `Accept`; hoy la URL decide el formato y no hay `Vary`.
- `Content-Type` real de los bytes (con `StdEncoder` puede ser `image/jpeg` o
  `image/png` aunque la URL diga `fm=webp`).
- `X-Content-Type-Options: nosniff`, `Access-Control-Allow-Origin: *`,
  `Timing-Allow-Origin: *`, `X-Image-Variant: <w>-<hit|miss|fallback>`.
- En CUALQUIER falla (cola llena, espera de 2 s agotada, imagen corrupta,
  enorme, formato no soportado, `Enabled=false` con un host que usa solo el
  handler) se sirve el ORIGINAL bajo la misma URL con `Cache-Control: no-store`
  y `X-Image-Variant: <w>-fallback`.

## Uso

```go
src, _ := mediavariant.NewDirSource("/var/lib/ops/public")   // raiz publica
opts := mediavariant.OptionsFromEnv(os.Getenv)
cache, _ := opts.NewCache("/var/lib/ops")                    // <raiz>/cache/variants, FUERA de la raiz publica
reg := metrics.NewRegistry()
h := mediavariant.Handler(mediavariant.Config{
    Enabled: opts.Enabled,
    Source:  src,
    Prefix:  "/storage",
    Next:    existingStaticHandler,       // sirve lo que no lleva parametros de variante
    Encoder: enc, // mediavariant.StdEncoder{} o, opt-in, el de mediavariant/webpenc (ver abajo)
    Cache:   cache,
    Limiter: opts.Limiter(),
    Metrics: mediavariant.NewMetrics(reg.Prometheus, cache),
})
// Fiber v3: fiber/middleware/adaptor.HTTPHandler(h)
```

Variables de entorno sugeridas (el kernel no lee el entorno por su cuenta):

| Variable | Por omision | Efecto |
|---|---|---|
| `MEDIA_VARIANTS` | apagado | `on`/`1`/`true`/`yes` enciende |
| `MEDIA_VARIANT_CACHE_MB` | 1024 | tope del cache en disco |
| `MEDIA_VARIANT_CONCURRENCY` | 2 | conversiones en paralelo |
| `MEDIA_VARIANT_QUEUE` | 32 | peticiones esperando turno |
| `MEDIA_VARIANT_MIN_FREE_MB` | 512 | no escribir cache con menos disco libre |
| `MEDIA_VARIANT_ENCODER` | `webp` | `std` = JPEG/PNG de stdlib; `webp` solo lo interpreta `webpenc.ForOptions` (falla si el binding cargo una libwebp del sistema) |

## Seguridad

- La ruta se valida ANTES de tocar disco: se rechazan `%2e`, `%00`, `%5c`,
  `%2f`, `\`, `//`, `:`, controles, segmentos `.`/`..`/ocultos y la raiz
  `private/` (404).
- La resolucion es `os.OpenRoot` (Go 1.24+): un `..` o un symlink que salga de
  la raiz lo rechaza el sistema, no solo una comparacion de cadenas.
- Nunca lee de la red (no hay URLs remotas: sin SSRF).
- Limites ANTES de decodificar: 25 MB y 16 MP (`DecodeConfig` lee solo la
  cabecera); una bomba 100000x100000 cuesta unos bytes. Un decodificador que
  entre en panico se convierte en `ErrCorrupt` (se sirve el original).
- El cache vive en `<raiz>/cache/variants`, fuera de lo que el host sirve.
- GET/HEAD solamente cuando hay parametros de variante (405 con `Allow`).

## Cache en disco

`<raiz>/cache/variants/<h[0:2]>/<h>/<w>-<clave24>.<ext>` con `h` = sha256 de
la ruta relativa. Desviacion respecto a la propuesta (`<w>.<fm>`): el nombre
lleva los 24 primeros hex de la clave `sha256(ruta, size, mtimeNs, w, fm,
version+encoder)` para que, tras reiniciar, el indice se reconstruya SIN
recalcular claves y una imagen reemplazada (otro size/mtime) invalide sola sus
variantes; `<ext>` es `webp|jpg|png` (el tipo real) u `orig`. Junto a los
archivos va `path.txt` con la ruta original (la purga por prefijo funciona
tambien despues de reiniciar).

- Indice LRU en memoria, reconstruido al arrancar (mtime = recencia; los hits
  refrescan el mtime como mucho cada 10 min).
- Tope en MB (1024) con desalojo del menos usado; una entrada mayor que el tope
  se rechaza en vez de vaciar el cache.
- Guarda de disco libre (por omision 512 MB): sin espacio no se escribe, pero
  la respuesta sigue saliendo desde memoria.
- Escritura atomica (temporal + rename); los restos `*.tmp*` se borran al
  arrancar.
- `PurgePath(rel)` / `PurgePrefix(prefix)`.

## Concurrencia

- singleflight por clave: 100 peticiones iguales = 1 conversion.
- `Limiter`: 2 conversiones a la vez, cola de 32, espera maxima de 2 s; despues
  de eso, el original con `no-store`. Una conversion tiene tope de 30 s.
- Cache negativa de 5 min (clave ruta+size+mtime) para imagenes corruptas,
  enormes o no soportadas. NO se recuerdan los 404 (a diferencia del
  precedente): un archivo subido justo despues de una primera peticion no debe
  quedar «inexistente» 5 min, y un `Open` fallido es barato. Tampoco se
  recuerdan la cola llena ni la espera agotada (son pasajeras).

## Pipeline de transformacion

1. `DecodeConfig` con tope (bytes y pixeles) antes de decodificar.
2. JPEG/PNG/WebP estatico; GIF, SVG, PDF, video y lo no soportado = original.
   WebP animado tambien (el decodificador de `x/image` no lo soporta: original).
3. Orientacion EXIF 1-8 (solo JPEG; se lee el APP1 con comprobacion de limites);
   la salida se codifica de cero, asi que EXIF/XMP/GPS no se copian.
4. Preescalado bilineal a 2x el destino y luego Catmull-Rom
   (`golang.org/x/image/draw`); alfa conservado.
5. Encoder. Si el resultado no pesa menos que el original, el original es la
   variante.

## Encoders y spike

Dependencias: `golang.org/x/image` ya estaba en el grafo del kernel (ahora
directa; necesaria para escalar y decodificar WebP, puro Go);
`github.com/gen2brain/webp` v0.6.4 (MIT; trae `github.com/ebitengine/purego`).
**No** se agrego `HugoSmits86/nativewebp`: ver abajo.

### gen2brain/webp

- Licencia MIT; libwebp (BSD-3) compilado a WASM y, desde la v0.6, transpilado a
  Go con `wasm2go` (sin cgo, SIN wazero). La v0.5.x usa wazero (1.9; el kernel
  trae 1.12) pero en las mediciones fue 1.2-1.5x mas lenta y el binario ~0.9 MB
  mas grande, asi que se fijo la v0.6.4 y wazero no interviene.
- API: `webp.Encode(w, img, webp.Options{Quality, Method, Lossless, Exact})`.
  No expone `alpha_quality`, asi que el alfa va sin perdida (libwebp por
  omision); la calidad 80 y el metodo 4 si se fijan. La propuesta de alfa 90 no
  es alcanzable con este binding.
- Por omision el binding intenta cargar una libwebp del sistema con purego (sin
  cgo) y cae al Go transpilado; `WebPEncoder.Name()` registra cual
  (`-wasm`/`-dyn`) y forma parte de la clave de cache. La etiqueta de
  compilacion `nodynamic` lo desactiva.
- Costo: un binario de prueba que solo codifica con este paquete pesa ~8.6 MB (v0.6.4) contra ~9.5 MB con la v0.5.5 sobre wazero; compilar en frio tarda 15-20 s.
- Memoria: la instancia WASM se crea por llamada; a 1024x1024 con alfa se medio
  +~100 MiB de heap durante la conversion. Por eso el `Limiter` por omision es 2.

### Tabla del spike

`MEDIAVARIANT_SPIKE=1 go test ./mediavariant -run TestEncoderSpike -v -count=1`
(deja la tabla en la salida; los bytes son deterministas, los ms dependen de la
maquina y los MiB son HeapSys, no RSS). OJO: el test usa fixtures SINTETICAS
(comprimen mejor que una foto real); la tabla de abajo salio de un programa de
spike aparte (no incluido) con fixtures reales: JPEG fotografico 2400x1800 q90 (la foto de
prueba clasica de 512x512 de los tests de gen2brain, ampliada con ruido de sensor), PNG con alfa 2000x2000 (recorte con borde
suave) y una captura de interfaz 1440x4484 (grafico plano, solo en el spike
previo). Resultados del spike previo (cuadro `w`x`w`, Windows 11, maquina
compartida y cargada: los tiempos son ordinales):

| Fixture -> w | Encoder | bytes | ms | notas |
|---|---|---:|---:|---|
| foto 2400x1800 -> 480 | WebP lossy q80 | 19 564 | 150-220 | |
| | JPEG q80 | 29 971 | 15-19 | +53 % de bytes, 10x mas rapido |
| | nativewebp lossless | 273 884 | 130 | 14x mas grande que lossy |
| | PNG | 307 428 | 60 | |
| PNG alfa 2000x2000 -> 480 | WebP lossy (alfa sin perdida) | 25 274 | 270-940 | |
| | PNG (plan B) | 337 558 | 84 | 13x mas grande |
| | nativewebp lossless | 269 842 | 150 | igual que PNG |
| foto -> 1024 | WebP lossy | 55 538 | 730-1 480 | |
| | JPEG q80 | 102 859 | 86-350 | +85 % de bytes |
| PNG alfa -> 1024 | WebP lossy | 70 160 | 1 840-2 780 | +~100 MiB heap |
| | JPEG (opaco) | 96 526 | 127-149 | sin alfa |
| | nativewebp lossless | 910 242 | 870 | 13x |

Conclusiones que fijan el encoder por omision:

1. WebP con perdida cuesta 35-45 % menos bytes que JPEG q80 en fotos y es la
   UNICA opcion con alfa razonable (la miniatura con alfa pesa ~25 KB contra
   ~270-340 KB de PNG/WebP sin perdida). Para catalogos con PNG de producto
   sobre fondo transparente (Gods) es el caso dominante.
2. Es 5-20x mas lento que JPEG. Es un costo UNICO por (imagen, ancho): despues
   sirve el cache en disco con `immutable`. Con 2 conversiones en paralelo y
   cola de 32 se absorbe un barrido de catalogo; lo que desborda se sirve
   como original (`no-store`) y se convierte despues.
3. `nativewebp` (sin perdida) no sirve como plan B para el alfa: pesa lo mismo
   que el PNG de stdlib y 10-14x lo del WebP con perdida. Anadirlo no aporta
   nada sobre `png.Encoder`, asi que NO se agrego como dependencia. El plan B
   `StdEncoder` queda en stdlib puro: JPEG q80 para opacos, PNG para alfa.
4. Default del nucleo: `StdEncoder` (sin dependencias, sin efectos globales). El
   WebP con perdida es OPT-IN en el subpaquete `mediavariant/webpenc` (ver abajo):
   lo elige el host con `webpenc.ForOptions(opts)` cuando quiere los 1.5-3x menos
   bytes y acepta la compilacion con `-tags nodynamic`.

## Lo que NO cubre esta fase

- Cableado en Ops (adaptador de Fiber, variables de entorno, destino del cache):
  otra fase.
- AVIF.
- Orientacion EXIF de WebP/PNG (solo JPEG). WebP animado, GIF y SVG: original.
- Alpha_quality 90 del diseno: el binding no lo expone.
- `os.OpenRoot` se probo en Linux (CI) y en Windows local; en macOS no.

### Segunda tabla (fixtures sinteticas, `TestEncoderSpike`)

Corrida en una maquina de desarrollo saturada: los BYTES son confiables, los
milisegundos NO (hubo picos de 20 s por contencion de CPU; usar los de la
tabla anterior como orden de magnitud). Bytes de la variante:

| Fixture | w | WebP lossy | JPEG q80 / PNG (plan B) |
|---|---:|---:|---:|
| foto sintetica 2400x1800 | 240 | 4 872 | 7 149 |
| | 480 | 5 454 | 17 645 |
| | 1024 | 30 652 | 82 820 |
| PNG alfa 2000x2000 | 240 | 4 722 | 12 285 (PNG) |
| | 480 | 11 454 | 32 917 (PNG) |
| | 1024 | 29 508 | 104 211 (PNG) |

En todos los casos WebP lossy pesa entre 1.4x y 3.6x menos que el plan B.

## Revision de #739: cambios y decisiones

### `mediavariant/webpenc` (opt-in) y efectos globales de gen2brain

Importar `github.com/gen2brain/webp` tiene efectos de proceso: un `init()` que
intenta `dlopen` de una libwebp del sistema por purego (en Windows
`LoadLibrary("libwebp.dll")`: siembra de DLL), un `image.RegisterFormat("webp")`
global que puede ganarle a `x/image/webp` en el resto del host, y purego vuelve
dinamico un binario `CGO_ENABLED=0`. Por eso `WebPEncoder` salio del nucleo:

- El nucleo (`mediavariant`) solo trae `StdEncoder` y `x/image`: no arrastra
  gen2brain ni purego.
- `mediavariant/webpenc` exporta `Encoder`, `Dynamic()`, `ErrDynamic` y
  `ForOptions(opts)`. **Los hosts que lo importen DEBEN compilar con
  `-tags nodynamic`** (Ops incluido): desactiva el `dlopen`/`LoadLibrary`.
  `ForOptions` falla con `ErrDynamic` si el binding cargo una libwebp del sistema
  de todos modos. El paso de CI que prueba `webpenc` ya usa `-tags nodynamic`.
- La copia transpilada es libwebp **v1.6.0** (`lib/Makefile` de gen2brain/webp
  v0.6.4), es decir posterior a 1.3.2 (CVE-2023-4863, desbordamiento en el
  decodificador de WebP sin perdida). Ademas el kernel solo CODIFICA con ella:
  decodificar WebP usa `golang.org/x/image/webp` (Go puro). Si se baja a otra
  version del binding, revisar `LIBWEBP_VERSION` otra vez.

### Contenido activo y `Next`

Una extension que no es jpg/jpeg/png/webp NUNCA la sirve el handler con
parametros de variante: va a `Next` como si no llevara query. Antes el original
se servia desde el handler con `Content-Type` por extension y `Access-Control-Allow-Origin: *`,
lo que habria saltado la proteccion de Ops para SVG/XML (CSP sandbox +
`Content-Disposition: attachment`) = XSS almacenado. Toda respuesta que el
handler sirve por si mismo lleva `nosniff` y `Content-Security-Policy: sandbox; default-src 'none'`.

### Memoria por conversion

El tope por omision bajo a **16 MP** (antes 24). El pico por conversion es
mucho mayor que `w*h*4`: un JPEG progresivo 4:4:4 grande ronda los 290 MB, un
CMYK ~480 MB, un PNG de 16 bits ~192 MB, y la instancia WASM suma ~100 MiB por
1024x1024 con alfa. Un JPEG de 25 KB con cabecera de 24 MP lo fuerza, asi que el
RSS con concurrencia 2 puede llegar a 1.5-2 GB. Recomendaciones para el host:

- `MEDIA_VARIANT_CONCURRENCY` <= nucleos / 2 (2 por omision).
- Fijar `GOMEMLIMIT` (p. ej. 75 % del tope del servicio) para que el GC no deje crecer el heap.
- Si hay `MemoryMax` en systemd, dimensionarlo con el peor caso por conversion x concurrencia.
- Pendiente (fase 2): semaforo ponderado por `w*h*bytes/px` en lugar de un tope fijo de pixeles.

### Cache en disco

- `fsync` del archivo temporal ANTES del `rename`: tras un corte de luz queda
  completo o ausente, nunca un archivo de 0 bytes servido como `immutable` un ano.
- Al reconstruir el indice se descartan (y borran) archivos de 0 bytes o cuyo
  encabezado no coincide con la extension (webp/jpg/png).
- Los marcadores `.orig` cuentan 4 KiB nominales (`origNominal`): tienen inodo,
  entrada de directorio y memoria de indice; ya no crecen sin tope.
- `Get` hace `Chtimes` fuera del candado. `PurgePath` borra por hash, asi que
  funciona aunque falte `path.txt`. En Windows, un archivo viejo que no se deja
  borrar queda fuera del indice (se limpia en el siguiente arranque o purga).

### Alias permisivo

Solo la forma canonica `w=&fm=` es estricta (400). La forma alias `width=`
con cualquier parametro desconocido o invalido (`&v=2`, `&quality=`, `&fit=`,
`width=0`, `width=abc`, repetidos, query larga) NO es una peticion de variante:
se sirve el original como hoy.

### Caja `w`x`w` y `fit=width`

La variante cabe en un cuadro de `w`x`w` (como en protekauto): una foto de
600x1800 con `w=480` sale de 160x480 (ancho 160, no 480). Este es el contrato y
no cambia. Si hace falta «ancho exacto» se anadira un parametro NUEVO
(`fit=width`) sin tocar el canonico, y su Vary/clave de cache.

### Color

Se descarta el perfil ICC y el escalado trabaja sobre valores sRGB sin
linealizar. Para no desaturar fotos Display P3 / Adobe RGB, si hay un perfil
embebido (JPEG APP2 `ICC_PROFILE`, PNG `iCCP`) que no dice «sRGB», la variante
ES el original. WebP no se inspecciona.

### Rutas

- `private/` se rechaza por nombre (404) y ademas `DirSource` (segunda capa)
  niega cualquier symlink interno cuyo destino pase por un directorio `private`.
- Se rechazan nombres que Windows normaliza: segmentos que terminan en `.` o
  espacio (`private.`) y alias 8.3 (`PRIVAT~1`).

## Fase 2 (plan, NO incluido en este PR)

1. **nginx** (`ops.asteby.com.conf`): `location /storage/` con `proxy_pass` al
   backend SOLO cuando `$args` tenga `w=`, `fm=` o `width=`; el resto sigue como
   hoy. Conservar el bloque que trata svg/xml (CSP sandbox + attachment) y poner
   las variantes DESPUES de el, para que ninguna extension de contenido activo
   llegue al handler (que de todos modos la delega a `Next`).
2. **Ops** (`appserver/server.go`): montar el handler DESPUES del middleware de
   proteccion de svg/xml (lineas 264-278) con `Next = static.New(...)`, adaptado
   con `adaptor.HTTPHandler`; compilar con `-tags nodynamic`; `GOMEMLIMIT` y
   `MEDIA_VARIANT_CONCURRENCY` segun la seccion de memoria.
3. **Cloudflare**: Cache Rule «respetar el origen» para `/storage/*?w=` y
   **purgar** las URLs alias (`?width=&height=`) que ya esten cacheadas con
   `max-age` de 1 ano, porque el handler ya no las trata como inmutables.
4. **SDK storefront-react**: usar la forma canonica `w=&fm=webp` con la lista de
   `widths.json`; quitar el alias cuando no queden clientes.
5. Semaforo ponderado por memoria (ver arriba) y AVIF.

## Pruebas anadidas tras la revision

`FuzzParseQuery`, `FuzzHandlerPath` (nunca devuelve bytes de fuera de la raiz ni
de `private/`), conteo de `Close` en la fuente, comparacion de goroutines tras
carga con limiter/singleflight, cache con archivos de 0 bytes o corruptos al
reiniciar, perfiles ICC, symlink interno hacia `private/`, SVG/XML/HTML a `Next`.
No cubierto: ENOSPC real en `WriteFile` (solo el guarda de disco libre) y la
medicion de memoria con JPEG progresivo/CMYK de 24 MP (el tope ahora es 16 MP).
