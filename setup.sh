#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OLLIN_DIR="${OLLIN_DIR:-/opt/ollin}"
CADDYFILE_PATH="${CADDYFILE_PATH:-/etc/caddy/Caddyfile}"
APT_KEYRINGS_DIR="${APT_KEYRINGS_DIR:-/etc/apt/keyrings}"
APT_SOURCES_DIR="${APT_SOURCES_DIR:-/etc/apt/sources.list.d}"
KEYRINGS_DIR="${KEYRINGS_DIR:-/usr/share/keyrings}"
ENV_FILE="${OLLIN_DIR}/.env"
COMPOSE_SRC="${SCRIPT_DIR}/compose.yml"
COMPOSE_DEST="${OLLIN_DIR}/compose.yml"

if [[ "${EUID:-$(id -u)}" -eq 0 ]]; then
  SUDO=""
else
  SUDO="sudo"
fi

run_root() {
  if [[ -n "$SUDO" ]]; then
    "$SUDO" "$@"
  else
    "$@"
  fi
}

log() {
  printf '[ollin-setup] %s\n' "$*"
}

die() {
  printf '[ollin-setup] ERROR: %s\n' "$*" >&2
  exit 1
}

read_env_value() {
  local key="$1"
  local file="$2"
  if [[ -f "$file" ]]; then
    awk -F= -v k="$key" '$1 == k { sub(/^[^=]*=/, ""); print; exit }' "$file"
  fi
}

prompt_value() {
  local label="$1"
  local default_val="${2:-}"
  local secret="${3:-false}"
  local val=""

  if [[ -n "$default_val" ]]; then
    if [[ "$secret" == "true" ]]; then
      printf '%s [leave blank to keep existing]: ' "$label" >&2
    else
      printf '%s [%s]: ' "$label" "$default_val" >&2
    fi
  else
    printf '%s: ' "$label" >&2
  fi

  if [[ "$secret" == "true" && -t 0 ]]; then
    IFS= read -rs val
    printf '\n' >&2
  else
    IFS= read -r val || true
  fi

  if [[ -z "$val" ]]; then
    val="$default_val"
  fi
  printf '%s' "$val"
}

install_docker_if_missing() {
  if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
    log "Docker Engine and Compose plugin already installed."
    return
  fi

  log "Installing Docker Engine and Compose plugin..."
  run_root apt-get update -qq
  run_root apt-get install -y -qq ca-certificates curl gnupg
  run_root install -m 0755 -d "$APT_KEYRINGS_DIR" "$APT_SOURCES_DIR"
  if [[ ! -f "${APT_KEYRINGS_DIR}/docker.asc" ]]; then
    curl -fsSL https://download.docker.com/linux/ubuntu/gpg | run_root tee "${APT_KEYRINGS_DIR}/docker.asc" >/dev/null
    run_root chmod a+r "${APT_KEYRINGS_DIR}/docker.asc"
  fi
  if [[ ! -f "${APT_SOURCES_DIR}/docker.list" ]]; then
    local arch codename
    arch="$(dpkg --print-architecture 2>/dev/null || uname -m)"
    if [[ -f /etc/os-release ]]; then
      codename="$(. /etc/os-release && printf '%s' "${VERSION_CODENAME:-noble}")"
    else
      codename="${VERSION_CODENAME:-noble}"
    fi
    printf 'deb [arch=%s signed-by=%s/docker.asc] https://download.docker.com/linux/ubuntu %s stable\n' "$arch" "$APT_KEYRINGS_DIR" "$codename" \
      | run_root tee "${APT_SOURCES_DIR}/docker.list" >/dev/null
  fi
  run_root apt-get update -qq
  run_root apt-get install -y -qq docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
  run_root systemctl enable --now docker
}

