# Self-Hosting Ollin

Ollin runs as a Docker Compose stack (`ollin` + `postgres`) behind host-level **Caddy** and **Cloudflare Tunnel (`cloudflared`)**, with automated builds and deployments via **GitHub Actions** and a **self-hosted runner**.

All secrets (`.env` and Cloudflare Tunnel tokens) live **only on the server** and must never be committed to Git.

## Quick start: One-step Ubuntu bootstrap (`setup.sh`)

On a fresh (or already-configured) Ubuntu host, clone the repository and run the idempotent bootstrap script:

```bash
git clone https://github.com/garrett-buryska/Ollin.git
cd Ollin
./setup.sh
```

`setup.sh` will:
1. Install only missing host prerequisites (Docker Engine + Compose plugin, Caddy, and `cloudflared`).
2. Prompt for `DOMAIN`, `POSTGRES_PASSWORD`, `ADMIN_PASSWORD`, and an optional Cloudflare `TUNNEL_TOKEN` (pressing Enter on an existing installation preserves previously saved values).
3. Write `/opt/ollin/.env` with `0600` permissions and sync `/opt/ollin/compose.yml`.
4. Configure `/etc/caddy/Caddyfile` with the `ollin_forward_auth` snippet, `http://ollin.<DOMAIN>:8880`, and Caddy's `admin` API bound to the Docker bridge gateway IP (so **Ollin Core** can reach `http://host.docker.internal:2019` without exposing port `2019` publicly), then reload Caddy.
5. Optionally install the `cloudflared` systemd service if `TUNNEL_TOKEN` is provided.
6. Pull and start the **Ollin Core** Compose stack.

If you prefer manual setup, follow the sections below.

## 1. Server prerequisites (Ubuntu)

Install Docker Engine (with the Compose plugin), Caddy, and `cloudflared` on the Ubuntu host.

Create `/opt/ollin` for the Compose stack and environment file:

```bash
sudo mkdir -p /opt/ollin
sudo chown "$USER":"$USER" /opt/ollin
```

Create `/opt/ollin/.env` from `.env.example` (keep permissions restricted). For multi-subdomain SSO across `ollin.<DOMAIN>`, `notes.<DOMAIN>`, `calendar.<DOMAIN>`, and any additional subdomain apps, set `DOMAIN` to your root domain:

```dotenv
DOMAIN=example.com
TRUST_PROXY=true

POSTGRES_USER=ollin
POSTGRES_PASSWORD=replace-with-strong-password
POSTGRES_DB=ollin

ADMIN_USERNAME=admin
ADMIN_PASSWORD=change-me-on-first-login
AUDIT_RETENTION_DAYS=90
```

When `DOMAIN` is set, Ollin automatically derives `ollin.<DOMAIN>` as its primary origin, sets `RP_ID=<DOMAIN>` for suite-wide Passkeys, and scopes SSO session cookies to `.<DOMAIN>`.

- **Local multi-subdomain development:** Set `DOMAIN=localhost` (with `TRUST_PROXY=false`) to mirror production locally on `http://ollin.localhost:8080`, `http://notes.localhost:8080`, and `http://calendar.localhost:8080`.
- **Single-origin fallback:** Leave `DOMAIN` unset and set `ORIGIN` and `RP_ID` explicitly (e.g. `ORIGIN=https://ollin.example.com`, `RP_ID=ollin.example.com`).

```bash
chmod 600 /opt/ollin/.env
```

> **Note:** After the initial **Admin** is created and you sign in, rotate the Admin password or clear `ADMIN_PASSWORD` in `/opt/ollin/.env`.

## 2. Configure host Caddy

Caddy runs on the host (`127.0.0.1:8880`) so `cloudflared` can terminate TLS at Cloudflare's edge and forward subdomains to Caddy, which in turn proxies to each app's localhost port.

Copy `deploy/Caddyfile.example` to `/etc/caddy/Caddyfile`, replace `example.com` with your real `DOMAIN`, and remove or comment out any subdomain blocks you are not running yet:

- `ollin.<DOMAIN>` routes directly to `127.0.0.1:8080` (Ollin handles its own authentication and `/api/auth/verify`).
- Protected subdomain blocks import the `ollin_forward_auth` snippet, which calls `GET /api/auth/verify` on `127.0.0.1:8080` and forwards `X-Ollin-Member-ID`, `X-Ollin-Username`, and `X-Ollin-Role` to the downstream app when the **Member**'s session is valid.

Reload Caddy after editing `/etc/caddy/Caddyfile`:

```bash
sudo systemctl reload caddy
```

## 3. Configure Cloudflare Tunnel (`cloudflared`)

1. In the **Cloudflare Zero Trust** dashboard, create a tunnel and copy its **Tunnel Token**.
2. Install the token as a host service on the server:

   ```bash
   sudo cloudflared service install <TUNNEL_TOKEN>
   ```

