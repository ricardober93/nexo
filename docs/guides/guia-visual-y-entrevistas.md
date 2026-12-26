# Nexo en diagramas y preguntas de entrevista

Guia visual para entender como funciona Nexo de punta a punta y preparar respuestas de entrevista tecnicas. Nexo es un motor de orquestacion de pagos **simulados** para portafolio: no procesa dinero real, no almacena PAN ni CVV y no debe presentarse como apto para produccion financiera ni conforme a PCI DSS.

## 1. Vista de 30 segundos

```text
Cliente (SDK / dashboard / curl)
        |
        v
API HTTP (Chi) -> auth JWT/API key -> tenant + RBAC + rate limit
        |
        v
Casos de uso por modulo (payments, ledger, providers, routing, risk, reconciliation, webhooks, identity)
        |
        +--> PostgreSQL (fuente de verdad: pagos, ledger, outbox, inbox, auditoria, RLS por tenant)
        |
        +--> Simuladores de proveedores (alpha-pay, beta-pay, gamma-pay)
        |
        +--> Worker: recuperacion, conciliacion, relay outbox -> Kafka, consumidores inbox, dispatcher webhooks
```

**Frase para entrevista:** "Nexo es un monolito modular en Go con arquitectura hexagonal, PostgreSQL como fuente de verdad, outbox transaccional hacia Kafka y workers idempotentes para recuperacion, conciliacion y webhooks; todo el dinero se maneja en unidades menores `int64` y cada tenant se aisla por aplicacion y RLS."

## 2. Arquitectura general

```mermaid
flowchart LR
    subgraph Clientes
        SDK[SDK TypeScript]
        DASH[Dashboard React]
        CURL[curl / API key]
        WH[Comercio receptor de webhooks]
    end

    subgraph API["cmd/api (composition root)"]
        MW[Middlewares: auth, tenant, RBAC, rate limit, tracing, redaccion]
        HTTP[Handlers HTTP /v1 + OpenAPI]
        APP[Casos de uso y puertos]
        DOM[Dominio puro]
    end

    subgraph Worker["cmd/worker (composition root)"]
        REC[RecoveryService]
        RECON[ReconciliationService]
        RELAY[Outbox relay]
        INBOX[Kafka runners + inbox deduplicado]
        WD[Webhook dispatcher]
    end

    subgraph Datos
        PG[(PostgreSQL 17)]
        KAFKA[(Kafka)]
    end

    subgraph Externos
        SIM[Simuladores alpha-pay / beta-pay / gamma-pay]
        PROM[Prometheus / Grafana / Loki / Tempo]
    end

    SDK --> MW
    DASH --> MW
    CURL --> MW
    WH -. webhooks firmados .- WD
    MW --> HTTP --> APP --> DOM
    APP --> PG
    APP --> SIM
    APP --> PG
    Worker --> PG
    REC --> SIM
    RECON --> SIM
    RELAY --> PG
    RELAY --> KAFKA
    KAFKA --> INBOX
    INBOX --> PG
    WD --> PG
    WD --> WH
    API --> PROM
    Worker --> PROM
```

### Modulos y responsabilidades

| Modulo | Responsabilidad | Tablas propias (prefijo) |
| --- | --- | --- |
| `payments` | Pagos, intentos, operaciones de proveedor, idempotencia, reembolsos, timeline | `payments_*` |
| `ledger` | Libro mayor de partida doble inmutable, cuentas, asientos, comisiones | `ledger_*` |
| `providers` | Puerto de proveedor, stub local, cliente HTTP, simulador | `provider_simulator_*` |
| `routing` | Politicas y decision de ruteo por salud/capacidades/costos | `routing_*` |
| `risk` | Politicas versionadas, reglas deterministas, revision manual | `risk_*` |
| `reconciliation` | Runs de conciliacion, discrepancias y resolucion con evidencia | `reconciliation_*` |
| `webhooks` | Endpoints, secretos cifrados, entregas, firma HMAC, reintentos y replay | `webhooks_*` |
| `identity` | JWT/JWKS, API keys argon2id, RBAC, auditoria | `identity_*` |
| `platform` | Config, HTTP, problem details, rate limit, outbox, inbox, resiliencia, observabilidad | `platform_*` |

## 3. Arquitectura hexagonal por modulo

