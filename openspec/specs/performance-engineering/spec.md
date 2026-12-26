# performance-engineering Specification

## Purpose

Medir de forma reproducible el rendimiento del sistema bajo carga y documentar con evidencia real el throughput, las latencias, el uso de recursos y las optimizaciones aplicadas.

## Requirements

### Requirement: Pruebas de carga reproducibles
El sistema SHALL incluir scripts de k6 y benchmarks de Go reproducibles, con entorno, datos y comandos documentados.

#### Scenario: Reporte de una prueba de carga
- GIVEN el entorno documentado, WHEN se ejecuta el script de carga, THEN produce un reporte con throughput, latencias p50, p95 y p99 y tasa de errores.

#### Scenario: Repeticion de la prueba
- GIVEN el mismo entorno y carga, WHEN se repite la prueba, THEN los resultados son comparables dentro de la variacion documentada.

### Requirement: Escenarios de linea base, carga sostenida y estres
El sistema SHALL ejecutar escenarios de linea base, carga sostenida de 60 minutos y estres, y SHALL reportar cada uno por separado.

#### Scenario: Linea base
- GIVEN el escenario de linea base, WHEN se ejecuta, THEN se registra el comportamiento con carga baja como referencia.

#### Scenario: Carga sostenida
- GIVEN el escenario de carga sostenida, WHEN transcurren 60 minutos, THEN se reportan latencias, errores y recursos durante toda la ventana.

#### Scenario: Estres
- GIVEN el escenario de estres, WHEN se supera la capacidad, THEN se documenta el punto de degradacion y el comportamiento de backpressure.

### Requirement: Separacion de latencia interna y externa
El sistema SHALL medir y reportar por separado la latencia interna de procesamiento y la latencia de los proveedores simulados, y SHALL indicar la tasa de operaciones que terminan de forma asincrona.

#### Scenario: Proveedor lento
- GIVEN una prueba con latencia simulada del proveedor, WHEN se reporta, THEN la latencia interna se muestra sin incluir la espera del proveedor.

#### Scenario: Respuestas 202
- GIVEN respuestas 202, WHEN se reporta la prueba, THEN se indica cuantas operaciones terminaron de forma asincrona y su tiempo hasta el estado definitivo.

### Requirement: Perfilado de recursos
El sistema SHALL medir CPU, memoria, GC, conexiones SQL y lag del outbox durante las pruebas, y SHALL usar pprof y benchmarks de Go para identificar cuellos de botella.

#### Scenario: Recoleccion de perfiles
- GIVEN una prueba de carga, WHEN se recolectan perfiles, THEN se documentan CPU, memoria, GC, conexiones y lag junto con las graficas o tablas.

#### Scenario: Optimizacion medida
- GIVEN un cuello de botella identificado, WHEN se aplica una optimizacion, THEN se reporta la mejora con una comparacion antes y despues.

### Requirement: Invariantes bajo carga
El sistema SHALL verificar al finalizar cada prueba que no hay duplicados financieros, asientos desbalanceados ni pagos confirmados sin asiento.

#### Scenario: Invariantes en estres
- GIVEN una prueba de estres con errores, WHEN se ejecuta la verificacion, THEN las invariantes financieras siguen cumpliendose.

#### Scenario: Violacion durante la prueba
- GIVEN una violacion de invariante durante la prueba, WHEN se detecta, THEN la prueba se marca como fallida y no se publica como exitosa.

### Requirement: Evidencia honesta y reproducible
El sistema SHALL publicar solo resultados reales de ejecuciones, con hardware, configuracion y fecha, y SHALL distinguir objetivos de laboratorio de resultados medidos.

#### Scenario: Contenido del reporte
- GIVEN un reporte de rendimiento, WHEN se revisa, THEN incluye hardware, version de la aplicacion, configuracion y fecha de ejecucion.

#### Scenario: Objetivos de laboratorio
- GIVEN un objetivo de laboratorio como 500 solicitudes por segundo o p95 interno menor a 200 ms, WHEN se documenta, THEN se etiqueta como objetivo y no como resultado alcanzado.
