package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"go.icco.me/etu-backend/internal/crypto"
	"go.icco.me/etu-backend/internal/models"
	"go.icco.me/gutil/logging"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	gormtracing "gorm.io/plugin/opentelemetry/tracing"
)

// DB wraps the GORM database connection.
// Loggers are sourced from per-call ctx via gutil/logging.
type DB struct {
	conn         *gorm.DB
	paywallGrace time.Duration
}

// Re-exported model types for backwards compatibility.
type (
	// Note is an alias for models.Note.
	Note = models.Note
	// Tag is an alias for models.Tag.
	Tag = models.Tag
	// User is an alias for models.User.
	User = models.User
	// ApiKey is an alias for models.ApiKey.
	//
	//nolint:revive // matches proto-generated pb.ApiKey
	ApiKey = models.ApiKey
	// NoteImage is an alias for models.NoteImage.
	NoteImage = models.NoteImage
	// NoteAudio is an alias for models.NoteAudio.
	NoteAudio = models.NoteAudio
)

// encryptNotionKey encrypts a Notion API key. Only when GCP_SECRET_NAME is
// unset does it log a warning and return the plaintext.
func (db *DB) encryptNotionKey(ctx context.Context, key string) (string, error) {
	if key == "" {
		return "", nil
	}

	encrypted, err := crypto.Encrypt(key)
	if errors.Is(err, crypto.ErrNotConfigured) {
		logging.FromContext(ctx).Warnw("encryption not configured, storing Notion key in plaintext", zap.Error(err))
		return key, nil
	}
	if err != nil {
		return "", fmt.Errorf("failed to encrypt Notion key: %w", err)
	}

	return encrypted, nil
}

// decryptNotionKey decrypts a Notion API key, falling back to treating it as
// plaintext if it was never encrypted.
func (db *DB) decryptNotionKey(ctx context.Context, encrypted string) string {
	return crypto.DecryptOrPlaintext(ctx, encrypted)
}

// New creates a new GORM database connection
func New() (*DB, error) {
	connStr := os.Getenv("DATABASE_URL")
	if connStr == "" {
		return nil, fmt.Errorf("DATABASE_URL environment variable not set")
	}

	conn, err := gorm.Open(postgres.Open(connStr), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Warn),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to open database connection: %w", err)
	}

	if err := conn.Use(gormtracing.NewPlugin(gormtracing.WithoutMetrics(), gormtracing.WithoutQueryVariables())); err != nil {
		return nil, fmt.Errorf("failed to register tracing plugin: %w", err)
	}

	// Configure connection pool
	sqlDB, err := conn.DB()
	if err != nil {
		return nil, fmt.Errorf("failed to get underlying sql.DB: %w", err)
	}

	sqlDB.SetMaxOpenConns(25)
	sqlDB.SetMaxIdleConns(5)
	sqlDB.SetConnMaxLifetime(5 * time.Minute)

	return &DB{
		conn:         conn,
		paywallGrace: defaultPaywallGrace,
	}, nil
}

// NewFromConn creates a DB from an existing *sql.DB (e.g. from sqlmock for testing).
// This allows testing actual query logic without a real database.
func NewFromConn(sqlDB *sql.DB) (*DB, error) {
	conn, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to open database connection: %w", err)
	}
	return &DB{
		conn:         conn,
		paywallGrace: defaultPaywallGrace,
	}, nil
}

// Close closes the database connection
func (db *DB) Close() error {
	sqlDB, err := db.conn.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

// AutoMigrate applies the GORM models to the connected database. Only cmd/schemagen calls it; deployed databases are migrated by Atlas from the migrations directory.
func (db *DB) AutoMigrate() error {
	if err := db.conn.AutoMigrate(
		&models.User{},
		&models.Note{},
		&models.Tag{},
		&models.NoteTag{},
		&models.ApiKey{},
		&models.SyncState{},
		&models.NoteImage{},
		&models.NoteAudio{},
		&models.AccountDeletionCleanup{},
		&models.AIUsage{},
		&models.StripeEvent{},
		&models.PlaySubscription{},
	); err != nil {
		return err
	}
	// Avatar URLs are no longer stored — User.image was replaced by
	// profileImageGCSObject and resolved on demand. Drop if still present.
	if db.conn.Migrator().HasColumn(&models.User{}, "image") {
		if err := db.conn.Migrator().DropColumn(&models.User{}, "image"); err != nil {
			return fmt.Errorf("drop User.image: %w", err)
		}
	}
	return db.ensureEmailIndex(context.Background())
}

// ListNotes retrieves notes for a user with optional filtering
func (db *DB) ListNotes(ctx context.Context, userID, search string, tags []string, startDate, endDate string, limit, offset int) ([]Note, int, error) {
	var notes []Note
	var total int64

	query := db.conn.WithContext(ctx).Model(&Note{}).Where(`"userId" = ?`, userID)

	// Parse tag: syntax from search string
	searchTags, remainingSearch := parseTagSearch(search)
	allTags := normalizeTagNames(append(tags, searchTags...))

	// Tag filtering
	if len(allTags) > 0 {
		query = query.Joins(`JOIN "NoteTag" ON "Note".id = "NoteTag"."noteId"`).
			Joins(`JOIN "Tag" ON "NoteTag"."tagId" = "Tag".id`).
			Where(`LOWER("Tag".name) IN ?`, allTags).
			Distinct()
	}

	// Search filter (remaining text after tag: extraction)
	if remainingSearch != "" {
		query = query.Where("content ILIKE ?", "%"+remainingSearch+"%")
	}

	// Date filters
	if startDate != "" {
		query = query.Where(`"createdAt" >= ?`, startDate)
	}
	if endDate != "" {
		query = query.Where(`"createdAt" <= ?`, endDate)
	}

	// Get total count
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("failed to count notes: %w", err)
	}

	// Get paginated results
	if err := query.Order(`"createdAt" DESC`).Limit(limit).Offset(offset).Find(&notes).Error; err != nil {
		return nil, 0, fmt.Errorf("failed to query notes: %w", err)
	}

	if len(notes) == 0 {
		return notes, int(total), nil
	}

	// Collect note IDs for batch fetching
	noteIDs := make([]string, len(notes))
	for i, n := range notes {
		noteIDs[i] = n.ID
	}

	// Batch fetch tags for all notes
	tagsByNoteID, err := db.getTagsForNotes(ctx, noteIDs)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to batch fetch tags: %w", err)
	}

	// Batch fetch images for all notes
	imagesByNoteID, err := db.getImagesForNotes(ctx, noteIDs)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to batch fetch images: %w", err)
	}

	// Assign tags and images to notes
	for i := range notes {
		notes[i].Tags = tagsByNoteID[notes[i].ID]
		notes[i].Images = imagesByNoteID[notes[i].ID]
	}

	return notes, int(total), nil
}

