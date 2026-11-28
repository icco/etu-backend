package db

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.icco.me/etu-backend/internal/models"
)

func notesPostgresUser(ctx context.Context, t *testing.T, d *DB) string {
	t.Helper()
	user, err := d.CreateUser(ctx, fmt.Sprintf("alice-%s@example.com", models.GenerateCUID()), "hash")
	if err != nil {
		t.Fatal(err)
	}
	return user.ID
}

func tagNames(tags []Tag) []string {
	out := make([]string, len(tags))
	for i, tag := range tags {
		out[i] = tag.Name
	}
	return out
}

func tagRows(ctx context.Context, t *testing.T, conn *sql.DB, userID string) int {
	t.Helper()
	var n int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM "Tag" WHERE "userId" = $1`, userID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestNotesPostgresDuplicateTags(t *testing.T) {
	d, conn := playPostgres(t)
	ctx := t.Context()
	user := notesPostgresUser(ctx, t, d)

	note, err := d.CreateNote(ctx, user, "hello", []string{"go", "Go", " go ", "notes"})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if diff := cmp.Diff([]string{"go", "notes"}, tagNames(note.Tags)); diff != "" {
		t.Errorf("create tags (-want +got):\n%s", diff)
	}
	updated, err := d.UpdateNote(ctx, user, note.ID, nil, []string{"Notes", "notes", "bob"}, true)
	if err != nil {
		t.Fatalf("UpdateNote: %v", err)
	}
	if diff := cmp.Diff([]string{"bob", "notes"}, tagNames(updated.Tags)); diff != "" {
		t.Errorf("update tags (-want +got):\n%s", diff)
	}
	if err := d.AddTagsToNote(ctx, user, note.ID, []string{"BOB", "bob", "go", "Go"}); err != nil {
		t.Fatalf("AddTagsToNote: %v", err)
	}
	got, err := d.GetNote(ctx, user, note.ID)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"bob", "go", "notes"}, tagNames(got.Tags)); diff != "" {
		t.Errorf("added tags (-want +got):\n%s", diff)
	}
	if n := tagRows(ctx, t, conn, user); n != 3 {
		t.Errorf("Tag rows = %d, want 3", n)
	}
}

func TestNotesPostgresConcurrentTagCreate(t *testing.T) {
	d, conn := playPostgres(t)
	ctx := t.Context()
	user := notesPostgresUser(ctx, t, d)

	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() {
			_, errs[i] = d.CreateNote(ctx, user, "race", []string{"shared"})
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("CreateNote: %v", err)
		}
	}
	if n := tagRows(ctx, t, conn, user); n != 1 {
		t.Errorf("Tag rows = %d, want 1", n)
	}
}

func TestNotesPostgresDeleteNoteWithMedia(t *testing.T) {
	d, conn := playPostgres(t)
	ctx := t.Context()
	alice := notesPostgresUser(ctx, t, d)
	bob := notesPostgresUser(ctx, t, d)

	note, err := d.CreateNote(ctx, alice, "with media", []string{"keep"})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.AddImageToNote(ctx, note.ID, &NoteImage{ID: models.GenerateCUID(), URL: "u", GCSObjectName: "notes/i"}); err != nil {
		t.Fatal(err)
	}
	if err := d.AddAudioToNote(ctx, note.ID, &NoteAudio{ID: models.GenerateCUID(), URL: "u", GCSObjectName: "notes/a"}); err != nil {
		t.Fatal(err)
	}

	if deleted, err := d.DeleteNote(ctx, bob, note.ID); err != nil || deleted {
		t.Fatalf("DeleteNote by bob = %v, %v", deleted, err)
	}
	if got, err := d.GetNote(ctx, alice, note.ID); err != nil || len(got.Tags) != 1 || len(got.Images) != 1 || len(got.Audios) != 1 {
		t.Fatalf("bob's delete touched alice's note: %+v, %v", got, err)
	}

	if _, err := conn.ExecContext(ctx, `INSERT INTO "note_tags" ("note_id", "tag_id") SELECT $1, "tagId" FROM "NoteTag" WHERE "noteId" = $1`, note.ID); err != nil {
		t.Fatal(err)
	}

	deleted, objects, err := d.DeleteNoteWithMedia(ctx, alice, note.ID)
	if err != nil || !deleted {
		t.Fatalf("DeleteNoteWithMedia = %v, %v", deleted, err)
	}
	if diff := cmp.Diff([]string{"notes/i", "notes/a"}, objects); diff != "" {
		t.Errorf("deleted objects (-want +got):\n%s", diff)
	}
	var legacy int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM "note_tags" WHERE "note_id" = $1`, note.ID).Scan(&legacy); err != nil {
		t.Fatal(err)
	}
	if legacy != 0 {
		t.Errorf("note_tags rows left = %d", legacy)
	}
	for _, table := range []string{"NoteTag", "NoteImage", "NoteAudio"} {
		var n int
		if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM "`+table+`" WHERE "noteId" = $1`, note.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%s rows left = %d", table, n)
		}
	}
	tags, err := d.ListTags(ctx, alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 1 || tags[0].Count != 0 {
		t.Errorf("ListTags = %+v, want one tag with count 0", tags)
	}
}

func TestNotesPostgresSearchEscapesWildcards(t *testing.T) {
	d, _ := playPostgres(t)
	ctx := t.Context()
	user := notesPostgresUser(ctx, t, d)
	for _, content := range []string{"100% done", "1000 done", "snake_case", "snakeXcase", `back\slash`} {
		if _, err := d.CreateNote(ctx, user, content, nil); err != nil {
			t.Fatal(err)
		}
	}
	for search, want := range map[string]string{"100%": "100% done", "e_c": "snake_case", `k\s`: `back\slash`} {
		notes, _, err := d.ListNotes(ctx, user, search, nil, "", "", 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, n := range notes {
			got = append(got, n.Content)
		}
		if diff := cmp.Diff([]string{want}, got); diff != "" {
			t.Errorf("search %q (-want +got):\n%s", search, diff)
		}
	}
}

func TestNotesPostgresStatsWords(t *testing.T) {
	d, _ := playPostgres(t)
	ctx := t.Context()
	user := notesPostgresUser(ctx, t, d)
	if _, _, words, err := d.GetStats(ctx, user); err != nil || words != 0 {
		t.Fatalf("empty user words = %d, %v", words, err)
	}
	contents := []string{"", "   ", "\t\n", "one", "  two words  ", "\tlead\ttab\n", "line\nbreak\r\nhere", "a b", "c　d", "e f"}
	var want int64
	for _, content := range contents {
		if _, err := d.CreateNote(ctx, user, content, nil); err != nil {
			t.Fatal(err)
		}
		want += countWords(content)
	}
	_, _, words, err := d.GetStats(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if words != want {
		t.Errorf("words = %d, want %d", words, want)
	}
}

func TestNotesPostgresEditClearsAITaggedAt(t *testing.T) {
	d, conn := playPostgres(t)
	ctx := t.Context()
	user := notesPostgresUser(ctx, t, d)

	note, err := d.CreateNote(ctx, user, "first draft", nil)
	if err != nil {
		t.Fatal(err)
	}
	taggedAt := func() bool {
		t.Helper()
		var tagged bool
		if err := conn.QueryRowContext(ctx, `SELECT "aiTaggedAt" IS NOT NULL FROM "Note" WHERE id = $1`, note.ID).Scan(&tagged); err != nil {
			t.Fatal(err)
		}
		return tagged
	}

	if err := d.MarkNoteAITagged(ctx, note.ID); err != nil {
		t.Fatal(err)
	}
	same := "first draft"
	if _, err := d.UpdateNote(ctx, user, note.ID, &same, nil, false); err != nil {
		t.Fatal(err)
	}
	if !taggedAt() {
		t.Error("unchanged content cleared aiTaggedAt")
	}

	edited := "second draft"
	if _, err := d.UpdateNote(ctx, user, note.ID, &edited, nil, false); err != nil {
		t.Fatal(err)
	}
	if taggedAt() {
		t.Error("edited content kept aiTaggedAt, so taggen would skip the note")
	}
}