```mermaid
flowchart TB
    subgraph Infra["Adaptadores (entrada/salida)"]
        H[adapters/http]
        P[adapters/postgres]
        K[adapters/kafka u otros]
    end
    subgraph Core["Modulo"]
        A[application: casos de uso + puertos]
        D[domain: entidades, value objects, estados, invariantes]
    end
    H --> A
    P --> A
    K --> A
    A --> D
    D --> STD[Biblioteca estandar]
```

Regla de dependencias: `adapters -> application -> domain`. El dominio no importa HTTP, SQL, Kafka ni otros modulos. `tests/architecture/hexagonal_test.go` analiza los imports de `internal/*/domain` e `internal/*/application` y falla CI si se rompe la regla.

Cada modulo es dueno de sus tablas; la comunicacion entre modulos usa contratos de aplicacion. Cuando una operacion financiera exige atomicidad (captura + asiento contable, reembolso + asiento + evento), se ejecuta dentro de la misma transaccion de PostgreSQL gestionada por el `UnitOfWork`.

## 4. Flujo principal de un pago

```mermaid
sequenceDiagram
    autonumber
    participant C as Cliente/SDK
    participant API as API /v1
    participant PAY as payments
    participant RISK as risk
    participant ROUT as routing
    participant PROV as proveedor simulado
    participant LED as ledger
    participant PG as PostgreSQL
    participant OUT as outbox
    participant K as Kafka
    participant W as worker
    participant WH as webhook comercio

    C->>API: POST /v1/payments (Idempotency-Key)
    API->>PAY: CreatePayment + hash canonico
    PAY->>PG: pago CREATED + registro idempotencia
    API-->>C: 201 Created

    C->>API: POST /v1/payments/{id}/authorize (Idempotency-Key)
    API->>PAY: AuthorizePayment
    PAY->>RISK: evaluar politicas
    alt riesgo DENY
        PAY->>PG: pago FAILED
        API-->>C: 200/202 con estado final
    else riesgo REVIEW
        PAY->>PG: pago CREATED + revision abierta
        API-->>C: 202 Accepted
    else riesgo ALLOW
        PAY->>ROUT: elegir proveedor
        PAY->>PROV: AUTHORIZE (clave estable del intento)
        PROV-->>PAY: SUCCEEDED
        PAY->>PG: pago AUTHORIZED + intento + operacion + outbox payment.authorized.v1
        API-->>C: 200 Authorized
    end

    C->>API: POST /v1/payments/{id}/capture
    API->>PAY: CapturePayment
    PAY->>PROV: CAPTURE (misma clave del intento)
    PROV-->>PAY: SUCCEEDED
    PAY->>PG: transaccion atomica: CAPTURED + asiento ledger + outbox payment.captured.v1
    API-->>C: 200 Captured

    W->>PG: relay outbox
    W->>K: publicar payment.captured.v1
    K->>W: inbox deduplicado (payment-projection, webhook-dispatcher)
    W->>PG: entrega webhook PENDING
    W->>WH: POST firmado HMAC-SHA256
    WH-->>W: 2xx
    W->>PG: entrega DELIVERED
```

### Estados de un pago

```mermaid
stateDiagram-v2
    [*] --> CREATED
    CREATED --> PROCESSING: authorize/capture/cancel inician intento
    CREATED --> FAILED: authorize rechazado/fallido definitivo
    CREATED --> CANCELED: cancel antes de autorizar
    CREATED --> CREATED: riesgo REVIEW
    PROCESSING --> AUTHORIZED: autorizacion exitosa
    PROCESSING --> CAPTURED: captura exitosa
    PROCESSING --> FAILED: fallo definitivo
    PROCESSING --> UNKNOWN: timeout o respuesta incierta
    AUTHORIZED --> PROCESSING: capture/cancel
    AUTHORIZED --> CAPTURED: captura exitosa
    AUTHORIZED --> CANCELED: cancelacion exitosa
    UNKNOWN --> AUTHORIZED: evidencia AUTHORIZED
    UNKNOWN --> CAPTURED: evidencia CAPTURED
    UNKNOWN --> FAILED: evidencia FAILED
    CAPTURED --> PARTIALLY_REFUNDED: reembolso parcial
    CAPTURED --> REFUNDED: reembolso total
    PARTIALLY_REFUNDED --> PARTIALLY_REFUNDED: otro reembolso parcial
    PARTIALLY_REFUNDED --> REFUNDED: completa el total
```

