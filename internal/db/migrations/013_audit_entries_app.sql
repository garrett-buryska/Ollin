ALTER TABLE audit_entries DROP CONSTRAINT IF EXISTS audit_entries_category_check;
ALTER TABLE audit_entries ADD CONSTRAINT audit_entries_category_check CHECK (category IN ('security', 'app', 'note', 'event'));
ALTER TABLE audit_entries ADD COLUMN IF NOT EXISTS app_slug TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_audit_entries_app_slug ON audit_entries(app_slug) WHERE app_slug <> '';
