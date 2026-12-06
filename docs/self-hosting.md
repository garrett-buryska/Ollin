# Self-Hosting Ollin on Ubuntu

Ollin compiles into a single self-contained Go binary with the React/TypeScript frontend embedded. It runs completely offline on your local network using a local PostgreSQL database, with optional remote access via Cloudflare Tunnel (`cloudflared`).

## 1. Build the binary

On your build machine (or directly on the Ubuntu host with Go 1.24+ and Node.js 20+ installed):

```bash
make build
```

This builds `web/dist` and produces `bin/ollin`.

## 2. Install local PostgreSQL

On Ubuntu:

```bash
sudo apt update
sudo apt install -y postgresql
sudo systemctl enable --now postgresql
```

Create a dedicated database role and database:

```bash
sudo -u postgres psql -c "CREATE USER ollin WITH PASSWORD 'replace-with-strong-password';"
sudo -u postgres psql -c "CREATE DATABASE ollin OWNER ollin;"
```

Database migrations run automatically on startup.

## 3. Install the binary and environment configuration

Create a dedicated system user and directories:

```bash
sudo useradd --system --no-create-home --shell /usr/sbin/nologin ollin
sudo mkdir -p /etc/ollin /var/lib/ollin
sudo chown ollin:ollin /var/lib/ollin

sudo install -m 0755 bin/ollin /usr/local/bin/ollin
sudo cp .env.example /etc/ollin/.env
sudo chown root:ollin /etc/ollin/.env
sudo chmod 0640 /etc/ollin/.env
```

Edit `/etc/ollin/.env`:

```dotenv
# Listen address (localhost-only when behind a reverse proxy or Cloudflare Tunnel)
ADDR=127.0.0.1:8080

# Public origin and WebAuthn Relying Party ID
ORIGIN=http://localhost:8080
RP_ID=localhost
TRUST_PROXY=false

# Local PostgreSQL connection string
DATABASE_URL=postgres://ollin:replace-with-strong-password@127.0.0.1:5432/ollin?sslmode=disable

# Initial Admin bootstrap (seeded on first startup when no Admin exists)
ADMIN_USERNAME=admin
ADMIN_PASSWORD=change-me-on-first-login

# Audit log retention in days (default: 90; set 0 to disable automatic pruning)
AUDIT_RETENTION_DAYS=90
```

> **Note:** After the initial Admin is created and you sign in, rotate the Admin password or remove `ADMIN_PASSWORD` from `.env` if you do not need CLI recovery.

## 4. Enable the `systemd` service

Install the sample unit from `deploy/ollin.service`:

```bash
sudo cp deploy/ollin.service /etc/systemd/system/ollin.service
sudo systemctl daemon-reload
sudo systemctl enable --now ollin
sudo systemctl status ollin
```

View logs with:

```bash
sudo journalctl -u ollin -f
```

## 5. Remote access via Cloudflare Tunnel (optional)

To expose Ollin securely over HTTPS without opening router ports:

1. Keep `ADDR=127.0.0.1:8080` in `/etc/ollin/.env`.
2. Set `ORIGIN`, `RP_ID`, and `TRUST_PROXY=true` in `/etc/ollin/.env`:

   ```dotenv
   ORIGIN=https://ollin.example.com
   RP_ID=ollin.example.com
   TRUST_PROXY=true
   ```

3. Install `cloudflared` and route your tunnel hostname (`ollin.example.com`) to `http://127.0.0.1:8080`.
4. Restart Ollin:

   ```bash
   sudo systemctl restart ollin
   ```

## 6. Admin recovery

If the Admin loses access to their password, 2FA authenticator, or Passkey:

```bash
sudo -u ollin /bin/sh -c 'set -a && . /etc/ollin/.env && set +a && exec /usr/local/bin/ollin reset-admin'
```

This resets the Admin's password to `ADMIN_PASSWORD`, clears their 2FA/Passkeys, revokes active sessions, and records an `cli.admin.reset` Audit Entry.
