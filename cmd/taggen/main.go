package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"go.icco.me/etu-backend/internal/ai"
	"go.icco.me/etu-backend/internal/auth"
	"go.icco.me/etu-backend/internal/db"
	"go.icco.me/etu-backend/internal/logger"
	"go.icco.me/etu-backend/internal/storage"
	"go.icco.me/etu-backend/internal/tagging"
	"go.icco.me/gutil/logging"
	"go.icco.me/gutil/tracing"
	"go.uber.org/zap"
	"golang.org/x/time/rate"
)

func main() {
	log := logger.New("etu-backend-taggen")
	if err := run(log); err != nil {
		log.Errorw("taggen exited with error", zap.Error(err))
		os.Exit(1)
	}
}

func run(log *zap.SugaredLogger) error {
	// rootCtx carries the application logger so descendant contexts
	// (signal-cancellable, per-task) can retrieve it via logging.FromContext.
	rootCtx := logging.NewContext(context.Background(), log)

	shutdown, err := tracing.Init(rootCtx, "etu-backend-taggen")
	if err != nil {
		return fmt.Errorf("init tracing: %w", err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdown(shutdownCtx); err != nil {
			log.Warnw("tracing shutdown", zap.Error(err))
		}
	}()

	interval := flag.Duration("interval", 0, "Run continuously with this interval (e.g., 1h). If not set, runs once and exits.")
	dryRun := flag.Bool("dry-run", false, "Run without actually adding tags (for testing)")
	flag.Parse()

	geminiProject := os.Getenv("GEMINI_PROJECT")
	if geminiProject == "" {
		return fmt.Errorf("GEMINI_PROJECT environment variable not set")
	}

	gcsBucket := os.Getenv("GCS_BUCKET")
	if gcsBucket == "" {
		return fmt.Errorf("GCS_BUCKET environment variable not set")
	}

	limit, err := dailyAILimit()
	if err != nil {
		return err
	}

	paywall, err := auth.NewPaywallFromEnv()
	if err != nil {
		return err
	}

	aiClient, err := ai.NewClient(geminiProject, os.Getenv("GEMINI_LOCATION"))
	if err != nil {
		return fmt.Errorf("failed to initialize AI client: %w", err)
	}

	storageClient, err := storage.New(rootCtx, gcsBucket)
	if err != nil {
		return fmt.Errorf("failed to initialize storage client: %w", err)
	}
	defer func() {
		if err := storageClient.Close(); err != nil {
			log.Errorw("error closing storage client", zap.Error(err))
		}
	}()

	intervalStr := "once"
	if *interval > 0 {
		intervalStr = interval.String()
	}

	log.Infow("starting AI processing job (tag generation, OCR, audio transcription)",
		"dry_run", *dryRun,
		"continuous", *interval > 0,
		"interval", intervalStr,
		"daily_ai_limit", limit)

	database, err := db.New()
	if err != nil {
		return fmt.Errorf("failed to connect to database: %w", err)
	}
	database.SetPaywallGrace(paywall.Grace)
	defer func() {
		if err := database.Close(); err != nil {
			log.Errorw("error closing database", zap.Error(err))
		}
	}()
	log.Infow("database connected")

	processCtx, cancel := context.WithCancel(rootCtx)
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		sig := <-sigCh
		log.Infow("received shutdown signal, stopping", "signal", sig.String())
		cancel()
	}()

	// 1 API call per second shared across all tasks.
	rateLimiter := rate.NewLimiter(rate.Every(1*time.Second), 1)

	if *interval > 0 {
		ticker := time.NewTicker(*interval)
		defer ticker.Stop()

		processOnce(processCtx, database, aiClient, storageClient, *dryRun, rateLimiter, limit)

		for {
			select {
			case <-processCtx.Done():
				log.Infow("shutting down AI processing job")
				return nil
			case <-ticker.C:
				processOnce(processCtx, database, aiClient, storageClient, *dryRun, rateLimiter, limit)
			}
		}
	}
	processOnce(processCtx, database, aiClient, storageClient, *dryRun, rateLimiter, limit)
	return nil
}

func processOnce(ctx context.Context, database *db.DB, aiClient *ai.Client, storageClient *storage.Client, dryRun bool, rateLimiter *rate.Limiter, limit int) {
	l := logging.FromContext(ctx)

	result := processAllTasks(ctx, database, aiClient, storageClient, dryRun, rateLimiter, limit)

	l.Infow("AI processing completed",
		"duration", result.Duration.String(),
		"users_processed", result.UsersProcessed,
		"notes_processed", result.NotesProcessed,
		"tags_added", result.TagsAdded,
		"images_processed", result.ImagesProcessed,
		"audios_processed", result.AudiosProcessed,
		"errors", result.Errors)
}

// ProcessResult holds the results of processing run
type ProcessResult struct {
	UsersProcessed  int
	NotesProcessed  int
	TagsAdded       int
	ImagesProcessed int
	AudiosProcessed int
	Errors          int
	Duration        time.Duration
}

