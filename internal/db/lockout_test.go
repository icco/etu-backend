package db

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestRecordFailedLogin(t *testing.T) {
	for _, tc := range []struct {
		name    string
		rows    int64
		wantErr bool
	}{
		{name: "increments atomically", rows: 1},
		{name: "missing user", rows: 0, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sqlDB, mock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("sqlmock.New: %v", err)
			}
			defer func() { _ = sqlDB.Close() }()
			db, err := NewFromConn(sqlDB)
			if err != nil {
				t.Fatalf("NewFromConn: %v", err)
			}
			mock.ExpectBegin()
			mock.ExpectExec(`UPDATE "User" SET "failedLoginAttempts"="failedLoginAttempts" \+ 1,"lastFailedLogin"=\$1 WHERE id = \$2`).
				WithArgs(sqlmock.AnyArg(), "user123").
				WillReturnResult(sqlmock.NewResult(0, tc.rows))
			mock.ExpectCommit()
			err = db.RecordFailedLogin(context.Background(), "user123")
			if (err != nil) != tc.wantErr {
				t.Fatalf("RecordFailedLogin err = %v, wantErr %v", err, tc.wantErr)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Errorf("unfulfilled mock expectations: %v", err)
			}
		})
	}
}

func TestRecordSuccessfulLogin(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "User"`).
		WithArgs(0, nil, sqlmock.AnyArg(), "user123").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ctx := context.Background()
	err = db.RecordSuccessfulLogin(ctx, "user123")
	if err != nil {
		t.Fatalf("RecordSuccessfulLogin: %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

