#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SETUP_SCRIPT="${REPO_ROOT}/setup.sh"
UPDATE_SCRIPT="${REPO_ROOT}/update.sh"
ROLLBACK_SCRIPT="${REPO_ROOT}/rollback.sh"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

assert_eq() {
  local expected="$1"
  local actual="$2"
  local msg="${3:-values do not match}"
  if [[ "$expected" != "$actual" ]]; then
    fail "${msg}: expected '${expected}', got '${actual}'"
  fi
}

assert_contains() {
  local haystack="$1"
  local needle="$2"
  local msg="${3:-missing expected text}"
  if ! grep -Fq -- "$needle" <<<"$haystack"; then
    fail "${msg}: expected to find '${needle}'"
  fi
}

assert_not_contains() {
  local haystack="$1"
  local needle="$2"
  local msg="${3:-unexpected text found}"
  if grep -Fq -- "$needle" <<<"$haystack"; then
    fail "${msg}: did not expect to find '${needle}'"
  fi
}

file_mode() {
  local path="$1"
  if stat -f "%Lp" "$path" >/dev/null 2>&1; then
    stat -f "%Lp" "$path"
  else
    stat -c "%a" "$path"
  fi
}

make_stub() {
  local bin_dir="$1"
  local name="$2"
  local body="$3"
  cat >"${bin_dir}/${name}" <<EOF
#!/usr/bin/env bash
set -euo pipefail
${body}
EOF
  chmod +x "${bin_dir}/${name}"
}

test_fresh_install_provisions_prereqs_env_caddy_tunnel_and_compose() {
  local tmpdir
  tmpdir="$(mktemp -d)"
  trap 'rm -rf "$tmpdir"' RETURN

  local stub_bin="${tmpdir}/bin"
  local ollin_dir="${tmpdir}/opt/ollin"
  local caddyfile="${tmpdir}/etc/caddy/Caddyfile"
  local log_file="${tmpdir}/commands.log"
  mkdir -p "$stub_bin" "$(dirname "$caddyfile")"
  : >"$log_file"

  # Stub sudo to execute directly
  make_stub "$stub_bin" "sudo" 'exec "$@"'

  make_stub "$stub_bin" "curl" "echo \"curl \$*\" >> \"${log_file}\""
  make_stub "$stub_bin" "gpg" "echo \"gpg \$*\" >> \"${log_file}\""
  make_stub "$stub_bin" "systemctl" "echo \"systemctl \$*\" >> \"${log_file}\"
if [[ \"\${1:-}\" == \"is-active\" ]]; then exit 1; fi"

  # Stub apt-get to log and drop stub binaries when packages are installed
  cat >"${stub_bin}/apt-get" <<OUTER
#!/usr/bin/env bash
set -euo pipefail
echo "apt-get \$*" >> "${log_file}"
for arg in "\$@"; do
  case "\$arg" in
    docker-ce)
      cat >"${stub_bin}/docker" <<STUB
#!/usr/bin/env bash
echo "docker \\\$*" >> "${log_file}"
if [[ "\\\${1:-}" == "network" && "\\\${2:-}" == "inspect" ]]; then
  echo "172.17.0.1"
fi
STUB
      chmod +x "${stub_bin}/docker"
      ;;
    caddy)
      cat >"${stub_bin}/caddy" <<STUB
#!/usr/bin/env bash
echo "caddy \\\$*" >> "${log_file}"
STUB
      chmod +x "${stub_bin}/caddy"
      ;;
    cloudflared)
      cat >"${stub_bin}/cloudflared" <<STUB
#!/usr/bin/env bash
echo "cloudflared \\\$*" >> "${log_file}"
STUB
      chmod +x "${stub_bin}/cloudflared"
      ;;
  esac
done
OUTER
  chmod +x "${stub_bin}/apt-get"

  # Minimal PATH containing stubs + standard POSIX utilities
  local test_path="${stub_bin}:/usr/bin:/bin:/usr/sbin:/sbin"

  env PATH="$test_path" \
    OLLIN_DIR="$ollin_dir" \
    CADDYFILE_PATH="$caddyfile" \
    APT_KEYRINGS_DIR="${tmpdir}/etc/apt/keyrings" \
    APT_SOURCES_DIR="${tmpdir}/etc/apt/sources.list.d" \
    KEYRINGS_DIR="${tmpdir}/usr/share/keyrings" \
    bash "$SETUP_SCRIPT" <<'EOF'
