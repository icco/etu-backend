package db

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"go.icco.me/etu-backend/internal/models"
)

func pgAIUser(ctx context.Context, t *testing.T, d *DB, conn *sql.DB, status string, pastDueAgo time.Duration) string {
	t.Helper()
	id := pgUser(ctx, t, d, conn, status, "", pastDueAgo)
	if _, err := conn.ExecContext(ctx, `UPDATE "User" SET "aiEnabled" = true WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	return id
}

func pgImage(ctx context.Context, t *testing.T, conn *sql.DB, userID string) string {
	t.Helper()
	noteID, imageID := models.GenerateCUID(), models.GenerateCUID()
	if _, err := conn.ExecContext(ctx, `INSERT INTO "Note" (id, content, "createdAt", "updatedAt", "userId") VALUES ($1, 'hello', now(), now(), $2)`, noteID, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO "NoteImage" (id, "noteId", url, "gcsObjectName", "extractedText", "createdAt") VALUES ($1, $2, 'u', 'o', '', now())`, imageID, noteID); err != nil {
		t.Fatal(err)
	}
	return imageID
}

func pendingImageIDs(ctx context.Context, t *testing.T, d *DB, userID string) []string {
	t.Helper()
	rows, err := d.ListPendingAIImages(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range rows {
		if r.OwnerID == userID {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

func TestAIPostgresEmptyResultIsNotRetried(t *testing.T) {
	d, conn := playPostgres(t)
	ctx := context.Background()
	alice := pgAIUser(ctx, t, d, conn, "active", 0)
	img := pgImage(ctx, t, conn, alice)

	if got := pendingImageIDs(ctx, t, d, alice); len(got) != 1 || got[0] != img {
		t.Fatalf("pending before OCR = %v, want [%s]", got, img)
	}
	if err := d.CompleteImageOCR(ctx, img, ""); err != nil {
		t.Fatal(err)
	}
	if got := pendingImageIDs(ctx, t, d, alice); len(got) != 0 {
		t.Errorf("pending after empty OCR = %v, want none", got)
	}
}

func TestAIPostgresPastDueGrace(t *testing.T) {
	d, conn := playPostgres(t)
	ctx := context.Background()
	for _, tt := range []struct {
		name string
		ago  time.Duration
		want bool
	}{
		{name: "within grace", ago: time.Minute, want: true},
		{name: "after grace", ago: 2 * time.Hour, want: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bob := pgAIUser(ctx, t, d, conn, SubscriptionStatusPastDue, tt.ago)
			pgImage(ctx, t, conn, bob)
			if got := len(pendingImageIDs(ctx, t, d, bob)) == 1; got != tt.want {
				t.Errorf("image pending = %v, want %v", got, tt.want)
			}
			ok, err := d.ConsumeAIQuota(ctx, bob, time.Now(), 10)
			if err != nil {
				t.Fatal(err)
			}
			if ok != tt.want {
				t.Errorf("ConsumeAIQuota = %v, want %v", ok, tt.want)
			}
		})
	}
}

func TestAIPostgresNoteTaggedOnce(t *testing.T) {
	d, conn := playPostgres(t)
	ctx := context.Background()
	alice := pgAIUser(ctx, t, d, conn, "active", 0)
	pgImage(ctx, t, conn, alice)
	notes, err := d.GetNotesWithFewTags(ctx, alice, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || notes[0].AITaggedAt != nil {
		t.Fatalf("notes before tagging = %+v, want one untagged", notes)
	}
	if err := d.MarkNoteAITagged(ctx, notes[0].ID); err != nil {
		t.Fatal(err)
	}
	notes, err = d.GetNotesWithFewTags(ctx, alice, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || notes[0].AITaggedAt == nil {
		t.Errorf("notes after tagging = %+v, want AITaggedAt set", notes)
	}
}
