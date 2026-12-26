# Changelog

Todos los cambios relevantes de `@nexo/sandbox-sdk` se documentan en este archivo. El SDK se versiona de forma independiente de la API y sigue [Semantic Versioning](https://semver.org/lang/es/): un cambio incompatible incrementa la version mayor, una funcionalidad nueva incrementa la menor y una correccion incrementa la de parche.

## [Unreleased]

## [0.1.0] - 2026-12-26

### Added

- Cliente `NexoClient` tipado a partir de `contracts/openapi/nexo.yaml` con generacion de tipos mediante `openapi-typescript`.
- Metodos de pagos (`create`, `get`, `authorize`, `capture`, `cancel`, `refund`, `listAttempts`), ledger (`listEntries`) y conciliacion (`startRun`, `getRun`, `listDiscrepancies`).
- Generacion automatica de `Idempotency-Key` por operacion logica, reutilizada en reintentos de red o `5xx`; sin reintentos para `409` ni `422`.
- Errores tipados RFC 9457: `NexoError`, `IdempotencyConflictError`, `ConflictError`, `ValidationError`, `RateLimitError`, `NotFoundError` y `AuthenticationError`.
- Verificacion de firma de webhooks con `verifyWebhookSignature` (HMAC-SHA256 sobre `timestamp.body` y tolerancia configurable).
- Ejemplo ejecutable `examples/typescript/capture-payment.ts` y script `scripts/run-sdk-example.swift` para ejecutarlo contra Compose.
- Guias de sandbox, idempotencia, errores, pagos UNKNOWN y webhooks en `docs/guides/`.
