package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"go.icco.me/etu-backend/internal/models"
	"golang.org/x/crypto/bcrypt"
)

func TestAPIKeyPostgresLastUsedThrottle(t *testing.T) {
	url := os.Getenv("STRIPE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("STRIPE_TEST_DATABASE_URL is not set")
	}
	conn, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	})
	conn.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	userID := models.GenerateCUID()
	keyID := models.GenerateCUID()
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		t.Fatal(err)
	}
	rawKey := "etu_" + hex.EncodeToString(secret)
	hash, err := bcrypt.GenerateFromPassword([]byte(rawKey), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO "User" (id, email) VALUES ($1, $2)`, userID, "alice-"+userID+"@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO "ApiKey" (id, "keyPrefix", "keyHash", "userId") VALUES ($1, $2, $3, $4)`, keyID, rawKey[:12], string(hash), userID); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name        string
		lastUsedAgo time.Duration
		wantUpdated bool
	}{
		{"recent use is not rewritten", 10 * time.Second, false},
		{"stale use is refreshed", 2 * time.Minute, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var before time.Time
			if err := conn.QueryRowContext(ctx, `UPDATE "ApiKey" SET "lastUsed" = now() - make_interval(secs => $1::float8) WHERE id = $2 RETURNING "lastUsed"`, tt.lastUsedAgo.Seconds(), keyID).Scan(&before); err != nil {
				t.Fatal(err)
			}
			got, err := (&Authenticator{db: conn}).VerifyAPIKey(ctx, rawKey)
			if err != nil || got != userID {
				t.Fatalf("VerifyAPIKey = %q, %v", got, err)
			}
			time.Sleep(200 * time.Millisecond)
			var after time.Time
			if err := conn.QueryRowContext(ctx, `SELECT "lastUsed" FROM "ApiKey" WHERE id = $1`, keyID).Scan(&after); err != nil {
				t.Fatal(err)
			}
			if updated := !after.Equal(before); updated != tt.wantUpdated {
				t.Fatalf("lastUsed updated = %v, want %v", updated, tt.wantUpdated)
			}
		})
	}
}
