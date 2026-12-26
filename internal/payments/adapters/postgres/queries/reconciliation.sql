-- name: ListReconciliationProviderOperations :many
SELECT po.payment_id,
       po.provider_id,
       po.provider_reference,
       po.idempotency_key,
       po.type AS operation,
       po.state AS status,
       p.currency,
       CASE WHEN po.type = 'CANCEL' THEN 0::bigint ELSE p.amount_minor END::bigint AS amount_minor
FROM payments_provider_operations po
JOIN payments_payment_intents p
  ON p.tenant_id = po.tenant_id AND p.id = po.payment_id
WHERE po.tenant_id = $1
  AND po.provider_id = $2
  AND po.started_at >= $3
  AND po.started_at <= $4
ORDER BY po.started_at ASC, po.id ASC;

-- name: ListReconciliationRefunds :many
SELECT payment_id,
       provider_id,
       provider_reference,
       id AS idempotency_key,
       'REFUND'::text AS operation,
       status,
       currency,
       amount_minor
FROM payments_refunds
WHERE tenant_id = $1
  AND provider_id = $2
  AND created_at >= $3
  AND created_at <= $4
ORDER BY created_at ASC, id ASC;