home.example.com
super-secret-pg
super-secret-admin
cf-tunnel-token-123
EOF

  local log_content
  log_content="$(cat "$log_file")"

  # Prerequisites installed
  assert_contains "$log_content" "docker-ce" "should install docker-ce"
  assert_contains "$log_content" "caddy" "should install caddy"
  assert_contains "$log_content" "cloudflared" "should install cloudflared"

  # .env written with 0600 permissions and expected values
  [[ -f "${ollin_dir}/.env" ]] || fail ".env was not created"
  assert_eq "600" "$(file_mode "${ollin_dir}/.env")" ".env permissions"
  local env_content
  env_content="$(cat "${ollin_dir}/.env")"
  assert_contains "$env_content" "DOMAIN=home.example.com" ".env DOMAIN"
  assert_contains "$env_content" "POSTGRES_PASSWORD=super-secret-pg" ".env POSTGRES_PASSWORD"
  assert_contains "$env_content" "ADMIN_PASSWORD=super-secret-admin" ".env ADMIN_PASSWORD"
  assert_contains "$env_content" "TRUST_PROXY=true" ".env TRUST_PROXY"
  assert_contains "$env_content" "CADDY_ADMIN_URL=http://host.docker.internal:2019" ".env CADDY_ADMIN_URL"
  assert_contains "$env_content" "DOCKER_GID=" ".env DOCKER_GID for docker socket access"
  assert_contains "$(cat "${ollin_dir}/compose.yml")" "DOCKER_GID" "compose.yml grants docker socket group"

  # compose.yml synced
  [[ -f "${ollin_dir}/compose.yml" ]] || fail "compose.yml was not synced"

  # Caddyfile configured with admin bridge access + ollin_forward_auth + ollin domain block
  [[ -f "$caddyfile" ]] || fail "Caddyfile was not created"
  local caddy_content
  caddy_content="$(cat "$caddyfile")"
  assert_contains "$caddy_content" "admin 172.17.0.1:2019" "Caddyfile admin listener on bridge gateway"
  assert_contains "$caddy_content" "auto_https off" "Caddyfile must disable auto HTTPS (Cloudflare terminates TLS; Admin API-added App hosts must not switch :8880 to TLS)"
  assert_contains "$caddy_content" "host.docker.internal:2019" "Caddyfile admin allowed origin"
  assert_contains "$caddy_content" "(ollin_forward_auth)" "Caddyfile ollin_forward_auth snippet"
  assert_contains "$caddy_content" "http://ollin.home.example.com:8880" "Caddyfile ollin site block"

  # cloudflared service installed with token and Caddy restarted
  assert_contains "$log_content" "cloudflared service install cf-tunnel-token-123" "cloudflared service install"
  assert_contains "$log_content" "systemctl restart caddy" "caddy restart"

  # Compose stack started
  assert_contains "$log_content" "docker compose --env-file ${ollin_dir}/.env -f ${ollin_dir}/compose.yml up -d" "docker compose up"
}