// getNoteTags retrieves tags for a note
func (db *DB) getNoteTags(ctx context.Context, noteID string) ([]Tag, error) {
	var tags []Tag
	err := db.conn.WithContext(ctx).
		Joins(`JOIN "NoteTag" ON "Tag".id = "NoteTag"."tagId"`).
		Where(`"NoteTag"."noteId" = ?`, noteID).
		Order(`"Tag".name`).
		Find(&tags).Error
	return tags, err
}

// getNoteImages retrieves images for a note
func (db *DB) getNoteImages(ctx context.Context, noteID string) ([]NoteImage, error) {
	var images []NoteImage
	err := db.conn.WithContext(ctx).
		Where(`"noteId" = ?`, noteID).
		Order(`"createdAt" ASC`).
		Find(&images).Error
	return images, err
}

// noteTagResult is used for batch fetching tags with their note associations
type noteTagResult struct {
	NoteID string
	Tag
}

// getTagsForNotes batch fetches tags for multiple notes
func (db *DB) getTagsForNotes(ctx context.Context, noteIDs []string) (map[string][]Tag, error) {
	var results []noteTagResult

	err := db.conn.WithContext(ctx).
		Table(`"Tag"`).
		Select(`"NoteTag"."noteId" as note_id, "Tag".*`).
		Joins(`JOIN "NoteTag" ON "Tag".id = "NoteTag"."tagId"`).
		Where(`"NoteTag"."noteId" IN ?`, noteIDs).
		Order(`"Tag".name`).
		Scan(&results).Error

	if err != nil {
		return nil, err
	}

	// Group tags by note ID
	tagsByNoteID := make(map[string][]Tag)
	for _, noteID := range noteIDs {
		tagsByNoteID[noteID] = []Tag{} // Initialize empty slice for notes with no tags
	}
	for _, r := range results {
		tagsByNoteID[r.NoteID] = append(tagsByNoteID[r.NoteID], r.Tag)
	}

	return tagsByNoteID, nil
}

// getImagesForNotes batch fetches images for multiple notes
func (db *DB) getImagesForNotes(ctx context.Context, noteIDs []string) (map[string][]NoteImage, error) {
	var images []NoteImage

	err := db.conn.WithContext(ctx).
		Where(`"noteId" IN ?`, noteIDs).
		Order(`"createdAt" ASC`).
		Find(&images).Error

	if err != nil {
		return nil, err
	}

	// Group images by note ID
	imagesByNoteID := make(map[string][]NoteImage)
	for _, noteID := range noteIDs {
		imagesByNoteID[noteID] = []NoteImage{} // Initialize empty slice for notes with no images
	}
	for _, img := range images {
		imagesByNoteID[img.NoteID] = append(imagesByNoteID[img.NoteID], img)
	}

	return imagesByNoteID, nil
}

// GetNote retrieves a single note by ID for a user
func (db *DB) GetNote(ctx context.Context, userID, noteID string) (*Note, error) {
	var note Note
	result := db.conn.WithContext(ctx).Where(`id = ? AND "userId" = ?`, noteID, userID).First(&note)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if result.Error != nil {
		return nil, fmt.Errorf("failed to get note: %w", result.Error)
	}

	tags, err := db.getNoteTags(ctx, note.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to get tags for note: %w", err)
	}
	note.Tags = tags

	images, err := db.getNoteImages(ctx, note.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to get images for note: %w", err)
	}
	note.Images = images

	return &note, nil
}

// CreateNote creates a new note with optional tags
func (db *DB) CreateNote(ctx context.Context, userID, content string, tagNames []string) (*Note, error) {
	var note Note

	err := db.conn.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockActiveUser(tx, userID); err != nil {
			return err
		}
		now := time.Now()
		note = Note{
			ID:        models.GenerateCUID(),
			Content:   content,
			CreatedAt: now,
			UpdatedAt: now,
			UserID:    userID,
		}

		if err := tx.Create(&note).Error; err != nil {
			return fmt.Errorf("failed to insert note: %w", err)
		}

		// Create tags and link them
		for _, tagName := range tagNames {
			tagName = strings.ToLower(strings.TrimSpace(tagName))
			if tagName == "" {
				continue
			}

			var tag models.Tag
			result := tx.Where(`"userId" = ? AND LOWER(name) = ?`, userID, tagName).First(&tag)
			if errors.Is(result.Error, gorm.ErrRecordNotFound) {
				tag = models.Tag{
					ID:        models.GenerateCUID(),
					Name:      tagName,
					CreatedAt: now,
					UserID:    userID,
				}
				if err := tx.Create(&tag).Error; err != nil {
					return fmt.Errorf("failed to create tag: %w", err)
				}
			} else if result.Error != nil {
				return result.Error
			}

			// Link note to tag
			noteTag := models.NoteTag{NoteID: note.ID, TagID: tag.ID}
			if err := tx.Create(&noteTag).Error; err != nil {
				return fmt.Errorf("failed to link note to tag: %w", err)
			}
		}

		return nil
	})

	if err != nil {
		return nil, err
	}

	// Reload tags and images
	tags, err := db.getNoteTags(ctx, note.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to get tags for note: %w", err)
	}
	note.Tags = tags

	images, err := db.getNoteImages(ctx, note.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to get images for note: %w", err)
	}
	note.Images = images

	return &note, nil
}

