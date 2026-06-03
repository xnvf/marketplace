#!/usr/bin/env bash
set -euo pipefail

strict="${MARKETPLACE_SECURITY_STRICT:-false}"
for arg in "$@"; do
  case "${arg}" in
    --strict) strict="true" ;;
    -h|--help)
      cat <<'HELP'
Usage: scripts/marketplace_security_audit.sh [--strict]

Runs a broad local security audit for Marketplace:
  - Go tests and frontend node --check static checks
  - govulncheck dependency vulnerability scan when installed
  - gosec Go static security scan when installed
  - shellcheck for shell scripts when installed
  - secret pattern scan across source and deploy templates
  - insecure configuration checks for Marketplace deploy files and docker-compose.yml
  - optional live marketplace_security_smoke.sh against MARKETPLACE_BASE_URL

Set MARKETPLACE_SECURITY_STRICT=true or pass --strict to fail on missing optional tools and warnings.
HELP
      exit 0
      ;;
    *) echo "unknown argument: ${arg}" >&2; exit 2 ;;
  esac
done

root_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${root_dir}"

if command -v go >/dev/null 2>&1; then
  go_bin_dir="$(go env GOPATH 2>/dev/null)/bin"
  if [[ -d "${go_bin_dir}" ]]; then
    PATH="${go_bin_dir}:${PATH}"
  fi
fi
export GOTOOLCHAIN="${GOTOOLCHAIN:-go1.25.11}"

failures=0
warnings=0

ok() { printf 'OK    %s\n' "$1"; }
warn() { printf 'WARN  %s\n' "$1" >&2; warnings=$((warnings + 1)); }
fail() { printf 'FAIL  %s\n' "$1" >&2; failures=$((failures + 1)); }

run_required() {
  local name="$1"
  shift
  printf '==> %s\n' "${name}"
  if "$@"; then
    ok "${name}"
  else
    fail "${name}"
  fi
}

run_optional() {
  local tool="$1" name="$2"
  shift 2
  if ! command -v "${tool}" >/dev/null 2>&1; then
    warn "${name} skipped: ${tool} is not installed"
    return 0
  fi
  run_required "${name}" "$@"
}

if [[ "${strict}" =~ ^(1|true|yes)$ ]]; then
  strict="true"
else
  strict="false"
fi

run_required "go test" env GOTOOLCHAIN="${GOTOOLCHAIN}" go test ./cmd/marketplace ./internal/...
run_required "frontend node --check" scripts/marketplace_static_check.sh

