package sync

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"go.icco.me/etu-backend/internal/models"
	"go.icco.me/etu-backend/internal/notion"
	"go.icco.me/etu-backend/internal/syncdb"
)

type fakeNotion struct {
	notionAPI
	posts []*notion.Post
}

func (f *fakeNotion) ListAllPosts(context.Context) ([]*notion.Post, error) { return f.posts, nil }

func (f *fakeNotion) ListPostsSince(context.Context, time.Time) ([]*notion.Post, error) {
	return f.posts, nil
}

func TestSyncPostgres(t *testing.T) {
	url := os.Getenv("STRIPE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("STRIPE_TEST_DATABASE_URL is not set")
	}
	conn, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	database, err := syncdb.NewFromConn(conn)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	alice := models.GenerateCUID()
	if _, err := conn.ExecContext(ctx, `INSERT INTO "User" (id, email, "createdAt", "updatedAt") VALUES ($1, $2, now(), now())`, alice, alice+"@example.com"); err != nil {
		t.Fatal(err)
	}
	post := &notion.Post{ID: models.GenerateCUID(), PageID: models.GenerateCUID(), Text: "hello", Tags: []string{"go"}, CreatedAt: time.Now(), ModifiedAt: time.Now()}
	fake := &fakeNotion{posts: []*notion.Post{post}}
	s := &Syncer{db: database, notion: fake}

	run := func() *Result {
		t.Helper()
		r, err := s.SyncUser(ctx, alice, false)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := run(); r.Created != 1 {
		t.Fatalf("first sync = %+v, want Created 1", r)
	}
	if r := run(); r.Unchanged != 1 || r.Updated != 0 {
		t.Errorf("unchanged resync = %+v, want Unchanged 1", r)
	}
	post.Tags = []string{"go", "rust"}
	if r := run(); r.Updated != 1 {
		t.Errorf("tag change resync = %+v, want Updated 1", r)
	}

	before, err := database.GetLastSyncTime(alice)
	if err != nil {
		t.Fatal(err)
	}
	fake.posts = append(fake.posts, &notion.Post{ID: models.GenerateCUID(), PageID: models.GenerateCUID(), Text: "bad\x00byte", CreatedAt: time.Now(), ModifiedAt: time.Now()})
	if r := run(); r.Errors != 1 {
		t.Fatalf("failing sync = %+v, want Errors 1", r)
	}
	after, err := database.GetLastSyncTime(alice)
	if err != nil {
		t.Fatal(err)
	}
	if !after.Equal(*before) {
		t.Errorf("last sync time moved from %v to %v despite errors", before, after)
	}
}
