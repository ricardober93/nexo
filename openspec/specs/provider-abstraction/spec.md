# provider-abstraction Specification

## Purpose

Aislar al dominio de pagos de los proveedores concretos mediante un puerto comun y simuladores que permitan probar autorizacion, captura, cancelacion, reembolso y consulta de estado con fallos y latencias controladas.

## Requirements

### Requirement: Puerto comun de proveedor
El sistema SHALL definir un puerto de proveedor con las operaciones Authorize, Capture, Cancel, Refund, GetStatus y Capabilities, de modo que el dominio y la aplicacion de pagos desconozcan que proveedor concreto se usa.

#### Scenario: Aplicacion independiente del proveedor
- GIVEN un pago que debe autorizarse, WHEN la aplicacion solicita la operacion al puerto, THEN el dominio no conoce ni depende del proveedor seleccionado.

#### Scenario: Operacion no soportada
- GIVEN un proveedor que no soporta reembolsos, WHEN se consultan sus capacidades, THEN el puerto informa que la operacion no esta soportada y la aplicacion no la solicita.

### Requirement: Operaciones idempotentes en el proveedor
El sistema SHALL enviar a cada proveedor una clave de idempotencia estable por operacion logica y SHALL tratar un reintento con la misma clave como la misma operacion.

#### Scenario: Reenvio con la misma clave
- GIVEN una autorizacion enviada con clave K, WHEN se reenvia la misma solicitud con K, THEN el proveedor devuelve el mismo resultado y no crea una segunda autorizacion.

#### Scenario: Clave reutilizada con otro payload
- GIVEN una clave K usada con un payload distinto, WHEN se reenvia, THEN el proveedor rechaza la solicitud como conflicto.

### Requirement: Tres simuladores contractuales
El sistema SHALL proporcionar tres proveedores simulados con estado persistente, idempotencia, latencia configurable y fallos configurables, y cada uno SHALL superar el mismo contract suite.

#### Scenario: Contract suite comun
- GIVEN el contract suite de proveedores, WHEN se ejecuta contra cada uno de los tres simuladores, THEN los tres lo superan con el mismo comportamiento observable.

#### Scenario: Latencia configurada
- GIVEN un simulador con latencia configurada en 500 ms, WHEN se ejecuta una autorizacion, THEN la operacion tarda al menos ese tiempo.

#### Scenario: Estado persistente tras reinicio
- GIVEN un simulador reiniciado, WHEN se consulta una operacion previa, THEN el simulador conserva su estado y su idempotencia.

### Requirement: Fallos configurables y clasificacion de errores
El sistema SHALL permitir configurar en cada simulador respuestas de rechazo definitivo, indisponibilidad previa a la ejecucion y perdida de respuesta despues de ejecutar, y SHALL clasificar cada error del proveedor como sin efecto, rechazo definitivo o resultado incierto.

#### Scenario: Rechazo definitivo
- GIVEN un simulador configurado para rechazar una autorizacion, WHEN se ejecuta la operacion, THEN el puerto devuelve un rechazo definitivo sin efecto y el pago pasa a FAILED.

#### Scenario: Respuesta perdida tras procesar
- GIVEN un simulador configurado para procesar y perder la respuesta, WHEN se ejecuta la operacion, THEN el puerto devuelve un resultado incierto y el pago pasa a UNKNOWN.

#### Scenario: Indisponibilidad previa
- GIVEN un simulador caido antes de procesar, WHEN se ejecuta la operacion, THEN el puerto devuelve un error sin efecto que permite reintentar o hacer failover.

### Requirement: Consulta de estado en el proveedor
El sistema SHALL poder consultar en cualquier simulador el estado de una operacion previa por su clave de idempotencia, sin generar un nuevo efecto financiero.

#### Scenario: Consulta de una operacion existente
- GIVEN una operacion cuya respuesta se perdio, WHEN se consulta su estado con la misma clave, THEN el proveedor informa si se autorizo, se capturo o se rechazo.

#### Scenario: Consulta de una clave desconocida
- GIVEN una clave desconocida para el proveedor, WHEN se consulta su estado, THEN el proveedor informa que no existe sin crear nada.

### Requirement: Cambio de proveedor sin tocar el dominio
El sistema SHALL permitir agregar o sustituir un proveedor implementando el puerto y registrandolo en la configuracion, sin modificar las reglas del dominio de pagos.

#### Scenario: Cuarto proveedor simulado
- GIVEN un cuarto simulador nuevo, WHEN se registra en la configuracion y supera el contract suite, THEN puede usarse en pagos sin cambios en el dominio.

#### Scenario: Cambio de adaptador
- GIVEN un cambio en el adaptador HTTP de un proveedor, WHEN se ejecutan las pruebas del dominio, THEN estas siguen pasando sin cambios.

### Requirement: Estado de cuenta del simulador
El sistema SHALL exponer en cada simulador un estado de cuenta por periodo con las operaciones procesadas, para que la reconciliacion pueda compararlas con los registros internos.

#### Scenario: Exportacion por periodo
- GIVEN un simulador con autorizaciones y capturas en un periodo, WHEN se solicita su estado de cuenta, THEN devuelve cada operacion con su referencia, moneda, importe y estado.
