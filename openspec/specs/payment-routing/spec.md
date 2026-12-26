# payment-routing Specification

## Purpose

Elegir de forma determinista y explicable el proveedor que procesa cada pago, aplicando politicas versionadas de filtrado y ranking sobre capacidades, limites, costo, latencia y salud observada.

## Requirements

### Requirement: Filtrado por compatibilidad
El sistema SHALL descartar todo proveedor que no soporte la moneda o la operacion requerida, que no cumpla los limites de importe o que este marcado como no saludable.

#### Scenario: Moneda no soportada
- GIVEN un pago en JPY y proveedores que solo soportan EUR, WHEN se calcula la ruta, THEN ningun proveedor incompatible es seleccionado y la decision explica el descarte.

#### Scenario: Limite de importe
- GIVEN un pago de 900000 y un proveedor con limite de 500000, WHEN se calcula la ruta, THEN ese proveedor se descarta por limite.

#### Scenario: Ningun proveedor elegible
- GIVEN todos los proveedores descartados, WHEN se calcula la ruta, THEN la autorizacion falla sin llamar a ningun proveedor y se registra el motivo.

### Requirement: Politicas versionadas e inmutables
El sistema SHALL almacenar las politicas de ruteo con version y estado, SHALL permitir editar solo borradores y SHALL fijar en cada decision la version de la politica utilizada.

#### Scenario: Edicion de una politica activa
- GIVEN una politica activa, WHEN se edita su estrategia, THEN se crea una version nueva y la version activa anterior no cambia.

#### Scenario: Version fijada en la decision
- GIVEN una decision de ruteo registrada, WHEN se consulta, THEN indica la politica y version con las que se tomo.

### Requirement: Seleccion determinista por estrategia
El sistema SHALL ordenar los proveedores elegibles segun la estrategia configurada (costo, latencia o exito observado), con desempate determinista por identificador de proveedor, de modo que la misma entrada y el mismo snapshot de politica produzcan siempre la misma decision.

#### Scenario: Misma entrada, misma decision
- GIVEN la misma entrada, la misma politica y el mismo snapshot de metricas, WHEN se calcula la ruta dos veces, THEN se selecciona el mismo proveedor.

#### Scenario: Desempate determinista
- GIVEN dos proveedores con el mismo costo, WHEN se calcula la ruta, THEN el desempate elige siempre el de identificador menor.

#### Scenario: Proveedor mas barato no saludable
- GIVEN una estrategia de costo, WHEN hay un proveedor mas barato pero no saludable, THEN se elige el siguiente elegible.

### Requirement: Explicacion de la decision
El sistema SHALL registrar cada decision de ruteo con los proveedores considerados, los descartados con su motivo, el orden de ranking y el proveedor elegido.

#### Scenario: Registro de la decision
- GIVEN una autorizacion, WHEN se completa la seleccion de proveedor, THEN se persiste una decision con la lista de candidatos, descartes, motivos y elegido.

#### Scenario: Consulta de una decision historica
- GIVEN una decision historica, WHEN se consulta, THEN se puede explicar por que se eligio ese proveedor sin recalcular metricas actuales.

### Requirement: Insumos de salud y metricas observadas
El sistema SHALL calcular la salud y las metricas de exito y latencia por proveedor a partir de las operaciones observadas en una ventana configurable, sin usar datos inventados ni aleatoriedad en la seleccion.

#### Scenario: Circuit breaker abierto
- GIVEN un proveedor con circuit breaker abierto, WHEN se calcula la ruta, THEN se considera no saludable y se descarta.

#### Scenario: Ventana sin trafico
- GIVEN una ventana sin trafico para un proveedor, WHEN se calcula la ruta, THEN la politica usa sus valores por defecto configurados y lo indica en la explicacion.

### Requirement: Gestion de politicas por API
El sistema SHALL exponer endpoints autenticados para crear borradores, activar versiones y consultar la politica activa y las decisiones de ruteo de un pago.

#### Scenario: Activacion de una politica
- GIVEN un borrador de politica, WHEN un usuario autorizado lo activa, THEN pasa a ser la version usada por las siguientes decisiones y la anterior queda archivada.

#### Scenario: Consulta de la ruta de un pago
- GIVEN un pago con decision registrada, WHEN se consulta su ruta, THEN se devuelve la explicacion registrada.
