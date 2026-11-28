package service

import (
	"context"
	"strings"
	"testing"

	pb "go.icco.me/etu-backend/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestNoteContentSizeCap(t *testing.T) {
	s := NewNotesService(nil, nil, nil, "")
	big := strings.Repeat("a", 1<<20+1)
	if _, err := s.CreateNote(context.Background(), &pb.CreateNoteRequest{UserId: "alice", Content: big}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("CreateNote: %v", err)
	}
	if _, err := s.UpdateNote(context.Background(), &pb.UpdateNoteRequest{UserId: "alice", Id: "n1", Content: &big}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("UpdateNote: %v", err)
	}
}
