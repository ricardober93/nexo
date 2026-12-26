# risk-management-engine Specification

## Purpose
Evaluar cada operacion financiera con reglas deterministas y versionadas de limites por monto, frecuencia y comercio, devolviendo allow, deny o review con una explicacion auditable y sin inteligencia artificial en la decision.

## Requirements

### Requirement: Reglas deterministas y versionadas
El sistema SHALL evaluar cada solicitud con un conjunto de reglas de riesgo versionado y SHALL producir la misma decision y explicacion para la misma entrada y version de reglas.

#### Scenario: Misma entrada, misma decision
- GIVEN la misma operacion, la misma politica de riesgo y el mismo historial, WHEN se evalua dos veces, THEN la decision y su explicacion son identicas.

#### Scenario: Nueva version de la politica
- GIVEN una politica de riesgo activa, WHEN se modifica, THEN se crea una version nueva y las decisiones previas conservan la version con la que se tomaron.

### Requirement: Limites por monto, frecuencia y comercio
El sistema SHALL evaluar limites de importe por transaccion, importe acumulado y numero de operaciones en una ventana de tiempo, y reglas por comercio, con umbrales configurables por tenant.

#### Scenario: Limite por transaccion
- GIVEN un limite de 50000 por transaccion, WHEN se intenta autorizar un pago de 60000, THEN la operacion no llega al proveedor y se registra el motivo del rechazo.

#### Scenario: Limite de frecuencia
- GIVEN un limite de 3 pagos por hora, WHEN se intenta el cuarto pago en esa hora, THEN se deniega con el motivo de frecuencia.

#### Scenario: Comercio bloqueado
- GIVEN un comercio bloqueado por regla, WHEN intenta operar, THEN se deniega sin llamar al proveedor.

### Requirement: Decision allow, deny o review con explicacion
El sistema SHALL devolver ALLOW, DENY o REVIEW para cada evaluacion, junto con las reglas evaluadas y el motivo de la decision.

#### Scenario: Operacion permitida
- GIVEN una operacion dentro de todos los limites, WHEN se evalua, THEN la decision es ALLOW y se registra la explicacion.

#### Scenario: Operacion denegada
- GIVEN una operacion que supera un limite, WHEN se evalua, THEN la decision es DENY y la autorizacion se rechaza sin llamar al proveedor.

#### Scenario: Operacion en revision
- GIVEN una operacion que activa una regla de revision, WHEN se evalua, THEN la decision es REVIEW y el pago queda retenido hasta que un usuario autorizado lo apruebe o rechace.

### Requirement: Revision manual autorizada
El sistema SHALL permitir aprobar o rechazar un pago retenido por REVIEW solo a usuarios con permiso, registrando actor, motivo y momento en auditoria.

#### Scenario: Aprobacion de una revision
- GIVEN un pago en revision, WHEN un operador autorizado lo aprueba, THEN la autorizacion puede continuar hacia el proveedor.

#### Scenario: Rechazo de una revision
- GIVEN un pago en revision, WHEN un operador autorizado lo rechaza, THEN el pago no llega al proveedor y queda registrada la decision.

#### Scenario: Usuario sin permiso
- GIVEN un usuario sin permiso, WHEN intenta resolver la revision, THEN se rechaza con 403.

### Requirement: Persistencia y trazabilidad de decisiones
El sistema SHALL persistir cada evaluacion de riesgo con la operacion evaluada, la version de reglas, la decision, la explicacion y los datos de entrada relevantes, sin incluir secretos.

#### Scenario: Decision visible en el pago
- GIVEN una autorizacion evaluada, WHEN se consulta el pago, THEN se muestra la decision de riesgo y su explicacion.

#### Scenario: Version de reglas historica
- GIVEN una decision historica, WHEN se consulta, THEN se identifica la version de reglas que la produjo.

### Requirement: Sin inteligencia artificial en la decision
El sistema SHALL tomar las decisiones de riesgo solo con reglas deterministicas y SHALL dejar cualquier modelo o sugerencia fuera del camino de autorizacion.

#### Scenario: Fallo de un servicio externo de analisis
- GIVEN un fallo o indisponibilidad de un servicio externo de analisis, WHEN se evalua una operacion, THEN la decision de riesgo se toma igualmente con las reglas configuradas.

### Requirement: Gestion de politicas de riesgo por API
El sistema SHALL exponer endpoints autenticados para consultar, crear borradores y activar versiones de la politica de riesgo.

#### Scenario: Activacion de un borrador
- GIVEN un borrador de politica, WHEN un usuario autorizado lo activa, THEN las siguientes evaluaciones usan la nueva version.
