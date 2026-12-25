# ADR 0001: Monolito modular con arquitectura hexagonal

- Estado: Aceptado
- Fecha: 2026-12-25
- Decisores: equipo de Nexo

## Contexto

Nexo es un motor de orquestacion de pagos simulados para portafolio. Necesita demostrar integridad financiera, concurrencia y una arquitectura evolutiva sin pagar el coste operativo de microservicios desde el primer dia. El dominio de pagos debe poder probarse sin base de datos, red ni broker, y cada modulo debe ser dueno de sus datos para permitir una extraccion futura solo si las metricas la justifican.

La especificacion maestra pide un monolito modular con puertos y adaptadores, con el dominio aislado de HTTP, SQL y Kafka. Este ADR concreta esa decision con arquitectura hexagonal y una regla de dependencias verificable en CI.

## Decision

1. **Un solo despliegue**: `cmd/api` expone la API HTTP y `cmd/worker` ejecuta trabajos en segundo plano. Ambos son el composition root y construyen las dependencias concretas.
2. **Modulos por capacidad de negocio**: `internal/payments`, `internal/ledger`, `internal/providers`, `internal/routing`, `internal/reconciliation`, `internal/identity`, `internal/webhooks`, `internal/risk`. Cada modulo posee sus tablas (prefijo propio) y sus contratos; ningun modulo lee tablas de otro.
3. **Tres capas por modulo**:
   - `domain`: entidades, value objects, maquinas de estado, invariantes y errores. Depende solo de la biblioteca estandar.
   - `application`: casos de uso y puertos (interfaces de entrada y salida). Depende del dominio y de contratos de puertos permitidos; no conoce HTTP, SQL ni Kafka.
   - `adapters`: `adapters/http` (entrada) y `adapters/postgres` (salida). Traducen entre el mundo exterior y los puertos. Los adaptadores de proveedores y simuladores viven en `internal/providers/adapters`.
4. **Regla de dependencias**: las dependencias apuntan siempre hacia dentro (`adapters` -> `application` -> `domain`). Un modulo solo importa de otro su capa de aplicacion o su contrato de puerto, nunca sus adaptadores ni sus tablas.
5. **Comunicacion entre modulos en el mismo proceso**: llamadas a traves de puertos de aplicacion. Cuando una operacion financiera exige atomicidad (por ejemplo, captura y asiento contable), el modulo llamador invoca el contrato del otro modulo dentro de la misma transaccion gestionada por el `UnitOfWork`.
6. **Verificacion automatica**: `tests/architecture/hexagonal_test.go` analiza los imports de `internal/*/domain` e `internal/*/application` y falla si dependen de adaptadores o de tecnologia.

## Consecuencias

- Positivas: dominio probable y rapido; sustitucion de adaptadores sin tocar reglas; transacciones locales mas simples que una saga distribuida; una sola base de datos que operar y respaldar.
- Negativas: hay que vigilar la frontera entre modulos (revisada por pruebas de arquitectura y revision humana); escalar un modulo obliga a escalar el proceso completo hasta que exista evidencia para extraerlo; las llamadas entre modulos comparten transaccion y acoplam el despliegue.
- Neutrales: el repositorio mantiene una estructura unica; no se descarta extraer un modulo en el futuro, pero solo con un ADR basado en mediciones (capacidad `architecture-evolution`).

## Alternativas descartadas

- **Microservicios desde el inicio**: coste operativo, consistencia distribuida y sagas prematuros para un equipo de una persona y un sandbox.
- **Arquitectura en capas clasica (controller -> service -> repository)**: mezcla responsabilidades, no protege el dominio de la infraestructura y dificulta las pruebas sin base de datos.
- **Clean Architecture con capas renombradas**: equivalente en intencion; se elige hexagonal por la terminologia de puertos y adaptadores y por su encaje con la especificacion maestra.
- **ORM o framework full-stack**: la integridad financiera se beneficia de SQL explicito y migraciones versionadas.
