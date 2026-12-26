# event-driven-architecture Specification

## Purpose

Propagar los cambios confirmados del dominio mediante eventos versionados con entrega al menos una vez y efectos exactamente una vez, usando un outbox transaccional e inbox deduplicado, sin perder eventos cuando el broker no esta disponible.

## Requirements

### Requirement: Outbox transaccional
El sistema SHALL persistir cada evento de dominio en la misma transaccion que el cambio de estado que lo origina y SHALL rechazar la confirmacion si el evento no puede registrarse.

#### Scenario: Evento junto al cambio de estado
- GIVEN una captura confirmada, WHEN se confirma la transaccion, THEN el evento payment.captured.v1 queda en el outbox junto al cambio de estado.

#### Scenario: Fallo al escribir el evento
- GIVEN un fallo al escribir el evento, WHEN la transaccion intenta confirmar, THEN el pago no cambia de estado y no se publica nada.

### Requirement: Relay con entrega al menos una vez
El sistema SHALL publicar los eventos del outbox a Kafka mediante un relay que no pierda eventos, que pueda reenviar tras una caida y que particione por identificador de agregado para conservar el orden por pago.

#### Scenario: Kafka no disponible
- GIVEN Kafka no disponible, WHEN se confirman pagos, THEN los eventos se acumulan en el outbox sin perderse y se publican cuando el broker vuelve.

#### Scenario: Caida del relay tras publicar
- GIVEN el relay cae despues de publicar y antes de marcar el evento, WHEN se reinicia, THEN reenvia el evento y el consumidor lo deduplica.

#### Scenario: Orden por pago
- GIVEN dos eventos del mismo pago, WHEN se publican, THEN llegan a la misma particion y se consumen en orden.

### Requirement: Inbox deduplicado atomicamente con los efectos
El sistema SHALL registrar cada evento consumido en un inbox con clave unica por consumidor y evento, en la misma transaccion que sus efectos, de modo que un mensaje duplicado no repita efectos.

#### Scenario: Mensaje duplicado
- GIVEN un evento ya procesado por un consumidor, WHEN llega un duplicado, THEN se ignora y no se repiten los efectos ni los asientos.

#### Scenario: Fallo antes de confirmar
- GIVEN un fallo despues de aplicar los efectos y antes de confirmar, WHEN llega el reintento, THEN el consumidor reprocesa el evento una sola vez y los efectos quedan aplicados una vez.

### Requirement: Contratos de eventos versionados
El sistema SHALL publicar los contratos de eventos en AsyncAPI con nombre y version, SHALL mantener compatibilidad hacia atras dentro de la misma version y SHALL usar una version nueva para cambios incompatibles.

#### Scenario: Campo opcional compatible
- GIVEN un evento con version v1, WHEN se agrega un campo opcional compatible, THEN los consumidores v1 siguen funcionando.

#### Scenario: Cambio incompatible
- GIVEN un cambio incompatible, WHEN se publica, THEN se hace con una version nueva y los consumidores eligen que version consumir.

### Requirement: Replay y DLQ controlados
El sistema SHALL permitir reenviar eventos desde el outbox o desde Kafka de forma auditada, y SHALL enviar a una cola de mensajes muertos los eventos que superan los reintentos, con posibilidad de reimpulsarlos tras corregir la causa.

#### Scenario: Evento que agota reintentos
- GIVEN un consumidor que falla siempre con un evento, WHEN agota los reintentos, THEN el evento va a la DLQ con el motivo y el resto de eventos sigue procesandose.

#### Scenario: Reimpulso desde la DLQ
- GIVEN un evento en la DLQ, WHEN se corrige la causa y se reimpulsa, THEN se procesa una sola vez y queda auditado.

#### Scenario: Replay de eventos ya procesados
- GIVEN un replay de eventos ya procesados, WHEN se ejecuta, THEN el inbox evita efectos duplicados y el replay queda auditado.

### Requirement: Trazabilidad y lag del outbox
El sistema SHALL propagar el contexto de traza a los eventos y SHALL exponer metricas de eventos pendientes, antiguedad del mas antiguo y fallos del relay.

#### Scenario: Traza hasta el consumidor
- GIVEN un pago capturado, WHEN se consulta su traza, THEN la traza continua desde la API hasta el consumidor del evento.

#### Scenario: Outbox acumulado
- GIVEN eventos acumulados en el outbox, WHEN su antiguedad supera el umbral, THEN la metrica y la alerta lo reflejan.

### Requirement: El broker no es fuente de verdad
El sistema SHALL mantener los saldos y el estado del pago en PostgreSQL como fuente de verdad y SHALL usar los eventos solo para propagar efectos derivados.

#### Scenario: Captura con Kafka detenido
- GIVEN Kafka detenido, WHEN se captura un pago, THEN el pago y su asiento contable quedan confirmados en PostgreSQL sin esperar al broker.

#### Scenario: Consumidor atrasado
- GIVEN un consumidor atrasado, WHEN se consulta un saldo, THEN el saldo es el confirmado en la base de datos y no depende del consumo.