// UpdateNote updates an existing note
func (db *DB) UpdateNote(ctx context.Context, userID, noteID string, content *string, tagNames []string, updateTags bool) (*Note, error) {
	var note Note

	err := db.conn.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockActiveUser(tx, userID); err != nil {
			return err
		}
		// Verify ownership and get current note
		result := tx.Where(`id = ? AND "userId" = ?`, noteID, userID).First(&note)
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil
		}
		if result.Error != nil {
			return fmt.Errorf("failed to verify note ownership: %w", result.Error)
		}

		now := time.Now()
		if content != nil {
			note.Content = *content
		}
		note.UpdatedAt = now

		if err := tx.Save(&note).Error; err != nil {
			return fmt.Errorf("failed to update note: %w", err)
		}

		// Update tags if requested
		if updateTags {
			// Remove existing tag links
			if err := tx.Where(`"noteId" = ?`, noteID).Delete(&models.NoteTag{}).Error; err != nil {
				return fmt.Errorf("failed to remove tag links: %w", err)
			}

			// Add new tags
			for _, tagName := range tagNames {
				tagName = strings.ToLower(strings.TrimSpace(tagName))
				if tagName == "" {
					continue
				}

				var tag models.Tag
				result := tx.Where(`"userId" = ? AND LOWER(name) = ?`, userID, tagName).First(&tag)
				if errors.Is(result.Error, gorm.ErrRecordNotFound) {
					tag = models.Tag{
						ID:        models.GenerateCUID(),
						Name:      tagName,
						CreatedAt: now,
						UserID:    userID,
					}
					if err := tx.Create(&tag).Error; err != nil {
						return fmt.Errorf("failed to create tag: %w", err)
					}
				} else if result.Error != nil {
					return result.Error
				}

				noteTag := models.NoteTag{NoteID: noteID, TagID: tag.ID}
				if err := tx.Create(&noteTag).Error; err != nil {
					return fmt.Errorf("failed to link note to tag: %w", err)
				}
			}
		}

		return nil
	})

	if err != nil {
		return nil, err
	}

	if note.ID == "" {
		return nil, nil
	}

	// Reload tags and images
	tags, err := db.getNoteTags(ctx, note.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to get tags for note: %w", err)
	}
	note.Tags = tags

	images, err := db.getNoteImages(ctx, note.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to get images for note: %w", err)
	}
	note.Images = images

	return &note, nil
}

// DeleteNote deletes a note by ID for a user
func (db *DB) DeleteNote(ctx context.Context, userID, noteID string) (bool, error) {
	result := db.conn.WithContext(ctx).Where(`id = ? AND "userId" = ?`, noteID, userID).Delete(&Note{})
	if result.Error != nil {
		return false, fmt.Errorf("failed to delete note: %w", result.Error)
	}
	return result.RowsAffected > 0, nil
}

// AddImageToNote adds an image to a note
func (db *DB) AddImageToNote(ctx context.Context, noteID string, image *NoteImage) error {
	image.NoteID = noteID
	if image.CreatedAt.IsZero() {
		image.CreatedAt = time.Now()
	}
	return db.conn.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockActiveNoteOwner(tx, noteID); err != nil {
			return err
		}
		if err := tx.Create(image).Error; err != nil {
			return fmt.Errorf("failed to add image to note: %w", err)
		}
		return nil
	})
}

// RemoveImageFromNote removes an image from a note and returns the GCS object name for cleanup
func (db *DB) RemoveImageFromNote(ctx context.Context, userID, noteID, imageID string) (string, error) {
	// First verify the note belongs to the user
	var note Note
	result := db.conn.WithContext(ctx).Where(`id = ? AND "userId" = ?`, noteID, userID).First(&note)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return "", fmt.Errorf("note not found")
	}
	if result.Error != nil {
		return "", fmt.Errorf("failed to verify note ownership: %w", result.Error)
	}

	// Get the image to return the GCS object name
	var image NoteImage
	result = db.conn.WithContext(ctx).Where(`id = ? AND "noteId" = ?`, imageID, noteID).First(&image)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return "", nil // Image doesn't exist, nothing to delete
	}
	if result.Error != nil {
		return "", fmt.Errorf("failed to get image: %w", result.Error)
	}

	// Delete the image
	if err := db.conn.WithContext(ctx).Delete(&image).Error; err != nil {
		return "", fmt.Errorf("failed to delete image: %w", err)
	}

	return image.GCSObjectName, nil
}

// GetNoteImages retrieves all images for a note (public version)
func (db *DB) GetNoteImages(ctx context.Context, noteID string) ([]NoteImage, error) {
	return db.getNoteImages(ctx, noteID)
}

// GetImagesByNoteID retrieves images for a note for deletion purposes
func (db *DB) GetImagesByNoteID(ctx context.Context, noteID string) ([]NoteImage, error) {
	var images []NoteImage
	err := db.conn.WithContext(ctx).Where(`"noteId" = ?`, noteID).Find(&images).Error
	if err != nil {
		return nil, fmt.Errorf("failed to get images: %w", err)
	}
	return images, nil
}

// AddAudioToNote adds an audio file to a note
func (db *DB) AddAudioToNote(ctx context.Context, noteID string, audio *NoteAudio) error {
	audio.NoteID = noteID
	if audio.CreatedAt.IsZero() {
		audio.CreatedAt = time.Now()
	}
	return db.conn.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockActiveNoteOwner(tx, noteID); err != nil {
			return err
		}
		if err := tx.Create(audio).Error; err != nil {
			return fmt.Errorf("failed to add audio to note: %w", err)
		}
		return nil
	})
}