`UNKNOWN` no significa fallo: significa que el proveedor pudo haber procesado la operacion y Nexo no tiene confirmacion fiable. Mientras dure, la API bloquea capturas, cancelaciones y nuevas autorizaciones para evitar un segundo cobro; el worker de recuperacion consulta al proveedor con la misma clave y la conciliacion puede resolver con evidencia.

## 5. Idempotencia

```mermaid
flowchart TD
    A[POST con Idempotency-Key] --> B{Existe clave para tenant + operacion?}
    B -- No --> C[Calcular hash canonico del payload]
    C --> D[Crear registro idempotencia + ejecutar operacion en la misma transaccion]
    D --> E[Responder y guardar respuesta]
    B -- Si --> F{Hash coincide?}
    F -- No --> G[409 IDEMPOTENCY_KEY_REUSED]
    F -- Si --> H{Operacion termino?}
    H -- Si --> I[Replay de la respuesta original]
    H -- No --> J[202 Accepted con el recurso en curso]
```

- La clave es unica por tenant y operacion; no se comparte entre tenants.
- Mismo payload -> misma respuesta sin crear otro pago, intento o reembolso.
- Payload distinto con la misma clave -> `409 IDEMPOTENCY_KEY_REUSED`.
- En proveedor se usa una clave estable por intento para que un reintento no cobre dos veces.
- `CanonicalPayloadHash` ordena claves JSON y preserva enteros grandes; tiene fast-path tipado para los payloads de creacion, autorizacion y reembolso.

## 6. Libro mayor de partida doble

Cuentas: `PROVIDER_CLEARING` (debito normal), `MERCHANT_PAYABLE` (credito normal) y `PLATFORM_FEE_REVENUE` (credito normal). Los asientos y postings son inmutables; una correccion se hace con asiento de reversion que referencia al original.

Ejemplo de captura de 10,000 unidades menores (100.00 EUR) con comision de 300 bps (3%):

| Cuenta | Direccion | Importe |
| --- | --- | --- |
| `PROVIDER_CLEARING` | DEBIT | 10,000 |
| `MERCHANT_PAYABLE` | CREDIT | 9,700 |
| `PLATFORM_FEE_REVENUE` | CREDIT | 300 |

```mermaid
flowchart LR
    subgraph Captura["Captura 100.00 EUR (comision 3%)"]
        D1[Debito clearing proveedor 100.00] --> C1[Credito pasivo comercio 97.00]
        D1 --> C2[Credito comision plataforma 3.00]
    end
    subgraph Reembolso["Reembolso total"]
        D2[Debito pasivo comercio 97.00] --> C3[Credito clearing proveedor 100.00]
        D3[Debito comision plataforma 3.00] --> C3
    end
```

La captura, su asiento y el evento `payment.captured.v1` se confirman en la misma transaccion. El reembolso reserva el importe de forma atomica antes de llamar al proveedor, conserva la reserva si el resultado es `UNKNOWN`, liquida con asiento compensatorio y evento en la misma transaccion, y revierte la comision en proporcion al importe reembolsado (ajustando el resto en el ultimo reembolso).

## 7. Eventos, outbox, Kafka y webhooks

```mermaid
flowchart LR
    TX[Transaccion de negocio] --> TBL[(platform_outbox)]
    TBL --> RELAY[Outbox relay con reintentos]
    RELAY --> K[(Kafka topics payment.*.v1)]
    K --> PROJ[payment-projection + inbox]
    K --> DISP[webhook-dispatcher + inbox]
    DISP --> DEL[(webhook_deliveries)]
    DEL --> SEND[Dispatcher HTTP con backoff]
    SEND -->|2xx| OK[DELIVERED]
    SEND -->|fallo| RETRY[Reintento]
    RETRY -->|agota intentos| DEAD[DEAD + replay auditado]
    K --> DLQ[nexo.dlq.v1]
```

- Eventos: `payment.authorized.v1`, `payment.captured.v1`, `payment.failed.v1`, `payment.canceled.v1`, `payment.partially_refunded.v1`, `payment.refunded.v1`.
- El evento se escribe en `platform_outbox` dentro de la misma transaccion que cambia el pago: si la transaccion falla, no hay evento; si se confirma, el evento no se pierde aunque Kafka este caido.
- Los consumidores deduplican por `event_id` con inbox; Kafka no define saldos, PostgreSQL es la fuente de verdad.
- Webhooks: `Nexo-Event-Id`, `Nexo-Event-Type`, `Nexo-Timestamp`, `Nexo-Signature` (`t=...,v1=HMAC-SHA256`), tolerancia de timestamp, secreto cifrado con AES-GCM, validacion SSRF, reintentos con backoff, estado `DEAD` y replay conservando el evento original.

