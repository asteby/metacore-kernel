# RFC · Tenancy de sucursal y datos compartidos por contrato

**Enmendado por** [Addendum: país por sucursal, dueño general de datos y destino de tienda](2026-11-29-pais-por-sucursal-y-duenyo-general.md) (29 de noviembre de 2026): el mercado deja de ser el eje de visibilidad.

**Estado propuesto para revisión.** 28 de noviembre de 2026. Dirigido a los equipos de Kernel, SDK, Ops, addons de comercio, POS y storefront. Este RFC define el comportamiento requerido para activar una instalación. La presencia de una tabla, una opción de interfaz o una prueba aislada resulta insuficiente para declarar que un tenant ya cumple el contrato.

## 1. Problema y decisión

Un mismo grupo puede operar dos negocios con catálogos completamente independientes y, al mismo tiempo, una cadena que escanea el mismo artículo en todas sus cajas. Un país determina condiciones de venta. Una sucursal determina quién ejecuta una operación. La propiedad de los datos determina quién puede editarlos. Las tres decisiones pueden coincidir o variar de forma independiente.

**Cada sucursal opera como tenant.** El alta comienza en Individual. Al elegir Compartir datos, el administrador marca los addons completos que deben usar datos comunes. Un check abarca todos los modelos propios, sus hijos y sus subsecciones dinámicas. Cada addon tiene un grupo y un permiso de edición. El administrador puede marcar todos los addons elegibles. Una versión nueva se habilita después de comprobar que sigue cumpliendo el contrato íntegro.

El RFC 0006 define al comercio como entidad legal × mercado dentro de la organización. Conservamos esa unidad para fiscalidad y cobro. En el modo nuevo, se modifica la premisa de que toda la organización comparte catálogo y clientes. La organización sigue delimitando el grupo y la sucursal tiene ahora un límite de datos y ejecución exigible. Las instalaciones existentes conservan su contrato hasta que se migren. [RFC 0006](0006-merchant-comercio-por-pais.md)

## 2. Tres situaciones que deben funcionar con el mismo sistema

| Operación | Qué administra el negocio | Resultado observable |
| --- | --- | --- |
| 7Leguas México y EE. UU. aisladas | Dos sucursales con conjuntos locales aunque coincidan nombres o SKU | EE. UU. guarda nombre EN y traducción ES en su registro. México guarda su propio nombre ES. Cambiar el español estadounidense solo modifica ese registro. |
| 7Leguas Llanteras comparte catálogo entre sus puntos de venta | Un grupo publica la ficha de una llanta, la medida, el SKU y el código de barras. Cada sucursal instala el POS y configura sus almacenes y medios de pago | Un escaneo identifica la misma referencia en todos los puntos adscritos. La caja comprueba si allí se vende, toma el precio de ese destino y descuenta la existencia de esa sucursal. |
| Gods Nutrition comparte algunos addons | El administrador marca solo los módulos de datos que el negocio mantiene en común. Los addons de clientes, pagos y logística pueden seguir siendo individuales. | Una edición autorizada llega a todas las subsecciones del módulo compartido. Cada sucursal conserva sus cuentas de proveedor y cobra en la moneda de su mercado. |

Una presentación de 500 g y otra de 1 kg son variantes diferentes. Una misma presentación puede venderse en MXN y USD con precios independientes. El dinero se identifica por importe y moneda. En un catálogo compartido la identidad de variante puede ser común y el surtido vendible varía por destino. En catálogos aislados incluso la identidad del producto y la variante son locales. No hay emparejamiento automático por SKU o código de barras.

## 3. Inventario previo y límites de reutilización

