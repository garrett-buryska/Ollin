#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SETUP_SCRIPT="${REPO_ROOT}/setup.sh"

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

  # compose.yml synced
  [[ -f "${ollin_dir}/compose.yml" ]] || fail "compose.yml was not synced"

  # Caddyfile configured with admin bridge access + ollin_forward_auth + ollin domain block
  [[ -f "$caddyfile" ]] || fail "Caddyfile was not created"
  local caddy_content
  caddy_content="$(cat "$caddyfile")"
  assert_contains "$caddy_content" "admin 172.17.0.1:2019" "Caddyfile admin listener on bridge gateway"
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

test_fresh_install_provisions_prereqs_env_caddy_tunnel_and_compose
test_idempotent_rerun_skips_installed_prereqs_and_preserves_env
test_optional_tunnel_token_skips_cloudflared_service_install
test_missing_domain_exits_nonzero
echo "PASS: all host script tests"
