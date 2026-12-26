# distributed-observability Specification

## Purpose

Hacer que cada operacion pueda rastrearse de extremo a extremo y que el estado del sistema sea medible y alertable con metricas, logs y trazas que no expongan datos sensibles.

## Requirements

### Requirement: Trazas distribuidas de extremo a extremo
El sistema SHALL instrumentar las peticiones HTTP, las llamadas a proveedores, las transacciones relevantes y la mensajeria con OpenTelemetry, propagando el contexto de traza entre servicios y eventos.

#### Scenario: Traza de un pago completo
- GIVEN una autorizacion y captura simuladas, WHEN se consulta la traza, THEN se ve el recorrido desde la API hasta el proveedor y el asiento contable en una sola traza correlacionada.

#### Scenario: Traza a traves de un evento
- GIVEN un evento publicado y consumido, WHEN se consulta la traza, THEN el contexto se propaga desde la peticion original hasta el consumidor.

### Requirement: Logs estructurados sin datos sensibles
El sistema SHALL emitir logs JSON con nivel, momento, servicio, trace_id, span_id, tenant_id y resultado, y SHALL excluir secretos, tokens, datos personales y cuerpos completos con datos sensibles.

#### Scenario: Cabeceras de autenticacion en logs
- GIVEN una peticion con cabeceras de autenticacion, WHEN se registran sus logs, THEN los valores sensibles se redactan y no aparecen en claro.

#### Scenario: Error en una operacion
- GIVEN un error en una operacion, WHEN se registra, THEN el log incluye trace_id, tenant_id, clase de error y resultado, sin identificadores de pago en etiquetas de metrica.

### Requirement: Metricas RED y financieras
El sistema SHALL exponer metricas de rate, errores y duracion por endpoint, y metricas financieras de pagos por estado, intentos UNKNOWN, tasa de exito y latencia por proveedor, discrepancias abiertas y lag del outbox, sin usar identificadores de pago como etiquetas.

#### Scenario: Metricas RED
- GIVEN trafico de pagos, WHEN se consultan las metricas, THEN se observan peticiones por endpoint, errores y latencias p50, p95 y p99.

#### Scenario: Metricas financieras
- GIVEN un aumento de pagos UNKNOWN o discrepancias, WHEN se consultan las metricas, THEN se refleja el conteo por estado sin etiquetas de alta cardinalidad.

### Requirement: Alertas operativas
El sistema SHALL definir alertas para acumulacion de outbox, aumento de UNKNOWN, tasa de error de proveedores, fallos de conciliacion y circuit breakers abiertos, con umbrales configurables.

#### Scenario: Acumulacion de outbox
- GIVEN eventos acumulados en el outbox por encima del umbral, WHEN se evalua la regla, THEN se dispara una alerta que enlaza con el runbook correspondiente.

#### Scenario: Circuit breaker abierto
- GIVEN un proveedor con circuit breaker abierto durante el tiempo definido, WHEN se evalua la regla, THEN se dispara una alerta con el proveedor como etiqueta.

### Requirement: SLI, SLO y runbooks
El sistema SHALL documentar SLI y SLO para disponibilidad, latencia interna y tasa de finalizacion de pagos, y SHALL publicar runbooks para outbox atascado, pagos UNKNOWN, proveedor caido y discrepancias.

#### Scenario: Runbook de outbox
- GIVEN la documentacion de operaciones, WHEN un operador investiga una alerta de outbox, THEN encuentra un runbook con pasos de diagnostico, mitigacion y verificacion.

#### Scenario: Definicion de un SLO
- GIVEN un objetivo de latencia interna, WHEN se revisa el SLO, THEN se define la ventana, el percentil y el error budget.

### Requirement: Separacion de latencia interna y externa
El sistema SHALL medir por separado la latencia interna de procesamiento y la latencia de las llamadas a proveedores, y SHALL exponer la tasa de operaciones que terminan de forma asincrona.

#### Scenario: Proveedor lento
- GIVEN una autorizacion lenta por el proveedor, WHEN se consultan las metricas, THEN la latencia externa se reporta aparte de la interna.

#### Scenario: Respuestas 202
- GIVEN operaciones que responden 202, WHEN se consulta la metrica, THEN se informa la proporcion de finalizacion asincrona y su tiempo de resolucion.

### Requirement: Stack de observabilidad en Compose
El sistema SHALL incluir en Docker Compose el colector de OpenTelemetry, Prometheus, Grafana, Loki y Tempo con dashboards y reglas de alerta versionados.

#### Scenario: Entorno completo
- GIVEN el entorno de Compose, WHEN se levanta con la aplicacion, THEN las metricas, logs y trazas son visibles en Grafana sin configuracion manual.

#### Scenario: Regla de alerta cargada
- GIVEN una alerta definida, WHEN se carga la configuracion, THEN Prometheus evalua la regla y Grafana la muestra.