bash_syntax_check() {
  for f in scripts/*.sh; do
    bash -n "$f"
  done
}
run_required "bash syntax check" bash_syntax_check

run_optional "govulncheck" "govulncheck vulnerability scan" env GOTOOLCHAIN="${GOTOOLCHAIN}" govulncheck ./...
run_gosec() {
  if ! command -v gosec >/dev/null 2>&1; then
    warn "gosec static security scan skipped: gosec is not installed"
    return 0
  fi
  printf "==> %s\n" "gosec static security scan"
  if [[ "${strict}" == "true" ]]; then
    if env GOTOOLCHAIN="${GOTOOLCHAIN}" gosec ./...; then
      ok "gosec static security scan"
    else
      fail "gosec static security scan"
    fi
    return 0
  fi
  if env GOTOOLCHAIN="${GOTOOLCHAIN}" gosec -severity=medium ./...; then
    ok "gosec static security scan"
  else
    warn "gosec reported medium/high findings; rerun with --strict to fail on them"
  fi
}

run_shellcheck() {
  if ! command -v shellcheck >/dev/null 2>&1; then
    warn "shellcheck scripts skipped: shellcheck is not installed"
    return 0
  fi
  if [[ "${strict}" == "true" ]]; then
    run_required "shellcheck scripts" shellcheck scripts/*.sh
  else
    run_required "shellcheck scripts" shellcheck -S error scripts/*.sh
  fi
}

run_gosec
run_shellcheck

printf '==> secret pattern scan\n'
secret_hits="$(mktemp)"
trap 'rm -f "${secret_hits}"' EXIT
{
  grep -RInE --exclude-dir=.git --exclude-dir=node_modules --exclude-dir=volumes --exclude='go.sum' --exclude='*.md' 'sk-[A-Za-z0-9_-]{16,}' . || true
  grep -RInE --exclude-dir=.git --exclude-dir=node_modules --exclude-dir=volumes --exclude='go.sum' --exclude='*.md' 'xox[baprs]-[A-Za-z0-9-]{16,}' . || true
  grep -RInE --exclude-dir=.git --exclude-dir=node_modules --exclude-dir=volumes --exclude='go.sum' --exclude='*.md' 'AKIA[0-9A-Z]{16}' . || true
  grep -RInE --exclude-dir=.git --exclude-dir=node_modules --exclude-dir=volumes --exclude='go.sum' --exclude='*.md' -- '-----BEGIN (RSA |EC |OPENSSH |DSA )?PRIVATE KEY-----' . || true
  grep -RInE --exclude-dir=volumes 'password[[:space:]]*=[[:space:]]*[^[:space:]<][^[:space:]]{7,}' configs deploy .env* 2>/dev/null || true
  grep -RInE --exclude-dir=volumes 'api[_-]?key[[:space:]]*[:=][[:space:]]*[A-Za-z0-9_-]{16,}' configs deploy .env* 2>/dev/null || true
} | grep -Ev '(marketplace_test.go|marketplace_conformance.sh|marketplace_security_audit.sh|deploy/marketplace/.env.example|deploy/marketplace/docker-compose.yml|configs/marketplace.json|internal/config/config.go|password=(change-me-now|marketplace_pg_change_me|marketplace_ch_change_me|cqyd_[a-z_]+_change_me)|sk-audit-|sk-param-|sk-header-|redactionfixture|auditsecretfixture)' >"${secret_hits}" || true
if [[ -s "${secret_hits}" ]]; then
  cat "${secret_hits}" >&2
  fail "secret-like values found; replace with placeholders or move to env"
else
  ok "secret pattern scan"
fi

printf '==> insecure configuration checks\n'
private_hits="$(mktemp)"
if grep -RInE --exclude-dir=volumes "^MARKETPLACE_ALLOW_PRIVATE_UPSTREAMS=(true|1)$" deploy configs >"${private_hits}" 2>/dev/null; then
  cat "${private_hits}" >&2
  fail "private upstreams enabled in checked-in config"
else
  ok "private upstreams disabled in checked-in config"
fi
rm -f "${private_hits}"

placeholder_hits="$(mktemp)"
if grep -RInE --exclude-dir=volumes 'change-me-now|change-this-integration-token|marketplace_pg_change_me|marketplace_ch_change_me' configs deploy >"${placeholder_hits}" 2>/dev/null; then
  cat "${placeholder_hits}" >&2
  warn "default placeholder credentials remain in templates; acceptable only for examples, never production env"
else
  ok "no default credential placeholders in configs/deploy"
fi
rm -f "${placeholder_hits}"

if [[ -f deploy/marketplace/docker-compose.yml ]]; then
  if grep -q 'postgres:16-alpine' deploy/marketplace/docker-compose.yml && grep -q 'clickhouse/clickhouse-server:24-alpine' deploy/marketplace/docker-compose.yml; then
    ok "docker-compose.yml pins major database images"
  else
    warn "docker-compose.yml should pin database image major versions"
  fi
  if grep -q 'restart: unless-stopped' deploy/marketplace/docker-compose.yml; then
    ok "docker-compose.yml restart policy present"
  else
    warn "docker-compose.yml missing restart policy"
  fi
fi

if [[ "${MARKETPLACE_SECURITY_SMOKE:-true}" =~ ^(1|true|yes)$ ]]; then
  if curl -fsS "${MARKETPLACE_BASE_URL:-http://127.0.0.1:28083}/api/health" >/dev/null 2>&1; then
    run_required "marketplace_security_smoke.sh" scripts/marketplace_security_smoke.sh
  else
    warn "marketplace_security_smoke.sh skipped: service health check failed"
  fi
fi

if (( failures > 0 )); then
  echo "security audit failed: ${failures} failure(s), ${warnings} warning(s)" >&2
  exit 1
fi
if [[ "${strict}" == "true" && ${warnings} -gt 0 ]]; then
  echo "security audit strict mode failed: ${warnings} warning(s)" >&2
  exit 1
fi

echo "security audit passed: ${warnings} warning(s)"