test_idempotent_rerun_skips_installed_prereqs_and_preserves_env() {
  local tmpdir
  tmpdir="$(mktemp -d)"
  trap 'rm -rf "$tmpdir"' RETURN

  local stub_bin="${tmpdir}/bin"
  local ollin_dir="${tmpdir}/opt/ollin"
  local caddyfile="${tmpdir}/etc/caddy/Caddyfile"
  local log_file="${tmpdir}/commands.log"
  mkdir -p "$stub_bin" "$ollin_dir" "$(dirname "$caddyfile")"
  : >"$log_file"

  cat >"${ollin_dir}/.env" <<'EOF'
DOMAIN=existing.example.com
POSTGRES_PASSWORD=old-pg-pass
ADMIN_PASSWORD=old-admin-pass
EOF
  chmod 600 "${ollin_dir}/.env"

  make_stub "$stub_bin" "sudo" 'exec "$@"'
  make_stub "$stub_bin" "apt-get" "echo \"apt-get \$*\" >> \"${log_file}\""
  make_stub "$stub_bin" "systemctl" "echo \"systemctl \$*\" >> \"${log_file}\"
if [[ \"\${1:-}\" == \"is-active\" && \"\${3:-}\" == \"cloudflared\" ]]; then exit 0; fi"
  make_stub "$stub_bin" "docker" "echo \"docker \$*\" >> \"${log_file}\"
if [[ \"\${1:-}\" == \"network\" && \"\${2:-}\" == \"inspect\" ]]; then echo \"172.18.0.1\"; fi"
  make_stub "$stub_bin" "caddy" "echo \"caddy \$*\" >> \"${log_file}\""
  make_stub "$stub_bin" "cloudflared" "echo \"cloudflared \$*\" >> \"${log_file}\""

  local test_path="${stub_bin}:/usr/bin:/bin:/usr/sbin:/sbin"
  env PATH="$test_path" \
    OLLIN_DIR="$ollin_dir" \
    CADDYFILE_PATH="$caddyfile" \
    APT_KEYRINGS_DIR="${tmpdir}/etc/apt/keyrings" \
    APT_SOURCES_DIR="${tmpdir}/etc/apt/sources.list.d" \
    KEYRINGS_DIR="${tmpdir}/usr/share/keyrings" \
    bash "$SETUP_SCRIPT" <<'EOF'




EOF

  local log_content env_content caddy_content
  log_content="$(cat "$log_file")"
  env_content="$(cat "${ollin_dir}/.env")"
  caddy_content="$(cat "$caddyfile")"

  assert_not_contains "$log_content" "apt-get" "should not run apt-get when prereqs exist"
  assert_not_contains "$log_content" "cloudflared service install" "should not reinstall active cloudflared service"
  assert_contains "$env_content" "DOMAIN=existing.example.com" "should preserve DOMAIN"
  assert_contains "$env_content" "POSTGRES_PASSWORD=old-pg-pass" "should preserve POSTGRES_PASSWORD"
  assert_contains "$env_content" "ADMIN_PASSWORD=old-admin-pass" "should preserve ADMIN_PASSWORD"
  assert_contains "$caddy_content" "admin 172.18.0.1:2019" "should use detected bridge gateway IP"
  assert_contains "$caddy_content" "http://ollin.existing.example.com:8880" "should use preserved DOMAIN in Caddyfile"
  assert_contains "$log_content" "docker compose --env-file ${ollin_dir}/.env -f ${ollin_dir}/compose.yml up -d" "should start compose stack"
}

test_optional_tunnel_token_skips_cloudflared_service_install() {
  local tmpdir
  tmpdir="$(mktemp -d)"
  trap 'rm -rf "$tmpdir"' RETURN

  local stub_bin="${tmpdir}/bin"
  local ollin_dir="${tmpdir}/opt/ollin"
  local caddyfile="${tmpdir}/etc/caddy/Caddyfile"
  local log_file="${tmpdir}/commands.log"
  mkdir -p "$stub_bin" "$(dirname "$caddyfile")"
  : >"$log_file"

  make_stub "$stub_bin" "sudo" 'exec "$@"'
  make_stub "$stub_bin" "systemctl" "echo \"systemctl \$*\" >> \"${log_file}\""
  make_stub "$stub_bin" "docker" "echo \"docker \$*\" >> \"${log_file}\"
if [[ \"\${1:-}\" == \"network\" && \"\${2:-}\" == \"inspect\" ]]; then echo \"172.17.0.1\"; fi"
  make_stub "$stub_bin" "caddy" "echo \"caddy \$*\" >> \"${log_file}\""
  make_stub "$stub_bin" "cloudflared" "echo \"cloudflared \$*\" >> \"${log_file}\""

  local test_path="${stub_bin}:/usr/bin:/bin:/usr/sbin:/sbin"
  env PATH="$test_path" \
    OLLIN_DIR="$ollin_dir" \
    CADDYFILE_PATH="$caddyfile" \
    bash "$SETUP_SCRIPT" <<'EOF'
no-tunnel.example.com
pg-secret
admin-secret

EOF

  local log_content
  log_content="$(cat "$log_file")"
  assert_not_contains "$log_content" "cloudflared service install" "should skip cloudflared service install when token is empty"
}

test_missing_domain_exits_nonzero() {
  local tmpdir
  tmpdir="$(mktemp -d)"
  trap 'rm -rf "$tmpdir"' RETURN

  local stub_bin="${tmpdir}/bin"
  mkdir -p "$stub_bin"
  make_stub "$stub_bin" "sudo" 'exec "$@"'
  make_stub "$stub_bin" "docker" 'exit 0'
  make_stub "$stub_bin" "caddy" 'exit 0'
  make_stub "$stub_bin" "cloudflared" 'exit 0'

  local test_path="${stub_bin}:/usr/bin:/bin:/usr/sbin:/sbin"
  local output
  if output="$(env PATH="$test_path" OLLIN_DIR="${tmpdir}/opt/ollin" CADDYFILE_PATH="${tmpdir}/Caddyfile" bash "$SETUP_SCRIPT" <<< $'\n\n\n\n' 2>&1)"; then
    fail "expected setup.sh to fail when DOMAIN is empty"
  fi
  assert_contains "$output" "DOMAIN is required" "error message for missing DOMAIN"
}

setup_update_test_env() {
  local tmpdir="$1"
  local stub_bin="${tmpdir}/bin"
  local ollin_dir="${tmpdir}/opt/ollin"
  local log_file="${tmpdir}/commands.log"
  mkdir -p "$stub_bin" "$ollin_dir"
  : >"$log_file"

  cat >"${ollin_dir}/.env" <<'EOF'
DOMAIN=home.example.com
POSTGRES_USER=ollin
POSTGRES_PASSWORD=secret
POSTGRES_DB=ollin
OLLIN_IMAGE=ghcr.io/garrett-buryska/ollin:latest
EOF
  cp "${REPO_ROOT}/compose.yml" "${ollin_dir}/compose.yml"

  cat >"${stub_bin}/docker" <<STUB
#!/usr/bin/env bash
set -euo pipefail
echo "docker \$*" >> "${log_file}"

if [[ "\${1:-}" == "compose" ]]; then
  shift
  while [[ \$# -gt 0 ]]; do
    case "\$1" in
      --env-file|-f) shift 2 ;;
      *) break ;;
    esac
  done
  case "\${1:-}" in
    ps)
      echo "core-cid-1"
      exit 0
      ;;
    exec)
      shift
      if [[ "\${1:-}" == "-T" ]]; then shift; fi
      local_svc="\${1:-}"
      shift || true
      if [[ "\$local_svc" == "postgres" ]]; then
        case "\${1:-}" in
          psql)
            shift
            if [[ "\$*" == *"pg_database"* ]]; then
              printf 'ollin\nollin_app_notes\n'
            elif [[ "\$*" == *"installed_apps"* ]]; then
              printf 'notes|notes|ghcr.io/garrett-buryska/ollin-notes:latest|app-cid-1|8081|8080\n'
            fi
            exit 0
            ;;
          pg_dump)
            shift
            db=""
            while [[ \$# -gt 0 ]]; do
              case "\$1" in
                -d) db="\$2"; shift 2 ;;
                *) shift ;;
              esac
            done
            echo "-- pg_dump for \${db}"
            exit 0
            ;;
        esac
      elif [[ "\$local_svc" == "ollin" ]]; then
        if [[ "\${FAIL_UPDATE_APPS:-0}" == "1" ]]; then
          echo "failed: notes (ghcr.io/garrett-buryska/ollin-notes:latest): pull error" >&2
          exit 1
        fi
        echo "succeeded: notes (ghcr.io/garrett-buryska/ollin-notes:latest)"
        exit 0
      fi
      ;;
    pull|up)
      exit 0
      ;;
  esac
fi

if [[ "\${1:-}" == "inspect" ]]; then
  fmt=""
  target=""
  shift
  while [[ \$# -gt 0 ]]; do
    case "\$1" in
      --format) fmt="\$2"; shift 2 ;;
      *) target="\$1"; shift ;;
    esac
  done
  case "\${target}:\${fmt}" in
    "core-cid-1:{{.Image}}") echo "sha256:core-old-id" ;;
    "core-cid-1:{{.Config.Image}}") echo "ghcr.io/garrett-buryska/ollin:latest" ;;
    "app-cid-1:{{.Image}}"|"ollin-app-notes:{{.Image}}") echo "sha256:notes-old-id" ;;
    "app-cid-1:{{.Config.Image}}"|"ollin-app-notes:{{.Config.Image}}") echo "ghcr.io/garrett-buryska/ollin-notes:latest" ;;
    "app-cid-1:{{range .Config.Env}}{{println .}}{{end}}"|"ollin-app-notes:{{range .Config.Env}}{{println .}}{{end}}")
      printf 'DATABASE_URL=postgres://ollin_app_notes:pw@host.docker.internal:5432/ollin_app_notes\nOLLIN_APP_TOKEN=tok-123\n'
      ;;
    "app-cid-1:{{range .HostConfig.Binds}}{{println .}}{{end}}"|"ollin-app-notes:{{range .HostConfig.Binds}}{{println .}}{{end}}")
      printf '/opt/ollin/data/notes:/data\n'
      ;;
    *) echo "" ;;
  esac
  exit 0