## 8. Resiliencia, recuperacion y conciliacion

```mermaid
flowchart TD
    REQ[Llamada a proveedor] --> DEADLINE{Deadline agotado o error de red?}
    DEADLINE -- No --> RESP[Respuesta definitiva: exito o fallo]
    DEADLINE -- Si --> UNK[Pago/operacion UNKNOWN]
    UNK --> BLOCK[Bloquear operaciones incompatibles]
    UNK --> REC[Worker: GetStatus al mismo proveedor con misma clave]
    UNK --> RECON[Conciliacion: comparar operaciones internas vs extracto]
    REC --> EVI[Evidencia: aplicar estado sin duplicar intento/asiento]
    RECON --> EVI
    EVI --> DONE[Pago resuelto y evento en outbox]
```

- Circuit breaker, bulkhead, deadlines, reintentos con backoff y jitter por proveedor; failover solo con ausencia de efecto confirmada.
- Recuperacion periodica de pagos `PROCESSING`/`UNKNOWN` y de reembolsos pendientes; la misma clave de idempotencia evita duplicados.
- Conciliacion por lotes con runs, discrepancias, resolucion manual auditada y evidencia (`REFUND_SETTLED`/`REFUND_FAILED`).
- Riesgo: reglas deterministas versionadas, decision `ALLOW`/`REVIEW`/`DENY` con explicacion persistida; `REVIEW` deja el pago en `CREATED` con revision manual.
- Ruteo: politicas y salud de proveedores para elegir proveedor con capacidades compatibles.

## 9. Seguridad y multi-tenancy

```mermaid
flowchart LR
    R[Request] --> AUTH{Authorization Bearer o X-API-Key?}
    AUTH --> JWT[JWT OIDC/JWKS: firma, iss, aud, exp]
    AUTH --> KEY[API key: hash argon2id, prefijo, revocacion]
    JWT --> PRIN[Principal con tenant, roles, scopes]
    KEY --> PRIN
    PRIN --> TEN[Tenant derivado del principal]
    TEN --> RBAC[RBAC / scopes]
    RBAC --> RL[Rate limit token bucket por tenant/API key]
    RL --> H[Handler]
    H --> TX[WithinTenantTx: SET LOCAL app.tenant_id]
    TX --> PG[(PostgreSQL con RLS)]
```

- Un `tenant_id` distinto en cuerpo o query se rechaza con `400`; recursos de otro tenant responden `404`.
- RLS en tablas con datos de tenant y `SET LOCAL app.tenant_id` por transaccion; filtro obligatorio por `tenant_id` en consultas.
- API keys solo como hash argon2id; secreto mostrado una vez; revocacion y auditoria.
- Rate limit por tenant/API key con `429`, `Retry-After`, `X-RateLimit-Limit` y `X-RateLimit-Remaining`.
- Logs y errores redactan `Authorization`, `X-API-Key`, JWT y secretos `nexo_sk_...`; no se registran PAN/CVV porque no existen en el sistema.
- Webhooks con validacion HTTPS, bloqueo de rangos privados/metadatos y sin redirecciones (SSRF); firma HMAC con timestamp y comparacion en tiempo constante.

## 10. Observabilidad y SLO

```mermaid
flowchart LR
    API[API + worker] --> MET[/metrics Prometheus/]
    API --> TR[OpenTelemetry traces]
    API --> LOG[Logs JSON con trace_id/span_id]
    MET --> PROM[Prometheus + reglas]
    TR --> TEMPO[Tempo]
    LOG --> LOKI[Loki]
    PROM --> GRAF[Grafana dashboards + alertas]
    TEMPO --> GRAF
    LOKI --> GRAF
    GRAF --> RB[docs/runbooks/*.md]
```

- Metricas RED, latencia interna vs externa, outbox lag/pendientes, circuit breakers, bulkheads, pagos `UNKNOWN`, conciliacion, proceso (CPU/RAM/GC/goroutines) y conexiones SQL.
- SLOs en `docs/architecture/slo.md`: disponibilidad API 99.5%, p95 interno del ledger <= 250 ms, autorizaciones exitosas 98%, lag de outbox < 60 s; alertas versionadas y runbooks en `docs/runbooks/`.
- Sin etiquetas de alta cardinalidad (`payment_id`, `tenant_id`, `merchant_id`) en metricas.

