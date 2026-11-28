package service

import (
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// MaxNoteContentSize is the largest note text, in bytes, CreateNote and UpdateNote accept.
const MaxNoteContentSize = 1 << 20

func checkContentSize(content string) error {
	if len(content) > MaxNoteContentSize {
		return status.Errorf(codes.InvalidArgument, "content too large: %d bytes (max %d)", len(content), MaxNoteContentSize)
	}
	return nil
}
