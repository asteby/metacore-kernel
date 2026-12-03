# Columnas traducibles y parches de traduccion

Dos piezas generales (cero codigo por addon ni por vertical):

1. **Declaracion** en el manifest v3: `columns[].translatable: true`.
2. **Mezcla de parches** en el paquete `translations` (solo stdlib; compila y se prueba en Windows y se puede usar desde WASM).

## 1. Declarar columnas traducibles

```json
{
  "key": "Product", "table": "products",
  "columns": [
    {"name": "name", "type": "text", "translatable": true},
    {"name": "description", "type": "text", "translatable": true},
    {"name": "translations", "type": "jsonb"}
  ]
}
```

- Forma canonica: `translatable: true` en la columna (campo de texto fuente; los valores de otros idiomas viven en la columna `translations` jsonb del modelo).
- Alias de compatibilidad: `models[].translation_fields: ["name", ...]`. Misma validacion y mismo resultado.
- Validacion (igual para ambas formas): el modelo debe tener una columna `translations` de tipo `jsonb` y cada campo traducible debe ser una columna `text` o `varchar`.
- Un unico helper calcula el conjunto efectivo: `v3.Model.TranslatableFields()` (union sin duplicados; primero el alias en su orden, luego las columnas marcadas en el orden de columnas). `manifest.FromV3` lo proyecta a `ModelDefinition.TranslationFields`, asi que los hosts que ya leen ese campo no cambian.
- Es metadata pura: no toca DDL.

## 2. Aplicar parches: `translations.Apply`

```go
res, err := translations.Apply(currentJSON, []translations.Patch{
    {Locale: "en", Field: "name", Expected: &old, Value: &newText},   // actualizar
    {Locale: "en", Field: "description", Expected: &d, Delete: true}, // borrar
}, translations.Options{
    Fields:  def.TranslationFields,     // del manifest
    Locales: []string{"en-US"}, // idiomas que ofrece el destino
    Source:  "es",               // idioma estable de las columnas fuente
})
```

El paquete no lee mercados, sucursales ni base de datos: el host pasa los idiomas ofrecidos por el destino y el idioma fuente estable del contenido. El destino no tiene que ofrecer el idioma fuente: un mercado US puede ofrecer solo `en` y editar una traduccion inglesa de columnas fuente en `es`.

Semantica por par (idioma, campo), port fiel de OPS `handlers/record_translations.go`:

| Intencion | Patch | Resultado |
|---|---|---|
| omitir | (sin parche) | el valor guardado no cambia |
| actualizar | `Value != nil` | el valor pasa a `*Value` |
| borrar | `Delete: true` | se quita el par; si el idioma queda vacio se quita el objeto del idioma |

- **Compare-and-set**: `Expected` es lo que el cliente vio (`nil` = nada, el par debe estar ausente). Si difiere del valor guardado: `*ConflictError{Code:"translation_conflict", Field, Locale, Current}` (el host responde 409). Es todo o nada: ante un conflicto no se devuelve resultado parcial.
- Errores de politica (el host responde 422), se validan antes de mezclar: `*LocaleNotAllowedError` (`translation_locale_not_allowed`), `*FieldNotTranslatableError` (`translation_field_not_translatable`), `ErrNotMultilingual` (menos de dos idiomas efectivos), `ErrInvalidPatch` (lista vacia o de mas de 256, par repetido, actualizacion sin valor).
- `ErrInvalidStored`: el JSON guardado no tiene la forma `{idioma: {campo: texto}}` en lo que se toca. Lo que no se toca (idiomas y campos desconocidos, el idioma fuente) se conserva tal cual.
- Entrada vacia, `null` y `{}` equivalen a "sin traducciones".
- Un objeto JSONB antiguo guardado como cadena JSON se lee y se escribe como objeto; las claves no tocadas se conservan. La guarda optimista del host debe comparar el valor original real, pues `Result.Old` contiene el objeto normalizado.
- `Result.Old` es el JSON canonico (claves ordenadas) previo, util como guarda optimista en el UPDATE; `Result.New` el resultante.

### Idiomas

`translations.Language(tag)` reduce BCP-47 a la lengua en minusculas (`en-US`, `EN_us` -> `en`); se aplica a los parches y a `Options.Locales`. No existia un normalizador equivalente: `i18n` conserva la region para buscar catalogos, que es otro trabajo. El idioma fuente nunca se puede parchear.

### Diferencias con OPS (documentadas, no cambian el contrato de conflicto)

- Los idiomas se normalizan a lengua (OPS comparaba el texto tal cual).
- El idioma fuente se excluye por valor, no por posicion: en OPS un perfil con el idioma fuente repetido (`["es","es","en"]`) habria permitido parchear el fuente.
- Si `Source` se indica explicitamente no necesita estar entre `Locales`; los idiomas ofrecidos distintos de la fuente son editables. El `Source` vacio conserva la convencion anterior `Locales[0]`.
- Borrar exige `Delete: true`; un parche sin `Value` ni `Delete` es `ErrInvalidPatch`. El host que migre desde OPS debe mapear `value: null` a `Delete: true`.
- La validacion de forma del cuerpo HTTP (los cuatro claves `locale/field/expected/value`, distinguir clave ausente de `null`) sigue siendo del host; el paquete recibe parches ya tipados.

OPS migrara a este paquete en un PR aparte.

## Escrituras acompañantes protegidas

`dynamic.Service.UpdateGuardedWithTx` permite al host escribir campos propios en la transacción del padre protegido mediante un callback `(context.Context, *gorm.DB) error`. El callback recibe el mismo handle bajo el bloqueo; su error revierte ambas escrituras. El callback debe usar ese handle y no realizar efectos externos. Un conflicto del guard ocurre antes de ejecutarlo; los eventos y hooks posteriores del padre siguen al commit.

En `UpdateGuardedWithTx` y `UpdateGuardedWithTxAndInlineAuth`, los `_children` planos comparten la transacción del padre y del callback. La planificación bloquea los hijos existentes y conserva su alcance de organización; el CRUD respeta sus permisos, validaciones y hooks previos. Se rechazan hijos con secuencias, estados, restricciones, stamps, extensiones o relaciones many-to-many, así como líneas de documento, hijos anidados y relaciones de más de 1000 filas. También se rechazan las líneas, extensiones y reemplazos many-to-many enviados junto con el padre, y padres con máquina de estados. El error es `ErrAtomicRelatedWritesUnsupported` para capacidades no soportadas; los hijos anidados son un error de validación.

`Update` y `UpdateGuarded` conservan la sincronización anterior de hijos y su compensación limitada: no son atómicos con el padre, la compensación no restaura columnas JSON y no revierte eventos u otros efectos externos.

En las APIs protegidas con callback, los eventos y hooks posteriores se ejecutan después del commit; la cola es en memoria y no garantiza entrega si el proceso termina tras el commit. Los hooks previos siguen pudiendo modificar datos o rechazar la operación, reciben el handle transaccional y deben usarlo para sus escrituras; la transacción no puede revertir sus efectos externos. Los bloqueos cubren los hijos existentes, pero un escritor independiente que inserte nuevos hijos sin coordinarse con el padre puede competir con la sincronización. La ruta heredada de OPS, la creación de padres con hijos y el kernel publicado que OPS fija aún no ofrecen esta garantía.
