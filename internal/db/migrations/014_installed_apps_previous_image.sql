ALTER TABLE installed_apps
    ADD COLUMN IF NOT EXISTS previous_image TEXT NOT NULL DEFAULT '';