| Pieza existente | Reutilización propuesta | Brecha que justifica trabajo nuevo |
| --- | --- | --- |
| Kernel Manifest v3, Model.scope, TenantScoper, MarketScoper | Mantener validación de manifiestos, composición de consultas y filtros de visibilidad para instalaciones actuales. | Se necesita declarar el alcance íntegro del addon y resolver un único dueño autorizado por modelo y operación. Un vector de mercados expresa publicación, no propiedad. |
| Kernel installer, metacore_installations y contrato de dependencias | Mantener un artefacto instalado y migraciones compatibles por despliegue. | Distinguir si la sucursal A habilitó la instancia del addon y si B puede usar una colección compartida. La unicidad actual es por organización y addon. |
| Ops branches, branch_members, DataScope, X-Branch-ID y directorio de mercados | Validar la sucursal en la organización y derivar Market, moneda e idiomas desde el servidor. | Resolver propietario, membresía, permiso del addon y revisión además de la sucursal activa. Un ID enviado por el cliente solo propone destino. |
| products.Product, ProductVariant, ProductImage, Category, Brand, BarcodeConfig | Conservar identidades públicas, referencias, lectura de códigos, traducciones y extensiones. Reutilizar ProductVariant para tamaño, medida, SKU y código de barras. | Hoy el producto y la variante contienen campos comerciales. Las relaciones embebidas pueden incluir PriceListItem de otro addon. Auditar esos límites antes de declarar un catálogo compartible. |
| products-tires, catalog_fitment, inventory, warehouse y POS product-search | Mantener atributos específicos de llantas en sus addons, stock en el inventario y escaneo en POS. | La búsqueda debe devolver una referencia del catálogo autorizado y resolver en la misma operación su disponibilidad y precio para la sucursal. |
| Precio del producto y la variante, listas de precios actuales, Markets y moneda de referencia | Reconciliar el precio efectivo vigente al migrar. Conservar descuentos, tarifas comerciales explícitas e históricos que los necesiten. | En el flujo ordinario del modo nuevo se captura un importe local con moneda visible. Prohibir en checkout la conversión implícita o el precio de otra sucursal cuando falta el propio. |
| JSONB translations en Product y Category, panel, CSV y fallback público | Mantener el formato por registro, idioma y campo. Distinguir idioma fuente y traducciones. | Escribir parches concurrentes por campo desde el modal. El editor necesita el valor exacto y el storefront puede presentar el fallback publicado. |
| org_integrations con alcance, addons de pagos y 3PL, kernel connectors | Reusar almacenamiento cifrado e instancias de conectores actuales. | En el contexto de tenant se exige coincidencia exacta de cuenta y sucursal. El fallback de organización o entidad vigente para otros contextos no acredita una cuenta propia. |
| DynamicRecord, acciones, BranchProvider y gate existente | Conservar el mismo sistema de formularios y permisos. | Elegir destino antes de cargar esquema, opciones y defaults. Aislar caché y explicar el impacto del guardado. |

Revisado en Kernel b140dd7, Ops 10bb9d66, SDK 84c877d7, addons dfbfe0c7. En addons revisar packages/products/manifest.json y sus migraciones/001_product_variants.up.sql, 003_variant_custom_price.up.sql, 014_barcode_generation.up.sql y 017_translations.up.sql. Revisar también packages/pos/frontend/src/components/product-search.tsx. En Ops revisar backend/services/data_scope.go, capability_dispatch.go, org_integration_scope.go y frontend/src/features/metacore/branch-create-gate.tsx. Las versiones desplegadas requieren inventario.

**Criterio contra duplicación.** Antes de añadir una entidad física de catálogo u oferta, trazar los consumidores de Product, ProductVariant y PriceListItem, su unicidad, propiedad y relaciones. Preferir añadir alcance a la identidad existente o extraer solo campos cuyo dueño sea distinto. Si hace falta una proyección de lectura para POS, identificar su fuente, su retraso permitido y cómo se reconstruye. Un catálogo provisional en la misma instalación requiere migración con correspondencia de IDs y retirada del camino anterior antes de habilitar edición por ambos caminos.

### Decisiones confirmadas al revisar los consumidores