## 11. Calidad: como se prueba

```mermaid
flowchart TB
    UNIT[Pruebas unitarias de dominio y aplicacion] --> ARCH[Pruebas de arquitectura hexagonal]
    ARCH --> CONTRACT[Contrato OpenAPI + SDK TypeScript]
    CONTRACT --> INT[Integracion con Testcontainers: PostgreSQL + Kafka + simuladores]
    INT --> CHAOS[Caos: 7 experimentos con Toxiproxy]
    CHAOS --> PERF[Performance: k6 baseline/sustained/stress + benchmarks Go + pprof]
    PERF --> E2E[Dashboard E2E con Playwright]
    E2E --> GATES[make verify: gofmt, vet, test-race, lint, govulncheck]
```

Evidencia real publicada en el repo:

- `make verify`: formato, `go vet`, `go test -race`, `golangci-lint` y `govulncheck` en verde.
- 17 specs OpenSpec sincronizadas y validadas con `openspec validate --specs --strict`.
- Caos: 7 experimentos reales en ~380 s, todos con invariantes financieras cumplidas; por ejemplo timeout tras captura se resuelve a `CAPTURED` con un solo asiento y Kafka caido recupera eventos en 5.132 s.
- Performance: linea base 18.4 req/s (2 VUs, pausa 0.5 s, 56 pagos), sostenida 60 min con 3,436 iteraciones y 4.77 req/s, estres hasta 30 VUs con 564.21 req/s y 0 errores HTTP pero backlog de outbox de 16,432 eventos; optimizacion del hash canonico de 3084 a 420.4 ns/op y de 42 a 3 allocs/op.

## 12. Guion de 2 minutos para entrevista

> "Nexo es un motor de pagos simulados en Go organizado como monolito modular con arquitectura hexagonal: cada capacidad como payments, ledger, routing, risk, reconciliation, webhooks e identity tiene dominio puro, casos de uso y adaptadores, y una prueba de arquitectura impide que el dominio dependa de infraestructura. PostgreSQL es la fuente de verdad; el dinero se representa en unidades menores `int64` con moneda ISO 4217 y nunca en `float64`. Las mutaciones financieras exigen `Idempotency-Key`, guardan un hash canonico del payload y usan claves estables hacia el proveedor para que reintentos y timeouts no dupliquen cobros. La captura confirma pago, asiento contable de partida doble y evento de outbox en la misma transaccion; un worker publica a Kafka, consumidores con inbox deduplican y otro worker entrega webhooks firmados. Si una respuesta del proveedor es incierta, el pago queda `UNKNOWN` y se bloquean operaciones incompatibles hasta que recuperacion o conciliacion obtienen evidencia. Todo se aisla por tenant con RBAC y RLS, se observa con Prometheus, trazas y logs correlacionados, y se verifica con pruebas de arquitectura, contrato, integracion, caos y rendimiento; por ejemplo los experimentos de caos confirman que un timeout despues de captura deja un solo asiento."

## 13. Preguntas de entrevista y respuestas sugeridas

### Arquitectura y diseno

**1. ¿Por que monolito modular y no microservicios?**
Porque el equipo es pequeno y el coste operativo de microservicios, sagas y consistencia distribuida no se justifica al inicio. Un solo despliegue con modulos duenos de sus tablas permite transacciones locales para pago + ledger + outbox, pruebas rapidas y una extraccion futura basada en metricas y ADR. Lo verifique con una regla automatica de dependencias hexagonales.

**2. ¿Como aplicas arquitectura hexagonal aqui?**
Cada modulo tiene `domain` (entidades, value objects, estados, invariantes, solo biblioteca estandar), `application` (casos de uso y puertos) y `adapters` (`http`, `postgres`). `cmd/api` y `cmd/worker` son los composition roots. `tests/architecture/hexagonal_test.go` falla si `domain` o `application` importan adaptadores o tecnologia.

**3. ¿Como se comunican los modulos sin leer tablas ajenas?**
Por contratos de aplicacion (interfaces/puertos). Cuando hace falta atomicidad, el modulo llamador invoca el contrato del otro dentro de la misma transaccion gestionada por el `UnitOfWork`; por ejemplo pagos invoca ledger y escribe el outbox en la misma transaccion de captura.

