package identitypostgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	identityapplication "github.com/ricardober93/nexo/internal/identity/application"
	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
	"github.com/ricardober93/nexo/internal/platform/postgres"
)

// APIKeyStore persists API keys and their hashes in PostgreSQL.
type APIKeyStore struct {
	pool *pgxpool.Pool
}

// NewAPIKeyStore builds a store over a pgx pool.
func NewAPIKeyStore(pool *pgxpool.Pool) *APIKeyStore {
	return &APIKeyStore{pool: pool}
}

func (s *APIKeyStore) querier(ctx context.Context) postgres.DBTX {
	return postgres.Querier(ctx, s.pool)
}

// CreateAPIKey inserts a new API key with its hashed secret.
func (s *APIKeyStore) CreateAPIKey(ctx context.Context, key identitydomain.APIKey, secretHash []byte) error {
	if err := postgres.RequireTenant(key.TenantID); err != nil {
		return err
	}
	scopes := make([]string, 0, len(key.Scopes))
	for _, scope := range key.Scopes {
		scopes = append(scopes, string(scope))
	}
	_, err := s.querier(ctx).Exec(ctx, `
		INSERT INTO identity_api_keys (
			id, tenant_id, merchant_id, name, prefix, secret_hash, scopes,
			created_at, revoked_at, last_used_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		key.ID, key.TenantID, key.MerchantID, key.Name, key.Prefix, secretHash, scopes,
		key.CreatedAt, key.RevokedAt, key.LastUsedAt,
	)
	if err != nil {
		return fmt.Errorf("create api key: %w", err)
	}
	return nil
}

// GetAPIKeyByID returns an API key and its secret hash by global key id. This
// is the pre-authentication lookup and uses the SECURITY DEFINER resolver so
// the tenant is discovered before a tenant transaction is opened; the direct
// identity_api_keys table remains protected by RLS.
func (s *APIKeyStore) GetAPIKeyByID(ctx context.Context, keyID string) (identitydomain.APIKey, []byte, error) {
	if keyID == "" {
		return identitydomain.APIKey{}, nil, identityapplication.ErrAPIKeyNotFound
	}
	row := s.querier(ctx).QueryRow(ctx, `
		SELECT id, tenant_id, merchant_id, name, prefix, secret_hash, scopes,
		       created_at, revoked_at, last_used_at
		FROM identity_resolve_api_key($1)`, keyID)
	key, hash, err := scanAPIKey(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return identitydomain.APIKey{}, nil, identityapplication.ErrAPIKeyNotFound
	}
	if err != nil {
		return identitydomain.APIKey{}, nil, fmt.Errorf("get api key: %w", err)
	}
	return key, hash, nil
}

// GetAPIKey returns an API key scoped to its tenant.
func (s *APIKeyStore) GetAPIKey(ctx context.Context, tenantID, keyID string) (identitydomain.APIKey, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return identitydomain.APIKey{}, err
	}
	key, _, err := s.getAPIKey(ctx, `WHERE tenant_id = $1 AND id = $2`, tenantID, keyID)
	return key, err
}

func (s *APIKeyStore) getAPIKey(ctx context.Context, where string, args ...any) (identitydomain.APIKey, []byte, error) {
	row := s.querier(ctx).QueryRow(ctx, `
		SELECT id, tenant_id, merchant_id, name, prefix, secret_hash, scopes,
		       created_at, revoked_at, last_used_at
		FROM identity_api_keys `+where, args...)
	key, hash, err := scanAPIKey(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return identitydomain.APIKey{}, nil, identityapplication.ErrAPIKeyNotFound
	}
	if err != nil {
		return identitydomain.APIKey{}, nil, fmt.Errorf("get api key: %w", err)
	}
	return key, hash, nil
}

// RevokeAPIKey marks a key as revoked if it is still active.
func (s *APIKeyStore) RevokeAPIKey(ctx context.Context, tenantID, keyID string, revokedAt time.Time) (bool, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return false, err
	}
	tag, err := s.querier(ctx).Exec(ctx, `
		UPDATE identity_api_keys
		SET revoked_at = $3
		WHERE tenant_id = $1 AND id = $2 AND revoked_at IS NULL`,
		tenantID, keyID, revokedAt)
	if err != nil {
		return false, fmt.Errorf("revoke api key: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// UpdateLastUsed records the last successful authentication of a key.
func (s *APIKeyStore) UpdateLastUsed(ctx context.Context, tenantID, keyID string, usedAt time.Time) error {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return err
	}
	if _, err := s.querier(ctx).Exec(ctx, `
		UPDATE identity_api_keys
		SET last_used_at = $3
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, keyID, usedAt); err != nil {
		return fmt.Errorf("update api key last used: %w", err)
	}
	return nil
}

// ListAPIKeys returns the keys of a tenant, newest first.
func (s *APIKeyStore) ListAPIKeys(ctx context.Context, tenantID string) ([]identitydomain.APIKey, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return nil, err
	}
	rows, err := s.querier(ctx).Query(ctx, `
		SELECT id, tenant_id, merchant_id, name, prefix, secret_hash, scopes,
		       created_at, revoked_at, last_used_at
		FROM identity_api_keys
		WHERE tenant_id = $1
		ORDER BY created_at DESC, id DESC`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list api keys: %w", err)
	}
	defer rows.Close()

	keys := make([]identitydomain.APIKey, 0)
	for rows.Next() {
		key, _, err := scanAPIKey(rows)
		if err != nil {
			return nil, fmt.Errorf("scan api key: %w", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate api keys: %w", err)
	}
	return keys, nil
}

type apiKeyScanner interface {
	Scan(dest ...any) error
}

func scanAPIKey(row apiKeyScanner) (identitydomain.APIKey, []byte, error) {
	var (
		key       identitydomain.APIKey
		hash      []byte
		scopes    []string
		createdAt time.Time
		revokedAt *time.Time
		lastUsed  *time.Time
	)
	if err := row.Scan(
		&key.ID, &key.TenantID, &key.MerchantID, &key.Name, &key.Prefix, &hash, &scopes,
		&createdAt, &revokedAt, &lastUsed,
	); err != nil {
		return identitydomain.APIKey{}, nil, err
	}
	key.Scopes = make([]identitydomain.Scope, 0, len(scopes))
	for _, scope := range scopes {
		key.Scopes = append(key.Scopes, identitydomain.Scope(scope))
	}
	key.CreatedAt = createdAt.UTC()
	if revokedAt != nil {
		t := revokedAt.UTC()
		key.RevokedAt = &t
	}
	if lastUsed != nil {
		t := lastUsed.UTC()
		key.LastUsedAt = &t
	}
	return key, hash, nil
}

var _ identityapplication.APIKeyStore = (*APIKeyStore)(nil)
