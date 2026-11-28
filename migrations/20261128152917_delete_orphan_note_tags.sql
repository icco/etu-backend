DELETE FROM "NoteTag" nt WHERE NOT EXISTS (SELECT 1 FROM "Note" n WHERE n."id" = nt."noteId");
DELETE FROM "note_tags" nt WHERE NOT EXISTS (SELECT 1 FROM "Note" n WHERE n."id" = nt."note_id");