**4. ¿Por que no usas un ORM?**
Porque la integridad financiera se beneficia de SQL explicito, restricciones, indices unicos parciales, triggers de inmutabilidad y migraciones versionadas con Goose/sqlc. Un ORM ocultaria condiciones de concurrencia y bloqueos que aqui son parte del diseno.

**5. ¿Que trade-off aceptaste con el monolito?**
Escalar un modulo obliga a escalar el proceso completo y las llamadas entre modulos comparten despliegue y transaccion. Lo acepto a cambio de simplicidad operativa y consistencia fuerte; documente que cualquier extraccion requiere ADR basado en mediciones.

### Dinero, dominio y ledger

**6. ¿Por que representas el dinero con `int64` en unidades menores?**
Para evitar errores de coma flotante y redondeos inconsistentes. Uso `minor_units int64` + moneda ISO 4217, valido moneda, importe positivo, mismo currency en postings y sumas exactas. `float64` esta prohibido en el dominio financiero.

**7. ¿Como garantizas que un asiento este balanceado?**
El dominio valida que debitos = creditos, direcciones validas, cuentas y moneda consistentes; la base de datos tambien tiene restricciones y los asientos/postings son inmutables por triggers. Cualquier correccion es un asiento de reversion que referencia al original.

**8. ¿Como funciona la comision?**
En captura se calcula con `NEXO_CAPTURE_FEE_BPS` (300 bps = 3% por defecto), fixed minor y overrides por tenant/proveedor; la regla mas especifica gana. El asiento debita clearing del proveedor por el bruto, acredita pasivo del comercio por el neto y acredita comision de la plataforma. En reembolsos se revierte la comision en proporcion al importe y se ajusta el resto en el ultimo reembolso.

**9. ¿Como evitas reembolsos concurrentes que excedan lo capturado?**
Reservo el importe de forma atomica con UPDATE condicional y CHECK antes de llamar al proveedor; la reserva se conserva si el resultado es `UNKNOWN` y el worker la liquida o libera. El dominio tiene estados de reserva y pruebas de concurrencia.

### Idempotencia y concurrencia

**10. ¿Como evitas un doble cobro por reintentos?**
Clave de idempotencia persistida por tenant y operacion, hash canonico del payload, restricciones unicas, respuesta original guardada y replay; hacia el proveedor uso una clave estable por intento. Si el pago queda `UNKNOWN`, bloqueo capturas/cancelaciones/nuevas autorizaciones y recupero consultando estado con la misma clave.

**11. ¿Que pasa si el mismo cliente reintenta con la misma clave pero payload distinto?**
Respondo `409 IDEMPOTENCY_KEY_REUSED`; no ejecuto la operacion. Si la clave existe y el payload coincide, devuelvo la respuesta original; si la operacion sigue en curso, `202 Accepted` con el recurso.

**12. ¿Por que hash canonico y no comparar JSON crudo?**
Porque el mismo objeto puede llegar con distinto orden de claves o espacios. Normalizo claves lexicograficamente, preservo numeros grandes sin convertirlos a float y comparo SHA-256; tengo un fast-path tipado verificado contra el camino generico.

**13. ¿Como manejas concurrencia en pagos?**
Versionado optimista en el pago, restricciones unicas parciales, transiciones de estado en dominio que rechazan operaciones invalidas y transacciones de PostgreSQL. Las operaciones financieras se hacen dentro de transacciones con bloqueo/actualizacion condicional y los duplicados se rechazan en aplicacion y en base de datos.

### Sistemas distribuidos, eventos y resiliencia

**14. ¿Por que outbox transaccional?**
Para resolver la doble escritura entre PostgreSQL y Kafka: el cambio de estado y el evento se confirman en la misma transaccion; si la transaccion falla no hay evento, y si Kafka cae el relay reintenta desde `platform_outbox`. Demostre con caos que al caer Kafka no se pierden eventos y los consumidores los procesan una sola vez.

**15. ¿Como garantizas exactamente una vez?**
No afirmo exactly-once end-to-end; uso at-least-once con consumidores idempotentes: inbox con `event_id` unico, proyeccion idempotente y claves unicas en entregas/ledger. El efecto financiero es exactamente una vez observable.