fi

if [[ "\${1:-}" == "image" && "\${2:-}" == "inspect" ]]; then
  shift 2
  fmt=""
  target=""
  while [[ \$# -gt 0 ]]; do
    case "\$1" in
      --format) fmt="\$2"; shift 2 ;;
      *) target="\$1"; shift ;;
    esac
  done
  case "\$target" in
    "sha256:core-old-id") echo "ghcr.io/garrett-buryska/ollin@sha256:coreolddigest" ;;
    "sha256:notes-old-id") echo "ghcr.io/garrett-buryska/ollin-notes@sha256:notesolddigest" ;;
    *) echo "" ;;
  esac
  exit 0
fi
STUB
  chmod +x "${stub_bin}/docker"
}

test_update_all_snapshots_before_pull_and_updates_core_and_apps() {
  local tmpdir
  tmpdir="$(mktemp -d)"
  trap 'rm -rf "$tmpdir"' RETURN

  setup_update_test_env "$tmpdir"
  local stub_bin="${tmpdir}/bin"
  local ollin_dir="${tmpdir}/opt/ollin"
  local log_file="${tmpdir}/commands.log"
  local test_path="${stub_bin}:/usr/bin:/bin:/usr/sbin:/sbin"

  env PATH="$test_path" \
    OLLIN_DIR="$ollin_dir" \
    BACKUP_TIMESTAMP="20261206T010000Z" \
    bash "$UPDATE_SCRIPT"

  local snap="${ollin_dir}/backups/20261206T010000Z"
  [[ -f "${snap}/ollin.sql" ]] || fail "missing ollin.sql snapshot"
  [[ -f "${snap}/ollin_app_notes.sql" ]] || fail "missing ollin_app_notes.sql snapshot"
  [[ -f "${snap}/manifest.json" ]] || fail "missing manifest.json snapshot"

  assert_contains "$(cat "${snap}/ollin.sql")" "-- pg_dump for ollin" "ollin dump content"
  assert_contains "$(cat "${snap}/ollin_app_notes.sql")" "-- pg_dump for ollin_app_notes" "app dump content"

  local manifest
  manifest="$(cat "${snap}/manifest.json")"
  assert_contains "$manifest" "sha256:core-old-id" "manifest core image_id"
  assert_contains "$manifest" "ghcr.io/garrett-buryska/ollin@sha256:coreolddigest" "manifest core digest"
  assert_contains "$manifest" "sha256:notes-old-id" "manifest app image_id"
  assert_contains "$manifest" "ghcr.io/garrett-buryska/ollin-notes@sha256:notesolddigest" "manifest app digest"

  local log_content
  log_content="$(cat "$log_file")"
  assert_contains "$log_content" "docker compose --env-file ${ollin_dir}/.env -f ${ollin_dir}/compose.yml pull ollin" "should pull ollin"
  assert_contains "$log_content" "docker compose --env-file ${ollin_dir}/.env -f ${ollin_dir}/compose.yml up -d ollin" "should start updated ollin"
  assert_contains "$log_content" "exec -T ollin /usr/local/bin/ollin update-apps" "should run ollin update-apps"

  # Verify pg_dump happened before pull
  local dump_line pull_line
  dump_line="$(grep -n "pg_dump" "$log_file" | head -n1 | cut -d: -f1)"
  pull_line="$(grep -n "pull ollin" "$log_file" | head -n1 | cut -d: -f1)"
  if [[ "$dump_line" -ge "$pull_line" ]]; then
    fail "expected pg_dump (line ${dump_line}) before pull (line ${pull_line})"
  fi
}

