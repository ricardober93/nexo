# merchant-dashboard Specification

## Purpose

Ofrecer a los operadores de un comercio una interfaz para investigar pagos, intentos, ledger, discrepancias y salud de proveedores, distinguiendo claramente los datos simulados y los estados pendientes.

## Requirements

### Requirement: Listado y filtros de pagos
El dashboard SHALL mostrar los pagos del tenant autenticado con filtros por estado, comercio y rango de fechas, y paginacion.

#### Scenario: Filtro por estado
- GIVEN cien pagos del tenant, WHEN el operador filtra por estado UNKNOWN, THEN solo ve los pagos UNKNOWN del tenant.

#### Scenario: Aislamiento en el listado
- GIVEN pagos de otro tenant, WHEN se listan, THEN nunca aparecen en el dashboard.

### Requirement: Detalle de pago con trazabilidad
El dashboard SHALL mostrar el detalle de un pago con su estado, importe, intentos, linea de tiempo de transiciones, operaciones de proveedor, asientos contables y entregas de webhook.

#### Scenario: Investigacion de un pago UNKNOWN
- GIVEN un pago UNKNOWN, WHEN el operador abre su detalle, THEN ve el ultimo intento con su clase de error, la linea de tiempo y la evidencia disponible sin modificar el pago.

#### Scenario: Detalle de un pago capturado
- GIVEN un pago capturado, WHEN el operador abre su detalle, THEN ve el asiento contable balanceado asociado.

### Requirement: Distincion de datos simulados y estados pendientes
El dashboard SHALL etiquetar de forma visible que los datos son simulados y SHALL diferenciar estados pendientes, inciertos y definitivos.

#### Scenario: Aviso de entorno sandbox
- GIVEN cualquier pantalla del dashboard, WHEN se muestra informacion de pagos, THEN se indica que el entorno es sandbox y que no se procesa dinero real.

#### Scenario: Estado pendiente o incierto
- GIVEN un pago PROCESSING o UNKNOWN, WHEN se muestra su estado, THEN se distingue visualmente de un estado definitivo y se explica que esta pendiente de resolucion.

### Requirement: Vistas de ledger, conciliacion y proveedores
El dashboard SHALL mostrar asientos contables con sus postings, runs y discrepancias de conciliacion con su estado, y salud de proveedores con circuit breaker y metricas basicas.

#### Scenario: Detalle de una discrepancia
- GIVEN una discrepancia abierta, WHEN el operador la abre, THEN ve las referencias externa e interna, el tipo y las acciones permitidas segun su rol.

#### Scenario: Proveedor no saludable
- GIVEN un proveedor con circuit breaker abierto, WHEN se consulta la vista de proveedores, THEN se muestra como no saludable con el motivo.

### Requirement: Acciones sujetas a RBAC
El dashboard SHALL mostrar solo las acciones permitidas por el rol del usuario y SHALL rechazar en el servidor cualquier accion no autorizada aunque se invoque fuera de la interfaz.

#### Scenario: Usuario viewer
- GIVEN un usuario viewer, WHEN abre un pago UNKNOWN, THEN puede ver la trazabilidad pero no ve ni puede ejecutar acciones de captura, reembolso o resolucion.

#### Scenario: Usuario operator
- GIVEN un usuario operator, WHEN resuelve una discrepancia desde el dashboard, THEN la accion se registra en auditoria con su identidad.

### Requirement: Accesibilidad y estados de carga
El dashboard SHALL ser accesible con navegacion por teclado, contraste suficiente y mensajes claros para estados vacios, errores y carga.

#### Scenario: Lista vacia
- GIVEN una lista vacia, WHEN se muestra, THEN se indica que no hay resultados con una accion para limpiar filtros.

#### Scenario: Error de la API
- GIVEN un error de la API, WHEN se produce, THEN se muestra un mensaje comprensible con opcion de reintentar.

### Requirement: Consumo exclusivo de la API versionada
El dashboard SHALL obtener todos sus datos de la API versionada y SHALL respetar la autenticacion y autorizacion del usuario, sin acceder directamente a la base de datos.

#### Scenario: Consulta de pagos y ledger
- GIVEN el dashboard en ejecucion, WHEN consulta pagos o ledger, THEN usa los endpoints /v1 con la sesion del usuario y sin credenciales de base de datos en el navegador.
