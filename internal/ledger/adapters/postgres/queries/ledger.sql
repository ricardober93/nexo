-- name: InsertLedgerAccount :execrows
INSERT INTO ledger_accounts (id, tenant_id, type, scope_ref, currency, created_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (tenant_id, type, scope_ref, currency) DO NOTHING;

-- name: GetLedgerAccountByKey :one
SELECT id, tenant_id, type, scope_ref, currency, created_at
FROM ledger_accounts
WHERE tenant_id = $1 AND type = $2 AND scope_ref = $3 AND currency = $4;

-- name: GetLedgerAccount :one
SELECT id, tenant_id, type, scope_ref, currency, created_at
FROM ledger_accounts
WHERE tenant_id = $1 AND id = $2;

-- name: SumLedgerPostingsByAccount :one
SELECT coalesce(sum(CASE WHEN direction = 'DEBIT' THEN amount_minor ELSE 0 END), 0)::bigint AS debits,
       coalesce(sum(CASE WHEN direction = 'CREDIT' THEN amount_minor ELSE 0 END), 0)::bigint AS credits
FROM ledger_postings
WHERE tenant_id = $1 AND account_id = $2;

-- name: InsertJournalEntry :execrows
INSERT INTO ledger_journal_entries (
    id, tenant_id, currency, source_type, source_id, payment_id, reversal_of, description, created_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9
)
ON CONFLICT (tenant_id, source_type, source_id) DO NOTHING;

-- name: InsertLedgerPosting :exec
INSERT INTO ledger_postings (id, tenant_id, entry_id, account_id, direction, amount_minor)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: GetJournalEntry :one
SELECT id, tenant_id, currency, source_type, source_id, payment_id, reversal_of, description, created_at
FROM ledger_journal_entries
WHERE tenant_id = $1 AND id = $2;

-- name: GetJournalEntryBySource :one
SELECT id, tenant_id, currency, source_type, source_id, payment_id, reversal_of, description, created_at
FROM ledger_journal_entries
WHERE tenant_id = $1 AND source_type = $2 AND source_id = $3;

-- name: GetJournalEntryByPaymentSource :one
SELECT id, tenant_id, currency, source_type, source_id, payment_id, reversal_of, description, created_at
FROM ledger_journal_entries
WHERE tenant_id = $1 AND payment_id = $2 AND source_type = $3
ORDER BY created_at ASC, id ASC
LIMIT 1;

-- name: ListLedgerPostingsByEntry :many
SELECT id, tenant_id, entry_id, account_id, direction, amount_minor
FROM ledger_postings
WHERE tenant_id = $1 AND entry_id = $2
ORDER BY id ASC;

-- name: ListLedgerPostingsByEntryIDs :many
SELECT id, tenant_id, entry_id, account_id, direction, amount_minor
FROM ledger_postings
WHERE tenant_id = $1 AND entry_id = ANY(sqlc.arg('entry_ids')::text[])
ORDER BY entry_id ASC, id ASC;

-- name: ListJournalEntries :many
SELECT e.id, e.tenant_id, e.currency, e.source_type, e.source_id, e.payment_id,
       e.reversal_of, e.description, e.created_at
FROM ledger_journal_entries e
WHERE e.tenant_id = $1
  AND (sqlc.arg('payment_id')::text = '' OR e.payment_id = sqlc.arg('payment_id'))
  AND (sqlc.arg('source_id')::text = '' OR e.source_id = sqlc.arg('source_id'))
  AND (sqlc.narg('from_ts')::timestamptz IS NULL OR e.created_at >= sqlc.narg('from_ts'))
  AND (sqlc.narg('to_ts')::timestamptz IS NULL OR e.created_at < sqlc.narg('to_ts'))
  AND (sqlc.arg('account_id')::text = '' OR EXISTS (
      SELECT 1 FROM ledger_postings p
      WHERE p.tenant_id = e.tenant_id
        AND p.entry_id = e.id
        AND p.account_id = sqlc.arg('account_id')
  ))
ORDER BY e.created_at ASC, e.id ASC
LIMIT sqlc.arg('limit');

-- name: ListJournalEntriesAfter :many
SELECT e.id, e.tenant_id, e.currency, e.source_type, e.source_id, e.payment_id,
       e.reversal_of, e.description, e.created_at
FROM ledger_journal_entries e
WHERE e.tenant_id = $1
  AND (sqlc.arg('payment_id')::text = '' OR e.payment_id = sqlc.arg('payment_id'))
  AND (sqlc.arg('source_id')::text = '' OR e.source_id = sqlc.arg('source_id'))
  AND (sqlc.narg('from_ts')::timestamptz IS NULL OR e.created_at >= sqlc.narg('from_ts'))
  AND (sqlc.narg('to_ts')::timestamptz IS NULL OR e.created_at < sqlc.narg('to_ts'))
  AND (sqlc.arg('account_id')::text = '' OR EXISTS (
      SELECT 1 FROM ledger_postings p
      WHERE p.tenant_id = e.tenant_id
        AND p.entry_id = e.id
        AND p.account_id = sqlc.arg('account_id')
  ))
  AND (e.created_at, e.id) > (sqlc.arg('cursor_at')::timestamptz, sqlc.arg('cursor_id')::text)
ORDER BY e.created_at ASC, e.id ASC
LIMIT sqlc.arg('limit');