- **Conservar Product y ProductVariant como referencias canónicas.** El addon de cotizaciones consulta Product, warehouse usa su ID para asignación y products-tires extiende esa ficha. Introducir CatalogProduct y CatalogVariant exigiría traducir identidades en caja, almacén, cotización y devolución. La medida, el SKU y el código de barras ya tienen sitio. La migración de propiedad debe preservar IDs donde exista una única ficha y mapear las copias locales donde haya varias.
- **Reutilizar el precio por variante.** customers ya proporciona PriceListVariantItem, con lista, producto, variante e importe. PriceList contiene la moneda. Evaluar una asociación interna de lista exclusiva por sucursal con su mercado, manteniendo en pantalla un solo campo «Precio (MXN)». Verificar moneda y pertenencia en servidor. Para productos simples reutilizar PriceListItem. Evitar otro modelo de oferta si estos contratos cubren la cotización efectiva. Investigar aparte un indicador de surtido si el negocio permite productos disponibles sin precio capturado. Revisar packages/customers/migrations/055_price_list_variant_items.up.sql y packages/customers/backend/wasm/pricing.go.
- **Un solo cálculo comercial.** Probar en el servidor la regla del addon customers y su representación para POS en packages/pos/frontend/src/lib/pricing.ts. El escaneo se origina en product-search.tsx. Los datos llegan por packages/pos/frontend/src/api/pos-api.ts, con caminos de batch y fallback. Ambos deben resolver el mismo dueño, surtido y precio y deben rechazar un faltante en una venta estricta.
- **Reutilizar las plantillas del negocio.** El kernel ya resuelve versiones, herencia y ciclos en preset/chain.go. Ops conserva un registro de valores aplicados en backend/models/preset_applied_value.go. Reutilizar versionado y previsualización de diferencias. La autorización efectiva se verifica en las relaciones vigentes de instalación y membresía. Un preset puede proponer datos propios, catálogo de cadena o una selección inicial y cualquier negocio puede ajustarlo. La política se define una vez y puede consultarse después con su revisión y actor.
- **Gobernar desde el panel y vender desde caja.** El responsable de configuración puede simular, asignar, revisar y retirar un perfil con permisos distintos de edición de catálogo y venta. El cajero abre un turno sobre una caja vinculada a su sucursal. Ese destino se mantiene hasta el cierre. El escaneo ordinario de la llanta no añade ningún paso de selección. Revisar packages/pos/backend/wasm/session_open.go y checkout_pay.go.
- **Criterio de admisión del catálogo.** Compartir Productos requiere probar todos sus modelos, productos simples, variantes, marcas, categorías, imágenes y configuración propia, junto con las vistas dinámicas y las rutas que los consumen. El ensayo histórico con Brand valida una pieza de persistencia. Productos se ofrecerá al certificar el conjunto completo y la política comercial de cada destino.

## 4. Contrato del plano de control

| Entidad lógica | Identidad estable e invariantes |
| --- | --- |
| Tenant de sucursal | (organización, sucursal). El modo de despliegue tiene vida independiente del perfil de datos. Una sucursal inactiva no es un destino válido para nuevas ventas. |
| Instalación lógica | (organización, sucursal, addon). Registra su activación explícita o como dependencia. Solo las activaciones explícitas habilitan módulos en el menú de la sucursal. Requiere artefacto compatible. Instalar, desactivar, actualizar y restaurar respetan este límite. Desinstalar de una sucursal conserva los artefactos y datos que aún usan otras. |
| Contrato de addon completo | (addon, versión de compartición, artefacto instalado). El manifiesto declara el contrato y el host comprueba la cobertura de todos los modelos y las rutas aplicables. Una sección dinámica consulta al mismo dueño que la ficha principal. |
| Espacio de datos | (organización, addon, versión contractual, grupo). Todos los modelos propios del addon resuelven ese único espacio. El grupo puede seguir activo tras la salida de su fundador. |
| Membresía del addon | (organización, sucursal, addon) enlaza con un solo grupo. El permiso de edición de la membresía se combina con los permisos de la persona sobre la acción y el modelo. La instalación, las cuentas y los secretos pertenecen a la sucursal. |
| Selección de proveedor | (organización, sucursal, capacidad) → instancia habilitada y compatible. Una referencia a un proveedor de otra sucursal no es válida. |
| Destino comercial | Sucursal, Market, moneda de cobro y locales. El servidor conserva dichos valores en la orden cuando corresponde. Un cambio monetario con operaciones vigentes requiere una transición explícita. |

