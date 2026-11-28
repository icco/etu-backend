package auth

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/go-cmp/cmp"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestVerifyAPIKeyMalformed(t *testing.T) {
	tests := []struct {
		name string
		key  string
	}{
		{"empty", ""},
		{"prefix only", "etu_"},
		{"short", "etu_x"},
		{"eleven chars", "etu_1234567"},
		{"too short hex", "etu_" + strings.Repeat("a", 63)},
		{"too long hex", "etu_" + strings.Repeat("a", 65)},
		{"non hex", "etu_" + strings.Repeat("g", 64)},
		{"uppercase hex", "etu_" + strings.Repeat("A", 64)},
		{"wrong prefix", "abc_" + strings.Repeat("a", 64)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			mock.ExpectClose()
			defer func() {
				if err := conn.Close(); err != nil {
					t.Errorf("close: %v", err)
				}
				if err := mock.ExpectationsWereMet(); err != nil {
					t.Errorf("unexpected db calls: %v", err)
				}
			}()
			a := &Authenticator{db: conn}

			got, err := a.VerifyAPIKey(context.Background(), tt.key)
			if diff := cmp.Diff("", got); diff != "" {
				t.Errorf("userID mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(codes.Unauthenticated, status.Code(err)); diff != "" {
				t.Errorf("code mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestVerifyAPIKeyCachesSuccess(t *testing.T) {
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	rawKey := "etu_" + strings.Repeat("a", 64)
	hash, err := bcrypt.GenerateFromPassword([]byte(rawKey), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery(`FROM "ApiKey"`).WithArgs(rawKey[:12]).
		WillReturnRows(sqlmock.NewRows([]string{"id", "keyHash", "userId"}).AddRow("key-1", string(hash), "alice"))
	mock.ExpectExec(`UPDATE "ApiKey"`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT EXISTS`).WithArgs("key-1", "alice").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	a := &Authenticator{db: conn}
	for i := range 2 {
		got, err := a.VerifyAPIKey(context.Background(), rawKey)
		if err != nil || got != "alice" {
			t.Fatalf("call %d: VerifyAPIKey = %q, %v", i, got, err)
		}
	}

	mock.ExpectQuery(`SELECT EXISTS`).WithArgs("key-1", "alice").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	if _, err := a.VerifyAPIKey(context.Background(), rawKey); !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("revoked key: err = %v, want ErrInvalidAPIKey", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