// RemoveAudioFromNote removes an audio file from a note and returns the GCS object name for cleanup
func (db *DB) RemoveAudioFromNote(ctx context.Context, userID, noteID, audioID string) (string, error) {
	// First verify the note belongs to the user
	var note Note
	result := db.conn.WithContext(ctx).Where(`id = ? AND "userId" = ?`, noteID, userID).First(&note)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return "", fmt.Errorf("note not found")
	}
	if result.Error != nil {
		return "", fmt.Errorf("failed to verify note ownership: %w", result.Error)
	}

	// Get the audio to return the GCS object name
	var audio NoteAudio
	result = db.conn.WithContext(ctx).Where(`id = ? AND "noteId" = ?`, audioID, noteID).First(&audio)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return "", nil // Audio doesn't exist, nothing to delete
	}
	if result.Error != nil {
		return "", fmt.Errorf("failed to get audio: %w", result.Error)
	}

	// Delete the audio
	if err := db.conn.WithContext(ctx).Delete(&audio).Error; err != nil {
		return "", fmt.Errorf("failed to delete audio: %w", err)
	}

	return audio.GCSObjectName, nil
}

// GetAudiosByNoteID retrieves audio files for a note for deletion purposes
func (db *DB) GetAudiosByNoteID(ctx context.Context, noteID string) ([]NoteAudio, error) {
	var audios []NoteAudio
	err := db.conn.WithContext(ctx).Where(`"noteId" = ?`, noteID).Find(&audios).Error
	if err != nil {
		return nil, fmt.Errorf("failed to get audios: %w", err)
	}
	return audios, nil
}

// GetImagesWithoutExtractedText returns all images that don't have extracted text yet
func (db *DB) GetImagesWithoutExtractedText(ctx context.Context) ([]NoteImage, error) {
	var images []NoteImage
	err := db.conn.WithContext(ctx).Where(`"extractedText" = ?`, "").Find(&images).Error
	if err != nil {
		return nil, fmt.Errorf("failed to get images without extracted text: %w", err)
	}
	return images, nil
}

// UpdateImageExtractedText updates the extracted text for an image
func (db *DB) UpdateImageExtractedText(ctx context.Context, imageID string, extractedText string) error {
	result := db.conn.WithContext(ctx).Model(&NoteImage{}).Where("id = ?", imageID).Update("extractedText", extractedText)
	if result.Error != nil {
		return fmt.Errorf("failed to update image extracted text: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("image not found")
	}
	return nil
}

// GetAudiosWithoutTranscription returns all audio files that don't have transcribed text yet
func (db *DB) GetAudiosWithoutTranscription(ctx context.Context) ([]NoteAudio, error) {
	var audios []NoteAudio
	err := db.conn.WithContext(ctx).Where(`"transcribedText" = ?`, "").Find(&audios).Error
	if err != nil {
		return nil, fmt.Errorf("failed to get audios without transcription: %w", err)
	}
	return audios, nil
}

// UpdateAudioTranscribedText updates the transcribed text for an audio file
func (db *DB) UpdateAudioTranscribedText(ctx context.Context, audioID string, transcribedText string) error {
	result := db.conn.WithContext(ctx).Model(&NoteAudio{}).Where("id = ?", audioID).Update("transcribedText", transcribedText)
	if result.Error != nil {
		return fmt.Errorf("failed to update audio transcribed text: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("audio not found")
	}
	return nil
}

// ListTags retrieves all tags for a user with usage counts
func (db *DB) ListTags(ctx context.Context, userID string) ([]Tag, error) {
	var tags []Tag
	err := db.conn.WithContext(ctx).
		Select(`"Tag".*, COUNT("NoteTag"."noteId") as count`).
		Joins(`LEFT JOIN "NoteTag" ON "Tag".id = "NoteTag"."tagId"`).
		Where(`"Tag"."userId" = ?`, userID).
		Group(`"Tag".id`).
		Order(`"Tag".name`).
		Find(&tags).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query tags: %w", err)
	}
	return tags, nil
}

// CreateUser creates a new user with email and password
func (db *DB) CreateUser(ctx context.Context, email, passwordHash string) (*User, error) {
	email = NormalizeEmail(email)
	now := time.Now()
	user := User{
		ID:                 models.GenerateCUID(),
		Email:              email,
		PasswordHash:       passwordHash,
		SubscriptionStatus: "free",
		CreatedAt:          now,
	}

	if err := db.conn.WithContext(ctx).Create(&user).Error; err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrEmailTaken
		}
		return nil, fmt.Errorf("failed to insert user: %w", err)
	}

	return &user, nil
}

// GetUserByEmail retrieves a user by email address
func (db *DB) GetUserByEmail(ctx context.Context, email string) (*User, error) {
	var user User
	result := db.conn.WithContext(ctx).Where("lower(trim(email)) = ?", NormalizeEmail(email)).First(&user)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if result.Error != nil {
		return nil, fmt.Errorf("failed to get user: %w", result.Error)
	}

	// Decrypt Notion key if present
	if user.NotionKey != nil && *user.NotionKey != "" {
		decrypted := db.decryptNotionKey(ctx, *user.NotionKey)
		user.NotionKey = &decrypted
	}

	return &user, nil
}

// GetUser retrieves a user by ID
func (db *DB) GetUser(ctx context.Context, userID string) (*User, error) {
	var user User
	result := db.conn.WithContext(ctx).Where("id = ?", userID).First(&user)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if result.Error != nil {
		return nil, fmt.Errorf("failed to get user: %w", result.Error)
	}

	// Decrypt Notion key if present
	if user.NotionKey != nil && *user.NotionKey != "" {
		decrypted := db.decryptNotionKey(ctx, *user.NotionKey)
		user.NotionKey = &decrypted
	}

	return &user, nil
}