Ejemplo del bloque que declara que una versión de un addon admite compartición íntegra.

```json
{
  "tenancy": {
    "addon_sharing": { "version": 1 }
  }
}
```

Cada modelo propio requiere un dueño exigible en lecturas y escrituras. Un hijo compuesto comparte dueño con el padre. Las referencias a modelos de otro addon respetan los permisos y la membresía de ese otro addon. Una extensión que incorpore datos nuevos obliga a revisar su alcance. Un modelo nuevo, una ruta que ignore al dueño o una versión instalada distinta dejan el addon fuera del selector hasta verificar la cobertura. El host conserva los vínculos históricos por subconjunto con su alcance original. El alta v2 acepta una sola membresía por addon.

## 5. Resolución en tiempo de ejecución

1. Autenticar al actor o servicio, verificar la organización y resolver la sucursal permitida. Confirmar que la sucursal está activa, que permite esa operación y que el addon está instalado.
2. Identificar el modelo y su contrato desde metadatos del servidor. Para una fila local, el dueño es el tenant. Para un addon compartido, el dueño es su espacio vigente y autorizado. La autorización efectiva es la intersección de permisos de actor, modelo, acción e instalación con la membresía editorial cuando corresponda.
3. Aplicar la misma resolución al cargar por ID, listar, buscar, buscar por código de barras, resolver hijos, importar, exportar y ejecutar tareas en segundo plano. Sellar el dueño al crear. Impedir reasignarlo con un update ordinario. Verificar el dueño de cada referencia en la misma transacción de escritura.
4. Crear por un único destino. Las claves únicas incluyen al dueño cuando la clave comercial es local. El servidor rechaza una sucursal ajena o un propietario contradictorio antes de escribir. En comprobaciones por ID, una fila ajena y una ausente ofrecen la misma respuesta.
5. Registrar actor, sucursal de actuación, dueño efectivo, operación, revisión e identificador de correlación. La caché y la idempotencia incluyen el destino y el permiso pertinente. Una revocación invalida la autorización antes de volver a servir un dato almacenado. Los jobs conservan la identidad de destino y revalidan al ejecutar.
6. En Todas las sucursales, calcular la unión de los datos visibles, deduplicar por dueño e ID, conservar procedencia y agrupar importes por moneda. Para despliegues múltiples usar APIs autorizadas, cursores estables y señalización de resultados parciales. Un guardado solo se acepta para un destino concreto.

El alta de sucursal debe ser idempotente. El servidor calcula primero una previsualización del perfil con dependencias, accesos de lectura o edición y datos operativos que se configurarán localmente. La confirmación incluye la revisión observada. Si cambió una política, devolver conflicto y recalcular. Activar después de crear instalaciones, membresías y permisos en la transacción local, o después de healthchecks en un despliegue dedicado. Una operación interrumpida se retoma por ID. Nunca divulgar secretos en previsualizaciones, registros ni exportaciones de configuración.

### Protocolo propuesto y estados observables

Los siguientes mensajes describen el contrato funcional. El método y la ruta públicos deben respetar el versionado de la API del host. El piloto de Ops ya reserva GET /metadata/create-destinations/:model para descubrir los destinos de creación del usuario.