install_caddy_if_missing() {
  if command -v caddy >/dev/null 2>&1; then
    log "Caddy already installed."
    return
  fi

  log "Installing Caddy..."
  run_root apt-get update -qq
  run_root apt-get install -y -qq debian-keyring debian-archive-keyring apt-transport-https curl gnupg
  run_root mkdir -p "$KEYRINGS_DIR" "$APT_SOURCES_DIR"
  if [[ ! -f "${KEYRINGS_DIR}/caddy-stable-archive-keyring.gpg" ]]; then
    curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' | run_root gpg --dearmor -o "${KEYRINGS_DIR}/caddy-stable-archive-keyring.gpg"
  fi
  if [[ ! -f "${APT_SOURCES_DIR}/caddy-stable.list" ]]; then
    curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' | run_root tee "${APT_SOURCES_DIR}/caddy-stable.list" >/dev/null
  fi
  run_root apt-get update -qq
  run_root apt-get install -y -qq caddy
  run_root systemctl enable --now caddy
}

install_cloudflared_if_missing() {
  if command -v cloudflared >/dev/null 2>&1; then
    log "cloudflared already installed."
    return
  fi

  log "Installing cloudflared..."
  run_root apt-get update -qq
  run_root apt-get install -y -qq curl gnupg
  run_root mkdir -p -m 0755 "$KEYRINGS_DIR" "$APT_SOURCES_DIR"
  if [[ ! -f "${KEYRINGS_DIR}/cloudflare-main.gpg" ]]; then
    curl -fsSL https://pkg.cloudflare.com/cloudflare-main.gpg | run_root tee "${KEYRINGS_DIR}/cloudflare-main.gpg" >/dev/null
  fi
  if [[ ! -f "${APT_SOURCES_DIR}/cloudflared.list" ]]; then
    printf 'deb [signed-by=%s/cloudflare-main.gpg] https://pkg.cloudflare.com/cloudflared any main\n' "$KEYRINGS_DIR" \
      | run_root tee "${APT_SOURCES_DIR}/cloudflared.list" >/dev/null
  fi
  run_root apt-get update -qq
  run_root apt-get install -y -qq cloudflared
}

detect_docker_bridge_gateway() {
  local gw=""
  gw="$(docker network inspect bridge --format '{{(index .IPAM.Config 0).Gateway}}' 2>/dev/null || true)"
  if [[ -z "$gw" ]]; then
    gw="172.17.0.1"
  fi
  printf '%s' "$gw"
}

detect_docker_gid() {
  local gid=""
  gid="$(getent group docker 2>/dev/null | cut -d: -f3 || true)"
  if [[ -z "$gid" && -S /var/run/docker.sock ]]; then
    gid="$(stat -c %g /var/run/docker.sock 2>/dev/null || stat -f %g /var/run/docker.sock 2>/dev/null || true)"
  fi
  printf '%s' "${gid:-999}"
}

write_env_file() {
  local domain="$1"
  local pg_pass="$2"
  local admin_pass="$3"
  local docker_gid
  docker_gid="$(detect_docker_gid)"

  run_root mkdir -p "$OLLIN_DIR"
  if [[ -n "$SUDO" ]]; then
    run_root chown "$(id -un):$(id -gn)" "$OLLIN_DIR"
  fi

  local tmp_env
  tmp_env="$(mktemp)"
  cat >"$tmp_env" <<EOF
DOMAIN=${domain}
TRUST_PROXY=true

POSTGRES_USER=ollin
POSTGRES_PASSWORD=${pg_pass}
POSTGRES_DB=ollin

ADMIN_USERNAME=admin
ADMIN_PASSWORD=${admin_pass}
AUDIT_RETENTION_DAYS=90

DOCKER_SOCKET=/var/run/docker.sock
DOCKER_GID=${docker_gid}
CADDY_ADMIN_URL=http://host.docker.internal:2019
EOF
  install -m 0600 "$tmp_env" "$ENV_FILE"
  rm -f "$tmp_env"
  log "Wrote ${ENV_FILE} (0600)."
}

sync_compose_file() {
  [[ -f "$COMPOSE_SRC" ]] || die "compose.yml not found at ${COMPOSE_SRC}"
  install -m 0644 "$COMPOSE_SRC" "$COMPOSE_DEST"
  log "Synced ${COMPOSE_DEST}."
}

