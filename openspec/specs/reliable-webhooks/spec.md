# reliable-webhooks Specification

## Purpose

Notificar a los comercios los eventos confirmados de sus pagos mediante webhooks firmados, persistentes y reintentables, protegiendo la plataforma frente a destinos maliciosos o inaccesibles.

## Requirements

### Requirement: Registro de endpoints con validacion de destino
El sistema SHALL permitir registrar endpoints de webhook por comercio, exigir HTTPS salvo en destinos de desarrollo explicitamente permitidos, y SHALL rechazar URLs que resuelvan a redes privadas, loopback, link-local o direcciones de metadatos.

#### Scenario: URL privada
- GIVEN una URL que resuelve a 127.0.0.1 o 169.254.169.254, WHEN se registra o se entrega, THEN se rechaza con un error de destino no permitido.

#### Scenario: URL publica valida
- GIVEN una URL HTTPS publica valida, WHEN se registra, THEN el endpoint queda activo y se muestra su secreto de firma una sola vez.

#### Scenario: Redireccion a red privada
- GIVEN un endpoint que redirige a una URL privada, WHEN se intenta entregar, THEN la redireccion no se sigue y la entrega se rechaza.

### Requirement: Firma HMAC con timestamp
El sistema SHALL firmar cada entrega con HMAC-SHA256 sobre el timestamp y el cuerpo exacto, usando el secreto del endpoint, e incluir la firma y el timestamp en cabeceras verificables por el receptor.

#### Scenario: Firma valida
- GIVEN un evento entregado, WHEN el receptor verifica la firma con su secreto y el cuerpo recibido, THEN la verificacion es valida.

#### Scenario: Cuerpo alterado o timestamp antiguo
- GIVEN un cuerpo alterado o un timestamp antiguo, WHEN el receptor verifica, THEN la firma no coincide o la entrega se considera expirada.

### Requirement: Persistencia de entregas y reintentos con backoff
El sistema SHALL persistir cada entrega con el mismo event ID, su estado y sus intentos, SHALL reintentar con backoff exponencial y jitter hasta un maximo configurable y SHALL marcar como fallida definitiva al agotarlos.

#### Scenario: Recuperacion tras tres fallos
- GIVEN un endpoint que falla tres veces y luego responde 2xx, WHEN se reintenta, THEN la entrega se recupera con el mismo event ID y queda DELIVERED.

#### Scenario: Reintentos agotados
- GIVEN un endpoint que nunca responde 2xx, WHEN se agotan los intentos, THEN la entrega queda DEAD con el ultimo error registrado.

#### Scenario: Reinicio del worker
- GIVEN un reinicio del worker, WHEN arranca, THEN las entregas pendientes se retoman sin perder el conteo de intentos.

### Requirement: Replay auditado
El sistema SHALL permitir a un usuario autorizado reenviar una entrega concreta, conservando el event ID original y registrando en auditoria quien, cuando y por que.

#### Scenario: Replay de una entrega DEAD
- GIVEN una entrega DEAD, WHEN un operador autorizado solicita su replay, THEN se crea un nuevo intento con el mismo event ID y queda en auditoria.

#### Scenario: Usuario sin permiso
- GIVEN un usuario sin permiso, WHEN intenta hacer replay, THEN se rechaza con 403.

### Requirement: Origen de eventos confirmados
El sistema SHALL generar las entregas solo a partir de eventos confirmados y persistidos en el outbox, sin emitir notificaciones de cambios no confirmados.

#### Scenario: Transaccion revertida
- GIVEN una captura que se revierte, WHEN la transaccion falla, THEN no se crea ninguna entrega de webhook.

#### Scenario: Captura confirmada
- GIVEN un evento de captura confirmado, WHEN el dispatcher lo procesa, THEN crea una entrega por endpoint suscrito al tipo de evento.

### Requirement: Seguridad contra SSRF en cada intento
El sistema SHALL volver a validar la direccion resuelta en el momento de cada intento, SHALL conectar a la IP validada y SHALL limitar redirecciones y tamanos de respuesta.

#### Scenario: DNS cambiado a IP privada
- GIVEN un dominio que cambia su DNS a una IP privada despues del registro, WHEN se entrega, THEN la conexion se rechaza porque la IP resuelta no esta permitida.

#### Scenario: Respuesta demasiado grande
- GIVEN una respuesta del receptor mayor que el limite configurado, WHEN se lee, THEN se corta y se registra el fallo sin consumir memoria ilimitada.

### Requirement: Observabilidad de entregas
El sistema SHALL exponer metricas de entregas pendientes, fallidas, reintentos y latencia por codigo de respuesta, sin incluir URLs completas con secretos ni datos sensibles.

#### Scenario: Entregas fallando
- GIVEN entregas fallando repetidamente, WHEN se consultan las metricas, THEN se observa el aumento de reintentos y entregas DEAD por endpoint.

#### Scenario: URL con parametros sensibles
- GIVEN una URL con parametros sensibles, WHEN se registra en logs, THEN se muestra redactada.
