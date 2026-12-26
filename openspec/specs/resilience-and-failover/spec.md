# resilience-and-failover Specification

## Purpose
Mantener el servicio estable y evitar cobros duplicados cuando un proveedor falla o tarda, mediante deadlines, circuit breakers, bulkheads, reintentos acotados y un failover que solo ocurre cuando hay constancia de que no hubo efecto externo.

## Requirements

### Requirement: Deadlines en toda operacion externa
El sistema SHALL aplicar un deadline configurable a cada operacion, derivado del contexto de la solicitud, y SHALL cancelar la llamada al proveedor al agotarse.

#### Scenario: Proveedor mas lento que el deadline
- GIVEN un proveedor que responde por encima del deadline de la operacion, WHEN se agota el tiempo, THEN la llamada se cancela y el intento se registra como resultado incierto.

#### Scenario: Cancelacion del cliente
- GIVEN una solicitud HTTP cancelada por el cliente, WHEN se propaga la cancelacion, THEN la operacion en curso se cancela sin dejar transacciones abiertas.

### Requirement: Clasificacion de errores
El sistema SHALL clasificar cada fallo de proveedor como rechazo definitivo, indisponibilidad sin efecto o resultado incierto, y SHALL decidir con esa clase si reintenta, hace failover, marca UNKNOWN o devuelve el fallo.

#### Scenario: Conexion rechazada antes de enviar
- GIVEN un error de conexion rechazada antes de enviar la peticion, WHEN se clasifica, THEN es indisponible sin efecto.

#### Scenario: Timeout despues de enviar
- GIVEN un timeout despues de enviar la peticion, WHEN se clasifica, THEN es resultado incierto.

#### Scenario: Rechazo explicito del proveedor
- GIVEN un rechazo explicito del proveedor, WHEN se clasifica, THEN es rechazo definitivo sin efecto.

### Requirement: Reintentos acotados con backoff y jitter
El sistema SHALL reintentar solo errores clasificados como sin efecto, con un maximo configurable de intentos, backoff exponencial con jitter y siempre dentro del deadline.

#### Scenario: Fallo previo y recuperacion
- GIVEN un proveedor que falla dos veces antes de ejecutar y luego responde, WHEN se reintenta, THEN la operacion tiene exito como maximo tras el numero configurado de intentos.

#### Scenario: Error incierto no se reintenta
- GIVEN un error de resultado incierto, WHEN se evalua el reintento, THEN no se reintenta la operacion y se marca UNKNOWN.

### Requirement: Circuit breaker y bulkhead por proveedor
El sistema SHALL abrir un circuit breaker por proveedor tras una tasa o numero de fallos configurable, SHALL limitar la concurrencia por proveedor con un bulkhead y SHALL rechazar carga nueva cuando no hay capacidad sin encolar trabajo ilimitado.

#### Scenario: Apertura del circuit breaker
- GIVEN un proveedor que supera el umbral de fallos, WHEN se abre su circuit breaker, THEN las llamadas siguientes se rechazan sin intentar la conexion hasta que pase el tiempo de prueba.

#### Scenario: Limite de concurrencia alcanzado
- GIVEN un proveedor lento que alcanza su limite de concurrencia, WHEN llegan mas solicitudes, THEN las nuevas reciben rechazo controlado o esperan como maximo el deadline, sin crecimiento ilimitado de goroutines.

#### Scenario: Cierre tras prueba exitosa
- GIVEN un circuit breaker abierto cuyo tiempo de prueba expira, WHEN una llamada de prueba tiene exito, THEN el circuit breaker vuelve a cerrado.

### Requirement: Failover solo sin efecto confirmado
El sistema SHALL hacer failover a otro proveedor elegible solo cuando exista constancia de que el proveedor anterior no produjo efecto externo, y SHALL registrar cada cambio de proveedor con su motivo.

#### Scenario: Failover seguro antes de ejecutar
- GIVEN un proveedor indisponible antes de ejecutar la autorizacion, WHEN hay otro proveedor elegible, THEN se hace failover y el pago se autoriza con el segundo sin duplicar intentos.

#### Scenario: Resultado incierto bloquea el failover
- GIVEN un proveedor que pudo haber procesado la operacion y perdio la respuesta, WHEN se evalua el failover, THEN no se envia a otro proveedor, el pago queda UNKNOWN y se registra el motivo.

#### Scenario: Candidatos agotados
- GIVEN dos proveedores no disponibles antes de ejecutar, WHEN se agotan los candidatos, THEN el pago pasa a FAILED con el detalle de los intentos.

### Requirement: Recuperacion de resultados inciertos
El sistema SHALL resolver un intento UNKNOWN consultando el estado en el mismo proveedor con la misma clave de idempotencia, y SHALL actualizar el pago y el intento con la evidencia obtenida sin generar un segundo cobro.

#### Scenario: Proveedor proceso y perdio la respuesta
- GIVEN un proveedor que proceso la autorizacion y perdio la respuesta, WHEN el worker de recuperacion consulta su estado, THEN el intento pasa a SUCCEEDED, el pago a AUTHORIZED y no se envia una nueva autorizacion.

#### Scenario: Proveedor confirma que no proceso
- GIVEN un proveedor que confirma que no proceso la operacion, WHEN se recupera el intento, THEN el intento y el pago pasan a FAILED sin llamar de nuevo al proveedor, el pago fallido no se reautoriza y un pago nuevo puede reintentarse de forma segura.

### Requirement: Recursos acotados y apagado ordenado
El sistema SHALL acotar el numero de goroutines y trabajos en segundo plano y SHALL realizar un apagado ordenado que deje de aceptar solicitudes y termine o deje recuperables las operaciones en curso.

#### Scenario: Senal de apagado
- GIVEN una senal de apagado, WHEN la API deja de aceptar solicitudes, THEN termina las operaciones en curso dentro del plazo y las restantes quedan recuperables al reiniciar.

#### Scenario: Carga sostenida
- GIVEN una carga alta sostenida, WHEN se alcanzan los limites de concurrencia, THEN el uso de goroutines y memoria permanece acotado y la presion se refleja como rechazos o latencia controlada.
