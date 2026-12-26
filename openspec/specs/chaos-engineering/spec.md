# chaos-engineering Specification

## Purpose

Demostrar con experimentos reproducibles que el sistema conserva las invariantes financieras ante fallos de red, proveedores, broker y workers, midiendo y documentando la recuperacion.

## Requirements

### Requirement: Experimentos reproducibles y aislados
El sistema SHALL incluir experimentos de caos reproducibles con Toxiproxy y Testcontainers, ejecutables en local y CI, que nunca se ejecutan contra produccion.

#### Scenario: Repeticion del experimento
- GIVEN un experimento definido, WHEN se ejecuta dos veces en el mismo entorno, THEN produce el mismo fallo inyectado y verifica las mismas invariantes.

#### Scenario: Destinos aislados
- GIVEN el entorno de ejecucion, WHEN se inspecciona la configuracion del experimento, THEN los destinos son contenedores o proxies locales y no direcciones externas.

### Requirement: Timeout despues de efecto
El sistema SHALL verificar que un timeout inyectado despues de que el proveedor procesa una operacion deja el pago en UNKNOWN, se recupera consultando el estado y no produce un segundo cobro.

#### Scenario: Corte tras autorizar
- GIVEN Toxiproxy corta la respuesta despues de que el proveedor autoriza, WHEN se ejecuta el experimento, THEN el pago queda UNKNOWN, la recuperacion lo pasa a AUTHORIZED y existe una sola autorizacion externa.

#### Scenario: Corte tras capturar
- GIVEN el mismo corte durante una captura, WHEN se recupera, THEN existe un solo asiento contable de captura.

### Requirement: Caida del broker y reinicio de workers
El sistema SHALL verificar que la caida de Kafka no pierde eventos confirmados y que el reinicio de un worker no duplica efectos.

#### Scenario: Kafka detenido
- GIVEN Kafka detenido, WHEN se confirman pagos y luego vuelve Kafka, THEN todos los eventos se publican y los consumidores los procesan una sola vez.

#### Scenario: Worker reiniciado
- GIVEN un worker de webhooks reiniciado a mitad de una entrega, WHEN arranca de nuevo, THEN la entrega se completa sin duplicar el evento.

### Requirement: Duplicacion, latencia y desorden
El sistema SHALL inyectar duplicacion de mensajes, latencia alta y entrega de eventos desordenados, y verificar que no se duplican efectos ni se rompen invariantes.

#### Scenario: Mensajes duplicados
- GIVEN cada evento duplicado tres veces, WHEN los consumidores los procesan, THEN cada efecto aparece una sola vez.

#### Scenario: Latencia superior al deadline
- GIVEN latencia inyectada superior al deadline, WHEN se ejecuta una operacion, THEN se comporta como resultado incierto y no como exito.

#### Scenario: Eventos desordenados
- GIVEN eventos de un mismo pago entregados en orden invertido, WHEN se procesan, THEN el estado final converge al correcto sin asientos duplicados.

### Requirement: Verificacion de invariantes financieras
Cada experimento SHALL comprobar al finalizar que no hay cobros duplicados, que los asientos estan balanceados, que no hay pagos confirmados sin asiento y que los estados son coherentes con las referencias externas.

#### Scenario: Invariantes cumplidas
- GIVEN un experimento terminado, WHEN se ejecuta la verificacion de invariantes, THEN todas las comprobaciones pasan o el experimento falla.

#### Scenario: Violacion de invariante
- GIVEN una violacion de invariante, WHEN ocurre, THEN el experimento falla y guarda evidencia para diagnostico.

### Requirement: Medicion y documentacion de recuperacion
El sistema SHALL registrar para cada experimento el tiempo de deteccion y de recuperacion y SHALL documentar resultados y limitaciones.

#### Scenario: Reporte de experimento
- GIVEN un experimento ejecutado, WHEN se publica su reporte, THEN incluye el fallo inyectado, las invariantes verificadas, el tiempo de recuperacion y el entorno.

#### Scenario: Fallo no reproducido
- GIVEN un experimento que no reproduce el fallo, WHEN se reporta, THEN se documenta como tal sin afirmar resultados inexistentes.