test_update_core_only_snapshots_core_and_skips_update_apps() {
  local tmpdir
  tmpdir="$(mktemp -d)"
  trap 'rm -rf "$tmpdir"' RETURN

  setup_update_test_env "$tmpdir"
  local stub_bin="${tmpdir}/bin"
  local ollin_dir="${tmpdir}/opt/ollin"
  local log_file="${tmpdir}/commands.log"
  local test_path="${stub_bin}:/usr/bin:/bin:/usr/sbin:/sbin"

  env PATH="$test_path" \
    OLLIN_DIR="$ollin_dir" \
    BACKUP_TIMESTAMP="20261206T020000Z" \
    bash "$UPDATE_SCRIPT" core

  local snap="${ollin_dir}/backups/20261206T020000Z"
  [[ -f "${snap}/ollin.sql" ]] || fail "missing ollin.sql snapshot for core update"
  [[ ! -f "${snap}/ollin_app_notes.sql" ]] || fail "core-only update should not dump app DBs"
  [[ -f "${snap}/manifest.json" ]] || fail "missing manifest.json"

  local log_content
  log_content="$(cat "$log_file")"
  assert_contains "$log_content" "pull ollin" "should pull ollin"
  assert_contains "$log_content" "up -d ollin" "should recreate ollin"
  assert_not_contains "$log_content" "update-apps" "core-only update must not run update-apps"
}

