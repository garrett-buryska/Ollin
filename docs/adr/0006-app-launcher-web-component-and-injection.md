# Core-Served App Launcher Web Component and Optional HTML Injection

Because each **App** runs in an isolated container on its own subdomain (`<subdomain>.<DOMAIN>`), **Ollin Core** serves a self-contained Shadow DOM Web Component (`<ollin-app-launcher>`) and `GET /api/apps` (with subdomain CORS and same-site session cookies) so Ollin-aware **Apps** can place the **App Launcher** anywhere in their UI and receive updates without per-App rebuilds. For third-party raw OCI **Apps** that have no Ollin integration, **Ollin Core** provides an optional HTML-injection proxy (enabled by default for raw OCI **Apps**) that injects the script and a user-draggable floating `<ollin-app-launcher>` trigger.

## Considered Options

- **Per-App React component + `/api/internal/apps` proxy**: Rejected because updating the **App Launcher** UI or behavior would require rebuilding and redeploying every **App** repository (`ollin-calendar`, `ollin-notes`, and future **Apps**).
- **Caddy `replace-response` module**: Rejected because standard `caddy:2` images do not ship `replace-response`, whereas **Ollin Core** can inject HTML directly in Go when enabled.
- **Core-hosted iframe shell**: Rejected because subdomain routing via Caddy `forward_auth` is already established (ADR 0004), and iframes break URL/deep-link ergonomics and third-party frame policies.