**16. ¿Que pasa si el proveedor procesa pero la respuesta se pierde por timeout?**
El pago queda `UNKNOWN`, no se marca fallido ni se reintenta con otra clave. El worker consulta estado en el mismo proveedor con la misma clave; si no hay confirmacion, conciliacion compara contra el extracto del proveedor y aplica evidencia. En caos, timeout tras captura termina en un solo asiento y estado `CAPTURED`.

**17. ¿Que patrones de resiliencia usas?**
Deadlines, circuit breaker con half-open probe, bulkhead por proveedor, reintentos con backoff y jitter, failover solo con ausencia de efecto confirmada, rate limit por tenant/API key, goroutines acotadas en workers y shutdown ordenado.

**18. ¿Como funciona la conciliacion?**
Runs por tenant/proveedor/periodo comparan operaciones internas contra el estado de cuenta del simulador, generan discrepancias (faltantes, importes/estados incoherentes, duplicados) y permiten resolucion auditada con evidencia; tambien puede resolver pagos `UNKNOWN` o reembolsos pendientes.

**19. ¿Como se gestionan los webhooks caidos?**
Dispatcher con backoff, estado `DEAD` al agotar intentos, replay auditado conservando el `Nexo-Event-Id`, firma HMAC con timestamp y secreto cifrado AES-GCM; validacion SSRF y sin redirecciones. Un reinicio del worker no duplica la entrega porque el inbox deduplica.

### Seguridad y multi-tenant

**20. ¿Como garantizas aislamiento entre tenants?**
El tenant se deriva siempre del principal autenticado (JWT o API key), nunca del body/query; si viene otro tenant se rechaza con 400, los recursos ajenos dan 404 y todas las consultas filtran por `tenant_id`. Como segunda capa, RLS con `SET LOCAL app.tenant_id` por transaccion en tablas con datos de tenant.

**21. ¿Como autenticas operadores y comercios?**
Operadores con JWT OIDC validado contra JWKS (firma, issuer, audience, expiracion, algoritmos permitidos) y RBAC. Comercios con API keys `nexo_sk_...` almacenadas solo como hash argon2id, con prefijo, revocacion y auditoria; scopes como `ledger:read`.

**22. ¿Cumple Nexo PCI DSS o sirve para produccion financiera?**
No. Es un sandbox de portafolio: no procesa dinero real, no almacena PAN ni CVV y no debe presentarse como conforme a PCI DSS ni apto para produccion financiera. Lo digo explicitamente en README, reportes y documentacion.

**23. ¿Como evitas fugas de secretos en logs?**
Redaccion centralizada de `Authorization`, `X-API-Key`, JWT y secretos `nexo_sk_...`; no se loguean cuerpos sensibles; pruebas de redaccion; API keys solo como hash y secretos de webhook cifrados; escaneo de dependencias con `govulncheck`.

### Observabilidad, SRE y rendimiento

**24. ¿Que observas y como correlacionas?**
Metricas Prometheus RED y de negocio (pagos, ledger, outbox, circuit breakers, `UNKNOWN`, conciliacion, proceso y DB), trazas OpenTelemetry y logs JSON con `trace_id`/`span_id`; Grafana conecta paneles con Tempo y Loki. SLOs y alertas versionadas con runbooks.

**25. ¿Como separas latencia interna y externa?**
Histogramas distintos: `nexo_internal_operation_duration_seconds` para procesamiento interno (sin espera de proveedor) y `nexo_provider_request_duration_seconds` para proveedores; k6 mide latencia extremo a extremo. Asi distingo si el cuello esta en la API o en el proveedor.

**26. ¿Como mides rendimiento y que encontraste?**
Con k6 en escenarios baseline, sostenida 60 min y estres, benchmarks Go y pprof. En M1 Pro: baseline 18.41 req/s (2 VUs, 0.5 s de pausa), sostenida 60 min 3,436 iteraciones / 4.77 req/s / p95 21.92 ms / outbox max 2, y estres hasta 30 VUs 564.21 req/s / p95 36.48 ms / 0 errores HTTP pero outbox con 16,432 pendientes y 113.54 s de antiguedad. El primer cuello observado fue el worker de outbox, no la API.

**27. ¿Que optimizaste y con que evidencia?**
`CanonicalPayloadHash`: fast-path tipado para payloads de creacion, autorizacion y reembolso; paso de 3084 a 420.4 ns/op y de 42 a 3 allocs/op en benchmark aislado. Verifique con test que el fast-path coincide con el camino generico, incluidos escapes y enteros mayores que 2^53. El baseline HTTP esta limitado por el think time, por eso no lo uso como prueba causal.

