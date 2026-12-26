// Package postgres implements routing persistence over PostgreSQL.
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ricardober93/nexo/internal/platform/idgen"
	"github.com/ricardober93/nexo/internal/platform/postgres"
	"github.com/ricardober93/nexo/internal/routing/application"
	"github.com/ricardober93/nexo/internal/routing/domain"
)

// Repository persists routing policies and decisions.
type Repository struct{ pool *pgxpool.Pool }

// NewRepository builds a routing repository.
func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

type policyConfig struct {
	AllowedProviders []string `json:"allowed_providers,omitempty"`
	MinSuccessRate   float64  `json:"min_success_rate,omitempty"`
	MaxLatencyP95Ms  int      `json:"max_latency_p95_ms,omitempty"`
}

func scanPolicy(row pgx.Row) (domain.Policy, error) {
	var p domain.Policy
	var status, strategy string
	var raw []byte
	var activated *time.Time
	err := row.Scan(&p.ID, &p.TenantID, &p.Version, &status, &strategy, &raw, &p.CreatedAt, &activated)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Policy{}, application.ErrPolicyNotFound
	}
	if err != nil {
		return domain.Policy{}, err
	}
	p.Status = domain.PolicyStatus(status)
	p.Strategy = domain.Strategy(strategy)
	p.ActivatedAt = activated
	if len(raw) > 0 {
		var cfg policyConfig
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return domain.Policy{}, fmt.Errorf("decode routing policy config: %w", err)
		}
		p.AllowedProviders = cfg.AllowedProviders
		p.MinSuccessRate = cfg.MinSuccessRate
		p.MaxLatencyP95Ms = cfg.MaxLatencyP95Ms
	}
	return p, nil
}

func (r *Repository) ActivePolicy(ctx context.Context, tenantID string) (domain.Policy, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Policy{}, err
	}
	row := postgres.Querier(ctx, r.pool).QueryRow(ctx, `
		SELECT id, tenant_id, version, status, strategy, config, created_at, activated_at
		FROM routing_policies WHERE tenant_id = $1 AND status = 'ACTIVE'`, tenantID)
	p, err := scanPolicy(row)
	if errors.Is(err, application.ErrPolicyNotFound) {
		return domain.Policy{}, err
	}
	if err != nil {
		return domain.Policy{}, fmt.Errorf("get active routing policy: %w", err)
	}
	return p, nil
}

func (r *Repository) GetPolicy(ctx context.Context, tenantID, policyID string) (domain.Policy, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Policy{}, err
	}
	row := postgres.Querier(ctx, r.pool).QueryRow(ctx, `
		SELECT id, tenant_id, version, status, strategy, config, created_at, activated_at
		FROM routing_policies WHERE tenant_id = $1 AND id = $2`, tenantID, policyID)
	p, err := scanPolicy(row)
	if err != nil {
		return domain.Policy{}, err
	}
	return p, nil
}

func (r *Repository) ListPolicies(ctx context.Context, tenantID, status string) ([]domain.Policy, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return nil, err
	}
	rows, err := postgres.Querier(ctx, r.pool).Query(ctx, `
		SELECT id, tenant_id, version, status, strategy, config, created_at, activated_at
		FROM routing_policies WHERE tenant_id = $1 AND ($2 = '' OR status = $2)
		ORDER BY version ASC`, tenantID, status)
	if err != nil {
		return nil, fmt.Errorf("list routing policies: %w", err)
	}
	defer rows.Close()
	out := make([]domain.Policy, 0)
	for rows.Next() {
		p, err := scanPolicy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *Repository) UpdatePolicy(ctx context.Context, p domain.Policy) error {
	if err := postgres.RequireTenant(p.TenantID); err != nil {
		return err
	}
	raw, err := json.Marshal(policyConfig{AllowedProviders: p.AllowedProviders, MinSuccessRate: p.MinSuccessRate, MaxLatencyP95Ms: p.MaxLatencyP95Ms})
	if err != nil {
		return err
	}
	tag, err := postgres.Querier(ctx, r.pool).Exec(ctx, `
		UPDATE routing_policies
		SET strategy = $3, config = $4::jsonb, status = $5, activated_at = $6
		WHERE tenant_id = $1 AND id = $2`,
		p.TenantID, p.ID, string(p.Strategy), string(raw), string(p.Status), p.ActivatedAt)
	if err != nil {
		return fmt.Errorf("update routing policy: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return application.ErrPolicyNotFound
	}
	return nil
}

func (r *Repository) CreatePolicy(ctx context.Context, p domain.Policy) error {
	if err := postgres.RequireTenant(p.TenantID); err != nil {
		return err
	}
	raw, err := json.Marshal(policyConfig{AllowedProviders: p.AllowedProviders, MinSuccessRate: p.MinSuccessRate, MaxLatencyP95Ms: p.MaxLatencyP95Ms})
	if err != nil {
		return err
	}
	_, err = postgres.Querier(ctx, r.pool).Exec(ctx, `
		INSERT INTO routing_policies (id, tenant_id, version, status, strategy, config, created_at, activated_at)
		VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7,$8)`,
		p.ID, p.TenantID, p.Version, string(p.Status), string(p.Strategy), string(raw), p.CreatedAt.UTC(), p.ActivatedAt)
	if err != nil {
		return fmt.Errorf("create routing policy: %w", err)
	}
	return nil
}

// EnsureDefaultPolicy inserts the default policy with ON CONFLICT DO NOTHING
// and returns the tenant's active policy, so concurrent first authorizations
// do not fail on the version/active unique constraints.
func (r *Repository) EnsureDefaultPolicy(ctx context.Context, tenantID string, p domain.Policy) (domain.Policy, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Policy{}, err
	}
	raw, err := json.Marshal(policyConfig{AllowedProviders: p.AllowedProviders, MinSuccessRate: p.MinSuccessRate, MaxLatencyP95Ms: p.MaxLatencyP95Ms})
	if err != nil {
		return domain.Policy{}, err
	}
	if _, err := postgres.Querier(ctx, r.pool).Exec(ctx, `
		INSERT INTO routing_policies (id, tenant_id, version, status, strategy, config, created_at, activated_at)
		VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7,$8)
		ON CONFLICT DO NOTHING`,
		p.ID, p.TenantID, p.Version, string(p.Status), string(p.Strategy), string(raw), p.CreatedAt.UTC(), p.ActivatedAt); err != nil {
		return domain.Policy{}, fmt.Errorf("ensure default routing policy: %w", err)
	}
	return r.ActivePolicy(ctx, tenantID)
}