| Operación | Entrada y procedencia | Resultado y errores esperados |
| --- | --- | --- |
| Descubrir destinos | Sesión autenticada y modelo. El servidor deriva organización, membresías y addons habilitados. | Grupo, contexto previo o lista de sucursales permitidas con moneda e idiomas. Una lista vacía bloquea el alta. La respuesta tiene caché privada. |
| Consultar opciones de alta | La sesión identifica la organización. El servidor coteja las instalaciones con los manifiestos y contratos vigentes. | `GET /organization/branch-tenancy/create-options` entrega `policy_version: 2`, addons instalados, versión de compartición y grupos compatibles. |
| Crear sucursal | `POST /organization/branch-tenancy/branches` recibe el registro, la clave idempotente, versiones de instalaciones y `shared_addons`. Cada entrada indica addon, versión, grupo existente o nuevo y permiso de edición. | El servidor valida el perfil vigente y guarda la sucursal y todas las membresías en una transacción. Una versión obsoleta produce conflicto. |
| Crear o editar | Sucursal de actuación, modelo, campos de negocio y revisión al editar. El payload público omite el dueño efectivo. | El host estampa dueño, normaliza moneda y valida relaciones en la transacción. Un usuario de solo lectura recibe denegación. Una traducción concurrente o una revisión antigua produce conflicto. |
| Escanear y cobrar | Turno autenticado, código de barras, cantidad e ID idempotente de venta. La caja determina la sucursal. | Una coincidencia vendible por contexto, importe + moneda, revisión de precio y disponibilidad. Ambigüedad de código o falta de oferta bloquea la línea. Una reejecución devuelve la venta original. |
| Retirar membresía | Permiso de gobierno, revisión del addon, estrategia de salida, dependencias y operaciones abiertas. | Plan de copia o desvinculación, auditoría y revocación. La caja que siga fuera de línea debe recibir la política antes de registrar nuevas operaciones una vez vencido su permiso. |

Una propuesta comienza en borrador. Tras la previsualización puede entrar en aplicación. Finaliza activa o fallida con causa y etapa reintentable. Al desactivar un tenant, conservar registros históricos y determinar el destino de operaciones abiertas antes de revocar credenciales. Versionar el perfil efectivamente aplicado y registrar quién lo aprobó. Si una actualización del preset amplía un conjunto, calcular diferencias para una nueva propuesta. La credencial del proveedor permanece en el almacén de secretos de la instancia local.

La elección de dueño y la escritura requieren la misma instantánea de autorización. Si otra transacción revoca una membresía entre ambas operaciones, usar bloqueo de la fila de membresía o una comprobación de revisión al hacer el cambio. Para jobs, indexación y proyecciones, publicar eventos de cambio tras el commit y revalidar la revisión al consumirlos. La restauración parcial de un tenant necesita un punto de restauración compatible con las identidades compartidas a las que todavía apuntan sus pedidos.

## 6. Contrato comercial y experiencia del operador

**Crear sucursal.** El mismo DynamicRecord muestra Nombre, Código y la política de datos. Individual oculta el selector. Compartir datos muestra los componentes de búsqueda, checkbox, paginación y logo que usan los addons de Ops. Los checks se conservan al filtrar y cambiar de página. Cada addon marcado solicita un único grupo y permiso que aplica a todas sus subsecciones. Un módulo con cobertura incompleta aparece como Solo individual.

**Consultar la sucursal.** La barra lateral y Addons instalados muestran el inventario explícito que el servidor autoriza para esa sucursal. Si el administrador marcó un solo addon, el menú contiene ese único módulo. Si eligió Individual, comienza vacío. El servidor registra por separado las dependencias internas. El menú de Todas las sucursales mantiene la administración de la organización según los permisos del usuario.

Un administrador autorizado puede inspeccionar el inventario desde el alta en estado pendiente de verificación. La consulta administrativa valida la organización, la sucursal de destino y los permisos de quien la solicita. Las secciones aparecen en el menú con enlaces desactivados hasta la activación operativa. Los datos del negocio conservan sus controles de acceso durante todo el proceso.

**Crear registro.** Desde Todas las sucursales, la primera elección es Sucursal. Con destino activo, mostrar su nombre al abrir. Después de elegir, cargar addon, permisos, esquema, moneda, idiomas y referencias de ese destino. Mantenerlo visible al editar y al guardar. Una ficha compartida indica los destinatarios autorizados afectados. Un usuario de solo lectura puede usar el artículo en POS si está autorizado a venderlo. Cambiar la sucursal con un borrador requiere descartar o reiniciar la parte dependiente y cancelar respuestas tardías del destino anterior.