// GetUserByStripeCustomerID retrieves a user by Stripe customer ID
func (db *DB) GetUserByStripeCustomerID(ctx context.Context, stripeCustomerID string) (*User, error) {
	var user User
	result := db.conn.WithContext(ctx).Where(`"stripeCustomerId" = ?`, stripeCustomerID).First(&user)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if result.Error != nil {
		return nil, fmt.Errorf("failed to get user: %w", result.Error)
	}

	// Decrypt Notion key if present
	if user.NotionKey != nil && *user.NotionKey != "" {
		decrypted := db.decryptNotionKey(ctx, *user.NotionKey)
		user.NotionKey = &decrypted
	}

	return &user, nil
}

// ErrStripeCustomerMismatch is returned when a conditional subscription update
// finds a different Stripe customer id than expected.
var ErrStripeCustomerMismatch = errors.New("stripe customer link changed")

// SubscriptionStatusPastDue is the Stripe status that starts the past-due grace period.
const SubscriptionStatusPastDue = "past_due"

// SubscriptionUpdate carries optional Stripe subscription fields written by
// UpdateUserSubscription. SubscriptionStatus is the only required field.
// Pointer-typed fields are only persisted when non-nil; pass an empty string
// pointer to explicitly clear the column. CancelAtPeriodEnd is always written.
type SubscriptionUpdate struct {
	StripeEventID string
	// ExpectedStripeCustomerID, when non-empty, makes the update conditional on
	// the stored Stripe customer id still matching it.
	ExpectedStripeCustomerID string
	SubscriptionStatus       string
	StripeCustomerID         *string
	SubscriptionEnd          *time.Time
	StripeSubscriptionID     *string
	StripePriceID            *string
	CancelAtPeriodEnd        bool
	CurrentPeriodStart       *time.Time
}

// UpdateUserSubscription updates a user's subscription information.
func (db *DB) UpdateUserSubscription(ctx context.Context, userID string, in SubscriptionUpdate) (*User, error) {
	return db.withStripeEvent(ctx, userID, in.StripeEventID, func(tx *DB) (*User, error) {
		return tx.updateUserSubscription(ctx, userID, in)
	})
}

