---
name: "event-driven-architecture"
description: "Outbox transaccional, relay a Kafka e inbox deduplicado"
created_at: "2026-12-25T16:36:13Z"

created_by:
  tool: "OpenCode"
  model:
    name: "DeepSeek V4.1 Flash"
    version: "1214"
    reasoning_effort: "high"
implemented_by:
  tool: "OpenCode"
  model:
    name: "DeepSeek V4.1 Flash"
    version: "1214"
    reasoning_effort: "high"
last_implementation_at: "2026-12-26T01:19:47Z"
---

# Arquitectura dirigida por eventos

## Goal

Publicar los cambios confirmados del dominio a traves de un outbox transaccional y un relay a Kafka con entrega al menos una vez, y consumirlos con un inbox que garantiza efectos una sola vez. Al terminar, una caida del broker no pierde eventos y un mensaje duplicado no repite efectos.

## Decisions

- Arquitectura hexagonal: los modulos publican eventos mediante un puerto `EventPublisher` en su capa de aplicacion; el outbox, el inbox y Kafka son adaptadores tecnicos en `internal/platform`, y Kafka no entra en `domain` ni en `application`.
- El outbox se escribe en la misma transaccion que el cambio de estado; el relay usa `FOR UPDATE SKIP LOCKED`, publica y marca; se descarta publicar directamente desde el caso de uso.
- El relay particiona por identificador de agregado para conservar el orden por pago; se descarta garantizar orden global.
- El ledger sigue siendo sincrono en la transaccion del pago; Kafka transporta eventos para webhooks, proyecciones y notificaciones, nunca saldos; se descarta mover los asientos a un consumidor.
- El inbox usa una clave unica por consumidor y evento en la misma transaccion que los efectos; se descarta deduplicar en memoria o con Redis.
- Los eventos llevan nombre y version (`payment.captured.v1`) y se documentan en AsyncAPI; se descartan cambios incompatibles dentro de la misma version.
- Out of scope: Kafka Streams, CDC con Debezium, schema registry externo y clusters multi-region.

## Phases

### Phase 1: Outbox y relay a Kafka

Entrega el puerto de publicacion de eventos, el outbox escrito atomicamente con el cambio de estado, el relay a Kafka con reintentos y el contrato AsyncAPI de los eventos de pagos.

**Contracts**

```go
// Puerto de publicacion: internal/platform/events
type Event struct {
    ID, TenantID, AggregateType, AggregateID, Type, Version string
    Payload []byte; TraceParent string; OccurredAt time.Time
}
type EventPublisher interface { Publish(ctx context.Context, events ...Event) error }
// Implementacion outbox: Append(ctx, events...) escribe en platform_outbox usando la transaccion del contexto

// Aplicacion: internal/payments/application
// Los cambios de estado confirmados publican payment.authorized.v1, payment.captured.v1, payment.failed.v1,
// payment.canceled.v1, payment.refunded.v1 y payment.partially_refunded.v1 con el payload documentado en AsyncAPI

// Relay: internal/platform/outbox
type Relay struct { /* ... */ }
func (r *Relay) Run(ctx context.Context) error // lotes con FOR UPDATE SKIP LOCKED, publica por aggregate_id y marca published_at

// Esquema SQL
// platform_outbox(id uuid, tenant_id, aggregate_type, aggregate_id, event_type, event_version, payload jsonb,
//   trace_parent text, created_at, published_at, attempts int, next_attempt_at, last_error text)
// Indice parcial sobre published_at IS NULL y next_attempt_at para el relay
// Kafka: topic nexo.<event_type>.v1 con clave aggregate_id
// Contrato: contracts/asyncapi/nexo.yaml
```

**Tests**

- `tests/integration/outbox_relay_test.go` (Testcontainers con PostgreSQL y Kafka): el evento se confirma en la misma transaccion que el pago y desaparece si la transaccion se revierte; con Kafka detenido los eventos quedan en el outbox y se publican al volver; el relay caido tras publicar reenvia y el evento llega duplicado a proposito; dos eventos del mismo pago llegan en orden a la misma particion.

- [x] Crear la migracion `platform_outbox` con los indices del relay y el contrato inicial `contracts/asyncapi/nexo.yaml`.
- [x] Implementar el puerto `EventPublisher` y su adaptador de outbox en `internal/platform/outbox`.
- [x] Publicar los eventos de pagos dentro de las transacciones existentes de `PaymentService` y `RecoveryService`.
- [x] Implementar el relay con lotes, reintentos con backoff, particion por `aggregate_id` y marcas de publicacion.
- [x] Conectar el relay en `cmd/worker` y anadir Kafka a `compose.yaml`.
- [x] Escribir las pruebas de integracion de atomicidad, Kafka caido, reenvio y orden por pago con Testcontainers.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Inbox, consumidores, replay y DLQ

Entrega el consumidor con inbox deduplicado, los primeros consumidores (despachador de webhooks y proyeccion de pagos), el replay auditado y la cola de mensajes muertos con reimpulso.

**Contracts**

```go
// internal/platform/inbox
type Handler interface { Handle(ctx context.Context, event events.Event) error }
type Consumer struct { /* ... */ }
func (c *Consumer) Consume(ctx context.Context, topic string, handler Handler) error
// Inbox: INSERT INTO platform_inbox(consumer, event_id) ON CONFLICT DO NOTHING dentro de la misma transaccion que los efectos

// Consumidores iniciales
// webhook-dispatcher: crea webhooks_deliveries a partir de payment.* (lo consume reliable-webhooks)
// payment-projection: mantiene una proyeccion de pagos por estado para consultas y metricas

// Operacion
// nexo replay --consumer <name> --from <outbox-id> --to <outbox-id> (registra actor y motivo en auditoria)
// Topico DLQ nexo.dlq.v1; reimpulso con nexo dlq redrive --message <id>

// Esquema SQL
// platform_inbox(consumer text, event_id uuid, processed_at timestamptz, PRIMARY KEY (consumer, event_id))
```

**Tests**

- `tests/integration/inbox_consumers_test.go`: un evento duplicado se ignora y no repite efectos; un fallo despues de aplicar efectos y antes del commit se reprocesa una sola vez; un consumidor que siempre falla agota reintentos y envia a la DLQ sin bloquear el resto; el reimpulso desde la DLQ se procesa una vez y queda auditado; un replay de eventos ya procesados no duplica efectos y queda auditado.

- [x] Implementar `platform_inbox` y el consumidor con deduplicacion atomica y reintentos acotados.
- [x] Implementar el despachador de webhooks como consumidor de eventos de pagos y la proyeccion de pagos por estado.
- [x] Implementar la politica de reintentos, el envio a DLQ y el comando de reimpulso.
- [x] Implementar el comando de replay auditado desde el outbox y desde Kafka.
- [x] Anadir la configuracion de consumidores y DLQ a `compose.yaml` y a los contratos AsyncAPI.
- [x] Escribir las pruebas de integracion de duplicados, fallo antes del commit, DLQ, reimpulso y replay con Testcontainers.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

## Next step

All phases are implemented. Review the change and archive it with `/opsx-archive` (or `/openspec-archive-change`).

Si Kafka se toma un cafe, el outbox guarda la cola y nadie pierde su evento. 🐢 💨
