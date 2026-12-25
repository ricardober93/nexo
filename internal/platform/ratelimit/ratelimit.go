// Package ratelimit implements in-process tenant and API key rate limiting.
// The RateLimiter interface can be replaced by a distributed implementation
// (for example Redis) without touching HTTP handlers.
package ratelimit

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
	"github.com/ricardober93/nexo/internal/platform/auth"
	"github.com/ricardober93/nexo/internal/platform/problem"
)

// RateLimiter decides whether a request for a tenant and optional API key is
// allowed. When denied, retryAfter is the time until the next token.
type RateLimiter interface {
	Allow(tenantID, keyID string) (allowed bool, retryAfter time.Duration)
}

// Decision is the detailed outcome used to render rate limit headers.
type Decision struct {
	Allowed    bool
	RetryAfter time.Duration
	Limit      int
	Remaining  int
}

// DecisionLimiter is implemented by limiters that can report headers.
type DecisionLimiter interface {
	RateLimiter
	Check(tenantID, keyID string) Decision
}

// Config configures a TokenBucketLimiter.
type Config struct {
	TenantLimit int
	APIKeyLimit int
	Window      time.Duration
}

type bucket struct {
	tokens   float64
	lastSeen time.Time
}

// TokenBucketLimiter keeps one token bucket per tenant and one per API key.
type TokenBucketLimiter struct {
	mu          sync.Mutex
	tenantLimit int
	apiKeyLimit int
	window      time.Duration
	now         func() time.Time
	buckets     map[string]*bucket
}

// NewTokenBucketLimiter builds an in-memory token bucket limiter. APIKeyLimit
// falls back to TenantLimit when not positive.
func NewTokenBucketLimiter(cfg Config) *TokenBucketLimiter {
	if cfg.TenantLimit <= 0 {
		cfg.TenantLimit = 1
	}
	if cfg.APIKeyLimit <= 0 {
		cfg.APIKeyLimit = cfg.TenantLimit
	}
	if cfg.Window <= 0 {
		cfg.Window = time.Minute
	}
	return &TokenBucketLimiter{
		tenantLimit: cfg.TenantLimit,
		apiKeyLimit: cfg.APIKeyLimit,
		window:      cfg.Window,
		now:         time.Now,
		buckets:     make(map[string]*bucket),
	}
}

// Allow implements RateLimiter.
func (l *TokenBucketLimiter) Allow(tenantID, keyID string) (bool, time.Duration) {
	decision := l.Check(tenantID, keyID)
	return decision.Allowed, decision.RetryAfter
}

// Check returns the detailed rate limit decision.
func (l *TokenBucketLimiter) Check(tenantID, keyID string) Decision {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	tenantKey := "tenant:" + tenantID
	tenantBucket := l.refill(tenantKey, l.tenantLimit, now)
	tenantTokens := tenantBucket.tokens

	var (
		keyTokens     float64
		keyBucket     *bucket
		keyLimit      int
		keyLimited    bool
		keyRetryAfter time.Duration
	)
	if keyID != "" {
		keyLimit = l.apiKeyLimit
		keyBucket = l.refill("api_key:"+keyID, keyLimit, now)
		keyTokens = keyBucket.tokens
		if keyTokens < 1 {
			keyLimited = true
			keyRetryAfter = retryAfter(keyTokens, keyLimit, l.window)
		}
	}

	if tenantTokens < 1 {
		return Decision{
			Allowed:    false,
			RetryAfter: retryAfter(tenantTokens, l.tenantLimit, l.window),
			Limit:      l.tenantLimit,
			Remaining:  0,
		}
	}
	if keyLimited {
		return Decision{
			Allowed:    false,
			RetryAfter: keyRetryAfter,
			Limit:      keyLimit,
			Remaining:  0,
		}
	}

	tenantBucket.tokens -= 1
	remaining := tenantBucket.tokens
	if keyBucket != nil {
		keyBucket.tokens -= 1
		if keyBucket.tokens < remaining {
			remaining = keyBucket.tokens
		}
	}
	limit := l.tenantLimit
	if keyID != "" && keyLimit < limit {
		limit = keyLimit
	}
	return Decision{
		Allowed:   true,
		Limit:     limit,
		Remaining: int(math.Floor(remaining)),
	}
}

func (l *TokenBucketLimiter) refill(key string, limit int, now time.Time) *bucket {
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: float64(limit), lastSeen: now}
		l.buckets[key] = b
		return b
	}
	elapsed := now.Sub(b.lastSeen)
	if elapsed > 0 {
		rate := float64(limit) / l.window.Seconds()
		b.tokens += elapsed.Seconds() * rate
		if b.tokens > float64(limit) {
			b.tokens = float64(limit)
		}
		b.lastSeen = now
	}
	return b
}

func retryAfter(tokens float64, limit int, window time.Duration) time.Duration {
	if tokens >= 1 {
		return 0
	}
	rate := float64(limit) / window.Seconds()
	if rate <= 0 {
		return window
	}
	seconds := (1 - tokens) / rate
	wait := time.Duration(seconds * float64(time.Second))
	if wait <= 0 {
		return time.Millisecond
	}
	return wait
}

// Middleware applies the rate limit after authentication using the tenant and
// the API key id of the authenticated principal.
func Middleware(limiter RateLimiter) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if limiter == nil {
				next.ServeHTTP(w, r)
				return
			}
			principal, ok := auth.PrincipalFrom(r.Context())
			if !ok {
				next.ServeHTTP(w, r)
				return
			}
			keyID := apiKeyID(principal)
			var decision Decision
			if detailed, ok := limiter.(DecisionLimiter); ok {
				decision = detailed.Check(principal.TenantID, keyID)
			} else {
				allowed, retry := limiter.Allow(principal.TenantID, keyID)
				decision = Decision{Allowed: allowed, RetryAfter: retry}
			}
			if decision.Limit > 0 {
				w.Header().Set("X-RateLimit-Limit", strconv.Itoa(decision.Limit))
				w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(max(0, decision.Remaining)))
			}
			if !decision.Allowed {
				seconds := int(math.Ceil(decision.RetryAfter.Seconds()))
				if seconds < 1 {
					seconds = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(seconds))
				problem.Write(w, r, problem.Problem{
					Status: http.StatusTooManyRequests,
					Code:   "RATE_LIMITED",
					Title:  "Too many requests",
					Detail: "rate limit exceeded; retry later",
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func apiKeyID(p identitydomain.Principal) string {
	if p.AuthMethod != "api_key" {
		return ""
	}
	return strings.TrimPrefix(p.Subject, "api_key:")
}
