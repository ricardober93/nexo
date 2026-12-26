-- name: CreateReconciliationRun :exec
INSERT INTO reconciliation_runs (
    id, tenant_id, provider_id, period_start, period_end, status,
    checked, matched, discrepancy_count, error, created_at, started_at, finished_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13
);

-- name: GetReconciliationRun :one
SELECT id, tenant_id, provider_id, period_start, period_end, status,
       checked, matched, discrepancy_count, error, created_at, started_at, finished_at
FROM reconciliation_runs
WHERE tenant_id = $1 AND id = $2;

-- name: UpdateReconciliationRun :execrows
UPDATE reconciliation_runs
SET status = $3,
    checked = $4,
    matched = $5,
    discrepancy_count = $6,
    error = $7,
    started_at = $8,
    finished_at = $9
WHERE tenant_id = $1 AND id = $2;

-- name: ClaimPendingReconciliationRuns :many
WITH pending AS (
    SELECT tenant_id, id
    FROM reconciliation_runs
    WHERE status = 'PENDING'
    ORDER BY created_at ASC, id ASC
    LIMIT sqlc.arg('limit')
    FOR UPDATE SKIP LOCKED
)
UPDATE reconciliation_runs r
SET status = 'RUNNING',
    started_at = sqlc.arg('started_at')
FROM pending
WHERE r.tenant_id = pending.tenant_id AND r.id = pending.id
RETURNING r.id, r.tenant_id, r.provider_id, r.period_start, r.period_end, r.status,
          r.checked, r.matched, r.discrepancy_count, r.error, r.created_at, r.started_at, r.finished_at;

-- name: ListReconciliationRuns :many
SELECT id, tenant_id, provider_id, period_start, period_end, status,
       checked, matched, discrepancy_count, error, created_at, started_at, finished_at
FROM reconciliation_runs
WHERE tenant_id = $1
  AND (sqlc.arg('provider_id')::text = '' OR provider_id = sqlc.arg('provider_id'))
  AND (sqlc.arg('status')::text = '' OR status = sqlc.arg('status'))
  AND (sqlc.narg('from_ts')::timestamptz IS NULL OR created_at >= sqlc.narg('from_ts')::timestamptz)
  AND (sqlc.narg('to_ts')::timestamptz IS NULL OR created_at < sqlc.narg('to_ts')::timestamptz)
  AND (sqlc.narg('cursor_at')::timestamptz IS NULL OR (created_at, id) > (sqlc.narg('cursor_at')::timestamptz, sqlc.narg('cursor_id')::text))
ORDER BY created_at ASC, id ASC
LIMIT sqlc.arg('limit');

-- name: DeleteExternalOperationsForRun :exec
DELETE FROM reconciliation_external_operations
WHERE tenant_id = $1 AND run_id = $2;

-- name: InsertExternalOperation :exec
INSERT INTO reconciliation_external_operations (
    tenant_id, run_id, provider_id, provider_reference, idempotency_key,
    operation, status, amount_minor, currency, occurred_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10
);

-- name: InsertReconciliationDiscrepancy :execrows
INSERT INTO reconciliation_discrepancies (
    id, tenant_id, run_id, provider_id, payment_id, external_ref, internal_ref,
    type, status, resolution, resolved_by, reason, created_at, resolved_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14
)
ON CONFLICT DO NOTHING;

-- name: GetOpenReconciliationDiscrepancy :one
SELECT id, tenant_id, run_id, provider_id, payment_id, external_ref, internal_ref,
       type, status, resolution, resolved_by, reason, created_at, resolved_at
FROM reconciliation_discrepancies
WHERE tenant_id = $1 AND provider_id = $2 AND external_ref = $3 AND type = $4 AND status = 'OPEN';

-- name: GetReconciliationDiscrepancyForUpdate :one
SELECT id, tenant_id, run_id, provider_id, payment_id, external_ref, internal_ref,
       type, status, resolution, resolved_by, reason, created_at, resolved_at
FROM reconciliation_discrepancies
WHERE tenant_id = $1 AND id = $2
FOR UPDATE;

-- name: UpdateReconciliationDiscrepancy :execrows
UPDATE reconciliation_discrepancies
SET status = $3,
    resolution = $4,
    resolved_by = $5,
    reason = $6,
    resolved_at = $7
WHERE tenant_id = $1 AND id = $2;

-- name: ListReconciliationDiscrepancies :many
SELECT id, tenant_id, run_id, provider_id, payment_id, external_ref, internal_ref,
       type, status, resolution, resolved_by, reason, created_at, resolved_at
FROM reconciliation_discrepancies
WHERE tenant_id = $1
  AND (sqlc.arg('run_id')::text = '' OR run_id = sqlc.arg('run_id'))
  AND (sqlc.arg('provider_id')::text = '' OR provider_id = sqlc.arg('provider_id'))
  AND (sqlc.arg('type')::text = '' OR type = sqlc.arg('type'))
  AND (sqlc.arg('status')::text = '' OR status = sqlc.arg('status'))
  AND (sqlc.narg('from_ts')::timestamptz IS NULL OR created_at >= sqlc.narg('from_ts')::timestamptz)
  AND (sqlc.narg('to_ts')::timestamptz IS NULL OR created_at < sqlc.narg('to_ts')::timestamptz)
  AND (sqlc.narg('cursor_at')::timestamptz IS NULL OR (created_at, id) > (sqlc.narg('cursor_at')::timestamptz, sqlc.narg('cursor_id')::text))
ORDER BY created_at ASC, id ASC
LIMIT sqlc.arg('limit');
