package db

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
)

const (
	colProcessedAt = "processedAt"
	colAITaggedAt  = "aiTaggedAt"
)

// AIEligibleSubscriptionStatuses lists subscription statuses that may use AI features.
var AIEligibleSubscriptionStatuses = []string{"active", "trial", "trialing", "pro", "premium", "past_due"}

// AIEligible reports whether a user has opted in to AI and has a paid, enabled account.
func AIEligible(u *User) bool {
	if u == nil || !u.AIEnabled || u.Disabled {
		return false
	}
	for _, s := range AIEligibleSubscriptionStatuses {
		if u.SubscriptionStatus == s {
			return true
		}
	}
	return false
}

// ConsumeAIQuota atomically records one AI operation for userID on the UTC day
// of now. It returns false without recording when the user is not currently
// AI eligible or already reached limit.
func (db *DB) ConsumeAIQuota(ctx context.Context, userID string, now time.Time, limit int) (bool, error) {
	if limit <= 0 {
		return false, nil
	}
	u := now.UTC()
	day := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)

	paid, paidArgs := paidClause(db.paywallGrace)
	args := append([]any{day, userID}, paidArgs...)
	var counts []int
	err := db.conn.WithContext(ctx).Raw(
		`INSERT INTO "AIUsage" ("userId", "day", "count") `+
			`SELECT "id", ?, 1 FROM "User" WHERE "id" = ? AND "aiEnabled" AND NOT "disabled" AND `+paid+` `+
			`ON CONFLICT ("userId", "day") DO UPDATE SET "count" = "AIUsage"."count" + 1 `+
			`WHERE "AIUsage"."count" < ? RETURNING "count"`,
		append(args, limit)...,
	).Scan(&counts).Error
	if err != nil {
		return false, fmt.Errorf("failed to consume AI quota: %w", err)
	}
	return len(counts) > 0, nil
}

// PendingAIImage is an image without extracted text plus the ID of the user who owns it.
type PendingAIImage struct {
	NoteImage `gorm:"embedded"`
	OwnerID   string `gorm:"column:ownerId"`
}

// PendingAIAudio is an audio file without a transcription plus the ID of the user who owns it.
type PendingAIAudio struct {
	NoteAudio `gorm:"embedded"`
	OwnerID   string `gorm:"column:ownerId"`
}

// ListPendingAIImages returns images not yet run through OCR owned by AI eligible users, newest first.
func (db *DB) ListPendingAIImages(ctx context.Context) ([]PendingAIImage, error) {
	var rows []PendingAIImage
	if err := db.pendingAIMedia(ctx, "NoteImage").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to list pending AI images: %w", err)
	}
	return rows, nil
}

// ListPendingAIAudios returns audio files not yet transcribed owned by AI eligible users, newest first.
func (db *DB) ListPendingAIAudios(ctx context.Context) ([]PendingAIAudio, error) {
	var rows []PendingAIAudio
	if err := db.pendingAIMedia(ctx, "NoteAudio").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to list pending AI audios: %w", err)
	}
	return rows, nil
}

func (db *DB) pendingAIMedia(ctx context.Context, table string) *gorm.DB {
	paid, paidArgs := paidClause(db.paywallGrace)
	return db.conn.WithContext(ctx).
		Table(fmt.Sprintf(`"%s"`, table)).
		Select(fmt.Sprintf(`"%s".*, "Note"."userId" AS "ownerId"`, table)).
		Joins(fmt.Sprintf(`JOIN "Note" ON "Note"."id" = "%s"."noteId"`, table)).
		Joins(`JOIN "User" ON "User"."id" = "Note"."userId"`).
		Where(fmt.Sprintf(`"%s"."processedAt" IS NULL AND "User"."aiEnabled" AND NOT "User"."disabled" AND `, table)+paid, paidArgs...).
		Order(fmt.Sprintf(`"%s"."createdAt" DESC`, table))
}

// CompleteImageOCR stores the OCR result for an image, empty included, and marks it processed.
func (db *DB) CompleteImageOCR(ctx context.Context, imageID, text string) error {
	return db.markProcessed(ctx, &NoteImage{}, imageID, map[string]any{colExtractedText: text, colProcessedAt: time.Now()})
}

// CompleteAudioTranscription stores the transcription for an audio file, empty included, and marks it processed.
func (db *DB) CompleteAudioTranscription(ctx context.Context, audioID, text string) error {
	return db.markProcessed(ctx, &NoteAudio{}, audioID, map[string]any{colTranscribedText: text, colProcessedAt: time.Now()})
}

// MarkNoteAITagged records that AI tag generation ran for a note, so it is not sent again.
func (db *DB) MarkNoteAITagged(ctx context.Context, noteID string) error {
	return db.markProcessed(ctx, &Note{}, noteID, map[string]any{colAITaggedAt: time.Now()})
}

func (db *DB) markProcessed(ctx context.Context, model any, id string, cols map[string]any) error {
	result := db.conn.WithContext(ctx).Model(model).Where("id = ?", id).UpdateColumns(cols)
	if result.Error != nil {
		return fmt.Errorf("failed to mark %s processed: %w", id, result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("%s not found", id)
	}
	return nil
}
