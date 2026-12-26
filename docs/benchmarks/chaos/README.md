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

## Limitaciones

- La inyeccion de red se limita a los proxies de Toxiproxy entre la API y los simuladores y entre los workers y Kafka; no se inyectan fallos en PostgreSQL.
- Los resultados de tiempos de recuperacion corresponden al entorno local o al runner de CI donde se ejecuta cada prueba; no se publican como metricas de produccion.
