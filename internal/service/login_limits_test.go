package service

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"go.icco.me/etu-backend/internal/db"
	pb "go.icco.me/etu-backend/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestLoginLimitsAccountAndRefill(t *testing.T) {
	l := newLoginLimits()
	now := time.Now()
	for range 5 {
		if !l.acquire("Test@example.com", now) {
			t.Fatal("burst denied")
		}
		l.release()
	}
	if l.acquire(" test@EXAMPLE.com ", now) {
		t.Fatal("normalized account bypassed limit")
	}
	if !l.acquire("test@example.com", now.Add(12*time.Second)) {
		t.Fatal("quota did not refill")
	}
	l.release()
}

func TestLoginLimitsConcurrent(t *testing.T) {
	l := newLoginLimits()
	var allowed atomic.Int32
	var wg sync.WaitGroup
	now := time.Now()
	for range 100 {
		wg.Go(func() {
			if l.acquire("test@example.com", now) {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if allowed.Load() != 4 {
		t.Fatalf("in-flight calls = %d, want 4", allowed.Load())
	}
	for range allowed.Load() {
		l.release()
	}
	if !l.acquire("test@example.com", now.Add(time.Minute)) {
		t.Fatal("in-flight slots were not released")
	}
	l.release()
}

func TestLoginThrottledBeforeDatabaseAccess(t *testing.T) {
	s := NewAuthService(nil) // Any database access would panic.
	now := time.Now()
	for range 5 {
		if !s.loginLimits.acquire(testEmail, now) {
			t.Fatal("burst denied")
		}
		s.loginLimits.release()
	}
	_, err := s.Login(context.Background(), &pb.AuthenticateRequest{Email: testEmail, Password: testPassword})
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("got %v", err)
	}
}

func TestLoginFloodingIPDoesNotBlockOtherIPs(t *testing.T) {
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	mock.MatchExpectationsInOrder(false)
	database, err := db.NewFromConn(conn)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewAuthService(database)
	from := func(ip string) context.Context {
		return metadata.NewIncomingContext(context.Background(), metadata.Pairs("x-forwarded-for", ip))
	}
	for i := range 100 {
		email := fmt.Sprintf("alice%d@example.com", i)
		mock.ExpectQuery(`SELECT \* FROM "User"`).WithArgs(email, 1).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		_, _ = svc.Login(from("192.0.2.1"), &pb.AuthenticateRequest{Email: email, Password: testPassword})
	}
	mock.ExpectQuery(`SELECT \* FROM "User"`).WithArgs("bob@example.com", 1).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	if _, err := svc.Login(from("198.51.100.7"), &pb.AuthenticateRequest{Email: "bob@example.com", Password: testPassword}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("other IP was blocked: %v", err)
	}
}