// processAllTasks runs all AI processing tasks in parallel: tag generation, OCR, and audio transcription.
func processAllTasks(ctx context.Context, database *db.DB, aiClient *ai.Client, storageClient *storage.Client, dryRun bool, rateLimiter *rate.Limiter, limit int) *ProcessResult {
	l := logging.FromContext(ctx)

	start := time.Now()
	result := &ProcessResult{}

	var wg sync.WaitGroup
	var mu sync.Mutex

	wg.Add(1)
	go func() {
		defer wg.Done()
		tagResult, err := generateTagsForAllUsers(ctx, database, aiClient, dryRun, rateLimiter, limit)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			l.Errorw("tag generation failed", zap.Error(err))
			result.Errors++
		} else {
			result.UsersProcessed = tagResult.UsersProcessed
			result.NotesProcessed = tagResult.NotesProcessed
			result.TagsAdded = tagResult.TagsAdded
			result.Errors += tagResult.Errors
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		imagesProcessed, imageErrors := processImagesWithoutText(ctx, database, aiClient, storageClient, dryRun, rateLimiter, limit)
		mu.Lock()
		defer mu.Unlock()
		result.ImagesProcessed = imagesProcessed
		result.Errors += imageErrors
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		audiosProcessed, audioErrors := processAudiosWithoutTranscription(ctx, database, aiClient, storageClient, dryRun, rateLimiter, limit)
		mu.Lock()
		defer mu.Unlock()
		result.AudiosProcessed = audiosProcessed
		result.Errors += audioErrors
	}()

	wg.Wait()

	result.Duration = time.Since(start)
	return result
}

// processImagesWithoutText runs OCR on pending images owned by AI eligible users.
func processImagesWithoutText(ctx context.Context, database *db.DB, aiClient *ai.Client, storageClient *storage.Client, dryRun bool, limiter *rate.Limiter, limit int) (int, int) {
	l := logging.FromContext(ctx)

	images, err := database.ListPendingAIImages(ctx)
	if err != nil {
		l.Errorw("failed to list pending AI images", zap.Error(err))
		return 0, 1
	}
	l.Infow("found images without extracted text", "count", len(images))

	return runPendingAI(ctx, images, limiter,
		func(img db.PendingAIImage) string { return img.OwnerID },
		func(img db.PendingAIImage) ([]byte, error) {
			l.Infow("processing image for OCR", "image_id", img.ID, "note_id", img.NoteID, "user_id", img.OwnerID)
			data, err := storageClient.GetImage(ctx, img.GCSObjectName)
			if err != nil {
				l.Errorw("failed to download image", "image_id", img.ID, zap.Error(err))
			}
			return data, err
		},
		func(userID string) bool { return allowAI(ctx, database, userID, limit) },
		func(img db.PendingAIImage, data []byte) error {
			text, err := aiClient.ExtractTextFromImage(ctx, data, img.MimeType)
			if err != nil {
				l.Errorw("failed to extract text from image", "image_id", img.ID, zap.Error(err))
				return err
			}
			l.Infow("extracted text from image", "image_id", img.ID, "text_length", len(text))
			if dryRun {
				return nil
			}
			if err := database.CompleteImageOCR(ctx, img.ID, text); err != nil {
				l.Errorw("failed to update image extracted text", "image_id", img.ID, zap.Error(err))
				return err
			}
			return nil
		},
	)
}

// processAudiosWithoutTranscription transcribes pending audio owned by AI eligible users.
func processAudiosWithoutTranscription(ctx context.Context, database *db.DB, aiClient *ai.Client, storageClient *storage.Client, dryRun bool, limiter *rate.Limiter, limit int) (int, int) {
	l := logging.FromContext(ctx)

	audios, err := database.ListPendingAIAudios(ctx)
	if err != nil {
		l.Errorw("failed to list pending AI audios", zap.Error(err))
		return 0, 1
	}
	l.Infow("found audios without transcription", "count", len(audios))

	return runPendingAI(ctx, audios, limiter,
		func(aud db.PendingAIAudio) string { return aud.OwnerID },
		func(aud db.PendingAIAudio) ([]byte, error) {
			l.Infow("processing audio for transcription", "audio_id", aud.ID, "note_id", aud.NoteID, "user_id", aud.OwnerID)
			// GetImage works for any file type stored in GCS.
			data, err := storageClient.GetImage(ctx, aud.GCSObjectName)
			if err != nil {
				l.Errorw("failed to download audio", "audio_id", aud.ID, zap.Error(err))
			}
			return data, err
		},
		func(userID string) bool { return allowAI(ctx, database, userID, limit) },
		func(aud db.PendingAIAudio, data []byte) error {
			text, err := aiClient.TranscribeAudio(ctx, data, aud.MimeType)
			if err != nil {
				l.Errorw("failed to transcribe audio", "audio_id", aud.ID, zap.Error(err))
				return err
			}
			l.Infow("transcribed audio", "audio_id", aud.ID, "text_length", len(text))
			if dryRun {
				return nil
			}
			if err := database.CompleteAudioTranscription(ctx, aud.ID, text); err != nil {
				l.Errorw("failed to update audio transcribed text", "audio_id", aud.ID, zap.Error(err))
				return err
			}
			return nil
		},
	)
}

