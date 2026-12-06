CREATE TABLE IF NOT EXISTS installed_apps (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    slug TEXT NOT NULL UNIQUE,
    subdomain TEXT NOT NULL UNIQUE CHECK (subdomain = lower(subdomain) AND subdomain <> 'ollin'),
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    version TEXT NOT NULL DEFAULT '',
    image TEXT NOT NULL,
    source_type TEXT NOT NULL DEFAULT 'oci' CHECK (source_type IN ('catalog', 'manifest', 'oci')),
    manifest_url TEXT NOT NULL DEFAULT '',
    container_id TEXT NOT NULL DEFAULT '',
    host_port INTEGER NOT NULL UNIQUE CHECK (host_port > 0 AND host_port <= 65535),
    container_port INTEGER NOT NULL CHECK (container_port > 0 AND container_port <= 65535),
    healthcheck TEXT NOT NULL DEFAULT '',
    database_name TEXT NOT NULL DEFAULT '',
    database_user TEXT NOT NULL DEFAULT '',
    auth_mode TEXT NOT NULL DEFAULT 'proxy_only' CHECK (auth_mode IN ('headers', 'proxy_only')),
    env_config JSONB NOT NULL DEFAULT '{}'::jsonb,
    volumes JSONB NOT NULL DEFAULT '[]'::jsonb,
    app_token_hash TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'stopped' CHECK (status IN ('pulling', 'running', 'stopped', 'unhealthy', 'error')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_installed_apps_status ON installed_apps(status);