func (db *DB) updateUserSubscription(ctx context.Context, userID string, in SubscriptionUpdate) (*User, error) {
	updates := map[string]interface{}{
		colSubscriptionStatus: in.SubscriptionStatus,
		colCancelAtPeriodEnd:  in.CancelAtPeriodEnd,
	}
	if IsPaidStatus(in.SubscriptionStatus) {
		updates[colBillingProvider] = BillingProviderStripe
	}
	if in.SubscriptionStatus == SubscriptionStatusPastDue {
		updates[colPastDueSince] = gorm.Expr(`COALESCE("pastDueSince", now())`)
	} else {
		updates[colPastDueSince] = gorm.Expr("NULL")
	}
	if in.StripeCustomerID != nil {
		updates[colStripeCustomerID] = *in.StripeCustomerID
	}
	if in.SubscriptionEnd != nil {
		updates[colSubscriptionEnd] = *in.SubscriptionEnd
	}
	if in.StripeSubscriptionID != nil {
		updates[colStripeSubscriptionID] = *in.StripeSubscriptionID
	}
	if in.StripePriceID != nil {
		updates[colStripePriceID] = *in.StripePriceID
	}
	if in.CurrentPeriodStart != nil {
		updates[colCurrentPeriodStart] = *in.CurrentPeriodStart
	}

	query := ownedBy(db.conn.WithContext(ctx).Model(&User{}).Where("id = ?", userID), BillingProviderStripe, db.paywallGrace)
	if in.ExpectedStripeCustomerID != "" {
		query = query.Where(`"stripeCustomerId" = ?`, in.ExpectedStripeCustomerID)
	}
	result := query.Updates(updates)
	if result.Error != nil {
		return nil, fmt.Errorf("failed to update user subscription: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		user, err := db.GetUser(ctx, userID)
		if err != nil || user == nil {
			return nil, err
		}
		if in.ExpectedStripeCustomerID != "" && (user.StripeCustomerID == nil || *user.StripeCustomerID != in.ExpectedStripeCustomerID) {
			return nil, ErrStripeCustomerMismatch
		}
		if user.BillingProvider != nil && *user.BillingProvider == BillingProviderPlay {
			return nil, ErrBillingProviderMismatch
		}
		if in.ExpectedStripeCustomerID != "" {
			return nil, ErrStripeCustomerMismatch
		}
		return nil, nil
	}

	return db.GetUser(ctx, userID)
}

// StripeCustomerUpdate carries optional Stripe customer-level profile fields
// written by UpdateUserStripeCustomer. Each non-nil pointer is persisted;
// an empty string pointer explicitly clears the column.
type StripeCustomerUpdate struct {
	StripeEventID     string
	Name              *string
	BillingLine1      *string
	BillingLine2      *string
	BillingCity       *string
	BillingState      *string
	BillingPostalCode *string
	BillingCountry    *string
}

// UpdateUserStripeCustomer updates Stripe customer profile fields synced from
// Stripe webhook events. Returns nil, nil if the user does not exist.
func (db *DB) UpdateUserStripeCustomer(ctx context.Context, userID string, in StripeCustomerUpdate) (*User, error) {
	return db.withStripeEvent(ctx, userID, in.StripeEventID, func(tx *DB) (*User, error) {
		return tx.updateUserStripeCustomer(ctx, userID, in)
	})
}

func (db *DB) updateUserStripeCustomer(ctx context.Context, userID string, in StripeCustomerUpdate) (*User, error) {
	updates := map[string]interface{}{}
	if in.Name != nil {
		updates[colName] = *in.Name
	}
	if in.BillingLine1 != nil {
		updates[colBillingLine1] = *in.BillingLine1
	}
	if in.BillingLine2 != nil {
		updates[colBillingLine2] = *in.BillingLine2
	}
	if in.BillingCity != nil {
		updates[colBillingCity] = *in.BillingCity
	}
	if in.BillingState != nil {
		updates[colBillingState] = *in.BillingState
	}
	if in.BillingPostalCode != nil {
		updates[colBillingPostalCode] = *in.BillingPostalCode
	}
	if in.BillingCountry != nil {
		updates[colBillingCountry] = *in.BillingCountry
	}
	if len(updates) == 0 {
		return db.GetUser(ctx, userID)
	}

	result := db.conn.WithContext(ctx).Model(&User{}).Where("id = ?", userID).Updates(updates)
	if result.Error != nil {
		return nil, fmt.Errorf("failed to update stripe customer: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}

	return db.GetUser(ctx, userID)
}

// IsAccountLocked checks if a user account is locked or disabled
func (db *DB) IsAccountLocked(ctx context.Context, userID string) (bool, error) {
	var user User
	result := db.conn.WithContext(ctx).Select(`disabled, "failedLoginAttempts", "lastFailedLogin"`).Where("id = ?", userID).First(&user)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return false, fmt.Errorf("user not found")
	}
	if result.Error != nil {
		return false, fmt.Errorf("failed to get user: %w", result.Error)
	}

	// Check if disabled
	if user.Disabled {
		return true, nil
	}

	return LockoutRemaining(user.FailedLoginAttempts, user.LastFailedLogin, time.Now()) > 0, nil
}

// RecordFailedLogin increments consecutive failed login attempts, which drive LockoutRemaining
func (db *DB) RecordFailedLogin(ctx context.Context, userID string) error {
	result := db.conn.WithContext(ctx).Model(&User{}).Where("id = ?", userID).UpdateColumns(map[string]interface{}{
		colFailedLoginAttempts: gorm.Expr(`"failedLoginAttempts" + 1`),
		colLastFailedLogin:     time.Now(),
	})
	if result.Error != nil {
		return fmt.Errorf("failed to record failed login: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("user not found")
	}
	return nil
}

// RecordSuccessfulLogin clears failed login attempts
func (db *DB) RecordSuccessfulLogin(ctx context.Context, userID string) error {
	updates := map[string]interface{}{
		colFailedLoginAttempts: 0,
		colLastFailedLogin:     nil,
	}

	result := db.conn.WithContext(ctx).Model(&User{}).Where("id = ?", userID).Updates(updates)
	if result.Error != nil {
		return fmt.Errorf("failed to clear failed login attempts: %w", result.Error)
	}

	return nil
}

// DisableUser disables a user account with a reason
func (db *DB) DisableUser(ctx context.Context, userID string, reason string) error {
	updates := map[string]interface{}{
		"disabled":       true,
		"disabledReason": reason,
	}

	result := db.conn.WithContext(ctx).Model(&User{}).Where("id = ?", userID).Updates(updates)
	if result.Error != nil {
		return fmt.Errorf("failed to disable user: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("user not found")
	}

	return nil
}

// EnableUser re-enables a user account
func (db *DB) EnableUser(ctx context.Context, userID string) error {
	updates := map[string]interface{}{
		"disabled":       false,
		"disabledReason": nil,
	}

	result := db.conn.WithContext(ctx).Model(&User{}).Where("id = ?", userID).Updates(updates)
	if result.Error != nil {
		return fmt.Errorf("failed to enable user: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("user not found")
	}

	return nil
}

// CreateApiKey creates a new API key for a user.
//
//nolint:revive // matches proto-generated naming
func (db *DB) CreateApiKey(ctx context.Context, userID, name, keyPrefix, keyHash string) (*ApiKey, error) {
	now := time.Now()
	apiKey := ApiKey{
		ID:        models.GenerateCUID(),
		Name:      name,
		KeyPrefix: keyPrefix,
		KeyHash:   keyHash,
		UserID:    userID,
		CreatedAt: now,
	}

	if err := db.conn.WithContext(ctx).Create(&apiKey).Error; err != nil {
		return nil, fmt.Errorf("failed to insert API key: %w", err)
	}

	return &apiKey, nil
}

// ListApiKeys retrieves all API keys for a user (without the hash).
//
//nolint:revive // matches proto-generated naming
func (db *DB) ListApiKeys(ctx context.Context, userID string) ([]ApiKey, error) {
	var keys []ApiKey
	err := db.conn.WithContext(ctx).
		Select(`id, name, "keyPrefix", "createdAt", "lastUsed", "userId"`).
		Where(`"userId" = ?`, userID).
		Order(`"createdAt" DESC`).
		Find(&keys).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query API keys: %w", err)
	}
	return keys, nil
}

// DeleteApiKey deletes an API key for a user.
//
//nolint:revive // matches proto-generated naming
func (db *DB) DeleteApiKey(ctx context.Context, userID, keyID string) (bool, error) {
	result := db.conn.WithContext(ctx).Where(`id = ? AND "userId" = ?`, keyID, userID).Delete(&ApiKey{})
	if result.Error != nil {
		return false, fmt.Errorf("failed to delete API key: %w", result.Error)
	}
	return result.RowsAffected > 0, nil
}

// GetApiKeysByPrefix retrieves API keys by prefix for verification.
//
//nolint:revive // matches proto-generated naming
func (db *DB) GetApiKeysByPrefix(ctx context.Context, keyPrefix string) ([]ApiKey, error) {
	var keys []ApiKey
	err := db.conn.WithContext(ctx).Where(`"keyPrefix" = ?`, keyPrefix).Find(&keys).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query API keys: %w", err)
	}
	return keys, nil
}

// UpdateApiKeyLastUsed updates the lastUsed timestamp for an API key.
//
//nolint:revive // matches proto-generated naming
func (db *DB) UpdateApiKeyLastUsed(ctx context.Context, keyID string) error {
	return db.conn.WithContext(ctx).Model(&ApiKey{}).Where("id = ?", keyID).Update("lastUsed", time.Now()).Error
}

// GetNotesWithFewTags retrieves notes for a user that have fewer than maxTags tags
func (db *DB) GetNotesWithFewTags(ctx context.Context, userID string, maxTags int) ([]Note, error) {
	var notes []Note

	// Query to find notes with tag count less than maxTags
	err := db.conn.WithContext(ctx).
		Select(`"Note".*`).
		Joins(`LEFT JOIN "NoteTag" ON "Note".id = "NoteTag"."noteId"`).
		Where(`"Note"."userId" = ?`, userID).
		Group(`"Note".id`).
		Having("COUNT(\"NoteTag\".\"tagId\") < ?", maxTags).
		Order(`"Note"."createdAt" DESC`).
		Find(&notes).Error

	if err != nil {
		return nil, fmt.Errorf("failed to query notes with few tags: %w", err)
	}

	// Fetch tags for each note
	for i := range notes {
		tags, err := db.getNoteTags(ctx, notes[i].ID)
		if err != nil {
			return nil, fmt.Errorf("failed to get tags for note %s: %w", notes[i].ID, err)
		}
		notes[i].Tags = tags
	}

	return notes, nil
}

// AddTagsToNote adds tags to a note without removing existing tags
func (db *DB) AddTagsToNote(ctx context.Context, userID, noteID string, tagNames []string) error {
	return db.conn.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockActiveUser(tx, userID); err != nil {
			return err
		}
		// Verify note ownership
		var note Note
		result := tx.Where(`id = ? AND "userId" = ?`, noteID, userID).First(&note)
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return fmt.Errorf("note not found")
		}
		if result.Error != nil {
			return fmt.Errorf("failed to verify note ownership: %w", result.Error)
		}

		now := time.Now()
		tagsAdded := false

		// Add new tags
		for _, tagName := range tagNames {
			tagName = strings.ToLower(strings.TrimSpace(tagName))
			if tagName == "" {
				continue
			}

			// Find or create the tag
			var tag models.Tag
			result := tx.Where(`"userId" = ? AND LOWER(name) = ?`, userID, tagName).First(&tag)
			if errors.Is(result.Error, gorm.ErrRecordNotFound) {
				tag = models.Tag{
					ID:        models.GenerateCUID(),
					Name:      tagName,
					CreatedAt: now,
					UserID:    userID,
				}
				if err := tx.Create(&tag).Error; err != nil {
					return fmt.Errorf("failed to create tag: %w", err)
				}
			} else if result.Error != nil {
				return result.Error
			}

			// Check if the tag is already linked to the note
			var noteTag models.NoteTag
			result = tx.Where(`"noteId" = ? AND "tagId" = ?`, noteID, tag.ID).First(&noteTag)
			if errors.Is(result.Error, gorm.ErrRecordNotFound) {
				// Link note to tag if not already linked
				noteTag = models.NoteTag{NoteID: noteID, TagID: tag.ID}
				if err := tx.Create(&noteTag).Error; err != nil {
					return fmt.Errorf("failed to link note to tag: %w", err)
				}
				tagsAdded = true
			} else if result.Error != nil {
				return result.Error
			}
		}

		// Update the note's updatedAt timestamp if tags were added
		if tagsAdded {
			if err := tx.Model(&note).Update(colUpdatedAt, now).Error; err != nil {
				return fmt.Errorf("failed to update note timestamp: %w", err)
			}
		}

		return nil
	})
}

