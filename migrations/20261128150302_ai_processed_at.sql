-- Create index "idx_ApiKey_key_prefix" to table: "ApiKey"
CREATE INDEX "idx_ApiKey_key_prefix" ON "ApiKey" ("keyPrefix");
-- Modify "Note" table
ALTER TABLE "Note" ADD COLUMN "aiTaggedAt" timestamptz NULL;
-- Modify "NoteAudio" table
ALTER TABLE "NoteAudio" ADD COLUMN "processedAt" timestamptz NULL;
-- Modify "NoteImage" table
ALTER TABLE "NoteImage" ADD COLUMN "processedAt" timestamptz NULL;
UPDATE "NoteImage" SET "processedAt" = now() WHERE "extractedText" <> '';
UPDATE "NoteAudio" SET "processedAt" = now() WHERE "transcribedText" <> '';
