package identityjwt

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"time"

	identityapplication "github.com/ricardober93/nexo/internal/identity/application"
	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
)

const devKeyID = "dev-key-1"

// DevIssuer is the local development OIDC issuer. It signs RS256 tokens and
// publishes its public JWKS; it is not meant for production.
type DevIssuer struct {
	key      *rsa.PrivateKey
	kid      string
	issuer   string
	audience string
	now      func() time.Time
}

// NewDevIssuer generates a development RSA key pair.
func NewDevIssuer(issuer, audience string) (*DevIssuer, error) {
	if issuer == "" || audience == "" {
		return nil, fmt.Errorf("dev issuer: issuer and audience are required")
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("dev issuer: generate key: %w", err)
	}
	return &DevIssuer{
		key:      key,
		kid:      devKeyID,
		issuer:   issuer,
		audience: audience,
		now:      time.Now,
	}, nil
}

// JWKSHandler serves the public JWKS document.
func (d *DevIssuer) JWKSHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		eBytes := big.NewInt(int64(d.key.PublicKey.E)).Bytes()
		doc := jwksDocument{Keys: []jwk{{
			Kty: "RSA",
			Kid: d.kid,
			Alg: algRS256,
			Use: "sig",
			N:   base64.RawURLEncoding.EncodeToString(d.key.N.Bytes()),
			E:   base64.RawURLEncoding.EncodeToString(eBytes),
		}}}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)
	})
}

// SignClaims are the claims signed by the development issuer.
type SignClaims struct {
	Subject    string
	TenantID   string
	MerchantID string
	Roles      []string
	Scopes     []string
	Issuer     string
	Audience   string
	IssuedAt   time.Time
	NotBefore  time.Time
	ExpiresAt  time.Time
}

// Sign issues an RS256 JWT.
func (d *DevIssuer) Sign(claims SignClaims) (string, error) {
	now := d.now().UTC()
	issuedAt := claims.IssuedAt
	if issuedAt.IsZero() {
		issuedAt = now
	}
	expiresAt := claims.ExpiresAt
	if expiresAt.IsZero() {
		expiresAt = now.Add(time.Hour)
	}
	issuer := claims.Issuer
	if issuer == "" {
		issuer = d.issuer
	}
	audience := claims.Audience
	if audience == "" {
		audience = d.audience
	}
	header := jwtHeader{Alg: algRS256, Kid: d.kid, Typ: "JWT"}
	payload := map[string]any{
		"iss":         issuer,
		"aud":         audience,
		"sub":         claims.Subject,
		"tenant_id":   claims.TenantID,
		"merchant_id": claims.MerchantID,
		"roles":       claims.Roles,
		"scopes":      claims.Scopes,
		"iat":         issuedAt.Unix(),
		"exp":         expiresAt.Unix(),
	}
	if !claims.NotBefore.IsZero() {
		payload["nbf"] = claims.NotBefore.Unix()
	}
	headerBytes, err := json.Marshal(header)
	if err != nil {
		return "", fmt.Errorf("dev issuer: encode header: %w", err)
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("dev issuer: encode payload: %w", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(headerBytes) + "." + base64.RawURLEncoding.EncodeToString(payloadBytes)
	digest := sha256.Sum256([]byte(signingInput))
	signature, err := rsa.SignPKCS1v15(rand.Reader, d.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("dev issuer: sign token: %w", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

// Verify implements TokenVerifier using the development public key.
func (d *DevIssuer) Verify(ctx context.Context, rawToken string) (identitydomain.Principal, error) {
	return verifyToken(ctx, rawToken, d.issuer, d.audience, d.now, func(_ context.Context, kid, alg string) (verificationKey, bool, error) {
		if kid != d.kid || alg != algRS256 {
			return verificationKey{}, false, nil
		}
		return verificationKey{alg: algRS256, rsa: &d.key.PublicKey}, true, nil
	})
}

var (
	_ identityapplication.TokenVerifier = (*DevIssuer)(nil)
)
