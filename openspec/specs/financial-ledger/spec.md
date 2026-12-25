# financial-ledger Specification

## Purpose

Registrar cada movimiento financiero confirmado como asientos contables inmutables de partida doble, balanceados por moneda y trazables a su evento de origen, para que los saldos sean siempre auditables.

## Requirements
### Requirement: Partida doble balanceada por moneda
El sistema SHALL registrar cada asiento con al menos dos postings de debito y credito en una unica moneda, de modo que la suma de debitos iguale a la suma de creditos, y SHALL rechazar asientos desbalanceados o con monedas mezcladas.

#### Scenario: Captura con comision
- GIVEN una captura de 100000 con comision de 3000, WHEN se registra el asiento, THEN se crean postings por 100000 al debito y 100000 al credito (97000 al comercio y 3000 de comision) y el asiento queda balanceado.

#### Scenario: Asiento desbalanceado
- GIVEN un asiento cuyos debitos y creditos no coinciden, WHEN se intenta confirmar, THEN se rechaza y no se persiste ningun posting.

#### Scenario: Monedas mezcladas
- GIVEN un asiento con postings en EUR y USD, WHEN se intenta confirmar, THEN se rechaza porque cada asiento se expresa en una sola moneda.

### Requirement: Inmutabilidad y correccion por reversion
El sistema SHALL impedir modificaciones o borrados de asientos y postings confirmados; cualquier correccion SHALL realizarse con un asiento de reversion que los referencie.

#### Scenario: Intento de modificar un asiento
- GIVEN un asiento confirmado, WHEN se intenta actualizar o eliminar, THEN la operacion se rechaza y el asiento permanece intacto.

#### Scenario: Correccion mediante reversion
- GIVEN un asiento erroneo, WHEN se registra su reversion, THEN se crea un asiento nuevo con signos opuestos que referencia al original y los saldos vuelven al estado previo.

### Requirement: Referencia unica al evento financiero
El sistema SHALL asociar cada asiento a un evento financiero confirmado mediante una referencia unica por tenant y SHALL rechazar un segundo asiento para la misma referencia.

#### Scenario: Replay del mismo evento
- GIVEN una captura confirmada, WHEN se reprocesa el mismo evento financiero, THEN no se duplican postings y se devuelve el asiento existente.

#### Scenario: Referencia ya utilizada
- GIVEN un asiento ya registrado para una captura, WHEN se intenta registrar otro asiento con la misma referencia, THEN se rechaza sin duplicar postings.

### Requirement: Catalogo de cuentas contables
El sistema SHALL definir cuentas de clearing del proveedor, pasivo del comercio y comision de la plataforma por tenant y moneda, y SHALL registrar cada posting contra una cuenta existente y compatible con su moneda.

#### Scenario: Saldos tras una captura
- GIVEN una captura exitosa, WHEN se consultan los saldos, THEN la cuenta de clearing del proveedor refleja el importe capturado, la del comercio el neto y la de comisiones la comision.

#### Scenario: Cuenta incompatible
- GIVEN un posting en una cuenta de otra moneda o de otro tenant, WHEN se intenta registrar, THEN se rechaza.

### Requirement: Consistencia con el evento que lo origina
El sistema SHALL registrar los asientos de una captura o reembolso confirmado en la misma transaccion que confirma el cambio de estado, de modo que no exista un pago confirmado sin asiento ni un asiento sin evento confirmado.

#### Scenario: Commit atomico
- GIVEN una captura que confirma, WHEN la transaccion hace commit, THEN el pago queda CAPTURED y el asiento existe en la misma transaccion.

#### Scenario: Fallo al registrar el asiento
- GIVEN un fallo al registrar el asiento, WHEN la transaccion de captura intenta confirmar, THEN todo se revierte y el pago no queda capturado.

### Requirement: Asientos compensatorios de reembolso
El sistema SHALL registrar cada reembolso liquidado con un asiento compensatorio que reduzca el pasivo del comercio y la comision en proporcion al importe reembolsado y acredite el clearing del proveedor.

#### Scenario: Reembolso parcial
- GIVEN una captura de 100000 con comision de 3000, WHEN se reembolsan 25000, THEN se debita el pasivo del comercio por 24250, se debita la comision por 750 y se acredita el clearing del proveedor por 25000.

#### Scenario: Reembolso total
- GIVEN un pago con reembolsos parciales previos, WHEN se reembolsa el importe restante, THEN se revierte la comision restante y la suma de reembolsos iguala lo capturado.

### Requirement: Consulta de asientos y saldos
El sistema SHALL exponer los asientos de forma paginada y filtrable por cuenta, pago o periodo, respetando el aislamiento por tenant.

#### Scenario: Consulta filtrada
- GIVEN asientos de varios pagos del mismo tenant, WHEN se consultan con filtros y paginacion, THEN se devuelven en orden cronologico con sus postings y solo del tenant autenticado.

#### Scenario: Aislamiento entre tenants
- GIVEN un tenant distinto, WHEN intenta consultar asientos ajenos, THEN no ve ningun asiento del otro tenant.
