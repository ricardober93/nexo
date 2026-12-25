# multi-tenant-security Specification

## Purpose

Garantizar que cada tenant solo pueda autenticar y operar sobre sus propios recursos, con roles y scopes acotados, secretos protegidos y trazabilidad de los cambios sensibles.

## Requirements
### Requirement: Autenticacion de operadores con OIDC/JWT
El sistema SHALL validar en cada solicitud de operador un token JWT emitido por un emisor OIDC confiable, comprobando firma, emisor, audiencia y vigencia, y SHALL rechazar tokens expirados, manipulados o de otro emisor.

#### Scenario: Token valido
- GIVEN un token valido y vigente, WHEN se llama a un endpoint protegido, THEN la solicitud se acepta con la identidad del token.

#### Scenario: Token expirado
- GIVEN un token expirado, WHEN se llama a un endpoint protegido, THEN se rechaza con 401.

#### Scenario: Token manipulado
- GIVEN un token con firma invalida o algoritmo no permitido, WHEN se valida, THEN se rechaza con 401.

### Requirement: API keys de comercio almacenadas como hash
El sistema SHALL autenticar integraciones de comercio mediante API keys con prefijo identificable, SHALL almacenar solo su hash y SHALL mostrarlas completas una unica vez en el momento de su creacion.

#### Scenario: Creacion de una API key
- GIVEN una API key recien creada, WHEN se crea, THEN se muestra una sola vez y en la base de datos solo queda su hash.

#### Scenario: API key revocada
- GIVEN una API key revocada, WHEN se usa, THEN se rechaza con 401.

#### Scenario: Uso de una API key valida
- GIVEN una API key valida, WHEN se usa en una operacion, THEN se resuelven su tenant, comercio y scopes sin exponer la clave en logs ni trazas.

### Requirement: RBAC y scopes
El sistema SHALL autorizar cada operacion segun el rol del usuario o los scopes de la API key, aplicando el minimo privilegio sobre pagos, ledger, reconciliacion, politicas y claves.

#### Scenario: Viewer intenta capturar
- GIVEN un usuario con rol viewer, WHEN intenta capturar un pago, THEN se rechaza con 403.

#### Scenario: Scope insuficiente
- GIVEN una API key solo con scope de lectura de pagos, WHEN intenta crear un reembolso, THEN se rechaza con 403.

#### Scenario: Operator resuelve discrepancia
- GIVEN un usuario con rol operator, WHEN resuelve una discrepancia, THEN se permite y se registra en auditoria.

### Requirement: Aislamiento por tenant
El sistema SHALL derivar el tenant exclusivamente de la identidad autenticada, SHALL filtrar toda consulta por tenant y SHALL responder como no encontrado cualquier recurso de otro tenant aunque su identificador sea conocido.

#### Scenario: Acceso a recurso de otro tenant
- GIVEN un recurso del tenant B y un token valido del tenant A, WHEN A intenta leerlo o modificarlo, THEN se responde 404 sin revelar que existe.

#### Scenario: Listado aislado
- GIVEN un listado del tenant A, WHEN se consulta, THEN nunca incluye recursos del tenant B.

#### Scenario: Tenant en el cuerpo distinto al autenticado
- GIVEN una peticion que incluye un tenant_id en el cuerpo distinto al de la identidad, WHEN se procesa, THEN se ignora o se rechaza y nunca cambia el alcance.

### Requirement: Defensa en profundidad en la base de datos
El sistema SHALL incluir tenant_id en todas las tablas con datos de tenant y en sus restricciones unicas, y SHALL aplicar politicas RLS de fila por tenant como segunda linea de defensa.

#### Scenario: Conexion sin contexto de tenant
- GIVEN una conexion sin contexto de tenant, WHEN intenta leer una tabla con RLS, THEN no obtiene filas.

#### Scenario: Contexto del tenant A
- GIVEN una consulta con contexto del tenant A, WHEN lee una tabla con RLS, THEN solo ve filas de A.

#### Scenario: Mismo identificador de negocio en dos tenants
- GIVEN dos tenants con el mismo identificador de negocio, WHEN insertan, THEN las restricciones unicas compuestas permiten ambos sin colision.

### Requirement: Limites por tenant
El sistema SHALL aplicar limites de tasa por tenant y por API key, respondiendo 429 con cabeceras de reintento cuando se exceden.

#### Scenario: Limite excedido
- GIVEN un tenant que supera su limite configurado, WHEN envia una nueva solicitud, THEN se rechaza con 429 y el tiempo de espera sugerido.

#### Scenario: Consumo de otro tenant
- GIVEN un tenant dentro de su limite, WHEN envia solicitudes normales, THEN no se ve afectado por el consumo de otro tenant.

### Requirement: Auditoria de cambios sensibles
El sistema SHALL registrar un registro de auditoria inmutable por cada cambio sensible (claves, politicas, resoluciones manuales, configuracion de tenant) con actor, tenant, accion, recurso y momento, sin incluir secretos.

#### Scenario: Creacion de una API key
- GIVEN la creacion de una API key, WHEN se completa, THEN se registra la auditoria con el actor y el identificador de la clave pero no con el secreto.

#### Scenario: Intento de alterar la auditoria
- GIVEN un intento de modificar o borrar un registro de auditoria, WHEN se ejecuta, THEN se rechaza.

### Requirement: Higiene de secretos y datos sensibles
El sistema SHALL evitar registrar secretos, tokens, API keys o datos personales en logs, trazas y mensajes de error.

#### Scenario: Cabeceras sensibles en logs
- GIVEN una solicitud con Authorization o X-API-Key, WHEN se registra la peticion, THEN los valores sensibles aparecen redactados.

#### Scenario: Error con un token
- GIVEN un error de validacion que incluye un token, WHEN se devuelve, THEN el token no aparece en la respuesta ni en los logs.
