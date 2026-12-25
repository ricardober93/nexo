# AGENTS.md

Reglas para agentes y personas que trabajen en Nexo. Nexo es un motor de orquestacion de pagos **simulados** para portafolio: no procesa dinero real, no almacena PAN ni CVV y no debe presentarse como apto para produccion financiera ni conforme a PCI DSS.

## Reglas no negociables

- No inventar metricas, resultados de rendimiento ni evidencia de pruebas. Publicar solo ejecuciones reales con su entorno.
- No introducir dependencias sin justificar para que se usan.
- No alterar invariantes financieras sin aprobacion humana explicita.
- No usar dinero real ni datos de clientes reales; todo proveedor es un simulador.
- Revisar los contratos (`contracts/openapi`, `contracts/asyncapi`) antes de implementar cambios de API o eventos.
- Ejecutar las pruebas y reportar los fallos; no ocultar ni posponer fallos sin dejarlos registrados.
- Requerir revision independiente antes de archivar una propuesta OpenSpec.
- Mantener las decisiones de arquitectura y seguridad en manos humanas: proponer con evidencia, no decidir en silencio.

## Arquitectura

Monolito modular con arquitectura hexagonal por modulo (ver `docs/adr/0001-monolito-modular-hexagonal.md`):

- `internal/<modulo>/domain`: reglas, entidades, value objects, estados e invariantes. Sin dependencias de infraestructura.
- `internal/<modulo>/application`: casos de uso y puertos de entrada y salida (interfaces).
- `internal/<modulo>/adapters/http` y `internal/<modulo>/adapters/postgres`: adaptadores de entrada y salida.
- `cmd/api` y `cmd/worker`: composition root; construyen repositorios, casos de uso y handlers.
- Cada modulo es dueno de sus tablas; no se leen tablas de otro modulo. La comunicacion entre modulos usa contratos de aplicacion.
- El dinero se representa en unidades menores enteras (`int64`) con moneda ISO 4217; nunca `float64`.
- PostgreSQL es la fuente de verdad; el broker no define saldos.
- `tests/architecture/hexagonal_test.go` hace fallar CI si `domain` o `application` importan adaptadores o tecnologia.

## Comandos

```bash
make up            # PostgreSQL en Docker Compose
make run           # API en http://localhost:8080
make test          # pruebas unitarias, de arquitectura y de integracion
make test-race     # pruebas con detector de carreras
make lint          # golangci-lint
make vulncheck     # govulncheck
make verify        # gofmt, vet, test-race, lint y vulncheck
```

## OpenSpec

- Los cambios viven en `openspec/changes/<capacidad>/` con `spec.md` y `plan.md` (schema `codely-spec-plan`).
- Implementar solo la primera fase con tareas sin marcar; al terminar su verificacion, actualizar `plan.md` y detenerse.
- No marcar una tarea como hecha si su comportamiento no esta implementado y verificado.

## Seguridad y datos

- Autenticacion de desarrollo por token solo para sandbox local; OIDC, API keys y RBAC llegan en `multi-tenant-security`.
- Nunca registrar secretos, tokens, API keys ni datos personales en logs, trazas o errores.
- Toda consulta debe filtrar por `tenant_id`; el tenant se deriva de la identidad autenticada.
