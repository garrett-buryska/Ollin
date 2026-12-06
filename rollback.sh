#!/usr/bin/env bash
set -euo pipefail

OLLIN_DIR="${OLLIN_DIR:-/opt/ollin}"
ENV_FILE="${OLLIN_DIR}/.env"
COMPOSE_FILE="${OLLIN_DIR}/compose.yml"
BACKUPS_DIR="${OLLIN_DIR}/backups"

log() {
  printf '[ollin-rollback] %s\n' "$*"
}

die() {
  printf '[ollin-rollback] ERROR: %s\n' "$*" >&2
  exit 1
}

read_env_value() {
  local key="$1"
  local file="$2"
  if [[ -f "$file" ]]; then
    awk -F= -v k="$key" '$1 == k { sub(/^[^=]*=/, ""); print; exit }' "$file"
  fi
}

dc() {
  docker compose --env-file "$ENV_FILE" -f "$COMPOSE_FILE" "$@"
}

main() {
  if [[ $# -ne 1 || "${1:-}" == "-h" || "${1:-}" == "--help" ]]; then
    printf 'Usage: %s <timestamp>\n' "$0" >&2
    exit 1
  fi

  local timestamp="$1"
  local snapshot_dir="${BACKUPS_DIR}/${timestamp}"
  local manifest="${snapshot_dir}/manifest.json"

  [[ -d "$snapshot_dir" ]] || die "Snapshot directory not found: ${snapshot_dir}"
  [[ -f "$manifest" ]] || die "Snapshot manifest not found: ${manifest}"
  [[ -f "$ENV_FILE" ]] || die "Environment file not found: ${ENV_FILE}"
  [[ -f "$COMPOSE_FILE" ]] || die "Compose file not found: ${COMPOSE_FILE}"

  local pg_user pg_db
  pg_user="$(read_env_value "POSTGRES_USER" "$ENV_FILE")"
  pg_user="${pg_user:-ollin}"
  pg_db="$(read_env_value "POSTGRES_DB" "$ENV_FILE")"
  pg_db="${pg_db:-ollin}"

  log "Ensuring PostgreSQL is running..."
  dc up -d postgres

  # Restore PostgreSQL dumps
  local dbs
  dbs="$(python3 -c '
import json, sys
with open(sys.argv[1]) as f:
    m = json.load(f)
for db in m.get("databases", []):
    print(db)
' "$manifest")"

  local db sql_file
  while IFS= read -r db; do
    [[ -z "$db" ]] && continue
    sql_file="${snapshot_dir}/${db}.sql"
    [[ -f "$sql_file" ]] || die "Expected database dump not found: ${sql_file}"
    log "Restoring database '${db}' from ${sql_file}..."
    dc exec -T postgres psql -v ON_ERROR_STOP=1 -U "$pg_user" -d "$db" < "$sql_file"
  done <<<"$dbs"

  # Revert Ollin Core container if recorded
  local core_rollback_image
  core_rollback_image="$(python3 -c '
import json, sys
with open(sys.argv[1]) as f:
    c = json.load(f).get("core", {})
print(c.get("digest") or c.get("image_id") or "")
' "$manifest")"

  if [[ -n "$core_rollback_image" ]]; then
    log "Reverting Ollin Core container to ${core_rollback_image}..."
    OLLIN_IMAGE="$core_rollback_image" dc up -d --no-build --pull never ollin
  fi

  # Revert attached App containers if recorded
  local app_lines
  app_lines="$(python3 -c '
import json, sys
with open(sys.argv[1]) as f:
    apps = json.load(f).get("apps", [])
for a in apps:
    img = a.get("digest") or a.get("image_id") or a.get("image") or ""
    print("|".join([
        a.get("slug", ""),
        a.get("container_name", ""),
        img,
        str(a.get("host_port", 0)),
        str(a.get("container_port", 0)),
    ]))
' "$manifest")"

  local line slug cname app_img host_port container_port
  while IFS= read -r line; do
    [[ -z "$line" ]] && continue
    IFS='|' read -r slug cname app_img host_port container_port <<<"$line"
    [[ -z "$cname" || -z "$app_img" ]] && continue

    log "Reverting App '${slug}' (${cname}) to ${app_img}..."

    local run_args=(
      -d
      --name "$cname"
      --restart unless-stopped
      --add-host host.docker.internal:host-gateway
    )
    if [[ "${host_port:-0}" -gt 0 && "${container_port:-0}" -gt 0 ]]; then
      run_args+=(-p "127.0.0.1:${host_port}:${container_port}")
    fi

    local env_line bind_line
    while IFS= read -r env_line; do
      [[ -n "$env_line" ]] && run_args+=(-e "$env_line")
    done < <(python3 -c '
import json, sys
slug = sys.argv[2]
with open(sys.argv[1]) as f:
    for a in json.load(f).get("apps", []):
        if a.get("slug") == slug:
            for item in a.get("env", []):
                print(item)
            break
' "$manifest" "$slug")

    while IFS= read -r bind_line; do
      [[ -n "$bind_line" ]] && run_args+=(-v "$bind_line")
    done < <(python3 -c '
import json, sys
slug = sys.argv[2]
with open(sys.argv[1]) as f:
    for a in json.load(f).get("apps", []):
        if a.get("slug") == slug:
            for item in a.get("binds", []):
                print(item)
            break
' "$manifest" "$slug")

    docker rm -f "$cname" >/dev/null 2>&1 || true
    local new_cid
    new_cid="$(docker run "${run_args[@]}" "$app_img")"
    if [[ -n "$new_cid" ]]; then
      dc exec -T postgres psql -v ON_ERROR_STOP=1 -U "$pg_user" -d "$pg_db" -c \
        "UPDATE installed_apps SET container_id = '${new_cid}', updated_at = now() WHERE slug = '${slug}'" >/dev/null 2>&1 || true
    fi
  done <<<"$app_lines"

  log "Rollback to snapshot ${timestamp} complete."
}

main "$@"
