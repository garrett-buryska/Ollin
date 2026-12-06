# Docker Compose, GHCR CI/CD, and host-level Caddy + Cloudflare Tunnel

Ollin is packaged as a multi-stage Docker image published to GitHub Container Registry (`ghcr.io/garrett-buryska/ollin`) via GitHub Actions and deployed via `compose.yml` (bundling `ollin` and `postgres`) on the Ubuntu host using a self-hosted GitHub Actions runner. Host-level Caddy and `cloudflared` (authenticated via a Cloudflare Zero Trust Tunnel Token) handle ingress and future subdomain forward-auth routing.

## Considered Options

- **Bare-metal `systemd` + local PostgreSQL**: Simpler single-host setup without containerization, but requires managing Go/Node toolchains or manual binary uploads and lacks clean isolation for future modular apps.
- **Bundling Caddy and `cloudflared` inside Ollin's `compose.yml`**: Self-contained for a single app, but couples shared host ingress and multi-subdomain routing to Ollin's lifecycle instead of allowing independent apps (e.g., Notes, Calendar, or external services) to plug into one host-level proxy and tunnel.
- **GitHub-hosted SSH / Tailscale deploy**: Avoids a self-hosted runner, but requires exposing SSH or adding a VPN layer for CI to reach a private LAN host.

## Consequences

- Pushing to `main` builds and publishes a new container image to GHCR and automatically updates `/opt/ollin` on the LAN server without opening router ports.
- All runtime secrets (`.env` in `/opt/ollin/.env` and the Cloudflare Tunnel token) stay exclusively on the server and are never committed to Git.
- Host-level Caddy (`127.0.0.1:8880`) sits between `cloudflared` and local app ports (`127.0.0.1:8080` for Ollin), preparing the server for modular subdomain apps and forward-auth SSO.
