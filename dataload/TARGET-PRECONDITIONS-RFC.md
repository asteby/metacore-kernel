# RFC: precondiciones del destino para planes revisados de dataload

Estado: etapas experimentales de lote único y coordinación de hasta **10.000
filas**, en memoria al preparar y con almacenamiento PostgreSQL optativo. El
circuito heredado de `Runner` no las invoca y OPS sigue bloqueado. No soportan
streaming, medios ni decisiones de la cola de revisión. No existe aún destino
canónico de producción para esta capacidad. Se limita a dataload;
el runtime dinámico y los addons tienen sus propios contratos de autorización,
eventos y auditoría que el destino debe respetar.

## Problema comprobado

`Existing.Hash` representa la última huella de importación, no necesariamente
la versión actual de la fila. `RowPlan.TargetHash` solo se guarda para revisión;
`Change` no lleva precondición. `PlanHash` incorpora clave, acción y hash del
registro nuevo, pero no la versión observada del destino. `Runner.execute`
vuelve a planificar, y `executeStream` puede escribir mientras planifica. Una
comprobación del plan anterior al arranque no impide una modificación entre
esa comprobación y `Apply`. `Recover` reconstruye fuente y perfil, pero vuelve
a leer el estado actual: no preserva necesariamente lo revisado.

## Contrato propuesto

La capacidad es explícita y opcional para no alterar destinos existentes. Una
entidad que requiera aplicación condicionada nunca puede caer silenciosamente
al camino de upsert actual. Los nombres siguientes son el contrato propuesto,
no una API ya implementada:

```go
type TargetVersion struct {
    Exists bool   // false es ausencia; no es un token vacío
    Token  []byte // opaco, acotado y estable para esa versión; solo si Exists
}
type VersionedExisting struct {
    Record  map[string]any // solo campos autorizados; para diff
    Version []byte         // token no vacío; ausencia = clave no retornada
}
type ConditionalChange struct {
    // clave, acción, registro, hash y diff revisado
    Expected TargetVersion
}
type ConditionalTarget interface {
    LookupVersioned(ctx context.Context, org, entity, actor string, keys, fields []string) (map[string]VersionedExisting, error)
    ApplyConditional(ctx context.Context, org, entity, actor, operationID string, changes []ConditionalChange) error
}
```

La etapa implementada ofrece `PrepareReviewedPlan`, `ReadReviewedPlan` y
`ApplyReviewedPlan`. El almacén implementa `ReviewedPlanStore` y `Authorizer`;
el kernel exige autorización antes de consultar claves/campos y al volver a leer
o aplicar. El host aún debe resolver el perfil privado y la identidad de sesión,
proteger el almacén y revalidar permisos/RLS dentro de la escritura canónica.
Repetir `ApplyReviewedPlan` tras una interrupción reutiliza el mismo ID de
operación; es recuperación invocada por el host, no integración automática
con `Runner.Recover`. `ReviewedOnlyTarget` bloquea la ruta heredada cuando el
host propaga la capacidad. La creación está desactivada por defecto y requiere
una opción explícita y autorización adicional. `ActionUnchanged` exige verificar
la versión sin modificar datos.

`LookupVersioned` devuelve un token de versión del destino real para cada
identidad existente; la falta de clave representa ausencia. Para una entidad
que solo actualiza, ausencia, duplicidad o identidad ambigua se reportan como
inválidas/revisión y jamás se transforman en creación. El token debe detectar
cambios relevantes, borrado, recreación y cambios de identidad; su contenido no
depende de la última importación. Se acotan longitud, cantidad y memoria. Una
versión ausente, token vacío o capacidad no implementada falla cerrada cuando
la entidad exige esta capacidad.

`ApplyConditional` comprueba y escribe cada lote **atómicamente en el destino**
con la organización, identidad y versión del plan congelado. Un conflicto deja
el lote sin efectos y se reporta con un código estable, sin valores del
producto en el mensaje. El destino no crea ni reemplaza campos ausentes por
defecto. La operación debe comprobar permisos del actor y políticas/RLS,
invocar el runtime canónico y preservar hooks, auditoría, eventos, cachés y
efectos de addons; una actualización SQL directa no satisface este contrato.
El actor procede de la corrida autorizada y persistida, nunca del contenido del
archivo o de un parámetro de identidad arbitrario del cliente.
La autorización previa del kernel y una lectura de permisos bajo bloqueo no
garantizan por sí solas que una revocación posterior a esa lectura y anterior
al commit sea respetada. El host necesita un protocolo transaccional de
autorización/revocación y pruebas de esa carrera antes de habilitar escritura.
Una guardia de columna solo sirve como token si se demuestra que cambia ante
**toda** escritura relevante, incluso de otros caminos y addons. La existencia
de `CheckGuardField` por sí sola no prueba esa propiedad. Si el evento canónico
se persiste después del commit, no es un outbox atómico: antes de activar hay
que verificar su reparación ante fallos o implementar una garantía durable
equivalente, sin dar por hecho que evento y recibo se confirman juntos.
La marca y los recibos idempotentes se confirman en la misma transacción que
los efectos, o el destino no puede prometer reanudación segura.

