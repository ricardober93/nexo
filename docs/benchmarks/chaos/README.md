# Experimentos de caos

Experimentos reproducibles de inyeccion de fallos para Nexo. Cada experimento levanta un entorno efimero y local con Testcontainers (PostgreSQL, Kafka y Toxiproxy), ejecuta el simulador de proveedores, la API y el worker reales, y verifica las invariantes financieras a traves de la API publica y de los extractos de los simuladores.

## Requisitos

- Go 1.27 o superior.
- Docker accesible por el cliente de Testcontainers.
- Imagenes `postgres:17-alpine`, `confluentinc/confluent-local:7.5.0`, `ghcr.io/shopify/toxiproxy:2.9.0` y `testcontainers/ryuk:0.14.0`.

No se ejecuta ningun experimento contra produccion: el arnes rechaza destinos que no sean locales (loopback, redes privadas, alias de Docker o nombres de contenedor) salvo que se habilite `Options.AllowExternal` de forma explicita.

## Ejecucion local

```bash
go test -tags=chaos ./tests/chaos/... -count=1 -v
```

Si Docker corre en Colima:

```bash
DOCKER_HOST="unix:///Users/<usuario>/.colima/default/docker.sock" \
TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE="/var/run/docker.sock" \
go test -tags=chaos ./tests/chaos/... -count=1 -v
```

Para ejecutar un solo experimento:

```bash
go test -tags=chaos ./tests/chaos -run TestTimeoutAfterAuthorizeEffect -count=1 -v
```

## Experimentos

| Experimento | Fallo inyectado | Verificacion |
| --- | --- | --- |
| `TestTimeoutAfterAuthorizeEffect` | Toxiproxy retrasa la respuesta de `AUTHORIZE` mas que el deadline de la API | El pago queda `UNKNOWN`, la recuperacion lo pasa a `AUTHORIZED` y existe una sola autorizacion externa |
| `TestTimeoutAfterCaptureEffect` | Toxiproxy retrasa la respuesta de `CAPTURE` mas que el deadline | El pago queda `UNKNOWN`, la conciliacion lo resuelve a `CAPTURED` y existe un solo asiento de captura |
| `TestKafkaDownNoEventLoss` | Se deshabilita el proxy Toxiproxy entre workers y Kafka | Los eventos confirmados se publican al volver Kafka y los consumidores los procesan una sola vez |
| `TestWebhookWorkerRestart` | El worker se detiene y arranca durante una entrega fallida | La entrega se completa sin duplicar el evento |

Cada experimento registra en la salida de `go test -v` el tiempo de deteccion y el tiempo de recuperacion medidos, y falla si la verificacion de invariantes financieras detecta cobros duplicados, asientos desbalanceados, pagos confirmados sin asiento o referencias externas incoherentes. En caso de violacion se guarda el reporte JSON como evidencia en el directorio temporal de la prueba.

## Integracion continua

El workflow `.github/workflows/ci.yml` ejecuta la misma suite con `go test -tags=chaos ./tests/chaos/... -count=1 -timeout 20m`. En Linux el arnes agrega `host.docker.internal:host-gateway` al contenedor de Toxiproxy para que pueda alcanzar los simuladores y Kafka en el host.

## Resultados reales

Ejecucion del `2026-12-26` con `go test -tags=chaos ./tests/chaos/... -count=1 -v -timeout 15m` (380s en total para los siete experimentos):

- Hardware: Apple M1 Pro, 10 CPUs, 16 GB de RAM, macOS 27.2.1 (Darwin arm64).
- Software: Go 1.27.5, Docker Server 29.5.2 (Colima), PostgreSQL 17-alpine, Confluent Kafka 7.5.0, Toxiproxy 2.9.0.
- Configuracion del arnes: deadline de proveedor de 400ms, un intento de proveedor, worker con relay de outbox, recuperacion y conciliacion cada 100ms, Toxiproxy delante de los simuladores y del broker Kafka.

| Experimento | Fallo inyectado | Deteccion | Recuperacion | Invariantes | Resultado |
| --- | --- | --- | --- | --- | --- |
| `TestTimeoutAfterAuthorizeEffect` | Respuesta de `AUTHORIZE` retrasada 1500ms en Toxiproxy con deadline de 400ms | 459ms | 72ms | Cumplidas (pagos=1, asientos=0, operaciones externas=1) | Exitoso |
| `TestTimeoutAfterCaptureEffect` | Respuesta de `CAPTURE` retrasada 1500ms en Toxiproxy con deadline de 400ms | 425ms | 141ms | Cumplidas (pagos=1, asientos=1, operaciones externas=2) | Exitoso |
| `TestKafkaDownNoEventLoss` | Proxy Toxiproxy de Kafka deshabilitado durante la captura de dos pagos | No observable por API (0s en el reporte) | 5.132s | Cumplidas (pagos=2, asientos=2, operaciones externas=4) | Exitoso |
| `TestWebhookWorkerRestart` | Worker de webhooks detenido y reiniciado mientras la primera entrega fallaba | 5.235s | 613ms | Cumplidas (pagos=1, asientos=1, operaciones externas=2) | Exitoso |
| `TestDuplicateEvents` | Evento `payment.captured.v1` publicado tres veces en Kafka | 1.042s (ventana de observacion) | 0s (sin degradacion) | Cumplidas (pagos=1, asientos=1, operaciones externas=2) | Exitoso |
| `TestHighLatencyExceedsDeadline` | Latencia de 2500ms en la respuesta de `AUTHORIZE` con deadline de 400ms | 461ms | 133ms | Cumplidas (pagos=1, asientos=0, operaciones externas=1) | Exitoso |
| `TestOutOfOrderEvents` | Eventos sinteticos de captura y autorizacion del mismo pago entregados en orden invertido | 374ms (hasta convergencia observable) | 0s (sin degradacion) | Cumplidas (pagos=1, asientos=1, operaciones externas=2) | Exitoso |

La recuperacion se mide desde que se retira el fallo (o se reactiva Kafka) hasta que el estado o la entrega esperados son observables por la API. En los experimentos sin degradacion de disponibilidad la recuperacion es 0s y la deteccion corresponde a la ventana en la que se comprueba que no aparecen efectos duplicados. `TestKafkaDownNoEventLoss` no expone un instante de deteccion por API, por lo que se reporta 0s y solo se mide la recuperacion.

Todos los experimentos de esta ejecucion reprodujeron el fallo inyectado; no hubo experimentos no reproducidos.

## Limitaciones

- La inyeccion de red se limita a los proxies de Toxiproxy entre la API y los simuladores y entre los workers y Kafka; no se inyectan fallos en PostgreSQL.
- El estado interno de la proyeccion de pagos no esta expuesto por la API; `TestOutOfOrderEvents` verifica la convergencia observable (estado del pago, un solo asiento de captura y una sola entrega por evento) mientras el worker procesa los eventos desordenados.
- Los resultados de tiempos de recuperacion corresponden al entorno local o al runner de CI donde se ejecuta cada prueba; no se publican como metricas de produccion.
