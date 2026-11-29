package db

import (
	"context"
	"os"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestTagDedupPostgres(t *testing.T) {
	d, conn := playPostgres(t)
	ctx := context.Background()
	migration, err := os.ReadFile("../../migrations/20261128150324_tag_unique_name.sql")
	if err != nil {
		t.Fatal(err)
	}
	alice := pgUser(ctx, t, d, conn, "active", "", 0)
	bob := pgUser(ctx, t, d, conn, "active", "", 0)

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	seed := []struct {
		sql  string
		args []any
	}{
		{`DROP INDEX "idx_Tag_user_id_name"`, nil},
		{`ALTER TABLE "Tag" ADD CONSTRAINT "Tag_userId_name_key" UNIQUE ("userId", "name")`, nil},
		{`INSERT INTO "Note" (id, content, "createdAt", "updatedAt", "userId") VALUES ('n1', 'a', now(), now(), $1), ('n2', 'b', now(), now(), $1), ('n3', 'c', now(), now(), $1)`, []any{alice}},
		{`INSERT INTO "Tag" (id, name, "createdAt", "userId") VALUES
			('t-old', 'Go', now() - interval '2 days', $1),
			('t-new', 'go', now() - interval '1 day', $1),
			('t-pad', ' go ', now(), $1),
			('t-bob', 'Go', now(), $2)`, []any{alice, bob}},
		{`INSERT INTO "NoteTag" ("noteId", "tagId") VALUES ('n1', 't-old'), ('n1', 't-new'), ('n2', 't-new'), ('n3', 't-pad')`, nil},
		{`INSERT INTO "note_tags" (note_id, tag_id) VALUES ('n1', 't-new'), ('n2', 't-pad')`, nil},
	}
	for _, s := range seed {
		if _, err := tx.ExecContext(ctx, s.sql, s.args...); err != nil {
			t.Fatalf("%s: %v", s.sql, err)
		}
	}
	if _, err := tx.ExecContext(ctx, string(migration)); err != nil {
		t.Fatalf("migration: %v", err)
	}

	query := func(q string, args ...any) []string {
		t.Helper()
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if diff := cmp.Diff([]string{"t-old:go"}, query(`SELECT id || ':' || name FROM "Tag" WHERE "userId" = $1`, alice)); diff != "" {
		t.Errorf("alice tags (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"t-bob:go"}, query(`SELECT id || ':' || name FROM "Tag" WHERE "userId" = $1`, bob)); diff != "" {
		t.Errorf("bob tags (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"n1:t-old", "n2:t-old", "n3:t-old"}, query(`SELECT "noteId" || ':' || "tagId" FROM "NoteTag" WHERE "noteId" IN ('n1', 'n2', 'n3') ORDER BY 1`)); diff != "" {
		t.Errorf("NoteTag (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"n1:t-old", "n2:t-old"}, query(`SELECT note_id || ':' || tag_id FROM "note_tags" WHERE note_id IN ('n1', 'n2', 'n3') ORDER BY 1`)); diff != "" {
		t.Errorf("note_tags (-want +got):\n%s", diff)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO "Tag" (id, name, "createdAt", "userId") VALUES ('t-dup', 'go', now(), $1)`, alice); err == nil {
		t.Error("duplicate tag insert succeeded, want unique violation")
	}
}
