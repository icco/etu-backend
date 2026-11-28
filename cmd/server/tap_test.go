package main

import (
	"context"
	"net"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"go.icco.me/etu-backend/internal/auth"
	"go.icco.me/etu-backend/internal/service"
	pb "go.icco.me/etu-backend/proto"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

type rawCodec struct{}

func (rawCodec) Marshal(v any) ([]byte, error)      { return *v.(*[]byte), nil }
func (rawCodec) Unmarshal(data []byte, v any) error { *v.(*[]byte) = data; return nil }
func (rawCodec) Name() string                       { return "proto" }

// An undecodable body distinguishes rejection before decoding (Unauthenticated) from after it (Internal).
func TestUnauthenticatedRejectedBeforeDecode(t *testing.T) {
	server, err := newGRPCServer(prometheus.NewRegistry(), nil, &auth.M2MConfig{}, auth.Paywall{}, zap.NewNop().Sugar())
	if err != nil {
		t.Fatal(err)
	}
	pb.RegisterNotesServiceServer(server, service.NewNotesService(nil, nil, nil, ""))
	pb.RegisterAuthServiceServer(server, service.NewAuthService(nil))
	lis := bufconn.Listen(1 << 20)
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	cc, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(rawCodec{})))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cc.Close() })
	garbage := []byte{0xff, 0xff, 0xff}
	tests := []struct {
		method string
		want   codes.Code
	}{
		{"/etu.NotesService/CreateNote", codes.Unauthenticated},
		{"/etu.AuthService/Login", codes.Internal},
	}
	for _, tt := range tests {
		var out []byte
		if err := cc.Invoke(context.Background(), tt.method, &garbage, &out); status.Code(err) != tt.want {
			t.Errorf("%s: got %v, want %v", tt.method, err, tt.want)
		}
	}
}
