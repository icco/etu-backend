package service

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestNoteCreatedAt(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	past := now.Add(-26 * time.Hour)
	tests := []struct {
		name string
		in   *timestamppb.Timestamp
		want time.Time
	}{
		{"unset uses now", nil, now},
		{"past is kept", timestamppb.New(past), past},
		{"future uses now", timestamppb.New(now.Add(time.Hour)), now},
		{"invalid uses now", &timestamppb.Timestamp{Seconds: 1, Nanos: -1}, now},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := noteCreatedAt(tt.in, now); !got.Equal(tt.want) {
				t.Errorf("noteCreatedAt = %v, want %v", got, tt.want)
			}
		})
	}
}
