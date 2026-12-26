-- name: CreatePayment :exec
INSERT INTO payments_payment_intents (
    id, tenant_id, merchant_id, amount_minor, currency, status,
    captured_minor, refunded_minor, refunded_reserved_minor,
    pending_operation, pending_attempt_id,
    reference, version, created_at, updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15
);

-- name: GetPayment :one
SELECT id, tenant_id, merchant_id, amount_minor, currency, status,
       captured_minor, refunded_minor, refunded_reserved_minor,
       pending_operation, pending_attempt_id,
       reference, version, created_at, updated_at
FROM payments_payment_intents
WHERE tenant_id = $1 AND id = $2;

-- name: GetPaymentForUpdate :one
SELECT id, tenant_id, merchant_id, amount_minor, currency, status,
       captured_minor, refunded_minor, refunded_reserved_minor,
       pending_operation, pending_attempt_id,
       reference, version, created_at, updated_at
FROM payments_payment_intents
WHERE tenant_id = $1 AND id = $2
FOR UPDATE;

-- name: UpdatePayment :execrows
UPDATE payments_payment_intents
SET status = $3,
    captured_minor = $4,
    refunded_minor = $5,
    refunded_reserved_minor = $6,
    pending_operation = $7,
    pending_attempt_id = $8,
    version = $9,
    updated_at = $10
WHERE tenant_id = $1 AND id = $2 AND version = $11;

-- name: ReservePaymentRefund :one
UPDATE payments_payment_intents
SET refunded_reserved_minor = refunded_reserved_minor + $3,
    version = version + 1,
    updated_at = $4
WHERE tenant_id = $1 AND id = $2
  AND status IN ('CAPTURED', 'PARTIALLY_REFUNDED')
  AND currency = $5
  AND refunded_minor + refunded_reserved_minor + $3 <= captured_minor
RETURNING id, tenant_id, merchant_id, amount_minor, currency, status,
          captured_minor, refunded_minor, refunded_reserved_minor,
          pending_operation, pending_attempt_id,
          reference, version, created_at, updated_at;

-- name: ListPayments :many
SELECT id, tenant_id, merchant_id, amount_minor, currency, status,
       captured_minor, refunded_minor, refunded_reserved_minor,
       pending_operation, pending_attempt_id,
       reference, version, created_at, updated_at
FROM payments_payment_intents
WHERE tenant_id = $1
  AND (sqlc.arg('status')::text = '' OR status = sqlc.arg('status'))
  AND (sqlc.arg('merchant_id')::text = '' OR merchant_id = sqlc.arg('merchant_id'))
  AND (sqlc.narg('created_from')::timestamptz IS NULL OR created_at >= sqlc.narg('created_from'))
  AND (sqlc.narg('created_to')::timestamptz IS NULL OR created_at < sqlc.narg('created_to'))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg('limit');

-- name: ListPaymentsAfter :many
SELECT id, tenant_id, merchant_id, amount_minor, currency, status,
       captured_minor, refunded_minor, refunded_reserved_minor,
       pending_operation, pending_attempt_id,
       reference, version, created_at, updated_at
FROM payments_payment_intents
WHERE tenant_id = $1
  AND (sqlc.arg('status')::text = '' OR status = sqlc.arg('status'))
  AND (sqlc.arg('merchant_id')::text = '' OR merchant_id = sqlc.arg('merchant_id'))
  AND (sqlc.narg('created_from')::timestamptz IS NULL OR created_at >= sqlc.narg('created_from'))
  AND (sqlc.narg('created_to')::timestamptz IS NULL OR created_at < sqlc.narg('created_to'))
  AND (created_at, id) < (sqlc.arg('cursor_at')::timestamptz, sqlc.arg('cursor_id')::text)
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg('limit');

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

-- name: GetLatestAttemptByPayment :one
SELECT id, tenant_id, payment_id, provider_id, operation, status,
       provider_reference, failure_class, created_at, updated_at
FROM payments_attempts
WHERE tenant_id = $1 AND payment_id = $2
ORDER BY created_at DESC, id DESC
LIMIT 1;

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

-- name: ListStatusHistory :many
SELECT id, tenant_id, payment_id, attempt_id, from_status, to_status, reason, occurred_at
FROM payments_status_history
WHERE tenant_id = $1 AND payment_id = $2
ORDER BY occurred_at ASC, id ASC;

-- name: ConfirmedPaymentStats :one
SELECT count(*)::bigint AS payment_count,
       COALESCE(SUM(amount_minor), 0)::bigint AS amount_minor
FROM payments_payment_intents
WHERE tenant_id = $1
  AND merchant_id = $2
  AND currency = $3
  AND status IN ('AUTHORIZED', 'CAPTURED', 'PARTIALLY_REFUNDED', 'REFUNDED')
  AND created_at >= $4
  AND created_at < $5;
