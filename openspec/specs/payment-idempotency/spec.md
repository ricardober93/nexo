# payment-idempotency Specification

## Purpose

Garantizar que reintentos y solicitudes concurrentes de una misma operacion financiera produzcan un solo efecto logico, incluso tras caidas, sin mantener transacciones abiertas durante llamadas externas.

## Requirements

### Requirement: Clave de idempotencia obligatoria y acotada
El sistema SHALL exigir el encabezado Idempotency-Key en toda mutacion financiera y SHALL aislar las claves por tenant y operacion, rechazando solicitudes sin clave.

#### Scenario: Solicitud sin clave
- GIVEN una solicitud de creacion, autorizacion, captura, cancelacion o reembolso sin Idempotency-Key, WHEN se envia a la API, THEN se rechaza con un error de validacion y no se ejecuta ninguna operacion.

#### Scenario: Misma clave en tenants distintos
- GIVEN dos tenants que usan la misma clave en la misma operacion, WHEN ambos envian sus solicitudes, THEN cada uno obtiene su propio resultado sin interferir con el otro.

### Requirement: Replay con el mismo payload
El sistema SHALL persistir por clave el hash canonico del payload y el resultado de la operacion; una solicitud posterior con la misma clave y el mismo payload SHALL devolver el mismo resultado sin volver a ejecutar la operacion.

#### Scenario: Repeticion de una operacion completada
- GIVEN una operacion completada con clave K y payload P, WHEN se repite la solicitud con K y P, THEN se devuelve la misma respuesta con el mismo codigo y cuerpo, y no se crea otro intento ni otra operacion.

#### Scenario: Cien solicitudes concurrentes
- GIVEN una operacion en curso con clave K y payload P, WHEN llegan 100 solicitudes concurrentes con K y P, THEN se crea un solo intent y una sola operacion logica y todas las solicitudes reciben la misma respuesta.

#### Scenario: Misma clave con payload distinto
- GIVEN una clave K ya usada con payload P, WHEN se envia una solicitud con K y un payload distinto, THEN se responde 409 con un problema RFC 9457 y no se modifica nada.

### Requirement: Llamadas externas fuera de la transaccion
El sistema SHALL reservar la clave y registrar la intencion de operacion en una transaccion corta, ejecutar la llamada al proveedor fuera de la transaccion y registrar el resultado en otra transaccion corta.

#### Scenario: Proveedor lento
- GIVEN una autorizacion en curso, WHEN el proveedor tarda mas que el timeout configurado, THEN ninguna transaccion de base de datos permanece abierta durante la espera y la clave queda en estado en curso.

#### Scenario: Caida despues de la respuesta externa
- GIVEN una caida del proceso justo despues de recibir la respuesta del proveedor y antes de persistirla, WHEN el proceso se reinicia y llega un reintento con la misma clave, THEN no se envia un segundo cobro al proveedor y el estado queda pendiente de recuperacion.

### Requirement: Recuperacion de operaciones pendientes
El sistema SHALL recuperar las operaciones que quedaron en curso tras un reinicio, consultando el estado en el proveedor con la misma clave de idempotencia antes de reintentar nada.

#### Scenario: Recuperacion de un resultado incierto
- GIVEN una clave en estado en curso con un intento cuyo resultado es incierto, WHEN el worker de recuperacion se ejecuta tras el reinicio, THEN consulta el estado en el proveedor y completa la operacion con el resultado confirmado sin crear otra operacion.

#### Scenario: Operacion que nunca llego al proveedor
- GIVEN una clave en curso cuyo intento nunca llego al proveedor, WHEN se recupera, THEN la operacion puede reintentarse de forma segura con la misma clave de proveedor o marcarse como fallida.

### Requirement: Respuesta de operacion en curso
El sistema SHALL responder 202 cuando la operacion aun no tiene resultado definitivo y SHALL exponer el recurso para que el cliente pueda consultarlo.

#### Scenario: Timeout sincrono
- GIVEN una autorizacion que excede el tiempo de espera sincrono, WHEN el cliente envia la solicitud con clave K, THEN recibe 202 con el pago en estado PROCESSING o UNKNOWN.

#### Scenario: Reintento mientras sigue en curso
- GIVEN la misma clave K y el mismo payload, WHEN el cliente reintenta mientras la operacion sigue en curso, THEN recibe 202 con el mismo recurso y no se crea un segundo intento.

### Requirement: Concurrencia respaldada por restricciones
El sistema SHALL usar restricciones unicas y transacciones en PostgreSQL como ultima defensa de la idempotencia, sin depender de locks en memoria o en Redis.

#### Scenario: Dos procesos compiten por la misma clave
- GIVEN dos procesos de API compitiendo por la misma clave, WHEN insertan la reserva a la vez, THEN solo una insercion prevalece y la otra espera o devuelve el resultado existente.

#### Scenario: Reintento tras reinicio de la API
- GIVEN el reinicio de la API, WHEN se repite una solicitud ya completada, THEN se devuelve la respuesta persistida porque la garantia vive en la base de datos.
