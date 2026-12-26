# Runbook: proveedor caido o circuit breaker abierto

Alertas asociadas: `NexoProviderErrorRateHigh`, `NexoBreakerOpen`.

## Sintoma

La tasa de errores de un proveedor supera el 20% durante 5 minutos, o su circuit breaker permanece abierto (`nexo_provider_circuit_state == 2`) durante 1 minuto.

## Diagnostico

1. Identificar proveedor y estado:
   ```promql
   sum by (provider, outcome) (rate(nexo_provider_requests_total[5m]))
   max by (provider_id) (nexo_provider_circuit_state)
   sum by (provider_id) (nexo_provider_calls_rejected_total)
   ```
2. Comparar la latencia externa con la interna:
   ```promql
   histogram_quantile(0.95, sum by (le, provider) (rate(nexo_provider_request_duration_seconds_bucket[5m])))
   ```
3. Revisar la salud del contenedor o endpoint del proveedor en Compose (`docker compose logs provider-alpha` para el simulador) y los logs de la API con `provider` y `error_class`.
4. Si el failover esta configurado con varios proveedores, comprobar `routing` y que existan alternativas con capacidades compatibles.

## Mitigacion

- Si el proveedor simulado se detuvo, levantarlo:
  ```bash
  docker compose up -d provider-alpha provider-beta provider-gamma
  ```
- Si el breaker esta abierto por fallos transitorios, esperar `NEXO_ROUTING_BREAKER_OPEN_MS` a que pase a half-open y confirmar que las llamadas de prueba tienen exito.
- Si el fallo es de configuracion (URL, timeout, credenciales de sandbox), corregir variables de entorno y recrear API/worker.
- No desactivar el breaker globalmente ni forzar `UNKNOWN` a exito sin evidencia.

## Verificación

1. La tasa de error por proveedor baja del 20%.
2. `nexo_provider_circuit_state` vuelve a 0 (cerrado) y `nexo_provider_circuit_healthy` a 1.
3. Las operaciones nuevas usan el proveedor sano o el failover con exito.
4. Las alertas `NexoProviderErrorRateHigh` y `NexoBreakerOpen` se resuelven.

## Enlaces

- Paneles: Grafana `Nexo - Proveedores y circuit breakers`.
- Metricas: `nexo_provider_requests_total`, `nexo_provider_request_duration_seconds_bucket`, `nexo_provider_circuit_state`.
- Trazas: Tempo, span `provider.authorize` y siguientes.
