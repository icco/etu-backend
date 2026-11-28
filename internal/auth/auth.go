package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"regexp"
	"sync"
	"time"

	"go.icco.me/etu-backend/internal/db"
	"go.icco.me/gutil/logging"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var apiKeyPattern = regexp.MustCompile(`^etu_[0-9a-f]{64}$`)

// ContextKey is the type used for context keys in authentication.
// Exported so all packages use the same type for context key comparison.
type ContextKey string

const (
	// UserIDKey is the context key for storing the authenticated user ID
	UserIDKey ContextKey = "userID"
	// AuthTypeKey is the context key for storing the authentication type
	AuthTypeKey ContextKey = "authType"
)

// GetUserID extracts the user ID from context
func GetUserID(ctx context.Context) (string, error) {
	userID, ok := ctx.Value(UserIDKey).(string)
	if !ok || userID == "" {
		return "", fmt.Errorf("user ID not found in context")
	}
	return userID, nil
}

// GetAuthType extracts the authentication type from context ("m2m" or "apikey")
func GetAuthType(ctx context.Context) string {
	authType, ok := ctx.Value(AuthTypeKey).(string)
	if !ok {
		return ""
	}
	return authType
}

// IsM2MAuth returns true if the request was authenticated via M2M token
func IsM2MAuth(ctx context.Context) bool {
	return GetAuthType(ctx) == "m2m"
}

// SetAuthContext adds authentication info to the context
func SetAuthContext(ctx context.Context, userID, authType string) context.Context {
	ctx = context.WithValue(ctx, UserIDKey, userID)
	ctx = context.WithValue(ctx, AuthTypeKey, authType)
	return ctx
}

// ErrInvalidAPIKey is returned when a key is malformed or matches no stored key.
var ErrInvalidAPIKey = status.Error(codes.Unauthenticated, "invalid API key")

const (
	apiKeyCacheTTL  = 30 * time.Second
	apiKeyCacheSize = 4096
)

type cachedAPIKey struct {
	keyID   string
	userID  string
	expires time.Time
}

// Authenticator handles API key authentication.
// Loggers are sourced from per-call ctx via gutil/logging.
type Authenticator struct {
	db    *sql.DB
	mu    sync.Mutex
	cache map[[sha256.Size]byte]cachedAPIKey
}

// NewFromDB creates an Authenticator on the shared database pool.
func NewFromDB(database *db.DB) (*Authenticator, error) {
	conn, err := database.SQL()
	if err != nil {
		return nil, fmt.Errorf("failed to get database pool: %w", err)
	}
	return &Authenticator{db: conn}, nil
}

// VerifyAPIKey verifies an API key and returns the associated user ID.
// API keys have the format: etu_<64 hex characters>. Successful bcrypt
// comparisons are cached briefly so bcrypt does not run on every RPC, but the
// key row is still checked each time so revocation takes effect immediately.
func (a *Authenticator) VerifyAPIKey(ctx context.Context, apiKey string) (string, error) {
	if !apiKeyPattern.MatchString(apiKey) {
		return "", ErrInvalidAPIKey
	}

	digest := sha256.Sum256([]byte(apiKey))
	now := time.Now()
	if entry, ok := a.cached(digest, now); ok {
		var exists bool
		if err := a.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM "ApiKey" WHERE id = $1 AND "userId" = $2)`, entry.keyID, entry.userID).Scan(&exists); err != nil {
			return "", fmt.Errorf("failed to check API key: %w", err)
		}
		if exists {
			return entry.userID, nil
		}
		a.forget(digest)
		return "", ErrInvalidAPIKey
	}

	rows, err := a.db.QueryContext(ctx, `
		SELECT id, "keyHash", "userId"
		FROM "ApiKey"
		WHERE "keyPrefix" = $1
	`, apiKey[:12])
	if err != nil {
		return "", fmt.Errorf("failed to query API keys: %w", err)
	}
	candidates, err := scanAPIKeys(rows)
	if err != nil {
		return "", err
	}

	l := logging.FromContext(ctx)
	for _, k := range candidates {
		if err := bcrypt.CompareHashAndPassword([]byte(k.hash), []byte(apiKey)); err == nil {
			if _, err := a.db.ExecContext(ctx, `
				UPDATE "ApiKey" SET "lastUsed" = now()
				WHERE id = $1 AND ("lastUsed" IS NULL OR "lastUsed" < now() - interval '1 minute')
			`, k.id); err != nil {
				l.Warnw("failed to update API key lastUsed", zap.Error(err), "key_id", k.id)
			}
			a.store(digest, k.id, k.userID, now)
			return k.userID, nil
		}
	}

	return "", ErrInvalidAPIKey
}

func (a *Authenticator) cached(digest [sha256.Size]byte, now time.Time) (cachedAPIKey, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	entry, ok := a.cache[digest]
	if !ok || !now.Before(entry.expires) {
		return cachedAPIKey{}, false
	}
	return entry, true
}

func (a *Authenticator) forget(digest [sha256.Size]byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.cache, digest)
}

func (a *Authenticator) store(digest [sha256.Size]byte, keyID, userID string, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cache == nil {
		a.cache = make(map[[sha256.Size]byte]cachedAPIKey)
	}
	if len(a.cache) >= apiKeyCacheSize {
		for k, v := range a.cache {
			if !now.Before(v.expires) {
				delete(a.cache, k)
			}
		}
	}
	if len(a.cache) >= apiKeyCacheSize {
		clear(a.cache)
	}
	a.cache[digest] = cachedAPIKey{keyID: keyID, userID: userID, expires: now.Add(apiKeyCacheTTL)}
}

type apiKeyRow struct{ id, hash, userID string }

// scanAPIKeys drains and closes rows so no pooled connection is held during bcrypt or the lastUsed update.
func scanAPIKeys(rows *sql.Rows) (_ []apiKeyRow, err error) {
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("failed to close API key rows: %w", closeErr)
		}
	}()
	var keys []apiKeyRow
	for rows.Next() {
		var k apiKeyRow
		if err := rows.Scan(&k.id, &k.hash, &k.userID); err != nil {
			return nil, fmt.Errorf("failed to scan API key: %w", err)
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating API keys: %w", err)
	}
	return keys, nil
}
