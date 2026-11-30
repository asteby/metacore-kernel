# Contrato de semillas (`models[].seed`)

Una semilla declara datos por defecto de un modelo. El kernel solo define la
forma (`manifest.SeedDef` / `v3.Seed`); **quien la ejecuta es el host** (Ops:
`AddonService.SeedForOrg`, llamado en install, upgrade y resync). Este
documento fija las reglas que todo ejecutor debe respetar.

```json
"seed": { "key": "code", "only_if_empty": true,
          "rows": [ { "name": "Sucursal Principal", "code": "main" } ] }
```

## Reglas

1. **Idempotencia por clave.** Una fila de `rows` se inserta solo si la
   organizacion no tiene ya ninguna fila con ese valor de `key`.
2. **Una fila borrada NO se resucita.** La busqueda por clave cuenta tambien las
   filas con borrado logico (`deleted_at`). Si el usuario elimino una fila
   sembrada, un upgrade/resync NO la vuelve a crear. (Antes la busqueda
   ignoraba las borradas y cada upgrade reinsertaba la fila.)
3. **`only_if_empty: true` (opcional, por defecto `false`).** El modelo solo se
   siembra si la organizacion no tiene NINGUNA fila en su tabla, activa o
   borrada logicamente. Se evalua una vez por ejecucion, antes de insertar, de
   modo que una semilla de varias filas se siembra completa o no se siembra.
   Pensado para datos "de arranque" que una organizacion que ya tiene los
   suyos nunca debe recibir (p. ej. la sucursal principal en una organizacion
   que ya tiene sucursales). Una organizacion cuyas unicas filas estan borradas
   cuenta como NO vacia: no se resiembra.
4. **Semillas nuevas en versiones posteriores** (una clave que antes no estaba
   en `rows`) se siembran una vez, salvo que `only_if_empty` lo impida.
5. **Desinstalar y reinstalar.** El kernel no borra datos al desinstalar, asi
   que las filas (vivas o borradas) siguen en la tabla y la reinstalacion no
   las recrea. Quien necesite volver a sembrar debe restaurar o crear la fila
   de forma explicita; el kernel no resucita nada por su cuenta.

## Compatibilidad

Aditivo. Sin `only_if_empty` el comportamiento es el de siempre salvo la regla 2,
que es una correccion: las filas borradas dejan de reinsertarse. Los hosts que
no cuentan filas borradas deben alinearse a esta regla.
