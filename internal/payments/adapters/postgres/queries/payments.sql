-- name: CreatePayment :exec
INSERT INTO payments_payment_intents (
    id, tenant_id, merchant_id, amount_minor, currency, status,
    captured_minor, refunded_minor, pending_operation, pending_attempt_id,
    reference, version, created_at, updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14
);

-- name: GetPayment :one
SELECT id, tenant_id, merchant_id, amount_minor, currency, status,
       captured_minor, refunded_minor, pending_operation, pending_attempt_id,
       reference, version, created_at, updated_at
FROM payments_payment_intents
WHERE tenant_id = $1 AND id = $2;

-- name: GetPaymentForUpdate :one
SELECT id, tenant_id, merchant_id, amount_minor, currency, status,
       captured_minor, refunded_minor, pending_operation, pending_attempt_id,
       reference, version, created_at, updated_at
FROM payments_payment_intents
WHERE tenant_id = $1 AND id = $2
FOR UPDATE;

-- name: UpdatePayment :execrows
UPDATE payments_payment_intents
SET status = $3,
    captured_minor = $4,
    refunded_minor = $5,
    pending_operation = $6,
    pending_attempt_id = $7,
    version = $8,
    updated_at = $9
WHERE tenant_id = $1 AND id = $2 AND version = $10;

-- name: CreateAttempt :exec
INSERT INTO payments_attempts (
    id, tenant_id, payment_id, provider_id, operation, status,
    provider_reference, failure_class, created_at, updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10
);

-- name: GetAttemptForUpdate :one
SELECT id, tenant_id, payment_id, provider_id, operation, status,
       provider_reference, failure_class, created_at, updated_at
FROM payments_attempts
WHERE tenant_id = $1 AND id = $2
FOR UPDATE;

-- name: UpdateAttempt :execrows
UPDATE payments_attempts
SET status = $3,
    provider_reference = $4,
    failure_class = $5,
    updated_at = $6
WHERE tenant_id = $1 AND id = $2;

-- name: ListAttempts :many
SELECT id, tenant_id, payment_id, provider_id, operation, status,
       provider_reference, failure_class, created_at, updated_at
FROM payments_attempts
WHERE tenant_id = $1 AND payment_id = $2
ORDER BY created_at ASC, id ASC
LIMIT $3;

-- name: ListAttemptsAfter :many
SELECT id, tenant_id, payment_id, provider_id, operation, status,
       provider_reference, failure_class, created_at, updated_at
FROM payments_attempts
WHERE tenant_id = $1 AND payment_id = $2
  AND (created_at, id) > ($3::timestamptz, $4::text)
ORDER BY created_at ASC, id ASC
LIMIT $5;

-- name: AppendStatusHistory :exec
INSERT INTO payments_status_history (
    id, tenant_id, payment_id, attempt_id, from_status, to_status, reason, occurred_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8
);