write_caddyfile() {
  local domain="$1"
  local bridge_gw="$2"

  run_root mkdir -p "$(dirname "$CADDYFILE_PATH")"

  local tmp_caddy
  tmp_caddy="$(mktemp)"
  cat >"$tmp_caddy" <<EOF
# Managed by Ollin setup.sh.
# Bind Caddy's Admin API to the Docker bridge gateway IP so Ollin Core can
# reach http://host.docker.internal:2019 without exposing port 2019 publicly.
{
	auto_https off
	admin ${bridge_gw}:2019 {
		origins 127.0.0.1:2019 localhost:2019 ${bridge_gw}:2019 host.docker.internal:2019
	}
}

(ollin_forward_auth) {
	forward_auth 127.0.0.1:8080 {
		uri /api/auth/verify
		header_up X-Forwarded-Proto {http.request.header.X-Forwarded-Proto}
		copy_headers X-Ollin-Member-ID X-Ollin-Username X-Ollin-Role
	}
}

http://ollin.${domain}:8880 {
	reverse_proxy 127.0.0.1:8080
}
EOF
  run_root install -m 0644 "$tmp_caddy" "$CADDYFILE_PATH"
  rm -f "$tmp_caddy"
  run_root systemctl restart caddy
  log "Configured ${CADDYFILE_PATH} (Admin API on ${bridge_gw}:2019) and restarted Caddy."
}

configure_cloudflared_service() {
  local tunnel_token="$1"
  if [[ -z "$tunnel_token" ]]; then
    log "No TUNNEL_TOKEN provided; skipping cloudflared service install."
    return
  fi

  if run_root systemctl is-active --quiet cloudflared 2>/dev/null; then
    log "cloudflared service is already active; skipping install."
    return
  fi

  log "Installing cloudflared service..."
  run_root cloudflared service install "$tunnel_token"
}

start_ollin_stack() {
  log "Starting Ollin Core Compose stack..."
  docker compose --env-file "$ENV_FILE" -f "$COMPOSE_DEST" pull
  docker compose --env-file "$ENV_FILE" -f "$COMPOSE_DEST" up -d --remove-orphans
}

main() {
  install_docker_if_missing
  install_caddy_if_missing
  install_cloudflared_if_missing

  local existing_domain existing_pg_pass existing_admin_pass
  existing_domain="$(read_env_value "DOMAIN" "$ENV_FILE")"
  existing_pg_pass="$(read_env_value "POSTGRES_PASSWORD" "$ENV_FILE")"
  existing_admin_pass="$(read_env_value "ADMIN_PASSWORD" "$ENV_FILE")"

  local domain pg_pass admin_pass tunnel_token
  domain="$(prompt_value "DOMAIN (root domain, e.g. example.com)" "$existing_domain" false)"
  [[ -n "$domain" ]] || die "DOMAIN is required."

  pg_pass="$(prompt_value "POSTGRES_PASSWORD" "$existing_pg_pass" true)"
  [[ -n "$pg_pass" ]] || die "POSTGRES_PASSWORD is required."

  admin_pass="$(prompt_value "ADMIN_PASSWORD" "$existing_admin_pass" true)"
  [[ -n "$admin_pass" ]] || die "ADMIN_PASSWORD is required."

  tunnel_token="$(prompt_value "Cloudflare TUNNEL_TOKEN (optional, press Enter to skip)" "" true)"

  write_env_file "$domain" "$pg_pass" "$admin_pass"
  sync_compose_file

  local bridge_gw
  bridge_gw="$(detect_docker_bridge_gateway)"
  write_caddyfile "$domain" "$bridge_gw"

  configure_cloudflared_service "$tunnel_token"
  start_ollin_stack

  log "Ollin bootstrap complete. Visit https://ollin.${domain} once Cloudflare Tunnel DNS is configured."
}

main "$@"
