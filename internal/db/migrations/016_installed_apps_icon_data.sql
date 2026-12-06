ALTER TABLE installed_apps
    ADD COLUMN IF NOT EXISTS icon_data BYTEA,
    ADD COLUMN IF NOT EXISTS icon_content_type TEXT NOT NULL DEFAULT '';
