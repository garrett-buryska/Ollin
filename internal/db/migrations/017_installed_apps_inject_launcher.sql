ALTER TABLE installed_apps
    ADD COLUMN IF NOT EXISTS inject_launcher BOOLEAN NOT NULL DEFAULT false;

UPDATE installed_apps
SET inject_launcher = true
WHERE source_type = 'oci';
