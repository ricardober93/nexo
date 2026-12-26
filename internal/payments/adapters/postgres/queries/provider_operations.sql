-- name: CreateProviderOperation :exec
INSERT INTO payments_provider_operations (
    id, tenant_id, payment_id, attempt_id, provider_id, type, idempotency_key,
    request_hash, state, provider_reference, error_class, started_at, finished_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13
);

-- name: GetProviderOperationByAttempt :one
SELECT id, tenant_id, payment_id, attempt_id, provider_id, type, idempotency_key,
       request_hash, state, provider_reference, error_class, started_at, finished_at
FROM payments_provider_operations
WHERE tenant_id = $1 AND attempt_id = $2;

-- name: ListProviderOperationsByPayment :many
SELECT id, tenant_id, payment_id, attempt_id, provider_id, type, idempotency_key,
       request_hash, state, provider_reference, error_class, started_at, finished_at
FROM payments_provider_operations
WHERE tenant_id = $1 AND payment_id = $2
ORDER BY started_at ASC, id ASC;

-- name: FinishProviderOperationByAttempt :execrows
UPDATE payments_provider_operations
SET state = $3,
    provider_reference = $4,
    error_class = $5,
    finished_at = $6
WHERE tenant_id = $1 AND attempt_id = $2
  AND state IN ('PENDING', 'UNKNOWN');
