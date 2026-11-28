package service

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"go.icco.me/etu-backend/internal/auth"
	"go.icco.me/etu-backend/internal/db"
	pb "go.icco.me/etu-backend/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestVerifyApiKeyRPCSharesAuthenticator(t *testing.T) {
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	database, err := db.NewFromConn(conn)
	if err != nil {
		t.Fatal(err)
	}
	s := NewApiKeysService(database)
	if _, err := s.VerifyApiKey(context.Background(), &pb.VerifyApiKeyRequest{RawKey: "etu_x"}); status.Code(err) != codes.Internal {
		t.Fatalf("unconfigured verifier: %v", err)
	}
	a, err := auth.NewFromDB(database)
	if err != nil {
		t.Fatal(err)
	}
	s.SetVerifier(a)
	resp, err := s.VerifyApiKey(context.Background(), &pb.VerifyApiKeyRequest{RawKey: "etu_x"})
	if err != nil || resp.Valid {
		t.Fatalf("malformed key: %v, %v", resp, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
