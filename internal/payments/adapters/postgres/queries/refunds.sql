-- name: CreateRefund :exec
INSERT INTO payments_refunds (
    id, tenant_id, payment_id, provider_id, amount_minor, currency,
    status, provider_reference, failure_class, reason, created_at, updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12
);

-- name: GetRefund :one
SELECT id, tenant_id, payment_id, provider_id, amount_minor, currency,
       status, provider_reference, failure_class, reason, created_at, updated_at
FROM payments_refunds
WHERE tenant_id = $1 AND id = $2;

-- name: GetRefundForUpdate :one
SELECT id, tenant_id, payment_id, provider_id, amount_minor, currency,
       status, provider_reference, failure_class, reason, created_at, updated_at
FROM payments_refunds
WHERE tenant_id = $1 AND id = $2
FOR UPDATE;

-- name: UpdateRefund :execrows
UPDATE payments_refunds
SET status = $3,
    provider_reference = $4,
    failure_class = $5,
    updated_at = $6
WHERE tenant_id = $1 AND id = $2;

-- name: ListRefundsByPayment :many
SELECT id, tenant_id, payment_id, provider_id, amount_minor, currency,
       status, provider_reference, failure_class, reason, created_at, updated_at
FROM payments_refunds
WHERE tenant_id = $1 AND payment_id = $2
ORDER BY created_at ASC, id ASC
LIMIT sqlc.arg('limit');

-- name: ListRefundsByPaymentAfter :many
SELECT id, tenant_id, payment_id, provider_id, amount_minor, currency,
       status, provider_reference, failure_class, reason, created_at, updated_at
FROM payments_refunds
WHERE tenant_id = $1 AND payment_id = $2
  AND (created_at, id) > (sqlc.arg('after_at')::timestamptz, sqlc.arg('after_id')::text)
ORDER BY created_at ASC, id ASC
LIMIT sqlc.arg('limit');

-- name: ListSucceededRefundsByPayment :many
SELECT id, tenant_id, payment_id, provider_id, amount_minor, currency,
       status, provider_reference, failure_class, reason, created_at, updated_at
FROM payments_refunds
WHERE tenant_id = $1 AND payment_id = $2 AND status = 'SUCCEEDED'
ORDER BY created_at ASC, id ASC;

-- name: ListOpenRefunds :many
SELECT id, tenant_id, payment_id, provider_id, amount_minor, currency,
       status, provider_reference, failure_class, reason, created_at, updated_at
FROM payments_refunds
WHERE status IN ('PROCESSING', 'UNKNOWN')
ORDER BY updated_at ASC, id ASC
LIMIT sqlc.arg('limit');
