---
name: "performance-engineering"
description: "Benchmarks, carga k6 y profiling con evidencia reproducible"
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
last_implementation_at: "2026-12-26T21:37:27Z"
---

# Ingenieria de rendimiento

## Goal

Medir de forma reproducible el rendimiento con k6 y benchmarks de Go: linea base, carga sostenida de 60 minutos y estres, perfilando CPU, memoria, GC, conexiones SQL y lag del outbox, y verificando invariantes financieras bajo carga. Al terminar, cada numero publicado tiene hardware, configuracion y fecha.

## Decisions

- Arquitectura hexagonal: las pruebas de carga atacan solo la API HTTP publica y los puertos externos; no llaman a funciones internas ni a la base de datos directamente.
- k6 para carga HTTP, `go test -bench` y `pprof` para componentes criticos, y Prometheus y Grafana para recursos; se descartan herramientas no reproducibles.
- Entorno de referencia documentado (hardware, Docker, versiones y configuracion) y resultados reales por ejecucion; se descartan numeros estimados o de otro equipo.
- Escenarios separados de linea base, sostenida de 60 minutos y estres, con latencia interna y externa medidas por separado; se descarta un unico numero de latencia.
- Las invariantes se verifican al final de cada prueba con las mismas comprobaciones que caos; se descarta publicar una prueba con invariantes violadas.
- Los objetivos de laboratorio (500 solicitudes por segundo, p95 interno menor a 200 ms, 60 minutos, 90% de cobertura de dominio) se etiquetan como objetivos hasta que una ejecucion real los alcance; se descartan afirmaciones sin evidencia.
- Out of scope: optimizacion sin perfil, pruebas contra proveedores reales y comparaciones entre lenguajes.

## Phases

### Phase 1: Arnes de carga, linea base y verificacion de invariantes

Entrega los scripts k6 de linea base, los benchmarks de Go de los componentes criticos, el script reproducible de ejecucion y la verificacion de invariantes financieras al terminar la prueba.

**Contracts**

```ts
// tests/performance/k6/lib/client.ts
export function createPayment(baseUrl: string, token: string, payload: CreatePaymentPayload): Response
export function authorizePayment(baseUrl: string, token: string, id: string, idempotencyKey: string): Response
export function capturePayment(baseUrl: string, token: string, id: string, idempotencyKey: string): Response

// tests/performance/k6/scenarios/baseline.js
//   opciones: VUs, duration, thresholds de http_req_failed y percentiles
//   mide respuestas 200, 202 y 409 y el tiempo hasta estado definitivo
// tests/performance/invariants_test.go: verifica duplicados, asientos y pagos confirmados sin asiento
// scripts/bench.sh <scenario>: levanta Compose, ejecuta k6, recoge metricas de Prometheus y escribe el reporte
```

**Tests**

- `go test -bench=. ./internal/payments/domain ./internal/payments/application ./internal/ledger/domain`: benchmarks de validacion de dinero, transiciones, reserva de reembolso y asiento.
- `tests/performance/invariants_test.go`: tras una ejecucion de carga se verifican duplicados, asientos balanceados y pagos confirmados sin asiento; una violacion hace fallar la prueba.
- `scripts/bench.sh baseline`: genera un reporte con throughput, p50, p95, p99, errores, hardware, configuracion y fecha.

- [x] Implementar la libreria de cliente k6 y el escenario `baseline.js` con umbrales de error y percentiles.
- [x] Implementar los benchmarks de Go de dominio de pagos, casos de uso criticos y ledger.
- [x] Implementar `scripts/bench.sh` con levantamiento de Compose, ejecucion de k6, recogida de metricas y generacion del reporte.
- [x] Implementar la verificacion de invariantes financieras al finalizar la carga reutilizando las comprobaciones de `tests/chaos/harness`.
- [x] Documentar la metodologia y el entorno de referencia en `docs/benchmarks/README.md`.
- [x] Escribir las pruebas del generador de reportes y de la verificacion de invariantes.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Carga sostenida, estres, profiling y reportes comparativos

Entrega los escenarios de 60 minutos y estres, la recoleccion de perfiles de CPU, memoria y goroutines, y reportes comparativos antes y despues de optimizaciones con resultados reales.

**Contracts**

```ts
// tests/performance/k6/scenarios/sustained.js: 60 minutos con VUs constantes y recogida continua
// tests/performance/k6/scenarios/stress.js: rampa creciente hasta superar la capacidad y documentar degradacion

// scripts/profile.sh: captura /debug/pprof (solo en perfil local) de CPU, heap y goroutines
// Metricas a reportar: throughput, p50/p95/p99 interno y externo, errores, CPU, RAM, GC,
// conexiones SQL, outbox lag y tasa de finalizacion asincrona

// docs/benchmarks/README.md: resultados reales de linea base, sostenida y estres,
// comparaciones antes y despues de cada optimizacion y limitaciones
```

**Tests**

- `scripts/bench.sh sustained --minutes 60` y `scripts/bench.sh stress`: generan reportes con la ventana completa, el punto de degradacion, la tasa de finalizacion asincrona y la verificacion de invariantes; `scripts/profile.sh` produce perfiles legibles con `go tool pprof`.
- `tests/performance/report_test.go`: el reporte etiqueta los objetivos de laboratorio como objetivos y exige hardware, version, configuracion y fecha; una prueba con invariantes violadas no se publica como exitosa.

- [ ] Implementar los escenarios k6 `sustained.js` de 60 minutos y `stress.js` con rampa y registro del punto de degradacion.
- [ ] Implementar `scripts/profile.sh` y la recoleccion de CPU, memoria, GC, conexiones SQL y lag del outbox durante la carga.
- [ ] Implementar la comparacion antes y despues de optimizaciones en el generador de reportes.
- [ ] Documentar en `docs/benchmarks/README.md` los resultados reales de los tres escenarios y las optimizaciones aplicadas.
- [ ] Escribir las pruebas del reporte honesto y de la verificacion de invariantes bajo estres.
- [ ] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

## Next step

Implementar la Fase 2: escenarios `sustained.js` y `stress.js`, `scripts/profile.sh`, comparacion antes y despues de optimizaciones y publicacion de resultados reales y limitaciones en `docs/benchmarks/README.md`.

Medir primero, optimizar despues y publicar solo lo que de verdad corrio. 🐢 💨