**Editar idioma.** El control ES / EN vive junto a la etiqueta del campo traducible y funciona con teclado. Una traducción ausente abre vacía. Alternar conserva los borradores y el idioma del resto de la interfaz. El parche distingue omitir, borrar y actualizar, y compara el valor esperado antes de guardar. Un conflicto identifica el campo e idioma para que el operador recupere su edición. El storefront aplica el fallback del mismo registro y dueño.

**Vender.** Para un artículo simple o una variante, el POS resuelve referencia, sucursal, disponibilidad y precio efectivo en moneda local. La UI muestra el código ISO al lado del importe. El backend vuelve a cotizar al confirmar, valida existencias y conserva el snapshot en la orden. Un cajero de Llanteras escanea una vez, sin elegir de qué otra sucursal proviene la ficha. Si falta precio o surtido autorizado, se informa qué configurar en ese destino. Evitar cobros con importes heredados accidentalmente.

**Integraciones.** Ysell, Emissary, Mercado Pago y Stripe son ejemplos de implementaciones de capacidades. El addon solicita la capacidad y el host selecciona la instalación local. Si existe más de una compatible, el administrador puede asignar una preferida mediante una relación tipada. Una operación iniciada conserva la cuenta, proveedor, moneda e identificador externo originales para webhook, reintento, cancelación y devolución. Validar firma y ruta de cuenta antes de procesar la notificación.

## 7. Alternativas y fundamento

| Alternativa | Ventaja | Coste y decisión |
| --- | --- | --- |
| Un catálogo único filtrado por Market | Aprovecha las rutas actuales y simplifica publicar un surtido común | La visibilidad de filas no expresa propiedad editorial ni separación de credenciales. Conservarlo como modo previo durante la migración. |
| Duplicar toda la plataforma por sucursal | Facilita respaldo y aislamiento físico independientes | Duplica el catálogo de una cadena, complica consolidación y operación. Ofrecer despliegue dedicado como decisión independiente. Compartición entre despliegues requiere API y consistencia explícitas. |
| Permitir compartir cada columna o tabla arbitrariamente | Ofrece flexibilidad inmediata | Rompe integridad de variantes, referencias y operaciones embebidas. Dificulta explicar el impacto al operador. El administrador selecciona un addon completo con cobertura versionada y verificada. |
| Fuente única para identidad compartida y operación local | Evita mantener varias copias editables del mismo artículo y conserva el control de cada caja | Requiere autorización por dueño, prueba de todas las rutas y una migración explícita al entrar o salir del grupo. Es la arquitectura propuesta. |