test_update_single_app_slug_routes_to_ollin_update_apps_slug() {
  local tmpdir
  tmpdir="$(mktemp -d)"
  trap 'rm -rf "$tmpdir"' RETURN

  setup_update_test_env "$tmpdir"
  local stub_bin="${tmpdir}/bin"
  local ollin_dir="${tmpdir}/opt/ollin"
  local log_file="${tmpdir}/commands.log"
  local test_path="${stub_bin}:/usr/bin:/bin:/usr/sbin:/sbin"

  env PATH="$test_path" \
    OLLIN_DIR="$ollin_dir" \
    BACKUP_TIMESTAMP="20261206T030000Z" \
    bash "$UPDATE_SCRIPT" notes

  local snap="${ollin_dir}/backups/20261206T030000Z"
  [[ -f "${snap}/ollin.sql" ]] || fail "missing ollin.sql"
  [[ -f "${snap}/ollin_app_notes.sql" ]] || fail "missing ollin_app_notes.sql"
  [[ -f "${snap}/manifest.json" ]] || fail "missing manifest.json"

  local log_content
  log_content="$(cat "$log_file")"
  assert_not_contains "$log_content" "pull ollin" "single-app update must not pull ollin core"
  assert_contains "$log_content" "exec -T ollin /usr/local/bin/ollin update-apps notes" "should route to ollin update-apps notes"
}

test_update_prunes_backups_beyond_last_5() {
  local tmpdir
  tmpdir="$(mktemp -d)"
  trap 'rm -rf "$tmpdir"' RETURN

  setup_update_test_env "$tmpdir"
  local stub_bin="${tmpdir}/bin"
  local ollin_dir="${tmpdir}/opt/ollin"
  local test_path="${stub_bin}:/usr/bin:/bin:/usr/sbin:/sbin"

  local ts
  for ts in 20261201T000000Z 20261202T000000Z 20261203T000000Z 20261204T000000Z 20261205T000000Z 20261206T000000Z; do
    mkdir -p "${ollin_dir}/backups/${ts}"
  done

  env PATH="$test_path" \
    OLLIN_DIR="$ollin_dir" \
    BACKUP_TIMESTAMP="20261206T040000Z" \
    bash "$UPDATE_SCRIPT" core

  local count
  count="$(find "${ollin_dir}/backups" -mindepth 1 -maxdepth 1 -type d | wc -l | tr -d ' ')"
  assert_eq "5" "$count" "should retain exactly 5 backups"
  [[ ! -d "${ollin_dir}/backups/20261201T000000Z" ]] || fail "oldest backup 20261201T000000Z should be pruned"
  [[ ! -d "${ollin_dir}/backups/20261202T000000Z" ]] || fail "second oldest backup 20261202T000000Z should be pruned"
  [[ -d "${ollin_dir}/backups/20261206T040000Z" ]] || fail "newest backup should be kept"
}

