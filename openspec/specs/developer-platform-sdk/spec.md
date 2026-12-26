# developer-platform-sdk Specification

## Purpose

Publicar la API versionada en OpenAPI junto con un SDK de TypeScript tipado, ejemplos reproducibles y documentacion de sandbox y webhooks para que un desarrollador externo integre pagos sin usar el dashboard.

## Requirements

### Requirement: Contrato OpenAPI versionado
El sistema SHALL publicar la API HTTP en un documento OpenAPI que describa endpoints, esquemas, errores RFC 9457, cabeceras de idempotencia y respuestas 202, y SHALL mantenerlo sincronizado con la implementacion.

#### Scenario: Contrato valido y completo
- GIVEN el contrato OpenAPI, WHEN se valida con un linter, THEN cumple las reglas y todas las rutas de la API estan descritas.

#### Scenario: Deriva entre contrato e implementacion
- GIVEN una diferencia entre la implementacion y el contrato, WHEN se ejecutan las pruebas de contrato, THEN la prueba falla.

### Requirement: SDK de TypeScript tipado
El SDK SHALL exponer metodos tipados para crear, consultar, autorizar, capturar, cancelar y reembolsar pagos, asi como para consultar ledger y conciliacion, con errores tipados y soporte de idempotency keys.

#### Scenario: Clave de idempotencia automatica
- GIVEN el SDK, WHEN un desarrollador crea un pago sin indicar clave de idempotencia, THEN el SDK genera una clave unica y la reutiliza en los reintentos de esa operacion.

#### Scenario: Error tipado de conflicto
- GIVEN un 409 de conflicto de idempotencia, WHEN el SDK recibe la respuesta, THEN lanza un error tipado con el problema RFC 9457.

### Requirement: Ejemplo reproducible de extremo a extremo
El sistema SHALL incluir un ejemplo ejecutable que cree, consulte y capture un pago usando el SDK contra el entorno sandbox sin usar el dashboard.

#### Scenario: Ejemplo ejecutado en sandbox
- GIVEN el entorno sandbox levantado con Docker Compose, WHEN se ejecuta el ejemplo, THEN crea un pago, lo autoriza, lo consulta y lo captura con exito.

### Requirement: Documentacion de sandbox y webhooks
El sistema SHALL documentar como obtener credenciales de sandbox, como usar claves de idempotencia, como interpretar 202 y UNKNOWN y como verificar la firma de los webhooks con ejemplos.

#### Scenario: Guia de webhooks
- GIVEN la documentacion, WHEN un desarrollador sigue la guia de webhooks, THEN puede verificar la firma de una entrega con el ejemplo de codigo.

#### Scenario: Respuesta 202
- GIVEN un pago que responde 202, WHEN el desarrollador consulta la documentacion, THEN entiende que debe consultar el recurso hasta obtener un estado definitivo.

### Requirement: Guia de errores y problemas
El SDK y la documentacion SHALL describir los tipos de problema RFC 9457, sus codigos y como actuar ante cada uno.

#### Scenario: Conflicto de estado
- GIVEN un error 409 por conflicto de estado, WHEN se consulta la documentacion, THEN se explica la causa y la accion recomendada.

#### Scenario: Limite de tasa
- GIVEN un error 429, WHEN se consulta el SDK, THEN se expone el tiempo de reintento sugerido.

### Requirement: Versionado del SDK
El sistema SHALL versionar el SDK de forma independiente y SHALL documentar los cambios incompatibles en un changelog.

#### Scenario: Cambio incompatible del SDK
- GIVEN una version nueva del SDK con un cambio incompatible, WHEN se publica, THEN el changelog describe el cambio y la version mayor se incrementa.

### Requirement: Pruebas del SDK contra la API sandbox
El sistema SHALL ejecutar las pruebas del SDK contra la API sandbox en CI para detectar roturas del contrato.

#### Scenario: Rotura del contrato
- GIVEN un cambio en la API que rompe el SDK, WHEN se ejecuta CI, THEN las pruebas del SDK fallan antes de publicar.
