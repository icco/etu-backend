package db

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/go-cmp/cmp"
)

// Shared sqlmock test fixtures. Extracted to satisfy goconst across the many
// table-driven cases below.
const (
	testUserID  = "user-1"
	testNoteID  = "note-1"
	testImageID = "img-1"
)

func TestNewFromConn(t *testing.T) {
	sqlDB, _, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}
	if db == nil {
		t.Fatal("NewFromConn returned nil DB")
	}
}

func TestGetUser_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID := "user-123"
	now := time.Now().UTC()

	// GORM generates: SELECT * FROM "User" WHERE id = $1 ORDER BY "User"."id" LIMIT $2
	mock.ExpectQuery(`SELECT (.+) FROM "User" (.+)`).
		WithArgs(userID, 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", colEmail, colName, colPasswordHash, colSubscriptionStatus,
			colSubscriptionEnd, colCreatedAt, colStripeCustomerID, colNotionKey, colUpdatedAt,
		}).AddRow(
			userID, "test@example.com", nil, "hash", "free",
			nil, now, nil, nil, now,
		))

	ctx := context.Background()
	user, err := db.GetUser(ctx, userID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if user == nil {
		t.Fatal("GetUser returned nil user")
		return
	}
	if user.ID != userID {
		t.Errorf("user.ID = %q, want %q", user.ID, userID)
	}
	if user.Email != "test@example.com" {
		t.Errorf("user.Email = %q, want test@example.com", user.Email)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestGetUser_NotFound(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	// Return empty rows so GORM sets ErrRecordNotFound and GetUser returns (nil, nil)
	mock.ExpectQuery(`SELECT (.+) FROM "User" (.+)`).
		WithArgs("nonexistent", 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", colEmail, colName, colPasswordHash, colSubscriptionStatus,
			colSubscriptionEnd, colCreatedAt, colStripeCustomerID, colNotionKey, colUpdatedAt,
		}))

	ctx := context.Background()
	user, err := db.GetUser(ctx, "nonexistent")
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if user != nil {
		t.Errorf("GetUser want nil, got user %+v", user)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestGetUserByEmail_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID := "user-456"
	email := "byemail@example.com"
	now := time.Now().UTC()

	// GORM: SELECT * FROM "User" WHERE email = $1 ORDER BY "User"."id" LIMIT $2
	mock.ExpectQuery(`SELECT (.+) FROM "User" (.+)`).
		WithArgs(email, 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", colEmail, colName, colPasswordHash, colSubscriptionStatus,
			colSubscriptionEnd, colCreatedAt, colStripeCustomerID, colNotionKey, colUpdatedAt,
		}).AddRow(
			userID, email, nil, "hash", "free",
			nil, now, nil, nil, now,
		))

	ctx := context.Background()
	user, err := db.GetUserByEmail(ctx, email)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if user == nil {
		t.Fatal("GetUserByEmail returned nil user")
		return
	}
	if user.Email != email {
		t.Errorf("user.Email = %q, want %q", user.Email, email)
	}
	if user.ID != userID {
		t.Errorf("user.ID = %q, want %q", user.ID, userID)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestDeleteNote_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID := testUserID
	noteID := testNoteID

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id FROM "Note" WHERE id = \$1 AND "userId" = \$2 FOR UPDATE`).
		WithArgs(noteID, userID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(noteID))
	for _, table := range []string{"NoteTag", "NoteImage", "NoteAudio"} {
		mock.ExpectExec(`DELETE FROM "` + table + `" WHERE "noteId" = \$1`).
			WithArgs(noteID).
			WillReturnResult(sqlmock.NewResult(0, 1))
	}
	mock.ExpectExec(`DELETE FROM "Note" WHERE id = \$1`).
		WithArgs(noteID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ctx := context.Background()
	deleted, err := db.DeleteNote(ctx, userID, noteID)
	if err != nil {
		t.Fatalf("DeleteNote: %v", err)
	}
	if !deleted {
		t.Error("DeleteNote: want true, got false")
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestDeleteNote_NotFound(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id FROM "Note"`).
		WithArgs("note-missing", testUserID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectCommit()

	ctx := context.Background()
	deleted, err := db.DeleteNote(ctx, testUserID, "note-missing")
	if err != nil {
		t.Fatalf("DeleteNote: %v", err)
	}
	if deleted {
		t.Error("DeleteNote: want false when no rows affected")
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestListTags_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID := "user-tags"
	now := time.Now().UTC()

	// ListTags: SELECT "Tag".*, COUNT("NoteTag".colNoteID) ... LEFT JOIN "NoteTag" ... WHERE "Tag".colUserID = $1 GROUP BY "Tag".id ORDER BY "Tag".name
	mock.ExpectQuery(`SELECT (.+) FROM "Tag"`).
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", colName, colCreatedAt, colUserID, colCount,
		}).AddRow("tag-1", tagWork, now, userID, 3).AddRow("tag-2", "personal", now, userID, 1))

	ctx := context.Background()
	tags, err := db.ListTags(ctx, userID)
	if err != nil {
		t.Fatalf("ListTags: %v", err)
	}
	if len(tags) != 2 {
		t.Fatalf("ListTags: got %d tags, want 2", len(tags))
	}
	if tags[0].Name != tagWork {
		t.Errorf("tags[0].Name = %q, want work", tags[0].Name)
	}
	if tags[0].Count != 3 {
		t.Errorf("tags[0].Count = %d, want 3", tags[0].Count)
	}
	if tags[1].Name != "personal" {
		t.Errorf("tags[1].Name = %q, want personal", tags[1].Name)
	}
	if tags[1].Count != 1 {
		t.Errorf("tags[1].Count = %d, want 1", tags[1].Count)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestGetNote_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID := "user-note"
	noteID := "note-abc"
	now := time.Now().UTC()

	// 1) GetNote: SELECT * FROM "Note" WHERE id = $1 AND colUserID = $2 ORDER BY ... LIMIT $3
	mock.ExpectQuery(`SELECT (.+) FROM "Note" (.+)`).
		WithArgs(noteID, userID, 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", colContent, colCreatedAt, colUpdatedAt, colUserID,
			colExternalID, colNotionUUID, colLastSyncedToNotion,
		}).AddRow(noteID, "hello world", now, now, userID, nil, nil, nil))

	mock.ExpectQuery(`SELECT (.+) FROM "Tag"`).
		WithArgs(noteID).
		WillReturnRows(sqlmock.NewRows([]string{"note_id", "id", colName, colCreatedAt, colUserID}).
			AddRow(noteID, "tag-1", tagWork, now, userID))
	mock.ExpectQuery(`SELECT (.+) FROM "NoteImage"`).
		WithArgs(noteID).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", colNoteID, colURL, colGCSObjectName, colExtractedText, colMimeType, colCreatedAt,
		}))
	mock.ExpectQuery(`SELECT (.+) FROM "NoteAudio"`).
		WithArgs(noteID).
		WillReturnRows(sqlmock.NewRows([]string{"id", colNoteID}).AddRow("audio-1", noteID))

	ctx := context.Background()
	note, err := db.GetNote(ctx, userID, noteID)
	if err != nil {
		t.Fatalf("GetNote: %v", err)
	}
	if note == nil {
		t.Fatal("GetNote returned nil note")
		return
	}
	if note.ID != noteID || note.Content != "hello world" {
		t.Errorf("note = %+v", note)
	}
	if len(note.Tags) != 1 || note.Tags[0].Name != tagWork {
		t.Errorf("note.Tags = %+v", note.Tags)
	}
	if len(note.Images) != 0 {
		t.Errorf("note.Images = %+v", note.Images)
	}
	if len(note.Audios) != 1 || note.Audios[0].ID != "audio-1" {
		t.Errorf("note.Audios = %+v", note.Audios)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestListNotes_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID := "user-list"
	noteID := testNoteID
	now := time.Now().UTC()

	// 1) Count: SELECT count(*) FROM "Note" WHERE colUserID = $1
	mock.ExpectQuery(`SELECT count\(.+\) FROM "Note"`).
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{colCount}).AddRow(1))

	// 2) Find: SELECT * FROM "Note" WHERE colUserID = $1 ORDER BY colCreatedAt DESC LIMIT $2 (offset 0 may be in SQL)
	mock.ExpectQuery(`SELECT (.+) FROM "Note"`).
		WithArgs(userID, 10).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", colContent, colCreatedAt, colUpdatedAt, colUserID,
			colExternalID, colNotionUUID, colLastSyncedToNotion,
		}).AddRow(noteID, colContent, now, now, userID, nil, nil, nil))

	// 3) getTagsForNotes: batch fetch tags for note IDs
	mock.ExpectQuery(`SELECT (.+) FROM "Tag"`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"note_id", "id", colName, colCreatedAt, colUserID}).
			AddRow(noteID, "tag-1", tagWork, now, userID))

	// 4) getImagesForNotes: batch fetch images
	mock.ExpectQuery(`SELECT (.+) FROM "NoteImage"`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", colNoteID, colURL, colGCSObjectName, colExtractedText, colMimeType, colCreatedAt,
		}))
	mock.ExpectQuery(`SELECT (.+) FROM "NoteAudio"`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", colNoteID}))

	ctx := context.Background()
	notes, total, err := db.ListNotes(ctx, userID, "", nil, "", "", 10, 0)
	if err != nil {
		t.Fatalf("ListNotes: %v", err)
	}
	if total != 1 {
		t.Errorf("total = %d, want 1", total)
	}
	if len(notes) != 1 {
		t.Fatalf("len(notes) = %d, want 1", len(notes))
	}
	if notes[0].ID != noteID {
		t.Errorf("notes[0].ID = %q, want %q", notes[0].ID, noteID)
	}
	if diff := cmp.Diff(notes[0].Tags, []Tag{{ID: "tag-1", Name: tagWork, CreatedAt: now, UserID: userID}}); diff != "" {
		t.Errorf("notes[0].Tags mismatch (-got +want):\n%s", diff)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestCreateNote_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID := "user-create-note"

	// Transaction: BEGIN, INSERT Note, COMMIT
	mock.ExpectBegin()
	mock.ExpectQuery(`FOR SHARE`).WithArgs(userID).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(userID))
	mock.ExpectExec(`INSERT INTO "Note"`).
		WithArgs(
			sqlmock.AnyArg(), "hello", sqlmock.AnyArg(), sqlmock.AnyArg(), userID,
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), nil,
		).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	mock.ExpectQuery(`SELECT (.+) FROM "Tag"`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", colName, colCreatedAt, colUserID}))
	mock.ExpectQuery(`SELECT (.+) FROM "NoteImage"`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", colNoteID, colURL, colGCSObjectName, colExtractedText, colMimeType, colCreatedAt}))
	mock.ExpectQuery(`SELECT (.+) FROM "NoteAudio"`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", colNoteID}))

	ctx := context.Background()
	note, err := db.CreateNote(ctx, userID, "hello", nil)
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if note == nil {
		t.Fatal("CreateNote returned nil note")
		return
	}
	if note.Content != "hello" || note.UserID != userID {
		t.Errorf("CreateNote: note = %+v", note)
	}

	// Override for expectations: CreateNote generates ID at runtime so we just check note ID is set
	if note.ID == "" {
		t.Error("CreateNote: note.ID is empty")
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestUpdateNote_NotFound(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	content := "updated"
	mock.ExpectBegin()
	mock.ExpectQuery(`FOR SHARE`).WithArgs(testUserID).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(testUserID))
	mock.ExpectQuery(`SELECT (.+) FROM "Note"`).
		WithArgs("note-missing", testUserID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", colContent, colCreatedAt, colUpdatedAt, colUserID, colExternalID, colNotionUUID, colLastSyncedToNotion}))
	mock.ExpectCommit()

	ctx := context.Background()
	note, err := db.UpdateNote(ctx, testUserID, "note-missing", &content, nil, false)
	if err != nil {
		t.Fatalf("UpdateNote: %v", err)
	}
	if note != nil {
		t.Errorf("UpdateNote: want nil when note not found, got %+v", note)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestAddImageToNote_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	noteID := "note-img"
	img := &NoteImage{
		ID:            testImageID,
		URL:           "https://example.com/img.png",
		GCSObjectName: "bucket/img.png",
		MimeType:      "image/png",
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`FOR SHARE OF "User"`).WithArgs(noteID).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(testUserID))
	mock.ExpectExec(`INSERT INTO "NoteImage"`).
		WithArgs(sqlmock.AnyArg(), noteID, img.URL, img.GCSObjectName, sqlmock.AnyArg(), img.MimeType, sqlmock.AnyArg(), nil).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ctx := context.Background()
	err = db.AddImageToNote(ctx, noteID, img)
	if err != nil {
		t.Fatalf("AddImageToNote: %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestRemoveImageFromNote_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID, noteID, imageID := testUserID, testNoteID, testImageID
	gcsName := "bucket/obj.png"
	now := time.Now().UTC()

	mock.ExpectQuery(`SELECT (.+) FROM "Note"`).
		WithArgs(noteID, userID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", colContent, colCreatedAt, colUpdatedAt, colUserID, colExternalID, colNotionUUID, colLastSyncedToNotion}).
			AddRow(noteID, "c", now, now, userID, nil, nil, nil))
	mock.ExpectQuery(`SELECT (.+) FROM "NoteImage"`).
		WithArgs(imageID, noteID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", colNoteID, colURL, colGCSObjectName, colExtractedText, colMimeType, colCreatedAt}).
			AddRow(imageID, noteID, "https://u", gcsName, "", "image/png", now))
	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM "NoteImage"`).
		WithArgs(imageID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ctx := context.Background()
	got, err := db.RemoveImageFromNote(ctx, userID, noteID, imageID)
	if err != nil {
		t.Fatalf("RemoveImageFromNote: %v", err)
	}
	if got != gcsName {
		t.Errorf("RemoveImageFromNote: got GCS name %q, want %q", got, gcsName)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestRemoveImageFromNote_NoteNotFound(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	mock.ExpectQuery(`SELECT (.+) FROM "Note"`).
		WithArgs("note-missing", testUserID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", colContent, colCreatedAt, colUpdatedAt, colUserID}))

	ctx := context.Background()
	_, err = db.RemoveImageFromNote(ctx, testUserID, "note-missing", testImageID)
	if err == nil || err.Error() != "note not found" {
		t.Errorf("RemoveImageFromNote: want 'note not found' error, got %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestGetNoteImages_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	noteID := "note-imgs"
	now := time.Now().UTC()

	mock.ExpectQuery(`SELECT (.+) FROM "NoteImage"`).
		WithArgs(noteID).
		WillReturnRows(sqlmock.NewRows([]string{"id", colNoteID, colURL, colGCSObjectName, colExtractedText, colMimeType, colCreatedAt}).
			AddRow(testImageID, noteID, "https://a", "gcs/a", "", "image/png", now))

	ctx := context.Background()
	images, err := db.GetNoteImages(ctx, noteID)
	if err != nil {
		t.Fatalf("GetNoteImages: %v", err)
	}
	if len(images) != 1 || images[0].ID != testImageID {
		t.Errorf("GetNoteImages: got %+v", images)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestGetImagesByNoteID_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	noteID := "note-by-id"
	now := time.Now().UTC()

	mock.ExpectQuery(`SELECT (.+) FROM "NoteImage"`).
		WithArgs(noteID).
		WillReturnRows(sqlmock.NewRows([]string{"id", colNoteID, colURL, colGCSObjectName, colExtractedText, colMimeType, colCreatedAt}).
			AddRow("i1", noteID, "u", "g", "", "", now))

	ctx := context.Background()
	images, err := db.GetImagesByNoteID(ctx, noteID)
	if err != nil {
		t.Fatalf("GetImagesByNoteID: %v", err)
	}
	if len(images) != 1 || images[0].ID != "i1" {
		t.Errorf("GetImagesByNoteID: got %+v", images)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestAddAudioToNote_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	noteID := "note-audio"
	audio := &NoteAudio{
		ID:            "aud-1",
		URL:           "https://example.com/a.mp3",
		GCSObjectName: "bucket/a.mp3",
		MimeType:      "audio/mpeg",
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`FOR SHARE OF "User"`).WithArgs(noteID).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(testUserID))
	mock.ExpectExec(`INSERT INTO "NoteAudio"`).
		WithArgs(sqlmock.AnyArg(), noteID, audio.URL, audio.GCSObjectName, sqlmock.AnyArg(), audio.MimeType, sqlmock.AnyArg(), nil).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ctx := context.Background()
	err = db.AddAudioToNote(ctx, noteID, audio)
	if err != nil {
		t.Fatalf("AddAudioToNote: %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestRemoveAudioFromNote_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID, noteID, audioID := testUserID, testNoteID, "aud-1"
	gcsName := "bucket/audio.mp3"
	now := time.Now().UTC()

	mock.ExpectQuery(`SELECT (.+) FROM "Note"`).
		WithArgs(noteID, userID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", colContent, colCreatedAt, colUpdatedAt, colUserID, colExternalID, colNotionUUID, colLastSyncedToNotion}).
			AddRow(noteID, "c", now, now, userID, nil, nil, nil))
	mock.ExpectQuery(`SELECT (.+) FROM "NoteAudio"`).
		WithArgs(audioID, noteID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", colNoteID, colURL, colGCSObjectName, colTranscribedText, colMimeType, colCreatedAt}).
			AddRow(audioID, noteID, "https://u", gcsName, "", "audio/mpeg", now))
	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM "NoteAudio"`).
		WithArgs(audioID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ctx := context.Background()
	got, err := db.RemoveAudioFromNote(ctx, userID, noteID, audioID)
	if err != nil {
		t.Fatalf("RemoveAudioFromNote: %v", err)
	}
	if got != gcsName {
		t.Errorf("RemoveAudioFromNote: got GCS name %q, want %q", got, gcsName)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestRemoveAudioFromNote_NoteNotFound(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	mock.ExpectQuery(`SELECT (.+) FROM "Note"`).
		WithArgs("note-missing", testUserID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", colContent, colCreatedAt, colUpdatedAt, colUserID}))

	ctx := context.Background()
	_, err = db.RemoveAudioFromNote(ctx, testUserID, "note-missing", "aud-1")
	if err == nil || err.Error() != "note not found" {
		t.Errorf("RemoveAudioFromNote: want 'note not found' error, got %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestGetAudiosByNoteID_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	noteID := "note-audios"
	now := time.Now().UTC()

	mock.ExpectQuery(`SELECT (.+) FROM "NoteAudio"`).
		WithArgs(noteID).
		WillReturnRows(sqlmock.NewRows([]string{"id", colNoteID, colURL, colGCSObjectName, colTranscribedText, colMimeType, colCreatedAt}).
			AddRow("a1", noteID, "u", "g", "", "", now))

	ctx := context.Background()
	audios, err := db.GetAudiosByNoteID(ctx, noteID)
	if err != nil {
		t.Fatalf("GetAudiosByNoteID: %v", err)
	}
	if len(audios) != 1 || audios[0].ID != "a1" {
		t.Errorf("GetAudiosByNoteID: got %+v", audios)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

// userRowColumns is the column set for scanning User in tests.
var userRowColumns = []string{
	"id", colEmail, colName, colPasswordHash, colSubscriptionStatus,
	colSubscriptionEnd, colCreatedAt, colStripeCustomerID, colNotionKey, "notionDatabaseName", colUpdatedAt,
}

func TestCreateUser_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	mock.ExpectBegin()
	mock.ExpectExec(`INSERT INTO "User"`).
		WithArgs(
			sqlmock.AnyArg(), "new@example.com", sqlmock.AnyArg(), "hashed", "free",
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			false, sqlmock.AnyArg(), sqlmock.AnyArg(),
		).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ctx := context.Background()
	user, err := db.CreateUser(ctx, "new@example.com", "hashed")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if user == nil {
		t.Fatal("CreateUser returned nil user")
		return
	}
	if user.Email != "new@example.com" || user.PasswordHash != "hashed" || user.SubscriptionStatus != "free" {
		t.Errorf("CreateUser: user = %+v", user)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestGetUserByStripeCustomerID_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	stripeID := "cus_abc"
	userID := "user-stripe"
	now := time.Now().UTC()

	mock.ExpectQuery(`SELECT (.+) FROM "User" (.+)`).
		WithArgs(stripeID, 1).
		WillReturnRows(sqlmock.NewRows(userRowColumns).
			AddRow(userID, "u@example.com", nil, "hash", "premium", nil, now, stripeID, nil, nil, now))

	ctx := context.Background()
	user, err := db.GetUserByStripeCustomerID(ctx, stripeID)
	if err != nil {
		t.Fatalf("GetUserByStripeCustomerID: %v", err)
	}
	if user == nil || user.ID != userID {
		t.Errorf("GetUserByStripeCustomerID: user = %+v", user)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestUpdateUserSubscription_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID := "user-sub"
	stripeID := "cus_xyz"
	now := time.Now().UTC()

	mock.ExpectBegin()
	// UPDATE "User" SET billingProvider=$1, cancelAtPeriodEnd=$2, stripeCustomerId=$3, subscriptionStatus=$4, updatedAt=$5 WHERE id=$6 AND ownership clause
	mock.ExpectExec(`UPDATE "User"`).
		WithArgs("stripe", false, stripeID, "premium", sqlmock.AnyArg(), userID, "stripe", "active", "trial", "trialing", "pro", "premium", (7 * 24 * time.Hour).Seconds()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	mock.ExpectQuery(`SELECT (.+) FROM "User"`).
		WithArgs(userID, 1).
		WillReturnRows(sqlmock.NewRows(userRowColumns).
			AddRow(userID, "u@example.com", nil, "hash", "premium", nil, now, stripeID, nil, nil, now))

	ctx := context.Background()
	stripeStr := stripeID
	user, err := db.UpdateUserSubscription(ctx, userID, SubscriptionUpdate{
		SubscriptionStatus: "premium",
		StripeCustomerID:   &stripeStr,
	})
	if err != nil {
		t.Fatalf("UpdateUserSubscription: %v", err)
	}
	if user == nil || user.SubscriptionStatus != "premium" {
		t.Errorf("UpdateUserSubscription: user = %+v", user)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestCreateApiKey_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID := "user-apikey"
	mock.ExpectBegin()
	mock.ExpectExec(`INSERT INTO "ApiKey"`).
		WithArgs(sqlmock.AnyArg(), "my key", "prefix", "hash", userID, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ctx := context.Background()
	key, err := db.CreateApiKey(ctx, userID, "my key", "prefix", "hash")
	if err != nil {
		t.Fatalf("CreateApiKey: %v", err)
	}
	if key == nil || key.Name != "my key" || key.KeyPrefix != "prefix" {
		t.Errorf("CreateApiKey: key = %+v", key)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestListApiKeys_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID := "user-keys"
	now := time.Now().UTC()

	mock.ExpectQuery(`SELECT (.+) FROM "ApiKey"`).
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{"id", colName, "keyPrefix", colCreatedAt, "lastUsed", colUserID}).
			AddRow("key-1", "k1", "pre", now, nil, userID))

	ctx := context.Background()
	keys, err := db.ListApiKeys(ctx, userID)
	if err != nil {
		t.Fatalf("ListApiKeys: %v", err)
	}
	if len(keys) != 1 || keys[0].Name != "k1" {
		t.Errorf("ListApiKeys: got %+v", keys)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestDeleteApiKey_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM "ApiKey"`).
		WithArgs("key-1", testUserID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ctx := context.Background()
	deleted, err := db.DeleteApiKey(ctx, testUserID, "key-1")
	if err != nil {
		t.Fatalf("DeleteApiKey: %v", err)
	}
	if !deleted {
		t.Error("DeleteApiKey: want true")
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestGetApiKeysByPrefix_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	now := time.Now().UTC()
	mock.ExpectQuery(`SELECT (.+) FROM "ApiKey"`).
		WithArgs("prefix_abc").
		WillReturnRows(sqlmock.NewRows([]string{"id", colName, "keyPrefix", "keyHash", colUserID, colCreatedAt, "lastUsed"}).
			AddRow("key-1", "k", "prefix_abc", "hash", testUserID, now, nil))

	ctx := context.Background()
	keys, err := db.GetApiKeysByPrefix(ctx, "prefix_abc")
	if err != nil {
		t.Fatalf("GetApiKeysByPrefix: %v", err)
	}
	if len(keys) != 1 || keys[0].KeyPrefix != "prefix_abc" {
		t.Errorf("GetApiKeysByPrefix: got %+v", keys)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestUpdateApiKeyLastUsed_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "ApiKey"`).
		WithArgs(sqlmock.AnyArg(), "key-1").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ctx := context.Background()
	err = db.UpdateApiKeyLastUsed(ctx, "key-1")
	if err != nil {
		t.Fatalf("UpdateApiKeyLastUsed: %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestGetNotesWithFewTags_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID := "user-few"
	noteID := testNoteID
	now := time.Now().UTC()

	mock.ExpectQuery(`SELECT (.+) FROM "Note"`).
		WithArgs(userID, 2).
		WillReturnRows(sqlmock.NewRows([]string{"id", colContent, colCreatedAt, colUpdatedAt, colUserID, colExternalID, colNotionUUID, colLastSyncedToNotion}).
			AddRow(noteID, colContent, now, now, userID, nil, nil, nil).
			AddRow("note-two", colContent, now, now, userID, nil, nil, nil))
	mock.ExpectQuery(`SELECT (.+) FROM "Tag"`).
		WithArgs(noteID, "note-two").
		WillReturnRows(sqlmock.NewRows([]string{"id", colName, colCreatedAt, colUserID}))

	ctx := context.Background()
	notes, err := db.GetNotesWithFewTags(ctx, userID, 2)
	if err != nil {
		t.Fatalf("GetNotesWithFewTags: %v", err)
	}
	if len(notes) != 2 || notes[0].ID != noteID {
		t.Errorf("GetNotesWithFewTags: got %+v", notes)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestAddTagsToNote_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID, noteID := testUserID, testNoteID
	now := time.Now().UTC()

	mock.ExpectBegin()
	mock.ExpectQuery(`FOR SHARE`).WithArgs(userID).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(userID))
	mock.ExpectQuery(`SELECT (.+) FROM "Note"`).
		WithArgs(noteID, userID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", colContent, colCreatedAt, colUpdatedAt, colUserID, colExternalID, colNotionUUID, colLastSyncedToNotion}).
			AddRow(noteID, "c", now, now, userID, nil, nil, nil))
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(tagLockNamespace, userID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT (.+) FROM "Tag"`).
		WithArgs(userID, tagWork).
		WillReturnRows(sqlmock.NewRows([]string{"id", colName, colCreatedAt, colUserID}))
	mock.ExpectExec(`INSERT INTO "Tag"`).
		WithArgs(sqlmock.AnyArg(), tagWork, sqlmock.AnyArg(), userID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO "NoteTag" (.+) ON CONFLICT DO NOTHING`).
		WithArgs(noteID, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "Note"`).
		WithArgs(sqlmock.AnyArg(), noteID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ctx := context.Background()
	err = db.AddTagsToNote(ctx, userID, noteID, []string{tagWork})
	if err != nil {
		t.Fatalf("AddTagsToNote: %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestGetUserSettings_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID := "user-settings"
	now := time.Now().UTC()

	mock.ExpectQuery(`SELECT (.+) FROM "User"`).
		WithArgs(userID, 1).
		WillReturnRows(sqlmock.NewRows(userRowColumns).
			AddRow(userID, "u@ex.com", nil, "hash", "free", nil, now, nil, nil, nil, now))

	ctx := context.Background()
	user, err := db.GetUserSettings(ctx, userID)
	if err != nil {
		t.Fatalf("GetUserSettings: %v", err)
	}
	if user == nil || user.ID != userID {
		t.Errorf("GetUserSettings: user = %+v", user)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestUpdateUserSettings_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID := "user-up"
	now := time.Now().UTC()
	name := "New Name"

	mock.ExpectQuery(`SELECT (.+) FROM "User"`).
		WithArgs(userID, 1).
		WillReturnRows(sqlmock.NewRows(userRowColumns).
			AddRow(userID, "u@ex.com", nil, "hash", "free", nil, now, nil, nil, nil, now))
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "User"`).
		WithArgs("New Name", sqlmock.AnyArg(), userID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	// Reload user: WHERE id = $1 AND "User"."id" = $2 ORDER BY ... LIMIT $3
	mock.ExpectQuery(`SELECT (.+) FROM "User"`).
		WithArgs(userID, userID, 1).
		WillReturnRows(sqlmock.NewRows(userRowColumns).
			AddRow(userID, "u@ex.com", &name, "hash", "free", nil, now, nil, nil, nil, now))

	ctx := context.Background()
	user, err := db.UpdateUserSettings(ctx, userID, nil, &name, nil, nil, nil)
	if err != nil {
		t.Fatalf("UpdateUserSettings: %v", err)
	}
	if user == nil || user.Name == nil || *user.Name != "New Name" {
		t.Errorf("UpdateUserSettings: user = %+v", user)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestGetUsersWithNotionKeys_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	now := time.Now().UTC()
	mock.ExpectQuery(`SELECT (.+) FROM "User"`).
		WillReturnRows(sqlmock.NewRows(userRowColumns).
			AddRow("u1", "a@b.com", nil, "h", "free", nil, now, nil, "notion-key", nil, now))

	ctx := context.Background()
	users, err := db.GetUsersWithNotionKeys(ctx)
	if err != nil {
		t.Fatalf("GetUsersWithNotionKeys: %v", err)
	}
	if len(users) != 1 || users[0].NotionKey == nil || *users[0].NotionKey != "notion-key" {
		t.Errorf("GetUsersWithNotionKeys: got %+v", users)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestListAllUsers_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	now := time.Now().UTC()
	mock.ExpectQuery(`SELECT (.+) FROM "User"`).
		WillReturnRows(sqlmock.NewRows(userRowColumns).
			AddRow("u1", "a@b.com", nil, "h", "free", nil, now, nil, nil, nil, now).
			AddRow("u2", "b@b.com", nil, "h", "free", nil, now, nil, nil, nil, now))

	ctx := context.Background()
	users, err := db.ListAllUsers(ctx)
	if err != nil {
		t.Fatalf("ListAllUsers: %v", err)
	}
	if len(users) != 2 {
		t.Errorf("ListAllUsers: got %d users, want 2", len(users))
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestGetRandomNotes_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID := "user-rand"
	noteID := testNoteID
	now := time.Now().UTC()

	mock.ExpectQuery(`SELECT (.+) FROM "Note"`).
		WithArgs(userID, 5).
		WillReturnRows(sqlmock.NewRows([]string{"id", colContent, colCreatedAt, colUpdatedAt, colUserID, colExternalID, colNotionUUID, colLastSyncedToNotion}).
			AddRow(noteID, "c", now, now, userID, nil, nil, nil))
	mock.ExpectQuery(`SELECT (.+) FROM "Tag"`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"note_id", "id", colName, colCreatedAt, colUserID}))
	mock.ExpectQuery(`SELECT (.+) FROM "NoteImage"`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", colNoteID, colURL, colGCSObjectName, colExtractedText, colMimeType, colCreatedAt}))
	mock.ExpectQuery(`SELECT (.+) FROM "NoteAudio"`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", colNoteID}))

	ctx := context.Background()
	notes, err := db.GetRandomNotes(ctx, userID, 5)
	if err != nil {
		t.Fatalf("GetRandomNotes: %v", err)
	}
	if len(notes) != 1 || notes[0].ID != noteID {
		t.Errorf("GetRandomNotes: got %+v", notes)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestGetStats_SQL(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	userID := "user-stats"

	mock.ExpectQuery(`SELECT count\(.+\) FROM "Note"`).
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{colCount}).AddRow(42))
	mock.ExpectQuery(`SELECT count\(.+\) FROM "Tag"`).
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{colCount}).AddRow(10))
	mock.ExpectQuery(`SELECT count\(\*\) FROM "Note", regexp_matches`).
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{colCount}).AddRow(3))

	ctx := context.Background()
	blips, tags, words, err := db.GetStats(ctx, userID)
	if err != nil {
		t.Fatalf("GetStats: %v", err)
	}
	if blips != 42 || tags != 10 || words != 3 {
		t.Errorf("GetStats: got blips=%d tags=%d words=%d", blips, tags, words)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestGetImagesWithoutExtractedText(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	now := time.Now().UTC()
	mock.ExpectQuery(`SELECT (.+) FROM "NoteImage" WHERE "extractedText" = (.+)`).
		WithArgs("").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", colNoteID, colURL, colGCSObjectName, colExtractedText, colMimeType, colCreatedAt,
		}).AddRow(
			testImageID, testNoteID, "https://example.com/img1.jpg", "images/img1.jpg", "", "image/jpeg", now,
		).AddRow(
			"img-2", "note-2", "https://example.com/img2.png", "images/img2.png", "", "image/png", now,
		))

	ctx := context.Background()
	images, err := db.GetImagesWithoutExtractedText(ctx)
	if err != nil {
		t.Fatalf("GetImagesWithoutExtractedText: %v", err)
	}
	if len(images) != 2 {
		t.Errorf("GetImagesWithoutExtractedText: got %d images, want 2", len(images))
	}
	if images[0].ID != testImageID || images[1].ID != "img-2" {
		t.Errorf("GetImagesWithoutExtractedText: unexpected image IDs")
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestUpdateImageExtractedText(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	imageID := "img-123"
	extractedText := "This is extracted text from the image"

	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "NoteImage" SET "extractedText"=\$1 WHERE id = \$2`).
		WithArgs(extractedText, imageID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ctx := context.Background()
	err = db.UpdateImageExtractedText(ctx, imageID, extractedText)
	if err != nil {
		t.Fatalf("UpdateImageExtractedText: %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestUpdateImageExtractedText_NotFound(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "NoteImage" SET "extractedText"=\$1 WHERE id = \$2`).
		WithArgs("text", "nonexistent").
		WillReturnResult(sqlmock.NewResult(0, 0)) // No rows affected
	mock.ExpectCommit()

	ctx := context.Background()
	err = db.UpdateImageExtractedText(ctx, "nonexistent", "text")
	if err == nil {
		t.Fatal("UpdateImageExtractedText: expected error for non-existent image, got nil")
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestGetAudiosWithoutTranscription(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	now := time.Now().UTC()
	mock.ExpectQuery(`SELECT (.+) FROM "NoteAudio" WHERE "transcribedText" = (.+)`).
		WithArgs("").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", colNoteID, colURL, colGCSObjectName, colTranscribedText, colMimeType, colCreatedAt,
		}).AddRow(
			"audio-1", testNoteID, "https://example.com/audio1.mp3", "audio/audio1.mp3", "", "audio/mpeg", now,
		).AddRow(
			"audio-2", "note-2", "https://example.com/audio2.wav", "audio/audio2.wav", "", "audio/wav", now,
		))

	ctx := context.Background()
	audios, err := db.GetAudiosWithoutTranscription(ctx)
	if err != nil {
		t.Fatalf("GetAudiosWithoutTranscription: %v", err)
	}
	if len(audios) != 2 {
		t.Errorf("GetAudiosWithoutTranscription: got %d audios, want 2", len(audios))
	}
	if audios[0].ID != "audio-1" || audios[1].ID != "audio-2" {
		t.Errorf("GetAudiosWithoutTranscription: unexpected audio IDs")
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestUpdateAudioTranscribedText(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	audioID := "audio-123"
	transcribedText := "This is the transcribed text from the audio file"

	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "NoteAudio" SET "transcribedText"=\$1 WHERE id = \$2`).
		WithArgs(transcribedText, audioID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ctx := context.Background()
	err = db.UpdateAudioTranscribedText(ctx, audioID, transcribedText)
	if err != nil {
		t.Fatalf("UpdateAudioTranscribedText: %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestUpdateAudioTranscribedText_NotFound(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	db, err := NewFromConn(sqlDB)
	if err != nil {
		t.Fatalf("NewFromConn: %v", err)
	}

	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "NoteAudio" SET "transcribedText"=\$1 WHERE id = \$2`).
		WithArgs("text", "nonexistent").
		WillReturnResult(sqlmock.NewResult(0, 0)) // No rows affected
	mock.ExpectCommit()

	ctx := context.Background()
	err = db.UpdateAudioTranscribedText(ctx, "nonexistent", "text")
	if err == nil {
		t.Fatal("UpdateAudioTranscribedText: expected error for non-existent audio, got nil")
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unfulfilled mock expectations: %v", err)
	}
}

func TestUpdateUserSubscription_PastDueSince_SQL(t *testing.T) {
	tests := []struct {
		name   string
		status string
		query  string
	}{
		{name: "past_due preserves first transition", status: "past_due", query: `UPDATE "User" SET .*"pastDueSince"=COALESCE\("pastDueSince", now\(\)\)`},
		{name: "active clears", status: "active", query: `UPDATE "User" SET .*"pastDueSince"=NULL`},
		{name: "canceled clears", status: "canceled", query: `UPDATE "User" SET .*"pastDueSince"=NULL`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sqlDB, mock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("sqlmock.New: %v", err)
			}
			defer func() { _ = sqlDB.Close() }()
			db, err := NewFromConn(sqlDB)
			if err != nil {
				t.Fatalf("NewFromConn: %v", err)
			}
			now := time.Now().UTC()
			mock.ExpectBegin()
			mock.ExpectExec(tt.query).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			mock.ExpectQuery(`SELECT (.+) FROM "User"`).
				WillReturnRows(sqlmock.NewRows(userRowColumns).
					AddRow("u1", "u@example.com", nil, "hash", tt.status, nil, now, nil, nil, nil, now))
			if _, err := db.UpdateUserSubscription(context.Background(), "u1", SubscriptionUpdate{SubscriptionStatus: tt.status}); err != nil {
				t.Fatalf("UpdateUserSubscription: %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Errorf("unfulfilled mock expectations: %v", err)
			}
		})
	}
}