// GetUserSettings retrieves user settings for a user
func (db *DB) GetUserSettings(ctx context.Context, userID string) (*User, error) {
	var user User
	result := db.conn.WithContext(ctx).Where(`"id" = ?`, userID).First(&user)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if result.Error != nil {
		return nil, fmt.Errorf("failed to get user: %w", result.Error)
	}

	// Decrypt Notion key if present
	if user.NotionKey != nil && *user.NotionKey != "" {
		decrypted := db.decryptNotionKey(ctx, *user.NotionKey)
		user.NotionKey = &decrypted
	}

	return &user, nil
}

// UpdateUserSettings updates or creates user settings
func (db *DB) UpdateUserSettings(ctx context.Context, userID string, notionKey, name, password, notionDatabaseName, profileImageGCSObject *string) (*User, error) {
	return db.UpdateUserSettingsWithAI(ctx, userID, notionKey, name, password, notionDatabaseName, profileImageGCSObject, nil)
}

// UpdateUserSettingsWithAI is UpdateUserSettings that also sets aiEnabled in the same update when non-nil.
func (db *DB) UpdateUserSettingsWithAI(ctx context.Context, userID string, notionKey, name, password, notionDatabaseName, profileImageGCSObject *string, aiEnabled *bool) (*User, error) {
	now := time.Now()

	var user User
	result := db.conn.WithContext(ctx).Where(`"id" = ?`, userID).First(&user)

	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("user not found")
	} else if result.Error != nil {
		return nil, fmt.Errorf("failed to get user: %w", result.Error)
	}

	// Update user fields
	updates := map[string]interface{}{
		colUpdatedAt: now,
	}
	if notionKey != nil {
		// Encrypt the Notion key before storing
		encrypted, err := db.encryptNotionKey(ctx, *notionKey)
		if err != nil {
			return nil, err
		}
		updates[colNotionKey] = encrypted
	}
	if name != nil {
		updates[colName] = *name
	}
	if password != nil && *password != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(*password), bcrypt.DefaultCost)
		if err != nil {
			return nil, fmt.Errorf("failed to hash password: %w", err)
		}
		updates["passwordHash"] = string(hash)
	}
	if notionDatabaseName != nil {
		updates["notionDatabaseName"] = *notionDatabaseName
	}
	if profileImageGCSObject != nil {
		updates["profileImageGCSObject"] = *profileImageGCSObject
	}
	if aiEnabled != nil {
		updates["aiEnabled"] = *aiEnabled
	}

	if err := db.conn.WithContext(ctx).Model(&user).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("failed to update user: %w", err)
	}

	// Reload to get updated values
	if err := db.conn.WithContext(ctx).Where(`"id" = ?`, userID).First(&user).Error; err != nil {
		return nil, fmt.Errorf("failed to reload user: %w", err)
	}

	// Decrypt Notion key if present for return
	if user.NotionKey != nil && *user.NotionKey != "" {
		decrypted := db.decryptNotionKey(ctx, *user.NotionKey)
		user.NotionKey = &decrypted
	}

	return &user, nil
}

