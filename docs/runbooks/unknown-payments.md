# Runbook: pagos UNKNOWN

Alerta asociada: `NexoUnknownPaymentsHigh`.

## Sintoma

`nexo_unknown_payments_total` supera 10 intentos pendientes durante 5 minutos. Un intento `UNKNOWN` significa que el proveedor pudo haber procesado la operacion y no se debe reintentar a ciegas.

## Diagnostico

1. Revisar el conteo por proveedor:
   ```promql
   sum by (provider) (nexo_unknown_payments_total)
   ```
2. Localizar los intentos UNKNOWN y su operacion en PostgreSQL:
   ```sql
   SELECT tenant_id, payment_id, provider_id, operation, status, updated_at
   FROM payments_attempts
   WHERE status = 'UNKNOWN'
   ORDER BY updated_at
   LIMIT 50;
   ```
3. Revisar logs del worker con `unknown_recovery_run`, `recovery_run` y `recovery_failed`; usar `trace_id` para abrir la traza del pago en Tempo.
4. Comprobar el estado del proveedor simulado o real de sandbox y si `GetStatus` devuelve `SUCCEEDED`, `FAILED` o `NOT_FOUND`.

## Mitigacion

- Confirmar que el worker de recuperacion esta activo y con `NEXO_PROVIDER_RETRY_*` y `NEXO_RECOVERY_*` razonables.
- Si el proveedor esta caido, seguir `provider-down.md` antes de esperar resolucion automatica.
- Si la recuperacion no avanza, revisar `provider_operations` y `idempotency_keys` del tenant afectado; no marcar pagos como fallidos manualmente sin evidencia del proveedor.
- Tras restaurar el proveedor, reiniciar el worker si su ciclo de recuperacion no reanuda:
  ```bash
  docker compose restart worker
  ```

## Verificación

1. `sum by (provider) (nexo_unknown_payments_total)` desciende.
2. No aparecen nuevos `unknown_recovery_failed` en logs del worker.
3. Los pagos afectados pasan a `AUTHORIZED`, `FAILED` o estado terminal coherente con la evidencia del proveedor.
4. La alerta `NexoUnknownPaymentsHigh` se resuelve.

## Enlaces

- Paneles: Grafana `Nexo - Pagos y estados` y `Nexo - Conciliacion`.
- Metricas: `nexo_unknown_payments_total`, `nexo_payments_status_total`, `nexo_provider_requests_total`.
- Runbooks relacionados: `provider-down.md`, `reconciliation-discrepancies.md`.