test_update_preserves_snapshot_on_partial_failure_with_rollback_guidance() {
  local tmpdir
  tmpdir="$(mktemp -d)"
  trap 'rm -rf "$tmpdir"' RETURN

  setup_update_test_env "$tmpdir"
  local stub_bin="${tmpdir}/bin"
  local ollin_dir="${tmpdir}/opt/ollin"
  local test_path="${stub_bin}:/usr/bin:/bin:/usr/sbin:/sbin"

  local output
  if output="$(env PATH="$test_path" OLLIN_DIR="$ollin_dir" BACKUP_TIMESTAMP="20261206T050000Z" FAIL_UPDATE_APPS=1 bash "$UPDATE_SCRIPT" 2>&1)"; then
    fail "expected update.sh to exit non-zero when update-apps fails"
  fi

  local snap="${ollin_dir}/backups/20261206T050000Z"
  [[ -f "${snap}/ollin.sql" ]] || fail "snapshot ollin.sql must be preserved on failure"
  [[ -f "${snap}/ollin_app_notes.sql" ]] || fail "snapshot ollin_app_notes.sql must be preserved on failure"
  [[ -f "${snap}/manifest.json" ]] || fail "snapshot manifest.json must be preserved on failure"
  assert_contains "$output" "rollback.sh 20261206T050000Z" "failure output should include rollback.sh <timestamp> guidance"
}

test_rollback_restores_dumps_and_reverts_core_and_app_containers() {
  local tmpdir
  tmpdir="$(mktemp -d)"
  trap 'rm -rf "$tmpdir"' RETURN

  setup_update_test_env "$tmpdir"
  local stub_bin="${tmpdir}/bin"
  local ollin_dir="${tmpdir}/opt/ollin"
  local log_file="${tmpdir}/commands.log"
  local test_path="${stub_bin}:/usr/bin:/bin:/usr/sbin:/sbin"

  # Extend docker stub to record stdin for psql and handle rm/run/inspect for app container
  cat >>"${stub_bin}/docker" <<STUB

if [[ "\${1:-}" == "rm" ]]; then
  exit 0
fi

if [[ "\${1:-}" == "run" ]]; then
  echo "reverted-app-cid-99"
  exit 0
fi
STUB

  # First create a real snapshot via update.sh
  env PATH="$test_path" \
    OLLIN_DIR="$ollin_dir" \
    BACKUP_TIMESTAMP="20261206T060000Z" \
    bash "$UPDATE_SCRIPT"

  : >"$log_file"

  # Now run rollback.sh against that snapshot
  env PATH="$test_path" \
    OLLIN_DIR="$ollin_dir" \
    bash "$ROLLBACK_SCRIPT" "20261206T060000Z"

  local log_content
  log_content="$(cat "$log_file")"
  assert_contains "$log_content" "exec -T postgres psql" "should restore postgres dumps via psql"
  assert_contains "$log_content" "-d ollin" "should restore ollin database"
  assert_contains "$log_content" "-d ollin_app_notes" "should restore ollin_app_notes database"
  assert_contains "$log_content" "up -d --no-build --pull never ollin" "should revert ollin core container"
  assert_contains "$log_content" "docker rm -f ollin-app-notes" "should remove updated app container"
  assert_contains "$log_content" "ghcr.io/garrett-buryska/ollin-notes@sha256:notesolddigest" "should recreate app container with recorded pre-update digest"
  assert_contains "$log_content" "OLLIN_APP_TOKEN=tok-123" "should restore app env from manifest.json"
  assert_contains "$log_content" "/opt/ollin/data/notes:/data" "should restore app binds from manifest.json"
}

test_rollback_missing_snapshot_exits_nonzero() {
  local tmpdir
  tmpdir="$(mktemp -d)"
  trap 'rm -rf "$tmpdir"' RETURN

  setup_update_test_env "$tmpdir"
  local stub_bin="${tmpdir}/bin"
  local ollin_dir="${tmpdir}/opt/ollin"
  local test_path="${stub_bin}:/usr/bin:/bin:/usr/sbin:/sbin"

  if env PATH="$test_path" OLLIN_DIR="$ollin_dir" bash "$ROLLBACK_SCRIPT" "nonexistent-ts" >/dev/null 2>&1; then
    fail "expected rollback.sh to fail for missing snapshot"
  fi
}

test_fresh_install_provisions_prereqs_env_caddy_tunnel_and_compose
test_idempotent_rerun_skips_installed_prereqs_and_preserves_env
test_optional_tunnel_token_skips_cloudflared_service_install
test_missing_domain_exits_nonzero
test_update_all_snapshots_before_pull_and_updates_core_and_apps
test_update_core_only_snapshots_core_and_skips_update_apps
test_update_single_app_slug_routes_to_ollin_update_apps_slug
test_update_prunes_backups_beyond_last_5
test_update_preserves_snapshot_on_partial_failure_with_rollback_guidance
test_rollback_restores_dumps_and_reverts_core_and_app_containers
test_rollback_missing_snapshot_exits_nonzero
echo "PASS: all host script tests"
