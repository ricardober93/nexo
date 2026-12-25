-- name: ReserveIdempotencyKey :one
INSERT INTO payments_idempotency_keys (
    tenant_id, operation, idempotency_key, request_hash, state, resource_id, created_at, expires_at
) VALUES (
    $1, $2, $3, $4, 'IN_PROGRESS', $5, $6, $7
)
ON CONFLICT (tenant_id, operation, idempotency_key) DO NOTHING
RETURNING tenant_id, operation, idempotency_key, request_hash, state, response_status,
          response_content_type, response_body, resource_id, created_at, completed_at, expires_at;

-- name: GetIdempotencyKey :one
SELECT tenant_id, operation, idempotency_key, request_hash, state, response_status,
       response_content_type, response_body, resource_id, created_at, completed_at, expires_at
FROM payments_idempotency_keys
WHERE tenant_id = $1 AND operation = $2 AND idempotency_key = $3;

-- name: CompleteIdempotencyKey :execrows
UPDATE payments_idempotency_keys
SET state = 'COMPLETED',
    response_status = $4,
    response_content_type = $5,
    response_body = $6,
    completed_at = now()
WHERE tenant_id = $1 AND operation = $2 AND idempotency_key = $3
  AND state = 'IN_PROGRESS';
