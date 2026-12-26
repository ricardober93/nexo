---
name: "chaos-engineering"
description: "Experimentos reproducibles de inyeccion de fallos"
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
last_implementation_at: "2026-12-26T20:53:06Z"
---

# Ingenieria del caos

## Goal

Demostrar con experimentos reproducibles que el sistema conserva las invariantes financieras ante timeouts despues de efecto, caida del broker, reinicio de workers, duplicacion, latencia y desorden, midiendo y documentando el tiempo de recuperacion.

## Decisions

- Arquitectura hexagonal: los experimentos viven en `tests/chaos` como adaptadores de prueba sobre la API HTTP, los simuladores y Kafka; no modifican el dominio ni acceden a tablas internas.
- Toxiproxy se coloca entre la API y los simuladores y entre workers y Kafka, y Testcontainers levanta el entorno; se descartan scripts contra entornos compartidos.
- Cada experimento es una prueba Go con la etiqueta de build `chaos`, con entorno efimero y verificacion de invariantes; se descarta depender de una herramienta externa de caos.
- Los experimentos nunca se ejecutan contra produccion: el arnes exige URLs locales y falla si detecta destinos externos.
- Las invariantes se verifican con la API y sus contratos de solo lectura; se descarta inspeccionar tablas de modulos desde el arnes.
- Los resultados se publican en `docs/benchmarks/chaos/` con fecha, entorno y tiempos de recuperacion; se descartan resultados estimados.
- Out of scope: caos en produccion, inyeccion de fallos en PostgreSQL, pruebas de red entre zonas y Chaos Mesh.

## Phases

### Phase 1: Arnes y experimentos de proveedor y broker

Entrega el arnes de entorno efimero con Toxiproxy, los experimentos de timeout despues de efecto, caida de Kafka y reinicio de workers, y la verificacion comun de invariantes financieras.

**Contracts**

```go
// tests/chaos/harness/harness.go
type Env struct { APIURL string; Providers map[string]string; ToxiproxyURL string; KafkaBroker string; DBURL string }
type Options struct { AllowExternal bool }
func Start(t *testing.T, opts Options) *Env
func (e *Env) CutProviderResponse(provider string, latency time.Duration)
func (e *Env) StopKafka(t *testing.T)
func (e *Env) StartKafka(t *testing.T)
func (e *Env) RestartWorker(t *testing.T, name string)
func (e *Env) AssertFinancialInvariants(t *testing.T) InvariantReport

// Invariantes: sin cobros duplicados, asientos balanceados, sin pago confirmado sin asiento,
// estados coherentes con las referencias externas

// tests/chaos/provider_timeout_test.go: TestTimeoutAfterAuthorizeEffect, TestTimeoutAfterCaptureEffect
// tests/chaos/broker_down_test.go: TestKafkaDownNoEventLoss, TestWebhookWorkerRestart
// Comando: go test -tags=chaos ./tests/chaos/...
```

**Tests**

- Los experimentos de esta fase son las propias pruebas: un timeout tras la autorizacion deja UNKNOWN, la recuperacion lo pasa a AUTHORIZED y existe una sola autorizacion externa; un timeout tras la captura produce un solo asiento; con Kafka detenido no se pierden eventos y los consumidores procesan una sola vez al volver; un worker de webhooks reiniciado completa la entrega sin duplicar el evento; el arnes rechaza cualquier destino externo.

- [x] Implementar el arnes `tests/chaos/harness` con Testcontainers, Toxiproxy, simuladores, Kafka y verificacion de invariantes por API.
- [x] Implementar los experimentos de timeout tras autorizacion y tras captura con medicion del tiempo de recuperacion.
- [x] Implementar los experimentos de Kafka detenido y reinicio del worker de webhooks.
- [x] Anadir la comprobacion de destinos locales que falla si el arnes apunta a una direccion externa.
- [x] Escribir el comando y la documentacion para ejecutar los experimentos en local y en CI.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Duplicacion, latencia, desorden y reportes

Entrega los experimentos de mensajes duplicados, latencia superior al deadline y eventos desordenados, y la generacion de reportes reproducibles con entorno y tiempos.

**Contracts**

```go
// tests/chaos/message_faults_test.go: TestDuplicateEvents, TestHighLatencyExceedsDeadline, TestOutOfOrderEvents

// tests/chaos/report.go
type Report struct {
    Experiment string; InjectedFault string; Invariants InvariantReport
    DetectionTime, RecoveryTime time.Duration
    Environment string; Date time.Time; Reproduced bool
}
func (r Report) WriteMarkdown(w io.Writer) error

// docs/benchmarks/chaos/README.md: resultados reales, entorno, limitaciones y experimentos no reproducidos
```

**Tests**

- `tests/chaos/message_faults_test.go`: cada evento duplicado tres veces produce un solo efecto; una latencia superior al deadline termina en resultado incierto y no en exito; eventos de un mismo pago entregados en orden invertido convergen al estado correcto sin asientos duplicados; el reporte incluye entorno, fecha, invariantes y tiempos, y marca los experimentos no reproducidos sin afirmar resultados.

- [ ] Implementar los experimentos de duplicacion de eventos, latencia superior al deadline y eventos desordenados.
- [ ] Implementar la generacion del reporte Markdown con entorno, fecha, invariantes y tiempos de deteccion y recuperacion.
- [ ] Publicar los resultados reales y limitaciones en `docs/benchmarks/chaos/README.md`.
- [ ] Escribir las pruebas de los experimentos y del generador de reportes.
- [ ] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

## Next step

Implementar la Fase 2: experimentos de duplicacion de eventos, latencia superior al deadline y eventos desordenados, generador de reportes Markdown y publicacion de resultados reales en `docs/benchmarks/chaos/README.md`.

Rompemos todo a proposito y el dinero sigue cuadrando. 🐢 💨
