-- name: GetActiveRiskPolicy :one
SELECT id, tenant_id, version, status, rules, created_at, activated_at
FROM risk_policies
WHERE tenant_id = $1 AND status = 'ACTIVE';

-- name: InsertRiskPolicy :execrows
INSERT INTO risk_policies (id, tenant_id, version, status, rules, created_at, activated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT DO NOTHING;

-- name: ListRiskPolicies :many
SELECT id, tenant_id, version, status, rules, created_at, activated_at
FROM risk_policies
WHERE tenant_id = $1
  AND ($2::text = '' OR status = $2::text)
ORDER BY version DESC;

-- name: GetRiskPolicy :one
SELECT id, tenant_id, version, status, rules, created_at, activated_at
FROM risk_policies
WHERE tenant_id = $1 AND id = $2;

-- name: GetNextRiskPolicyVersion :one
SELECT COALESCE(MAX(version), 0) + 1 AS next_version
FROM risk_policies
WHERE tenant_id = $1;

-- name: ArchiveActiveRiskPolicy :exec
UPDATE risk_policies
SET status = 'ARCHIVED'
WHERE tenant_id = $1 AND status = 'ACTIVE';

-- name: ActivateRiskPolicy :execrows
UPDATE risk_policies
SET status = 'ACTIVE', activated_at = $3
WHERE tenant_id = $1 AND id = $2 AND status = 'DRAFT';

-- name: InsertRiskDecision :exec
INSERT INTO risk_decisions (
    id, tenant_id, payment_id, policy_id, policy_version,
    decision, explanations, input, created_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: LatestRiskDecisionForPayment :one
SELECT id, tenant_id, payment_id, policy_id, policy_version,
       decision, explanations, input, created_at
FROM risk_decisions
WHERE tenant_id = $1 AND payment_id = $2
ORDER BY created_at DESC, id DESC
LIMIT 1;

-- name: GetRiskReviewForPayment :one
SELECT tenant_id, payment_id, status, actor, reason, created_at, resolved_at
FROM risk_reviews
WHERE tenant_id = $1 AND payment_id = $2;

-- name: InsertRiskReview :execrows
INSERT INTO risk_reviews (tenant_id, payment_id, status, actor, reason, created_at, resolved_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (tenant_id, payment_id) DO NOTHING;

-- name: ResolveRiskReview :execrows
UPDATE risk_reviews
SET status = $3, actor = $4, reason = $5, resolved_at = $6
WHERE tenant_id = $1 AND payment_id = $2 AND status = 'OPEN';
