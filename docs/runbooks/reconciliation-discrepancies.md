# Runbook: discrepancias de conciliacion abiertas

Alerta asociada: `NexoReconciliationFailed`.

## Sintoma

`nexo_reconciliation_discrepancies_open` es mayor que cero durante 5 minutos. Hay diferencias entre el estado interno de pagos y el extracto del proveedor.

## Diagnostico

1. Ver discrepancias por proveedor y tipo:
   ```promql
   sum by (provider, type) (nexo_reconciliation_discrepancies_open)
   ```
2. Listar las discrepancias abiertas:
   ```sql
   SELECT id, tenant_id, provider_id, payment_id, external_ref, internal_ref, type, reason, created_at
   FROM reconciliation_discrepancies
   WHERE status = 'OPEN'
   ORDER BY created_at;
   ```
3. Revisar la ejecucion de conciliacion en logs del worker (`reconciliation_run`, `reconciliation_failed`) y el extracto del proveedor (`provider-alpha`, `provider-beta`, `provider-gamma`).
4. Usar la `payment_id` solo en la investigacion interna y la traza en Tempo; nunca anadir identificadores de pago a etiquetas de metrica.

## Mitigacion

- Si el proveedor estaba caido o devolvio un extracto incompleto, normalizar el proveedor y esperar la siguiente ejecucion de conciliacion.
- Para `MISSING_INTERNAL` o `STATUS_MISMATCH`, verificar si el pago requiere recuperacion (`UNKNOWN`) o resolucion manual auditada desde el endpoint de conciliacion.
- Para `AMOUNT_MISMATCH` o `CURRENCY_MISMATCH`, no ajustar saldos manualmente: conservar la evidencia y escalar como incidente financiero simulado.
- Las resoluciones manuales quedan auditadas con actor y motivo; no modificar tablas directamente.

## Verificación

1. `sum by (provider, type) (nexo_reconciliation_discrepancies_open)` vuelve a 0 o solo muestra casos en revision documentada.
2. La siguiente ejecucion del worker registra `reconciliation_run` sin `failed`.
3. Los pagos afectados tienen estado y asientos contables coherentes en ledger.
4. La alerta `NexoReconciliationFailed` se resuelve.

## Enlaces

- Paneles: Grafana `Nexo - Conciliacion`.
- Metricas: `nexo_reconciliation_discrepancies_open`, `nexo_unknown_payments_total`.
- Runbooks relacionados: `unknown-payments.md`, `provider-down.md`.