## Plan persistido y vínculo con ejecución

1. El host autentica y autoriza al actor y resuelve el perfil privado dentro de
   su organización. El contenido normalizado recibido del navegador es no
   confiable: se validan esquema, tipos, permisos, límites, origen e identidad.
2. El kernel genera el plan con `LookupVersioned`; cada fila aplicable conserva
   la presencia/ausencia y token observados. La semántica de revisión registra
   la misma precondición. El host persiste el plan completo de forma inmutable,
   privada y acotada por organización antes de ofrecerlo para ejecución.
3. Se introduce un formato de huella **versionado** para el plan condicionado:
   hash canónico y sin ambigüedades del identificador de formato, organización,
   entidad, perfil/versión y overrides/extracción, fuente y parámetros, orden,
   acciones, identidad, contenido, medios, y cada precondición. Serialización
   canónica con longitudes explícitas; probar igualdad entre memoria y páginas.
   No cambiar silenciosamente la huella de planes heredados.
4. La petición de ejecución lleva solo una referencia opaca al plan persistido;
   el servidor vuelve a cargarlo bajo la organización de la sesión, verifica
   integridad y permisos actuales y enlaza esa referencia a la solicitud y a la
   corrida durable. Un hash aportado por el cliente es una referencia para
   detectar cambios, no autoridad para elegir campos o versiones. No aceptar un
   plan, token, actor u organización suministrados por el cliente como autoridad.
5. El ejecutor usa exactamente los cambios y precondiciones congelados. Ni el
   arranque asíncrono ni `Force` pueden sustituirlos por un plan nuevo. El plan
   puede ser inválido al aplicarlo: CAS decide en la misma transacción de la
   escritura, no solo en una lectura previa. Un plan vencido o purgado falla.

La API pública puede mostrar diffs autorizados y un identificador/huella de
plan, pero los tokens y el plan interno no deben aparecer en logs, errores ni
respuestas que no los necesiten. La persistencia y acceso a planes, revisiones,
fuentes y recibos deben quedar aislados por organización y con retención.

## Recuperación, streaming y revisión

- El `RunRequest` durable debe incluir la referencia inmutable y versión de
  formato del plan, y `Recover` debe recuperarlo bajo la misma organización,
  comprobar su huella y revalidar autorización. Nunca recalcular precondiciones
  de filas pendientes. Si falta o cambió el plan, fallar cerrado.
- Por lote, el identificador idempotente debe ligar organización, corrida,
  plan y rango/identidades; el destino guarda resultados y `ApplyMark` junto con
  la escritura. Tras un fallo entre aplicación y checkpoint, consultar el recibo
  durable; igualdad de valores no prueba que esa corrida escribió la fila.
  Un recibo inexistente deja aplicar solo si aún coinciden las precondiciones.
- En streaming, persistir páginas y sus precondiciones antes de aprobar o
  escribir; verificar la huella global y el orden completo antes de la primera
  escritura. No usar la pasada actual que escribe mientras calcula el plan ni
  volver a consultar para sustituir versiones. Acotar almacenamiento, tamaño de
  página y número de filas; un lote no implica atomicidad del archivo entero.
- `ReviewEntry` y la decisión deben quedar vinculadas a la huella de fila, plan
  y precondición de destino. Reservar la decisión y usar CAS en el destino al
  aplicar; la comprobación previa de `BaseHash` no reemplaza el CAS atómico.
  Si cambió el destino, marcar conflicto/superseded y exigir nuevo plan y nueva
  decisión. La recuperación de revisiones usa recibos, no replanificación.
- Una entidad condicionada exige destino condicional, almacenamiento durable de
  planes y marcas, y almacén de revisión condicional cuando aplique. La ausencia
  de cualquiera impide arrancar, también en recuperación y con `Force`.

### Coordinación de varios lotes (experimental)

Implementado: `PrepareReviewedBatches` captura páginas completas con las
precondiciones, rechaza duplicados entre páginas y publica un solo manifiesto
inmutable con huella global, organización y actor. `ReadReviewedBatch` ofrece
la vista autorizada sin tokens. `ApplyReviewedBatches` verifica todas las
páginas antes de empezar y autoriza de nuevo; repite cada página ante reanudación
y exige que el destino reconcilie sus recibos. `Completed` cuenta checkpoints de
la llamada actual, no demuestra que el siguiente lote no haya confirmado;
`OutcomeUnknown` obliga a recuperar mediante el recibo. El límite actual es
10.000 filas y 64 MiB de manifiesto, con páginas de hasta 200 filas. No se ha
probado ni prometido streaming, grandes volúmenes arbitrarios ni aprobación
durable de un revisor distinto.

