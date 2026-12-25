# payment-domain-core Specification

## Purpose

Definir el lenguaje del dinero y el ciclo de vida de un pago: importes en unidades menores enteras, estados y transiciones validas, intentos externos con estado propio e historial completo, todo aislado de la infraestructura.

## Requirements


### Requirement: Importes monetarios validos
El sistema SHALL aceptar solo importes positivos expresados en unidades menores enteras de una moneda ISO 4217 soportada, rechazando decimales, ceros, negativos, monedas desconocidas y desbordamientos aritmeticos.

#### Scenario: Pago con importe valido
- GIVEN una solicitud de pago de 100000 unidades menores en EUR, WHEN se crea el pago, THEN se registra exactamente 100000 EUR sin usar coma flotante.

#### Scenario: Importe invalido
- GIVEN una solicitud con importe 0, negativo, con decimales o con una moneda desconocida, WHEN se intenta crear el pago, THEN se rechaza con un error de validacion y no se persiste ningun pago.

#### Scenario: Desbordamiento aritmetico
- GIVEN dos importes cuya suma supera el rango de entero de 64 bits, WHEN se intenta sumar, THEN la operacion se rechaza sin alterar ningun estado.

### Requirement: Ciclo de vida del pago
El sistema SHALL gobernar cada pago con los estados CREATED, PROCESSING, AUTHORIZED, CAPTURED, FAILED, CANCELED, UNKNOWN, PARTIALLY_REFUNDED y REFUNDED, permitiendo solo transiciones definidas y registrando cada cambio con marca de tiempo UTC.

#### Scenario: Autorizacion y captura exitosas
- GIVEN un pago en CREATED, WHEN el proveedor autoriza y despues se captura, THEN el pago pasa por AUTHORIZED hasta CAPTURED y el historial registra cada transicion con su marca de tiempo UTC.

#### Scenario: Cancelacion
- GIVEN un pago en AUTHORIZED, WHEN se cancela con exito, THEN pasa a CANCELED y ya no admite captura ni nuevos intentos.

#### Scenario: Transicion no permitida
- GIVEN un pago en FAILED o CANCELED, WHEN se intenta capturar o cancelar, THEN la operacion se rechaza con conflicto de estado y sin efecto financiero.

#### Scenario: Reembolsos acumulados
- GIVEN un pago CAPTURED por 100000, WHEN se liquidan reembolsos por 25000 y despues por 75000, THEN el pago pasa a PARTIALLY_REFUNDED y luego a REFUNDED; un reembolso que supere lo capturado se rechaza.

### Requirement: Captura unica y completa
El sistema SHALL permitir una sola captura del importe autorizado completo en el MVP; cualquier segunda captura o captura parcial se rechaza sin generar movimientos financieros.

#### Scenario: Segunda captura
- GIVEN un pago autorizado, WHEN se captura dos veces con operaciones distintas, THEN la segunda captura se rechaza sin efecto financiero.

#### Scenario: Captura parcial
- GIVEN un pago AUTHORIZED por 100000, WHEN se solicita capturar 50000, THEN la captura se rechaza.

#### Scenario: Capturas concurrentes
- GIVEN dos solicitudes de captura concurrentes sobre el mismo pago, WHEN ambas compiten, THEN solo una se confirma y la otra recibe conflicto de estado.

### Requirement: Intentos externos con estado propio
El sistema SHALL registrar cada intento de operacion externa con su propio estado, proveedor, referencia externa y clase de error, separado del estado del pago, y SHALL exponerlos en orden cronologico.

#### Scenario: Resultado exitoso
- GIVEN un intento de autorizacion enviado a un proveedor, WHEN el proveedor confirma, THEN el intento queda SUCCEEDED con su referencia externa y el pago pasa a AUTHORIZED.

#### Scenario: Rechazo definitivo
- GIVEN un intento rechazado definitivamente por el proveedor, WHEN se registra el resultado, THEN el intento queda FAILED con su clase de error y el pago pasa a FAILED.

#### Scenario: Resultado incierto
- GIVEN un intento cuyo resultado externo no se puede confirmar, WHEN se registra, THEN el intento queda UNKNOWN y el pago pasa a UNKNOWN.

#### Scenario: Consulta de intentos
- GIVEN un pago con varios intentos, WHEN se consultan sus intentos, THEN se devuelven paginados en orden cronologico con su estado y clase de error.

### Requirement: Bloqueo por estado UNKNOWN
El sistema SHALL bloquear nuevas operaciones incompatibles sobre un pago en estado UNKNOWN hasta que se resuelva, permitiendo consultas e intentos de recuperacion.

#### Scenario: Operacion incompatible sobre UNKNOWN
- GIVEN un pago en UNKNOWN, WHEN se solicita capturar, cancelar o una nueva autorizacion, THEN se rechaza con conflicto de estado sin llamar al proveedor.

#### Scenario: Consulta sobre UNKNOWN
- GIVEN un pago en UNKNOWN, WHEN se consulta el pago o sus intentos, THEN se responde con normalidad y se muestra el estado UNKNOWN.

### Requirement: Identidad opaca y alcance
El sistema SHALL asignar identificadores opacos no secuenciales a pagos e intentos y SHALL conservar tenant y comercio en cada entidad.

#### Scenario: Identificador opaco
- GIVEN un pago recien creado, WHEN se consulta su identificador, THEN este no revela secuencia, importe ni datos del comercio y el pago conserva su tenant y comercio.

### Requirement: Dominio aislado de infraestructura
El dominio de pagos SHALL expresar reglas, estados e invariantes sin depender de HTTP, SQL, mensajeria ni del reloj del sistema.

#### Scenario: Pruebas deterministas
- GIVEN las pruebas del dominio de pagos, WHEN se ejecutan sin base de datos, red ni broker, THEN validan importes, transiciones e invariantes de forma determinista.

#### Scenario: Cambio de adaptador
- GIVEN un cambio en el transporte HTTP, la persistencia o el proveedor, WHEN se ejecutan las pruebas del dominio, THEN estas no cambian y siguen pasando.

### Requirement: Arquitectura hexagonal por modulo
El sistema SHALL organizar cada modulo con arquitectura hexagonal: dominio puro en el centro, casos de uso y puertos en la capa de aplicacion y adaptadores de entrada y salida en la capa de adaptadores, de modo que todas las dependencias apunten hacia dentro.

#### Scenario: Dependencias hacia dentro
- GIVEN la prueba de arquitectura sobre los imports de `internal/*/domain` e `internal/*/application`, WHEN se ejecuta, THEN falla si alguno importa adaptadores, HTTP, SQL, Kafka u otro modulo no permitido.

#### Scenario: Puerto y adaptador
- GIVEN un caso de uso que necesita persistir o llamar a un proveedor, WHEN se ejecuta, THEN depende de un puerto definido en la capa de aplicacion y el adaptador concreto se inyecta desde el composition root en `cmd`.
