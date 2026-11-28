package db

import (
	"context"
	"database/sql/driver"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

type captureArg struct{ got *driver.Value }

func (c captureArg) Match(v driver.Value) bool { *c.got = v; return true }

func TestNotionKeyNotStoredPlaintextWhenEncryptionConfigured(t *testing.T) {
	t.Setenv("GCP_SECRET_NAME", "projects/example/secrets/missing")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "/nonexistent")
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	d, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	mock.ExpectQuery(`SELECT (.+) FROM "User"`).WithArgs("alice", 1).
		WillReturnRows(sqlmock.NewRows(userRowColumns).AddRow("alice", "alice@example.com", nil, "hash", "free", nil, now, nil, nil, nil, now))
	var stored driver.Value
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "User"`).WithArgs(captureArg{&stored}, sqlmock.AnyArg(), "alice").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	mock.ExpectQuery(`SELECT (.+) FROM "User"`).
		WillReturnRows(sqlmock.NewRows(userRowColumns).AddRow("alice", "alice@example.com", nil, "hash", "free", nil, now, nil, nil, nil, now))

	key := "secret_notion_key"
	_, err = d.UpdateUserSettingsWithAI(context.Background(), "alice", &key, nil, nil, nil, nil, nil)
	if stored == key {
		t.Fatal("Notion key stored in plaintext")
	}
	if err == nil {
		t.Fatal("expected an error when the encryption key is unavailable")
	}
}
