-- name: ReserveIdempotencyKey :one
INSERT INTO payments_idempotency_keys (
    tenant_id, operation, idempotency_key, request_hash, state, resource_id, created_at, expires_at,
    owner_id, lease_expires_at, attempts
) VALUES (
    $1, $2, $3, $4, 'IN_PROGRESS', $5, $6, $7, $8, $9, 0
)
ON CONFLICT (tenant_id, operation, idempotency_key) DO NOTHING
RETURNING tenant_id, operation, idempotency_key, request_hash, state, response_status,
          response_content_type, response_body, resource_id, created_at, completed_at, expires_at,
          owner_id, lease_expires_at, attempts;

-- name: GetIdempotencyKey :one
SELECT tenant_id, operation, idempotency_key, request_hash, state, response_status,
       response_content_type, response_body, resource_id, created_at, completed_at, expires_at,
       owner_id, lease_expires_at, attempts
FROM payments_idempotency_keys
WHERE tenant_id = $1 AND operation = $2 AND idempotency_key = $3;

-- name: CompleteIdempotencyKey :execrows
UPDATE payments_idempotency_keys
SET state = 'COMPLETED',
    response_status = $4,
    response_content_type = $5,
    response_body = $6,
    completed_at = now(),
    owner_id = '',
    lease_expires_at = NULL
WHERE tenant_id = $1 AND operation = $2 AND idempotency_key = $3
  AND state IN ('IN_PROGRESS', 'COMPLETED');

-- name: ClaimExpiredIdempotencyKeys :many
WITH candidates AS (
    SELECT k0.tenant_id, k0.operation, k0.idempotency_key
    FROM payments_idempotency_keys k0
    WHERE k0.state = 'IN_PROGRESS'
      AND (k0.lease_expires_at IS NULL OR k0.lease_expires_at <= $1)
    ORDER BY k0.created_at ASC, k0.idempotency_key ASC
    LIMIT $2
    FOR UPDATE SKIP LOCKED
)
UPDATE payments_idempotency_keys k
SET owner_id = $3,
    lease_expires_at = $4,
    attempts = k.attempts + 1
FROM candidates c
WHERE k.tenant_id = c.tenant_id
  AND k.operation = c.operation
  AND k.idempotency_key = c.idempotency_key
RETURNING k.tenant_id, k.operation, k.idempotency_key, k.request_hash, k.state, k.response_status,
          k.response_content_type, k.response_body, k.resource_id, k.created_at, k.completed_at,
          k.expires_at, k.owner_id, k.lease_expires_at, k.attempts;

-- name: ReleaseIdempotencyKeyLease :execrows
UPDATE payments_idempotency_keys
SET owner_id = '',
    lease_expires_at = $5
WHERE tenant_id = $1 AND operation = $2 AND idempotency_key = $3
  AND owner_id = $4
  AND state IN ('IN_PROGRESS', 'COMPLETED');

-- name: CountInProgressIdempotencyKeys :one
SELECT count(*)
FROM payments_idempotency_keys
WHERE state = 'IN_PROGRESS';

-- name: ClaimUnknownAuthorizationKeys :many
WITH candidates AS (
    SELECT k0.tenant_id, k0.operation, k0.idempotency_key
    FROM payments_idempotency_keys k0
    JOIN payments_payment_intents p
      ON p.tenant_id = k0.tenant_id
     AND p.id = k0.resource_id
    WHERE k0.operation = 'payment.authorize'
      AND k0.state = 'COMPLETED'
      AND (p.status = 'UNKNOWN' OR k0.response_status = 202)
      AND (k0.lease_expires_at IS NULL OR k0.lease_expires_at <= $1)
    ORDER BY p.updated_at ASC, k0.idempotency_key ASC
    LIMIT $2
    FOR UPDATE OF k0 SKIP LOCKED
)
UPDATE payments_idempotency_keys k
SET owner_id = $3,
    lease_expires_at = $4,
    attempts = k.attempts + 1
FROM candidates c
WHERE k.tenant_id = c.tenant_id
  AND k.operation = c.operation
  AND k.idempotency_key = c.idempotency_key
RETURNING k.tenant_id, k.operation, k.idempotency_key, k.request_hash, k.state, k.response_status,
          k.response_content_type, k.response_body, k.resource_id, k.created_at, k.completed_at,
          k.expires_at, k.owner_id, k.lease_expires_at, k.attempts;
