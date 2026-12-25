# Threat model inicial

- Version: 0.1 (fase 1, foundation)
- Alcance: Nexo sandbox, API HTTP, PostgreSQL, proveedores simulados y workers. No procesa dinero real ni almacena PAN ni CVV.
- Estado: vivo; se actualiza al incorporar cada capacidad.

## Activos

1. Integridad de pagos y saldos: pagos, intentos, asientos contables y reservas de reembolso.
2. Aislamiento de tenants: datos de pagos, ledger, politicas, webhooks y auditoria de cada tenant.
3. Secretos: API keys, secretos de firma de webhooks, tokens de desarrollo y credenciales de base de datos.
4. Disponibilidad del servicio y de los workers.
5. Contratos publicos: OpenAPI, AsyncAPI y SDK.

## Actores y fronteras de confianza

- Comercio/integrador (externo, no confiable): usa la API con API key y recibe webhooks.
- Operador del dashboard (semiconfiable): autenticado con OIDC/JWT, sujeto a RBAC.
- Proveedor simulado (externo en red local): responde por HTTP; puede fallar, tardar o perder respuestas.
- Operador de la plataforma: acceso a Compose, variables de entorno y base de datos.
- Frontera: navegador/cliente -> API HTTP -> PostgreSQL. Los workers acceden a PostgreSQL, proveedores y (en fase 2) Kafka.

## Amenazas y mitigaciones

| Amenaza | Impacto | Mitigacion | Capacidad / fase |
| --- | --- | --- | --- |
| Reintento o concurrencia que crea dos cobros | Critico | Clave de idempotencia persistida por tenant y operacion, hash canonico, restricciones unicas, recuperacion con la misma clave de proveedor | `payment-idempotency` (P0) |
| Captura duplicada o parcial no deseada | Critico | Captura unica completa, indice unico parcial, transiciones de dominio, versionado optimista | `payment-domain-core` (P0) |
| Asiento desbalanceado o duplicado | Critico | Partida doble validada en dominio y en SQL, inmutabilidad por triggers, referencia unica al evento | `financial-ledger` (P0) |
| Failover tras un resultado incierto que duplica el cobro | Critico | Failover solo con ausencia de efecto confirmada; UNKNOWN bloquea operaciones incompatibles; recuperacion por GetStatus | `resilience-and-failover` (P0) |
| Acceso o modificacion de recursos de otro tenant | Critico | Tenant derivado del principal, filtro obligatorio, 404 para recursos ajenos, RLS como segunda capa | `multi-tenant-security` (P0) |
| Token expirado o manipulado | Alto | Validacion de firma, emisor, audiencia y vigencia con JWKS; algoritmos permitidos | `multi-tenant-security` (P0) |
| Robo de API keys | Alto | Almacenamiento solo como hash argon2id, prefijo identificable, revocacion, nunca en logs | `multi-tenant-security` (P0) |
| Fuga de secretos en logs, trazas o errores | Alto | Redaccion centralizada, prohibicion de cuerpos sensibles, pruebas de redaccion | `multi-tenant-security`, `distributed-observability` (P0/P1) |
| SSRF mediante URLs de webhook o redirecciones | Alto | Validacion HTTPS, bloqueo de rangos privados y metadatos, conexion a IP validada, sin redirecciones, limite de respuesta | `reliable-webhooks` (P1) |
| Webhook falsificado o replay de entrega | Medio | Firma HMAC-SHA256 con timestamp y tolerancia, secreto cifrado, event ID persistido | `reliable-webhooks` (P1) |
| Perdida de eventos confirmados ante caida de Kafka | Alto | Outbox transaccional, relay con reintentos, inbox deduplicado, DLQ y replay auditado | `event-driven-architecture` (P1) |
| Reembolsos concurrentes que exceden lo capturado | Critico | Reserva atomica con UPDATE condicional y CHECK, reserva retenida ante UNKNOWN | `refunds-and-compensation` (P1) |
| Reglas de riesgo manipulables o no auditables | Medio | Reglas deterministicas versionadas, decisiones persistidas con explicacion, revision manual auditada | `risk-management-engine` (P1) |
| Inyeccion de prompt en logs o datos para un copiloto | Medio | Fuera del nucleo inicial; si llega, herramientas de solo lectura con tenant scope y logs tratados como datos no confiables | `ai-operations-copilot` (P2, no iniciado) |
| Dependencias vulnerables o secretos en el repositorio | Medio | govulncheck en CI, secret scanning, SBOM y dependency scanning | `cloud-native-deployment` (P2) y CI base |
| Denegacion de servicio o agotamiento de recursos | Medio | Limites de tasa por tenant, bulkheads, deadlines, goroutines acotadas, paginacion con maximo | `multi-tenant-security`, `resilience-and-failover` (P0) |
| Cambios silenciosos en configuracion sensible | Medio | Auditoria inmutable de claves, politicas, resoluciones manuales y configuracion | `multi-tenant-security` (P0) |

## Supuestos y limites

- El sandbox no procesa dinero real; no se afirma cumplimiento PCI DSS ni aptitud para produccion financiera.
- La autenticacion de desarrollo por token de la fase 1 es solo para local y pruebas; no debe exponerse a redes publicas.
- El proveedor simulado y la base de datos se ejecutan en la red local de Compose; el modelo de amenazas de red entre zonas no aplica en esta fase.
- No se almacenan PAN, CVV ni datos personales; los datos de pago son identificadores y unidades menores.
- Las decisiones de seguridad y arquitectura requieren revision humana antes de archivar una propuesta.

## Revisiones

- Fase 1 (foundation): version inicial con foco en integridad financiera, aislamiento y secretos.
- Se revisara al completar cada cambio OpenSpec que introduzca nuevas superficies (webhooks, Kafka, dashboard, SDK, observabilidad, copiloto).