// generateTagsForAllUsers adds hashtag tags for every user and AI tags for AI eligible users.
func generateTagsForAllUsers(ctx context.Context, database *db.DB, aiClient *ai.Client, dryRun bool, limiter *rate.Limiter, limit int) (*TagGenResult, error) {
	l := logging.FromContext(ctx)

	start := time.Now()
	result := &TagGenResult{}

	users, err := database.ListAllUsers(ctx)
	if err != nil {
		return nil, err
	}

	for _, user := range users {
		select {
		case <-ctx.Done():
			result.Duration = time.Since(start)
			return result, ctx.Err()
		default:
		}

		userResult, err := generateTagsForUser(ctx, database, user.ID, aiClient, dryRun, limiter, limit, db.AIEligible(&user))
		if err != nil {
			l.Errorw("failed to generate tags for user", "user_id", user.ID, zap.Error(err))
			result.Errors++
			continue
		}

		result.UsersProcessed++
		result.NotesProcessed += userResult.NotesProcessed
		result.TagsAdded += userResult.TagsAdded
		result.Errors += userResult.Errors
	}

	result.Duration = time.Since(start)
	return result, nil
}

// TagGenResult holds the results of a tag generation run
type TagGenResult struct {
	UsersProcessed int
	NotesProcessed int
	TagsAdded      int
	Errors         int
	Duration       time.Duration
}

func generateTagsForUser(ctx context.Context, database *db.DB, userID string, aiClient *ai.Client, dryRun bool, limiter *rate.Limiter, limit int, aiAllowed bool) (*TagGenResult, error) {
	l := logging.FromContext(ctx).With("user_id", userID)

	result := &TagGenResult{}

	existingTags, err := database.ListTags(ctx, userID)
	if err != nil {
		return nil, err
	}

	existingTagValues := make([]string, 0, len(existingTags))
	for _, tag := range existingTags {
		existingTagValues = append(existingTagValues, tag.Name)
	}
	existingTagNames, existingTagList := tagging.BuildExistingTagContext(existingTagValues)

	notes, err := database.GetNotesWithFewTags(ctx, userID, 3)
	if err != nil {
		return nil, err
	}

	l.Infow("processing user for tag generation",
		"notes_with_few_tags", len(notes),
		"existing_tags", len(existingTags))

	for _, note := range notes {
		result.NotesProcessed++

		currentTagCount := len(note.Tags)
		maxNewTags := 3 - currentTagCount

		if maxNewTags <= 0 {
			continue
		}

		existingNoteTagValues := make([]string, 0, len(note.Tags))
		for _, tag := range note.Tags {
			existingNoteTagValues = append(existingNoteTagValues, tag.Name)
		}
		existingNoteTagNames := tagging.BuildExistingTagSet(existingNoteTagValues)

		hashtagsToAdd := tagging.SelectHashtagsToAdd(note.Content, existingNoteTagNames, maxNewTags)

		if len(hashtagsToAdd) > 0 {
			l.Infow("adding hashtags to note",
				"note_id", note.ID,
				"hashtags", hashtagsToAdd,
				"dry_run", dryRun)

			if !dryRun {
				if err := database.AddTagsToNote(ctx, userID, note.ID, hashtagsToAdd); err != nil {
					l.Errorw("failed to add hashtags to note", "note_id", note.ID, zap.Error(err))
					result.Errors++
					continue
				}
			}
			result.TagsAdded += len(hashtagsToAdd)
			maxNewTags -= len(hashtagsToAdd)
		}

		if maxNewTags <= 0 {
			continue
		}

		if !aiAllowed || note.AITaggedAt != nil {
			continue
		}

		if !allowAI(ctx, database, userID, limit) {
			return result, nil
		}

		if limiter != nil {
			if err := limiter.Wait(ctx); err != nil {
				l.Errorw("rate limiter error", zap.Error(err))
				return result, err
			}
		}

		generatedTags, err := aiClient.GenerateTags(ctx, note.Content, existingTagList)
		if err != nil {
			l.Errorw("failed to generate tags for note", "note_id", note.ID, zap.Error(err))
			result.Errors++
			continue
		}

		newTags := tagging.SelectGeneratedTags(generatedTags, existingNoteTagNames, existingTagNames, maxNewTags)

		if len(newTags) > 0 {
			l.Infow("adding tags to note",
				"note_id", note.ID,
				"new_tags", newTags,
				"count", len(newTags),
				"dry_run", dryRun)

			if !dryRun {
				if err := database.AddTagsToNote(ctx, userID, note.ID, newTags); err != nil {
					l.Errorw("failed to add tags to note", "note_id", note.ID, zap.Error(err))
					result.Errors++
					continue
				}
			}
			result.TagsAdded += len(newTags)
		}

		if dryRun {
			continue
		}
		if err := database.MarkNoteAITagged(ctx, note.ID); err != nil {
			l.Errorw("failed to mark note AI tagged", "note_id", note.ID, zap.Error(err))
			result.Errors++
		}
	}

	return result, nil
}