commercetools documenta surtidos por tienda con selección de variantes. Adobe Commerce documenta precio y moneda base por website y muestra el alcance cerca del campo. Tomamos como referencia la separación entre identidad, surtido y precio, y la indicación de contexto en la interfaz. El modelo de sucursales y membresías de este RFC es una decisión propia de Ops. [Catálogo y surtido en commercetools](https://docs.commercetools.com/api/product-catalog-overview) · [Alcance de precios en Adobe Commerce](https://experienceleague.adobe.com/en/docs/commerce-admin/catalog/products/pricing/catalog-price-scope)

## 8. Migración, escalabilidad y operación

- Clasificar cada modelo y cada superficie de acceso. Incluir POS en línea y sin conexión, WASM, storefront público, cuentas, archivos, cachés, CSV, índices de búsqueda, callbacks y conciliación. Un modelo sin dueño demostrable no se habilita en el modo estricto.
- Inventariar productos con varios markets, arrays vacíos, traducciones, moneda de referencia, tarifas y ventas pendientes. Simular el resultado por sucursal y conciliar IDs, relaciones, precios y totales históricos. Un artículo ambiguo se presenta al operador para resolverlo.
- Al unir catálogos, mostrar diferencias por SKU, código, medida e idioma y elegir el dueño. Al separar un miembro, congelar cambios o usar una revisión consistente, copiar solo lo acordado, remapear referencias, conservar snapshots y revocar el acceso anterior. La salida de un tenant no elimina el conjunto de sus pares.
- Indexar por organización, dueño, identificador de negocio y estado según consultas reales. Revisar con EXPLAIN el escaneo de un código, la búsqueda de surtido y el consolidado. Medir latencias p95, consumo de conexiones y cardinalidad con el catálogo y la concurrencia del piloto. Los umbrales salen de la línea base de negocio. En el piloto, el consolidado local realiza dos consultas iniciales y después una o dos por sucursal administrada para resolver el dueño de un modelo. En una cadena grande se debe comparar una resolución por lote con este recorrido y medir la paginación con EXPLAIN ANALYZE antes de habilitarlo.
- Para POS offline, distribuir un snapshot de catálogo y precio autorizado por sucursal y revisión, aislar el almacenamiento local y definir vigencia de cotizaciones y revocaciones. Las ventas en cola conservan sucursal y configuración de origen. Una caja con catálogo vencido aplica la política aprobada para esa operación.
- Desplegar esquema y lectores compatibles, comparar resultados, migrar por destino y activar con trazabilidad. Para revertir tras escrituras nuevas, conciliar ventas y callbacks antes de cambiar tráfico. Ensayar restauración de una sucursal y referencias al espacio compartido.

## 9. Evidencia para aprobar una activación

| Prueba | Resultado exigido |
| --- | --- |
| Aislamiento MX/US | Mismo SKU local, distinto ID, variantes y precios propios. Editar el nombre ES en US no cambia MX. Un ID cruzado falla en lista, detalle, update, export y agente. |
| Catálogo compartido Llanteras | Dos cajas identifican la misma llanta. Cada una obtiene su precio y existencia. La venta y devolución afectan la caja y almacén correctos. Validar dos cobros concurrentes y offline si está habilitado. |
| Permiso editorial y revocación | El editor autorizado publica una vez. El lector vende sin editar la ficha. Revocar acceso invalida lecturas cacheadas y una escritura en vuelo se revalida. |
| Provider binding | Dos sucursales del mismo mercado con distintos proveedores. Una cuenta ausente bloquea el cobro. Reintento y webhook duplicado no crean otra venta ni usan credenciales del vecino. |
| Selección y traducciones | Verificar destino al abrir y antes de guardar, moneda visible, ES/EN con teclado, borradores y conflicto de edición. Cero destinos bloquea. Uno requiere selección desde Todas. |
| Alta, cambios y salida | Interrumpir y reintentar aprovisionamiento. Unir y separar catálogos con colisiones. Conservar históricos y verificar restauración por destino. |

**Limitaciones del piloto.** El ensayo anterior por Marcas se conserva como antecedente v1. El primer candidato de addon completo es Compatibilidad vehicular (`catalog_fitment`). Product, ProductVariant y Category necesitan completar la separación comercial y la auditoría de sus consumidores antes de habilitar Productos entero. En traducciones, coexistir con editores antiguos que guardan el JSON completo permite que esos editores sobrescriban cambios concurrentes. Migrar panel y CSV al mismo control de revisión y determinar el idioma fuente real de cada ficha antes de activar edición concurrente. La activación estricta requiere probar también cambios simultáneos de membresía, consultas SQL directas y recuperación de operaciones abiertas. En caja, una respuesta de stock tardía de la sucursal A jamás debe poblar la caché de la misma referencia en B.

**Criterio de aprobación.** La primera entrega puede probar un addon completo en un entorno local. El estado de cada piloto debe indicar qué contratos están implementados y verificados. La etiqueta «sucursal aislada» en producción requiere pruebas de todas las rutas habilitadas para esa sucursal. La activación entre VPS requiere además resolución confiable del dominio, autorización federada, backup probado y conciliación del storefront.
