package syncdb

import (
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.icco.me/etu-backend/internal/models"
)

func TestNotesPostgresSyncDuplicateTags(t *testing.T) {
	url := os.Getenv("STRIPE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("STRIPE_TEST_DATABASE_URL is not set")
	}
	conn, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	})
	d, err := NewFromConn(conn)
	if err != nil {
		t.Fatal(err)
	}
	user := models.GenerateCUID()
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO "User" (id, email) VALUES ($1, $2)`, user, "alice-"+user+"@example.com"); err != nil {
		t.Fatal(err)
	}

	note, _, err := d.UpsertNoteFromNotion(user, "uuid-"+user, "page-"+user, "synced", []string{"go", "Go", "notes"}, time.Now(), time.Now())
	if err != nil {
		t.Fatalf("UpsertNoteFromNotion: %v", err)
	}
	rows, err := conn.QueryContext(t.Context(), `SELECT "Tag".name FROM "Tag" JOIN "NoteTag" ON "NoteTag"."tagId" = "Tag".id WHERE "NoteTag"."noteId" = $1 ORDER BY 1`, note.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Error(err)
		}
	}()
	var got []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got = append(got, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"go", "notes"}, got); diff != "" {
		t.Errorf("tags (-want +got):\n%s", diff)
	}
}