func (r *Repository) ArchiveActive(ctx context.Context, tenantID string, now time.Time) error {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return err
	}
	_, err := postgres.Querier(ctx, r.pool).Exec(ctx, `
		UPDATE routing_policies SET status = 'ARCHIVED'
		WHERE tenant_id = $1 AND status = 'ACTIVE'`, tenantID)
	return err
}

func (r *Repository) NextVersion(ctx context.Context, tenantID string) (int, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return 0, err
	}
	var version int
	err := postgres.Querier(ctx, r.pool).QueryRow(ctx, `
		SELECT coalesce(max(version), 0) + 1 FROM routing_policies WHERE tenant_id = $1`, tenantID).Scan(&version)
	return version, err
}

func (r *Repository) Save(ctx context.Context, tenantID, paymentID string, d domain.Decision, now time.Time) error {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return err
	}
	ranked, err := json.Marshal(d.Ranked)
	if err != nil {
		return err
	}
	excluded, err := json.Marshal(d.Excluded)
	if err != nil {
		return err
	}
	operation := d.Operation
	if operation == "" {
		operation = "AUTHORIZE"
	}
	decisionID := idgen.UUIDv7{}.NewID("rdec")
	_, err = postgres.Querier(ctx, r.pool).Exec(ctx, `
		INSERT INTO routing_decisions (
			id, tenant_id, payment_id, operation, policy_id, policy_version,
			selected_provider_id, ranked, excluded, explanation, created_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9::jsonb,$10,$11)`,
		decisionID, tenantID, paymentID, operation,
		d.PolicyID, d.PolicyVersion, d.ProviderID, string(ranked), string(excluded), d.Explanation, now.UTC())
	if err != nil {
		return fmt.Errorf("save routing decision: %w", err)
	}
	return nil
}

func (r *Repository) LatestForPayment(ctx context.Context, tenantID, paymentID string) (domain.Decision, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Decision{}, err
	}
	var d domain.Decision
	var ranked, excluded []byte
	err := postgres.Querier(ctx, r.pool).QueryRow(ctx, `
		SELECT operation, selected_provider_id, policy_id, policy_version, ranked, excluded, explanation
		FROM routing_decisions WHERE tenant_id = $1 AND payment_id = $2
		ORDER BY created_at DESC, id DESC LIMIT 1`, tenantID, paymentID).Scan(
		&d.Operation, &d.ProviderID, &d.PolicyID, &d.PolicyVersion, &ranked, &excluded, &d.Explanation)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Decision{}, application.ErrDecisionNotFound
	}
	if err != nil {
		return domain.Decision{}, fmt.Errorf("get routing decision: %w", err)
	}
	_ = json.Unmarshal(ranked, &d.Ranked)
	_ = json.Unmarshal(excluded, &d.Excluded)
	if d.Ranked == nil {
		d.Ranked = []string{}
	}
	if d.Excluded == nil {
		d.Excluded = []domain.Exclusion{}
	}
	return d, nil
}

var (
	_ application.PolicyRepository   = (*Repository)(nil)
	_ application.DecisionRepository = (*Repository)(nil)
)
