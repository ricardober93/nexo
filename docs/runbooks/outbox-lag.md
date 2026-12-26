# Runbook: outbox acumulado o atrasado

Alerta asociada: `NexoOutboxLagHigh`.

## Sintoma

`nexo_outbox_oldest_age_seconds` supera 60 segundos durante 2 minutos, o `nexo_outbox_pending_events` crece de forma sostenida.

## Diagnostico

1. Confirmar la magnitud en Prometheus o Grafana (`Nexo - Outbox y consumidores`):
   ```promql
   max(nexo_outbox_oldest_age_seconds)
   max(nexo_outbox_pending_events)
   ```
2. Revisar el estado del worker y del relay en los logs estructurados (filtrar por `outbox_relay_failed` o `worker_shutdown_timeout`).
3. Consultar los eventos pendientes mas antiguos en PostgreSQL:
   ```sql
   SELECT id, event_type, attempts, next_attempt_at, last_error, created_at
   FROM platform_outbox
   WHERE published_at IS NULL
   ORDER BY created_at
   LIMIT 20;
   ```
4. Si hay Kafka configurado, comprobar conectividad del broker y errores de publicacion en los logs del worker. Si no hay Kafka, verificar que el worker este ejecutandose sin relay y que el backlog corresponda al entorno esperado.

## Mitigacion

- Si el broker estaba caido, restaurarlo y esperar a que el relay reintente con backoff exponencial.
- Si `attempts` crece con `last_error` de publicacion, corregir la causa (broker, red o configuracion) antes de forzar reintentos.
- Si el relay quedo detenido, reiniciar el worker:
  ```bash
  docker compose restart worker
  ```
- No borrar ni marcar manualmente eventos de `platform_outbox`: el relay usa transacciones y los consumidores deduplican por inbox. Un borrado manual pierde eventos confirmados.

## Verificación

1. `max(nexo_outbox_oldest_age_seconds)` vuelve por debajo de 60 segundos.
2. `max(nexo_outbox_pending_events)` decrece hasta estabilizarse.
3. Los logs del worker muestran `outbox_relay` sin errores y los consumidores procesan eventos sin `event_consumer_failed`.
4. La alerta `NexoOutboxLagHigh` pasa a estado inactivo en Prometheus/Grafana.

## Enlaces

- Paneles: Grafana `Nexo - Outbox y consumidores`.
- Metricas: `nexo_outbox_pending_events`, `nexo_outbox_oldest_age_seconds`.
- Trazas: Tempo, operacion `outbox.publish` / `outbox.relay` / `event.consume`.
