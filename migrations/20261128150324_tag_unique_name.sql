DO $$ BEGIN LOCK TABLE "Tag", "NoteTag", "note_tags" IN SHARE ROW EXCLUSIVE MODE; END $$;
CREATE TEMP TABLE "tag_merge" AS
SELECT "id", "keeper" FROM (
  SELECT "id", first_value("id") OVER (PARTITION BY "userId", lower(trim("name")) ORDER BY "createdAt" NULLS LAST, "id") AS "keeper"
  FROM "Tag" WHERE "userId" IS NOT NULL AND "name" IS NOT NULL
) t WHERE "id" <> "keeper";
INSERT INTO "NoteTag" ("noteId", "tagId")
SELECT DISTINCT nt."noteId", m."keeper" FROM "NoteTag" nt JOIN "tag_merge" m ON m."id" = nt."tagId"
ON CONFLICT DO NOTHING;
DELETE FROM "NoteTag" nt USING "tag_merge" m WHERE nt."tagId" = m."id";
INSERT INTO "note_tags" ("note_id", "tag_id")
SELECT DISTINCT nt."note_id", m."keeper" FROM "note_tags" nt JOIN "tag_merge" m ON m."id" = nt."tag_id"
ON CONFLICT DO NOTHING;
DELETE FROM "note_tags" nt USING "tag_merge" m WHERE nt."tag_id" = m."id";
DELETE FROM "Tag" t USING "tag_merge" m WHERE t."id" = m."id";
DROP TABLE "tag_merge";
UPDATE "Tag" SET "name" = lower(trim("name")) WHERE "name" <> lower(trim("name"));
-- Create index "idx_Tag_user_id_name" to table: "Tag"
CREATE UNIQUE INDEX "idx_Tag_user_id_name" ON "Tag" ("userId", "name");
