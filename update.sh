#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OLLIN_DIR="${OLLIN_DIR:-/opt/ollin}"
ENV_FILE="${OLLIN_DIR}/.env"
COMPOSE_FILE="${OLLIN_DIR}/compose.yml"
BACKUPS_DIR="${OLLIN_DIR}/backups"
BACKUP_RETENTION="${BACKUP_RETENTION:-5}"

log() {
  printf '[ollin-update] %s\n' "$*"
}

die() {
  printf '[ollin-update] ERROR: %s\n' "$*" >&2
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

json_escape() {
  local s="$1"
  s="${s//\\/\\\\}"
  s="${s//\"/\\\"}"
  printf '%s' "$s"
}

inspect_image_digest() {
  local image_id="$1"
  if [[ -z "$image_id" ]]; then
    return
  fi
  docker image inspect --format '{{index .RepoDigests 0}}' "$image_id" 2>/dev/null || true
}

json_array_from_lines() {
  local out="" line item
  while IFS= read -r line; do
    [[ -z "$line" ]] && continue
    item=$(printf '"%s"' "$(json_escape "$line")")
    if [[ -n "$out" ]]; then
      out="${out},${item}"
    else
      out="${item}"
    fi
  done
  printf '%s' "$out"
}

update_core() {
  log "Updating Ollin Core..."
  dc pull ollin && dc up -d ollin
}

main() {
  if [[ $# -gt 1 ]]; then
    die "Usage: $0 [all|core|<app-slug>]"
  fi

  local target="${1:-all}"
  if [[ "$target" == "-h" || "$target" == "--help" ]]; then
    printf 'Usage: %s [all|core|<app-slug>]\n' "$0"
    exit 0
  fi

  [[ -f "$ENV_FILE" ]] || die "Environment file not found at ${ENV_FILE}"
  [[ -f "$COMPOSE_FILE" ]] || die "Compose file not found at ${COMPOSE_FILE}"

  local pg_user pg_db
  pg_user="$(read_env_value "POSTGRES_USER" "$ENV_FILE")"
  pg_user="${pg_user:-ollin}"
  pg_db="$(read_env_value "POSTGRES_DB" "$ENV_FILE")"
  pg_db="${pg_db:-ollin}"

  local timestamp
  timestamp="${BACKUP_TIMESTAMP:-$(date -u +%Y%m%dT%H%M%SZ)}"
  local snapshot_dir="${BACKUPS_DIR}/${timestamp}"
  mkdir -p "$snapshot_dir"

  log "Capturing pre-update snapshot in ${snapshot_dir}..."

  # Discover databases to dump
  local all_dbs
  all_dbs="$(dc exec -T postgres psql -U "$pg_user" -d "$pg_db" -Atc \
    "SELECT datname FROM pg_database WHERE datname = '${pg_db}' OR datname LIKE 'ollin_app_%' ORDER BY datname" 2>/dev/null || printf '%s\n' "$pg_db")"

  local dumped_dbs=()
  local db
  while IFS= read -r db; do
    [[ -z "$db" ]] && continue
    case "$target" in
      all)
        ;;
      core)
        [[ "$db" == "$pg_db" ]] || continue
        ;;
      *)
        [[ "$db" == "$pg_db" || "$db" == "ollin_app_${target}" ]] || continue
        ;;
    esac
    dc exec -T postgres pg_dump -U "$pg_user" -d "$db" --clean --if-exists > "${snapshot_dir}/${db}.sql"
    dumped_dbs+=("$db")
  done <<<"$all_dbs"

  # Capture Ollin Core image state
  local core_cid="" core_image="" core_image_id="" core_digest=""
  if [[ "$target" == "all" || "$target" == "core" ]]; then
    core_cid="$(dc ps -q ollin 2>/dev/null | head -n1 || true)"
    if [[ -n "$core_cid" ]]; then
      core_image_id="$(docker inspect --format '{{.Image}}' "$core_cid" 2>/dev/null || true)"
      core_image="$(docker inspect --format '{{.Config.Image}}' "$core_cid" 2>/dev/null || true)"
      core_digest="$(inspect_image_digest "$core_image_id")"
    fi
    if [[ -z "$core_image" ]]; then
      core_image="$(read_env_value "OLLIN_IMAGE" "$ENV_FILE")"
      core_image="${core_image:-ghcr.io/garrett-buryska/ollin:latest}"
    fi
  fi

  # Capture attached Apps image state
  local apps_json=""
  if [[ "$target" != "core" ]]; then
    local app_rows
    app_rows="$(dc exec -T postgres psql -U "$pg_user" -d "$pg_db" -Atc \
      "SELECT slug || '|' || subdomain || '|' || image || '|' || COALESCE(container_id, '') || '|' || host_port || '|' || container_port FROM installed_apps ORDER BY slug" 2>/dev/null || true)"
    local row slug subdomain app_image app_cid host_port container_port cname app_image_id app_digest
    while IFS= read -r row; do
      [[ -z "$row" ]] && continue
      IFS='|' read -r slug subdomain app_image app_cid host_port container_port <<<"$row"
      if [[ "$target" != "all" && "$slug" != "$target" ]]; then
        continue
      fi
      cname="ollin-app-${subdomain}"
      local inspect_target="${app_cid:-$cname}"
      app_image_id="$(docker inspect --format '{{.Image}}' "$inspect_target" 2>/dev/null || true)"
      if [[ -z "$app_image_id" && -n "$app_cid" ]]; then
        app_image_id="$(docker inspect --format '{{.Image}}' "$cname" 2>/dev/null || true)"
      fi
      app_digest="$(inspect_image_digest "$app_image_id")"
      local app_env_json="" app_binds_json=""
      app_env_json="$(docker inspect --format '{{range .Config.Env}}{{println .}}{{end}}' "$inspect_target" 2>/dev/null | json_array_from_lines || true)"
      app_binds_json="$(docker inspect --format '{{range .HostConfig.Binds}}{{println .}}{{end}}' "$inspect_target" 2>/dev/null | json_array_from_lines || true)"
      local entry
      entry=$(printf '{"slug":"%s","subdomain":"%s","container_name":"%s","container_id":"%s","image":"%s","image_id":"%s","digest":"%s","host_port":%s,"container_port":%s,"env":[%s],"binds":[%s]}' \
        "$(json_escape "$slug")" \
        "$(json_escape "$subdomain")" \
        "$(json_escape "$cname")" \
        "$(json_escape "$app_cid")" \
        "$(json_escape "$app_image")" \
        "$(json_escape "$app_image_id")" \
        "$(json_escape "$app_digest")" \
        "${host_port:-0}" \
        "${container_port:-0}" \
        "$app_env_json" \
        "$app_binds_json")
      if [[ -n "$apps_json" ]]; then
        apps_json="${apps_json},${entry}"
      else
        apps_json="${entry}"
      fi
    done <<<"$app_rows"
  fi

  # Write manifest.json
  local dbs_json=""
  local d
  for d in "${dumped_dbs[@]+"${dumped_dbs[@]}"}"; do
    local item
    item=$(printf '"%s"' "$(json_escape "$d")")
    if [[ -n "$dbs_json" ]]; then
      dbs_json="${dbs_json},${item}"
    else
      dbs_json="${item}"
    fi
  done

  cat >"${snapshot_dir}/manifest.json" <<EOF
{
  "timestamp": "$(json_escape "$timestamp")",
  "target": "$(json_escape "$target")",
  "databases": [${dbs_json}],
  "core": {
    "container_id": "$(json_escape "$core_cid")",
    "image": "$(json_escape "$core_image")",
    "image_id": "$(json_escape "$core_image_id")",
    "digest": "$(json_escape "$core_digest")"
  },
  "apps": [${apps_json}]
}
EOF

  # Prune backups beyond the last BACKUP_RETENTION (default 5)
  local existing_backups=()
  while IFS= read -r bdir; do
    [[ -n "$bdir" ]] && existing_backups+=("$bdir")
  done < <(find "$BACKUPS_DIR" -mindepth 1 -maxdepth 1 -type d -exec basename {} \; | sort -r)

  if [[ ${#existing_backups[@]} -gt "$BACKUP_RETENTION" ]]; then
    local i
    for ((i = BACKUP_RETENTION; i < ${#existing_backups[@]}; i++)); do
      rm -rf "${BACKUPS_DIR}/${existing_backups[$i]}"
    done
  fi

  # Perform update
  local update_failed=0
  case "$target" in
    all)
      if ! update_core; then
        update_failed=1
      else
        log "Updating all attached Apps..."
        if ! dc exec -T ollin /usr/local/bin/ollin update-apps; then
          update_failed=1
        fi
      fi
      ;;
    core)
      if ! update_core; then
        update_failed=1
      fi
      ;;
    *)
      log "Updating App '${target}'..."
      if ! dc exec -T ollin /usr/local/bin/ollin update-apps "$target"; then
        update_failed=1
      fi
      ;;
  esac

  if [[ "$update_failed" -ne 0 ]]; then
    printf '[ollin-update] ERROR: Update failed. Pre-update snapshot preserved at %s\n' "$snapshot_dir" >&2
    printf '[ollin-update] To roll back, run: %s/rollback.sh %s\n' "$SCRIPT_DIR" "$timestamp" >&2
    exit 1
  fi

  log "Update complete (snapshot: ${snapshot_dir})."
}

main "$@"
