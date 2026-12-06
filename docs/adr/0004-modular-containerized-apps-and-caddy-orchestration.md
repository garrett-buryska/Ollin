# Modular containerized Apps orchestrated via Docker socket and Caddy Admin API

Ollin is split into a minimal **Ollin Core** (database management, Household/Member Passkey auth, Audit Entries, Member App Launcher, and Admin control plane) and independently hosted **Apps** (starting with extracting Notes and Calendar into separate repositories: `ollin-notes` and `ollin-calendar`). **Ollin Core** pulls prebuilt OCI images via the host Docker socket (`/var/run/docker.sock`), provisions isolated per-App PostgreSQL databases (`ollin_app_<slug>`) and `OLLIN_APP_TOKEN` credentials, and reconciles `<subdomain>.<DOMAIN>` routes with `ollin_forward_auth` into the host Caddy Admin API (`host.docker.internal:2019`).

## Considered Options

- **In-process Go/WASM plugins**: Simpler single-binary deployment, but forces third-party App authors to use Go/WASM and lacks container-level fault and dependency isolation.
- **Path-based reverse proxy through Ollin Core (`/apps/<slug>/`)**: Avoids wildcard DNS/Caddy mutations, but breaks SPAs and third-party apps that assume root `/` paths and duplicates proxy logic already handled by host Caddy.
- **On-server `git clone` + `docker build`**: Lets unbuilt Git repos run directly, but pulls Git/build toolchains and untrusted build steps into Ollin Core instead of keeping runtime pulls strictly to prebuilt OCI images.
- **Move Caddy into `compose.yml`**: Simplifies container-to-container networking, but breaks ADR-0003's separation between host-level ingress and Ollin's compose stack.

## Consequences

- Every **App** (first-party or custom) must be published as a prebuilt OCI image (GHCR/Docker Hub) and is attached either via an `ollin-app.json` **App Manifest** (from the **Catalog** or a URL) or via a raw OCI image fallback (`proxy_only` auth mode).
- **Ollin Core** binds each **App** container to an auto-assigned `127.0.0.1:<port>` and is the authoritative source of truth for Caddy routes, idempotently reconciling them on startup.
- Attached **Apps** receive `X-Ollin-Member-ID`, `X-Ollin-Username`, and `X-Ollin-Role` from Caddy `forward_auth` and can query **Ollin Core**'s internal API (`OLLIN_CORE_URL` + `OLLIN_APP_TOKEN`) for the **Household** **Member** directory and **Audit Entry** submission.
- Uninstalling an **App** stops/removes its container while retaining its Postgres database and volumes by default unless the **Admin** explicitly requests data deletion.