// GetUsersWithNotionKeys retrieves all users who have a Notion API key configured
func (db *DB) GetUsersWithNotionKeys(ctx context.Context) ([]User, error) {
	var users []User
	err := db.conn.WithContext(ctx).
		Where(`"notionKey" IS NOT NULL AND "notionKey" != ''`).
		Find(&users).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query users with Notion keys: %w", err)
	}

	// Decrypt Notion keys for all users
	for i := range users {
		if users[i].NotionKey != nil && *users[i].NotionKey != "" {
			decrypted := db.decryptNotionKey(ctx, *users[i].NotionKey)
			users[i].NotionKey = &decrypted
		}
	}

	return users, nil
}

// ListAllUsers retrieves all users
func (db *DB) ListAllUsers(ctx context.Context) ([]User, error) {
	var users []User
	err := db.conn.WithContext(ctx).Find(&users).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query users: %w", err)
	}
	return users, nil
}

// GetRandomNotes retrieves a random set of notes for a user
func (db *DB) GetRandomNotes(ctx context.Context, userID string, count int) ([]Note, error) {
	if count <= 0 {
		count = 5 // Default to 5 notes
	}

	var notes []Note
	err := db.conn.WithContext(ctx).
		Where(`"userId" = ?`, userID).
		Order("RANDOM()").
		Limit(count).
		Find(&notes).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query random notes: %w", err)
	}

	if len(notes) == 0 {
		return notes, nil
	}

	// Collect note IDs for batch fetching
	noteIDs := make([]string, len(notes))
	for i, n := range notes {
		noteIDs[i] = n.ID
	}

	// Batch fetch tags for all notes
	tagsByNoteID, err := db.getTagsForNotes(ctx, noteIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to batch fetch tags: %w", err)
	}

	// Batch fetch images for all notes
	imagesByNoteID, err := db.getImagesForNotes(ctx, noteIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to batch fetch images: %w", err)
	}

	// Assign tags and images to notes
	for i := range notes {
		notes[i].Tags = tagsByNoteID[notes[i].ID]
		notes[i].Images = imagesByNoteID[notes[i].ID]
	}

	return notes, nil
}

// parseTagSearch extracts tag:tagname patterns from a search string.
// Returns the extracted tag names and the remaining search text.
var tagSearchRegex = regexp.MustCompile(`\btag:([a-z0-9]+)\b`)

func parseTagSearch(search string) (tags []string, remaining string) {
	matches := tagSearchRegex.FindAllStringSubmatch(search, -1)
	for _, match := range matches {
		if len(match) > 1 {
			tags = append(tags, match[1])
		}
	}

	// Remove the tag: patterns from the search string
	remaining = tagSearchRegex.ReplaceAllString(search, "")
	remaining = strings.TrimSpace(remaining)
	// Clean up multiple spaces
	remaining = regexp.MustCompile(`\s+`).ReplaceAllString(remaining, " ")

	return tags, remaining
}

func normalizeTagNames(tagNames []string) []string {
	if len(tagNames) == 0 {
		return nil
	}

	normalized := make([]string, 0, len(tagNames))
	for _, tagName := range tagNames {
		tagName = strings.ToLower(strings.TrimSpace(tagName))
		if tagName == "" {
			continue
		}
		normalized = append(normalized, tagName)
	}
	return normalized
}

// GetStats retrieves statistics for a user or all users
// If userID is empty, returns stats for all users
func (db *DB) GetStats(ctx context.Context, userID string) (totalBlips, uniqueTags, wordsWritten int64, err error) {
	// Count total blips (notes)
	blipsQuery := db.conn.WithContext(ctx).Model(&Note{})
	if userID != "" {
		blipsQuery = blipsQuery.Where(`"userId" = ?`, userID)
	}
	if err = blipsQuery.Count(&totalBlips).Error; err != nil {
		return 0, 0, 0, fmt.Errorf("failed to count notes: %w", err)
	}

	// Count unique tags
	tagsQuery := db.conn.WithContext(ctx).Model(&Tag{})
	if userID != "" {
		tagsQuery = tagsQuery.Where(`"userId" = ?`, userID)
	}
	if err = tagsQuery.Count(&uniqueTags).Error; err != nil {
		return 0, 0, 0, fmt.Errorf("failed to count tags: %w", err)
	}

	// Calculate total words written using batch processing to avoid memory issues
	const batchSize = 1000
	var offset int

	for {
		var notes []Note
		notesQuery := db.conn.WithContext(ctx).Model(&Note{}).Select("content").Limit(batchSize).Offset(offset)
		if userID != "" {
			notesQuery = notesQuery.Where(`"userId" = ?`, userID)
		}
		if err = notesQuery.Find(&notes).Error; err != nil {
			return 0, 0, 0, fmt.Errorf("failed to fetch notes for word count: %w", err)
		}

		// If no more notes, we're done
		if len(notes) == 0 {
			break
		}

		// Count words in this batch
		for _, note := range notes {
			wordsWritten += countWords(note.Content)
		}

		// If we got fewer notes than the batch size, we're done
		if len(notes) < batchSize {
			break
		}

		offset += batchSize
	}

	return totalBlips, uniqueTags, wordsWritten, nil
}

// countWords counts the number of words in a string
// Words are defined as sequences of non-whitespace characters
func countWords(text string) int64 {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0
	}
	// Split by whitespace and count non-empty parts
	words := strings.Fields(text)
	return int64(len(words))
}
