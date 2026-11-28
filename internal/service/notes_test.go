package service

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/go-cmp/cmp"
	"go.icco.me/etu-backend/internal/auth"
	"go.icco.me/etu-backend/internal/db"
	"go.icco.me/etu-backend/internal/models"
	pb "go.icco.me/etu-backend/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func notesPostgres(t *testing.T) (*NotesService, *attachmentStorage, context.Context, string) {
	t.Helper()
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
	database, err := db.NewFromConn(conn)
	if err != nil {
		t.Fatal(err)
	}
	user, err := database.CreateUser(t.Context(), fmt.Sprintf("alice-%s@example.com", models.GenerateCUID()), "hash")
	if err != nil {
		t.Fatal(err)
	}
	svc := NewNotesService(database, nil, nil, "")
	store := &attachmentStorage{}
	svc.storage = store
	return svc, store, auth.SetAuthContext(t.Context(), user.ID, "apikey"), user.ID
}

type noteShape struct {
	Content string
	Tags    []string
	Images  int
	Audios  int
}

func shape(n *pb.Note) noteShape {
	return noteShape{Content: n.GetContent(), Tags: n.GetTags(), Images: len(n.GetImages()), Audios: len(n.GetAudios())}
}

func TestNotesPostgresLifecycle(t *testing.T) {
	svc, store, ctx, user := notesPostgres(t)

	created, err := svc.CreateNote(ctx, &pb.CreateNoteRequest{UserId: user, Content: "hello", Tags: []string{"go", "Go", "notes"}, Images: images(1), Audios: audios(1)})
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	want := noteShape{Content: "hello", Tags: []string{"go", "notes"}, Images: 1, Audios: 1}
	if diff := cmp.Diff(want, shape(created.Note)); diff != "" {
		t.Errorf("CreateNote (-want +got):\n%s", diff)
	}
	id := created.Note.Id

	got, err := svc.GetNote(ctx, &pb.GetNoteRequest{UserId: user, Id: id})
	if err != nil {
		t.Fatalf("GetNote: %v", err)
	}
	if diff := cmp.Diff(want, shape(got.Note)); diff != "" {
		t.Errorf("GetNote (-want +got):\n%s", diff)
	}

	list, err := svc.ListNotes(ctx, &pb.ListNotesRequest{UserId: user})
	if err != nil || len(list.Notes) != 1 {
		t.Fatalf("ListNotes = %v, %v", list, err)
	}
	if diff := cmp.Diff(want, shape(list.Notes[0])); diff != "" {
		t.Errorf("ListNotes (-want +got):\n%s", diff)
	}

	random, err := svc.GetRandomNotes(ctx, &pb.GetRandomNotesRequest{UserId: user})
	if err != nil || len(random.Notes) != 1 {
		t.Fatalf("GetRandomNotes = %v, %v", random, err)
	}
	if diff := cmp.Diff(want, shape(random.Notes[0])); diff != "" {
		t.Errorf("GetRandomNotes (-want +got):\n%s", diff)
	}

	content := "edited"
	updated, err := svc.UpdateNote(ctx, &pb.UpdateNoteRequest{UserId: user, Id: id, Content: &content, Tags: []string{"Bob", "bob"}, UpdateTags: true})
	if err != nil {
		t.Fatalf("UpdateNote: %v", err)
	}
	want = noteShape{Content: "edited", Tags: []string{"bob"}, Images: 1, Audios: 1}
	if diff := cmp.Diff(want, shape(updated.Note)); diff != "" {
		t.Errorf("UpdateNote (-want +got):\n%s", diff)
	}

	deleted, err := svc.DeleteNote(ctx, &pb.DeleteNoteRequest{UserId: user, Id: id})
	if err != nil || !deleted.Success {
		t.Fatalf("DeleteNote = %v, %v", deleted, err)
	}
	if diff := cmp.Diff(store.uploads, store.deleted); diff != "" {
		t.Errorf("deleted objects (-uploaded +deleted):\n%s", diff)
	}
	if _, err := svc.GetNote(ctx, &pb.GetNoteRequest{UserId: user, Id: id}); status.Code(err) != codes.NotFound {
		t.Errorf("GetNote after delete = %v, want NotFound", err)
	}
	tags, err := svc.db.ListTags(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range tags {
		if tag.Count != 0 {
			t.Errorf("tag %q count = %d after delete", tag.Name, tag.Count)
		}
	}
}

func TestNotesPostgresRandomNotesCapped(t *testing.T) {
	svc, _, ctx, user := notesPostgres(t)
	for i := range MaxNotesLimit + 1 {
		if _, err := svc.db.CreateNote(ctx, user, fmt.Sprintf("note %d", i), nil); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := svc.GetRandomNotes(ctx, &pb.GetRandomNotesRequest{UserId: user, Count: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Notes) != MaxNotesLimit {
		t.Errorf("notes = %d, want %d", len(resp.Notes), MaxNotesLimit)
	}
}

func TestNotesRequestValidation(t *testing.T) {
	svc := NewNotesService(nil, nil, nil, "")
	alice := auth.SetAuthContext(context.Background(), "alice", "apikey")
	for name, tt := range map[string]struct {
		call func(context.Context) error
		want codes.Code
	}{
		"create missing user": {func(ctx context.Context) error {
			_, err := svc.CreateNote(ctx, &pb.CreateNoteRequest{Content: "x"})
			return err
		}, codes.InvalidArgument},
		"create empty": {func(ctx context.Context) error {
			_, err := svc.CreateNote(ctx, &pb.CreateNoteRequest{UserId: "alice"})
			return err
		}, codes.InvalidArgument},
		"create for bob": {func(ctx context.Context) error {
			_, err := svc.CreateNote(ctx, &pb.CreateNoteRequest{UserId: "bob", Content: "x"})
			return err
		}, codes.PermissionDenied},
		"get missing id": {func(ctx context.Context) error {
			_, err := svc.GetNote(ctx, &pb.GetNoteRequest{UserId: "alice"})
			return err
		}, codes.InvalidArgument},
		"get for bob": {func(ctx context.Context) error {
			_, err := svc.GetNote(ctx, &pb.GetNoteRequest{UserId: "bob", Id: "n"})
			return err
		}, codes.PermissionDenied},
		"list missing user": {func(ctx context.Context) error {
			_, err := svc.ListNotes(ctx, &pb.ListNotesRequest{})
			return err
		}, codes.InvalidArgument},
		"delete missing id": {func(ctx context.Context) error {
			_, err := svc.DeleteNote(ctx, &pb.DeleteNoteRequest{UserId: "alice"})
			return err
		}, codes.InvalidArgument},
		"delete for bob": {func(ctx context.Context) error {
			_, err := svc.DeleteNote(ctx, &pb.DeleteNoteRequest{UserId: "bob", Id: "n"})
			return err
		}, codes.PermissionDenied},
		"random missing user": {func(ctx context.Context) error {
			_, err := svc.GetRandomNotes(ctx, &pb.GetRandomNotesRequest{})
			return err
		}, codes.InvalidArgument},
	} {
		t.Run(name, func(t *testing.T) {
			if got := status.Code(tt.call(alice)); got != tt.want {
				t.Errorf("code = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestUpdateNoteConcurrentDelete(t *testing.T) {
	database, mock := attachmentDB(t)
	expectSavedNote(mock, true, &savedNoteID{})
	mock.ExpectQuery(`SELECT \* FROM "Note"`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	svc := NewNotesService(database, nil, nil, "")
	ctx := auth.SetAuthContext(context.Background(), "alice", "apikey")
	if _, err := svc.UpdateNote(ctx, &pb.UpdateNoteRequest{UserId: "alice", Id: "saved-note"}); status.Code(err) != codes.NotFound {
		t.Fatalf("UpdateNote = %v, want NotFound", err)
	}
}
