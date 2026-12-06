ALTER TABLE notes
    ADD COLUMN IF NOT EXISTS last_edited_by UUID REFERENCES members(id) ON DELETE SET NULL;

ALTER TABLE events
    ADD COLUMN IF NOT EXISTS last_edited_by UUID REFERENCES members(id) ON DELETE SET NULL;

UPDATE notes SET last_edited_by = owner_id WHERE last_edited_by IS NULL;
UPDATE events SET last_edited_by = owner_id WHERE last_edited_by IS NULL;
