# refunds-and-compensation Specification

## Purpose

Permitir reembolsos parciales y totales seguros sobre pagos capturados, reservando importe bajo concurrencia, resolviendo resultados inciertos y generando los asientos compensatorios correspondientes.

## Requirements
### Requirement: Reembolso parcial y total acumulado
El sistema SHALL aceptar reembolsos parciales o totales sobre un pago CAPTURED o PARTIALLY_REFUNDED, por importe positivo en la misma moneda, y SHALL rechazar cualquier reembolso que haga que el total reembolsado o reservado supere lo capturado.

#### Scenario: Reembolsos sucesivos
- GIVEN un pago capturado por 100000, WHEN se reembolsan 25000 y luego 75000 con exito, THEN el pago pasa a PARTIALLY_REFUNDED y luego a REFUNDED.

#### Scenario: Reembolso por encima del saldo
- GIVEN un pago capturado por 100000 con 60000 ya reembolsados, WHEN se solicita un reembolso de 50000, THEN se rechaza con conflicto y no se llama al proveedor.

#### Scenario: Pago no capturado
- GIVEN un pago no capturado, WHEN se solicita un reembolso, THEN se rechaza con conflicto de estado.

### Requirement: Reserva concurrente del importe
El sistema SHALL reservar el importe de cada reembolso de forma atomica en PostgreSQL antes de llamar al proveedor, de modo que dos reembolsos concurrentes no puedan exceder el importe capturado.

#### Scenario: Dos reembolsos concurrentes
- GIVEN un pago capturado por 100000 sin reembolsos, WHEN dos reembolsos concurrentes de 60000 compiten, THEN solo uno se acepta y el otro se rechaza con conflicto.

#### Scenario: Diez reembolsos concurrentes
- GIVEN diez reembolsos concurrentes de 20000 sobre 100000, WHEN se ejecutan, THEN como maximo cinco quedan aceptados y los demas se rechazan.

### Requirement: Reembolso idempotente con clave estable
El sistema SHALL exigir Idempotency-Key en cada solicitud de reembolso y SHALL enviar al proveedor una clave de idempotencia estable derivada del reembolso, de modo que un reintento no duplique el reembolso externo.

#### Scenario: Repeticion de un reembolso completado
- GIVEN un reembolso completado con clave K, WHEN se repite la solicitud con la misma clave y payload, THEN se devuelve el mismo resultado sin nuevo reembolso.

#### Scenario: Respuesta perdida del proveedor
- GIVEN un reembolso cuya respuesta se pierde, WHEN se consulta su estado en el proveedor con la misma clave, THEN se confirma o se libera la reserva segun la evidencia.

### Requirement: Fallo incierto conserva la reserva
El sistema SHALL mantener reservado el importe de un reembolso cuyo resultado es incierto hasta que se resuelva, y SHALL liberarlo solo cuando se confirme que no hubo efecto.

#### Scenario: Reembolso UNKNOWN
- GIVEN un reembolso cuyo proveedor pierde la respuesta, WHEN se registra el resultado incierto, THEN el reembolso queda UNKNOWN y su importe sigue reservado sin permitir nuevos reembolsos que excedan lo capturado.

#### Scenario: Evidencia de que no se proceso
- GIVEN la conciliacion confirma que el reembolso no se proceso, WHEN se resuelve, THEN la reserva se libera y el importe vuelve a estar disponible.

#### Scenario: Evidencia de que se proceso
- GIVEN la conciliacion confirma que el reembolso se proceso, WHEN se resuelve, THEN la reserva pasa a reembolsado y se registra el asiento compensatorio una sola vez.

### Requirement: Asientos compensatorios
El sistema SHALL registrar cada reembolso liquidado con un asiento compensatorio balanceado en la misma transaccion que actualiza el importe reembolsado, reduciendo el pasivo del comercio y la comision en proporcion al importe reembolsado.

#### Scenario: Reembolso parcial con comision proporcional
- GIVEN una captura de 100000 con comision de 3000, WHEN se reembolsan 25000, THEN se debita el pasivo del comercio por 24250, se debita la comision por 750 y se acredita el clearing del proveedor por 25000.

#### Scenario: Reembolso total posterior
- GIVEN un reembolso total posterior, WHEN se liquida, THEN se revierte la comision restante y el asiento queda balanceado.

#### Scenario: Reembolso procesado dos veces
- GIVEN un reembolso que se procesa dos veces, WHEN se registra el asiento, THEN la referencia unica impide duplicarlo.

### Requirement: Consulta de reembolsos
El sistema SHALL exponer los reembolsos de un pago con su estado, importe y reserva, paginados y aislados por tenant.

#### Scenario: Reembolsos de un pago
- GIVEN un pago con reembolsos en distintos estados, WHEN se consultan, THEN se muestran con su estado e importe y solo del tenant autenticado.

### Requirement: Respuesta de reembolso pendiente
El sistema SHALL responder 202 con el reembolso cuando su resultado aun no es definitivo y SHALL exponer su estado para consulta posterior.

#### Scenario: Reembolso lento
- GIVEN un reembolso que excede el tiempo de espera sincrono, WHEN se solicita, THEN se responde 202 con el reembolso en estado PROCESSING o UNKNOWN y su reserva visible.