Opcionalmente el host selecciona columnas de texto de origen para la vista
previa. Se requiere autorización explícita separada para dichas columnas; los
valores se incluyen en la huella del plan y solo en la vista, nunca en el
destino. Esta autorización debe reflejar la sensibilidad y la política de
retención del origen. El código no crea una coordinación entre producto e
inventario ni agrega automáticamente anotaciones de un perfil privado de OPS.

`pgreview.Store` guarda bytes por organización y actor, rechaza la modificación
del manifiesto y adjudica cercos crecientes. El host debe instalar el esquema con
una migración propia, controlar roles de base, cifrado, cuotas, expiración y
purga; el kernel no crea automáticamente tablas ni expone rutas. Un error de
proceso deja el lease hasta su expiración. El checkpoint es informativo: no se
omite una página basándose en él, pues el recibo del destino es la autoridad.

#### Contrato para el adaptador OPS #2573

Dentro de la **misma transacción PostgreSQL**, el adaptador debe bloquear y
validar el cerco del plan con `pgreview.VerifyFenceTx`, serializar la autorización
con todos los escritores de permisos y pertenencias hasta commit, validar una
versión que cambie en todos los escritores y ante borrado/recreación, ejecutar el
CAS mediante el camino canónico y persistir un recibo que ligue organización,
actor, entidad, plan, huella, ordinal, operación y contenido. Cada replay debe
comprobar autorización y recibo sin repetir efectos; un recibo diferente falla.
El lock del plan se mantiene hasta commit, impidiendo que un nuevo cerco se
adelante a una transacción anterior. No basta consultar el lease o los permisos
fuera de esa transacción. El adaptador también debe demostrar alcance, RLS,
hooks y caché; el evento canónico poscommit no es un outbox atómico. Mientras
estos requisitos no se demuestren, no conectar ni activar el destino de OPS.
El borrador OPS #2573 declara actualmente que busca paridad con HTTP y no
fortalece la carrera de revocación; por tanto aún no cumple este requisito del
coordinador. Hace falta acordar el protocolo o conservar el gate cerrado.

La siguiente descripción conserva el diseño y sus objetivos pendientes:

El servidor construye y persiste primero un manifiesto inmutable con el orden
total, número de lotes, hash global y hash de cada página de registros con sus
precondiciones. Detecta duplicados y errores sobre el conjunto completo antes
de aceptar la aprobación; no deriva páginas nuevas durante la aplicación. La
corrida durable referencia ese manifiesto y el actor autorizado. Un lote se
identifica por `(organización, plan, ordinal, hash de página)` y solo avanza
cuando el destino confirma en una misma transacción CAS, efectos y recibo.

Al recuperar, el nuevo dueño verifica manifiesto, fuente, permisos y cerco;
consulta recibos para identificar lotes confirmados, incluso si falta su último
checkpoint, y prosigue con los mismos bytes y versiones de los lotes pendientes.
Un recibo cuyo hash no corresponde o un resultado incierto que no pueda
reconciliarse detiene la corrida. Un conflicto de versión detiene el lote sin
escrituras y deja la corrida en estado parcial explícito con sus lotes ya
confirmados; no deshace esos lotes ni replanifica silenciosamente. Reintentar
usa los recibos y las precondiciones originales; cualquier nuevo plan requiere
revisión propia. Se necesitan ensayos con múltiples réplicas, expiración de
lease y fallo en cada punto entre CAS, recibo, checkpoint y publicación de
eventos antes de retirar el límite de la etapa actual.

## Validación antes de activar

- Plan/hash deterministas, cambios del destino o del perfil que alteran el hash,
  ausencia distinta de token vacío, límites y equivalencia memoria/streaming.
- Aislamiento por organización y actor, referencias cruzadas, plan manipulado,
  expirado o inexistente, permisos revocados y tipos/campos no autorizados.
- Cambios concurrentes antes de arrancar, entre comprobación y escritura, y
  durante cada lote; borrado/recreación, SKU duplicado y versión obsoleta.
- Fallo antes/después del commit y del checkpoint, pérdida de lease, replay y
  recuperación en otra réplica; sin duplicar eventos ni acreditar trabajo ajeno.
- Decisión de revisión simultánea, cambio de versión antes y durante la
  aplicación y recuperación con resultado incierto; sin sobrescritura silenciosa.
- Destino canónico real: preservación de campos ausentes y precio, RLS y permisos,
  auditoría, hooks, eventos e invalidación de caché, con rollback verificable.
- Compatibilidad de destinos y planes anteriores, incapacidad explícita y
  rechazo del modo no condicionado para entidades que lo exijan.

La implementación restante debe acordar interfaces y capacidades con los hosts
antes de publicar una versión de kernel. La coordinación probada con destino
sintético no constituye soporte operativo de OPS. Esta propuesta no autoriza
integrar ni ejecutar un destino de catálogo o inventario sin sus pruebas de
extremo a extremo.
