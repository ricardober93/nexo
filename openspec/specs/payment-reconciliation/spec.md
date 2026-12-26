# payment-reconciliation Specification

## Purpose

Comparar los registros internos con los estados de cuenta de los proveedores para detectar diferencias, resolver pagos en estado UNKNOWN con evidencia y dejar constancia auditable de cada resolucion.

## Requirements

### Requirement: Conciliacion por proveedor y periodo
El sistema SHALL ejecutar una conciliacion por tenant, proveedor y periodo que compare los registros externos con los internos por identificador de operacion, moneda, importe y estado, y SHALL registrar el resultado y las metricas del run.

#### Scenario: Periodo conciliado
- GIVEN un periodo con operaciones internas y externas coincidentes, WHEN se ejecuta el run, THEN todas se marcan como conciliadas y el run termina COMPLETED con sus contadores.

#### Scenario: Inicio asincrono
- GIVEN un run solicitado por API, WHEN comienza su ejecucion asincrona, THEN responde 202 con el identificador del run y su estado puede consultarse hasta completarse.

#### Scenario: Fallo al obtener el estado de cuenta
- GIVEN un fallo al obtener el estado de cuenta del proveedor, WHEN el run falla, THEN se registra como FAILED con el motivo y puede reintentarse.

### Requirement: Clasificacion de discrepancias
El sistema SHALL clasificar cada diferencia como operacion faltante en interno, faltante en externo, importe distinto, moneda distinta o estado distinto, y SHALL evitar duplicar discrepancias ya abiertas para la misma operacion y periodo.

#### Scenario: Estado distinto
- GIVEN un pago interno marcado como autorizado y un registro externo con estado distinto, WHEN se compara, THEN se crea una discrepancia de estado.

#### Scenario: Importe distinto
- GIVEN un registro externo de 100000 EUR y un registro interno de 90000 EUR, WHEN se compara, THEN se crea una discrepancia de importe.

#### Scenario: Run repetido sin cambios
- GIVEN un run repetido sobre el mismo periodo sin cambios, WHEN se ejecuta, THEN no se duplican discrepancias abiertas.

### Requirement: Resolucion automatica de UNKNOWN con evidencia
El sistema SHALL resolver un pago en estado UNKNOWN cuando la evidencia del proveedor confirme el resultado, aplicando la transicion correspondiente y registrando el asiento contable una sola vez.

#### Scenario: Evidencia de autorizacion
- GIVEN un pago interno UNKNOWN y un reporte externo que confirma la autorizacion, WHEN se concilia, THEN el pago pasa a AUTHORIZED y el intento se completa sin un segundo cobro.

#### Scenario: Evidencia de captura
- GIVEN un pago interno UNKNOWN y un reporte externo que confirma la captura, WHEN se concilia, THEN el pago pasa a CAPTURED y se registra el asiento de captura exactamente una vez.

#### Scenario: Evidencia de rechazo o ausencia
- GIVEN un pago interno UNKNOWN y un reporte externo que muestra que la operacion fue rechazada o no existe, WHEN se concilia, THEN el pago pasa a FAILED y se libera el bloqueo.

#### Scenario: Evidencia procesada dos veces
- GIVEN que la misma evidencia se procesa dos veces, WHEN se aplica la resolucion, THEN el estado y los asientos no se duplican.

### Requirement: Resolucion manual autorizada
El sistema SHALL permitir resolver manualmente una discrepancia solo a usuarios con permiso, exigiendo un motivo y registrando un registro de auditoria con actor, momento y decision.

#### Scenario: Resolucion por operador autorizado
- GIVEN una discrepancia abierta, WHEN un operador autorizado la resuelve con motivo, THEN la discrepancia pasa a resuelta manualmente y se crea el registro de auditoria.

#### Scenario: Usuario sin permiso
- GIVEN una discrepancia abierta, WHEN un usuario sin permiso intenta resolverla, THEN se rechaza con 403 y no se modifica nada.

### Requirement: Consulta de discrepancias y runs
El sistema SHALL exponer los runs y sus discrepancias de forma paginada y filtrable por proveedor, estado, tipo y periodo, respetando el aislamiento por tenant.

#### Scenario: Consulta filtrada
- GIVEN discrepancias de varios proveedores, WHEN se consultan filtrando por proveedor y tipo, THEN se devuelven solo las que cumplen el filtro y del tenant autenticado.

#### Scenario: Run de otro tenant
- GIVEN un run de otro tenant, WHEN se consulta su identificador, THEN se responde como no encontrado.

### Requirement: Trazabilidad de la evidencia
El sistema SHALL guardar en cada discrepancia y resolucion la referencia al registro externo y al interno que la sustentan.

#### Scenario: Detalle de una discrepancia resuelta
- GIVEN una discrepancia resuelta, WHEN se consulta, THEN muestra las referencias externa e interna, el tipo, el estado y la resolucion aplicada.