**28. ¿Que mejorarias despues de los resultados?**
Optimizar el worker/outbox (batch, paralelismo acotado o particionado) porque el estres mostro backlog; ampliar escenarios de estres mas alla de 30 VUs y probar fallos en PostgreSQL, que el caos actual no inyecta; y definir objetivos de capacidad reales antes de extraer modulos.

### Testing y calidad

**29. ¿Que tipos de prueba tienes?**
Unitarias de dominio/aplicacion sin infraestructura, arquitectura hexagonal, contrato OpenAPI/AsyncAPI, integracion con Testcontainers (PostgreSQL, Kafka, simuladores), caos con Toxiproxy, rendimiento con k6/Go benchmarks/pprof, SDK TypeScript y E2E del dashboard con Playwright. `make verify` ejecuta formato, vet, race, lint y govulncheck.

**30. ¿Como pruebas un fallo dificil como timeout despues de efecto?**
Con un experimento de caos reproducible: Toxiproxy retrasa la respuesta de captura mas que el deadline, el pago queda `UNKNOWN`, la recuperacion/conciliacion lo resuelve y verifico por API publica y extractos que existe un solo asiento y una sola operacion externa. No inyecto contra produccion y el arnes rechaza destinos no locales.

### Preguntas de comportamiento (STAR)

**31. "Cuentame un problema tecnico dificil que resolviste."**
Situacion: un timeout del proveedor despues de capturar podia dejar estado incierto. Tarea: evitar doble cobro y asiento duplicado. Accion: modele `UNKNOWN` en dominio, bloquee operaciones incompatibles, use la misma clave de proveedor en recuperacion, conciliacion por evidencia y outbox transaccional; lo verifique con caos. Resultado: timeout tras captura se resuelve a `CAPTURED` con un solo asiento y una sola operacion externa.

**32. "Hablame de una decision con trade-offs."**
Elegi monolito modular hexagonal en lugar de microservicios. Sacrifique escalado independiente y algo de acoplamiento de despliegue para obtener transacciones locales, consistencia fuerte pago+ledger+outbox y menor coste operativo. Documente consecuencias y cuando reconsiderarlo con un ADR.

**33. "¿Como decides que optimizar?"**
Primero mido: k6, Prometheus y pprof. El estres mostro que la API sostenia 30 VUs con 0 errores pero el outbox acumulaba backlog; por eso el siguiente paso es el worker, no optimizar prematuramente el handler. La unica optimizacion aplicada fue guiada por benchmark aislado y verificada con pruebas de equivalencia.

**34. "¿Que aprendiste de este proyecto?"**
Que en pagos la consistencia y la idempotencia importan mas que la velocidad inicial: `UNKNOWN` es un estado de primera clase, el ledger debe ser inmutable y balanceado, y el outbox resuelve la doble escritura. Tambien que la evidencia (caos, benchmarks, SLOs) vale mas que afirmar que algo "funciona".

## 14. Chuleta de comandos y archivos clave

```bash
# Verificacion completa
make verify

# Stack local
docker compose up -d --build
go test ./...
go test -race ./...
go test -tags=chaos ./tests/chaos/... -count=1 -v -timeout 15m

# Rendimiento
scripts/bench.sh baseline
scripts/bench.sh sustained --minutes 60
scripts/bench.sh stress
scripts/profile.sh

# OpenSpec
openspec validate --specs --strict
```

| Tema | Archivo |
| --- | --- |
| Vision y arranque | `README.md` |
| ADR arquitectura | `docs/adr/0001-monolito-modular-hexagonal.md` |
| Contrato HTTP | `contracts/openapi/nexo.yaml` |
| Contrato eventos | `contracts/asyncapi/nexo.yaml` |
| Idempotencia | `docs/guides/idempotency.md` |
| Pagos UNKNOWN / 202 | `docs/guides/unknown-payments.md` |
| Webhooks y firma | `docs/guides/webhooks.md` |
| Errores RFC 9457 | `docs/guides/errors.md` |
| SLOs | `docs/architecture/slo.md` |
| Threat model | `docs/architecture/threat-model.md` |
| Runbooks | `docs/runbooks/` |
| Caos | `docs/benchmarks/chaos/README.md` |
| Rendimiento | `docs/benchmarks/README.md` |
| Specs OpenSpec | `openspec/specs/` |