3. In the Cloudflare Zero Trust dashboard, add a **Public Hostname** for `ollin.<DOMAIN>` (and each enabled subdomain such as `notes.<DOMAIN>`, `calendar.<DOMAIN>`) pointing to:
   - **Type**: `HTTP`
   - **URL**: `127.0.0.1:8880`

## 4. Adding a new subdomain app safely

To place a modular or third-party app at `<app>.<DOMAIN>` behind Ollin authentication without exposing unauthenticated endpoints:

1. **Bind the app only to localhost.** In the app's `compose.yml` or service config, publish its port on `127.0.0.1:<port>` (for example, `127.0.0.1:8083:8080`), never `0.0.0.0:<port>`. Binding to `0.0.0.0` allows LAN or host traffic to reach the app directly and bypass Caddy's `forward_auth`.
2. **Add a Caddy block with `ollin_forward_auth`.** In `/etc/caddy/Caddyfile`, add a site block on `:8880` that imports `ollin_forward_auth` before `reverse_proxy`:

   ```caddyfile
   http://<app>.example.com:8880 {
   	import ollin_forward_auth
   	reverse_proxy 127.0.0.1:8083
   }
   ```

   Do not bypass `forward_auth` for subpaths unless an endpoint is intentionally public. Reload Caddy (`sudo systemctl reload caddy`).
3. **Route Cloudflare Zero Trust through Caddy, never directly to the app.** In the Cloudflare Zero Trust dashboard, add a **Public Hostname** for `<app>.<DOMAIN>` pointing to `HTTP` `127.0.0.1:8880` (Caddy), **not** `127.0.0.1:8083` (the app). Pointing `cloudflared` directly at the app port would expose it without authentication.
4. **Trust `X-Ollin-*` headers only behind Caddy.** Caddy's `copy_headers` sets `X-Ollin-Member-ID`, `X-Ollin-Username`, and `X-Ollin-Role` from Ollin's `/api/auth/verify` response and strips/overwrites client-supplied values on authenticated requests. Because the app is bound to `127.0.0.1` and only reachable through Caddy, clients cannot spoof those headers.
5. **Verify unauthenticated access is blocked.** Test from an incognito window: visiting `https://<app>.<DOMAIN>` should redirect (`302`) to `https://ollin.<DOMAIN>/login?redirect=...`, and an XHR/API request (`curl -I -H 'X-Requested-With: XMLHttpRequest' https://<app>.<DOMAIN>`) should return `401 Unauthorized`.

## 5. Deploy via GitHub Actions (GHCR + self-hosted runner)

`.github/workflows/deploy.yml` builds the Docker image on `ubuntu-latest`, pushes it to `ghcr.io/garrett-buryska/ollin`, and runs the `deploy` job on your `self-hosted` runner on the server:

1. Register a GitHub Actions self-hosted runner on the server (with the runner user in the `docker` group and write access to `/opt/ollin`).
2. Push to `main` (or trigger **Build and Deploy** manually from GitHub Actions).

## 6. Universal updates & rollback (`update.sh` / `rollback.sh`)

Use `update.sh` to update **Ollin Core** and/or attached **Apps** safely with automatic pre-update snapshots:

```bash
# Update Ollin Core and all attached Apps
./update.sh

# Update Ollin Core only
./update.sh core

# Update a single attached App by slug
./update.sh notes
```

Before pulling any image, `update.sh` creates a timestamped snapshot under `/opt/ollin/backups/<timestamp>/` containing:
- `pg_dump` backups (`ollin.sql` and each `ollin_app_<slug>.sql` for the targeted scope).
- `manifest.json` recording the pre-update immutable image IDs and RepoDigests for **Ollin Core** and attached **Apps**.

Older snapshots beyond the last 5 are automatically pruned. If `ollin update-apps` reports a partial failure, `update.sh` preserves the pre-update snapshot intact and exits non-zero with instructions to roll back.

To restore PostgreSQL dumps and revert **Ollin Core** and/or **App** containers to a recorded snapshot:

```bash
./rollback.sh <timestamp>
```

If you need to start or inspect the stack manually on the server:

```bash
docker compose --env-file /opt/ollin/.env -f /opt/ollin/compose.yml pull
docker compose --env-file /opt/ollin/.env -f /opt/ollin/compose.yml up -d
```

View logs:

```bash
docker compose --env-file /opt/ollin/.env -f /opt/ollin/compose.yml logs -f ollin
```

## 7. Admin recovery

If the **Admin** loses access to their password, 2FA authenticator, or Passkey:

```bash
docker compose --env-file /opt/ollin/.env -f /opt/ollin/compose.yml exec ollin /usr/local/bin/ollin reset-admin
```

This resets the Admin's password to `ADMIN_PASSWORD`, clears their 2FA/Passkeys, revokes active sessions, and records a `cli.admin.reset` Audit Entry.
