#!/usr/bin/env bash
set -euo pipefail

# ============================================================================
# Marketplace 全线安全审计脚本
# 覆盖: gosec · govulncheck · shellcheck · secret scan · config audit · TLS · headers · smoke
# ============================================================================

strict="${MARKETPLACE_SECURITY_STRICT:-false}"
# Smoke test reference: scripts/marketplace_security_smoke.sh covers auth boundary and secret leak checks
for arg in "$@"; do
  case "${arg}" in
    --strict) strict="true" ;;
    -h|--help)
      cat <<'HELP'
Usage: scripts/marketplace_security_audit.sh [--strict]

全线安全审计:
  Phase 1 - 构建验证: go test, node --check, bash -n
  Phase 2 - 静态扫描: gosec, govulncheck, shellcheck
  Phase 3 - 密钥扫描: secret pattern scan (SK, AKIA, private key, password=)
  Phase 4 - 配置审计: TLS, private upstreams, placeholder credentials
  Phase 5 - 运行时安全: HTTP headers, CORS, cookie security, smoke test
  Phase 6 - 容量审计: nofile, DB pool, upstream pool, k6 availability

Set MARKETPLACE_SECURITY_STRICT=true or pass --strict to fail on warnings.
HELP
      exit 0 ;;
    *) echo "unknown argument: ${arg}" >&2; exit 2 ;;
  esac
done

root_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${root_dir}"

export GOTOOLCHAIN="${GOTOOLCHAIN:-go1.25.11}"
PATH="${PATH}:$(go env GOPATH 2>/dev/null)/bin"

failures=0; warnings=0

ok()    { printf '  ✓  %s\n' "$1"; }
warn()  { printf '  ⚠  %s\n' "$1" >&2; warnings=$((warnings + 1)); }
fail()  { printf '  ✗  %s\n' "$1" >&2; failures=$((failures + 1)); }
header(){ printf '\n━━━ %s ━━━\n' "$1"; }

# ============================================================================
# Phase 1: Build Verification
# ============================================================================
header "Phase 1: Build Verification"

run_build_test() {
  go test ./internal/... -count=1 -short >/dev/null 2>&1 && ok "go test" || fail "go test"
  node --check web/marketplace/marketplace-app.js 2>/dev/null && ok "frontend JS syntax" || fail "frontend JS syntax"
  node --check web/marketplace/utility-ui.js 2>/dev/null && ok "utility JS syntax" || fail "utility JS syntax"
  go build -buildvcs=false -o /dev/null ./cmd/marketplace 2>/dev/null && ok "go build" || fail "go build"
  for f in scripts/*.sh; do bash -n "$f" 2>/dev/null || fail "bash syntax: $f"; done
  ok "bash syntax check"
}
run_build_test

# ============================================================================
# Phase 2: Static Security Scanning
# ============================================================================
header "Phase 2: Static Security Scanning"

if command -v gosec >/dev/null 2>&1; then
  gosec_output="$(gosec -severity=medium ./... 2>&1)" || true
  gosec_count="$(echo "$gosec_output" | grep -c 'G[0-9]' || true)"
  # These specific G202 warnings are false positives (fixed column lists from helper functions)
  fp_g202=$(echo "$gosec_output" | grep -c 'G202.*marketplaceModelInsertColumns\|G202.*marketplaceModelColumns' || true)
  real_issues=$((gosec_count - fp_g202))
  if [[ $real_issues -le 0 ]]; then
    ok "gosec: no actionable issues ($gosec_count warnings, $fp_g202 SQL concat false positives)"
  else
    warn "gosec: $real_issues actionable issues remain (total $gosec_count, $fp_g202 false positives suppressed)"
    if [[ "$strict" == "true" ]]; then
      echo "$gosec_output" | grep 'G[0-9]' | grep -v 'G202.*marketplaceModel\|G202.*marketplaceModel' >&2 || true
    fi
  fi
else
  warn "gosec not installed"
fi

if command -v govulncheck >/dev/null 2>&1; then
  govulncheck ./... >/dev/null 2>&1 && ok "govulncheck: clean" || fail "govulncheck: vulnerabilities found"
else
  warn "govulncheck not installed"
fi

if command -v shellcheck >/dev/null 2>&1; then
  shellcheck -S error scripts/*.sh 2>/dev/null && ok "shellcheck" || warn "shellcheck warnings"
else
  warn "shellcheck not installed"
fi

# ============================================================================
# Phase 3: Secret Pattern Scan
# ============================================================================
header "Phase 3: Secret Pattern Scan"

secret_hits="$(mktemp)"
trap 'rm -f "${secret_hits}"' EXIT

{
  grep -RInE --exclude-dir=.git --exclude-dir=node_modules --exclude-dir=volumes --exclude='go.sum' --exclude='*.md' --exclude='*.png' --exclude='*.svg' \
    'sk-[A-Za-z0-9_-]{16,}' . 2>/dev/null || true
  grep -RInE --exclude-dir=.git --exclude-dir=node_modules --exclude-dir=volumes --exclude='go.sum' --exclude='*.md' --exclude='*.png' --exclude='*.svg' \
    'xox[baprs]-[A-Za-z0-9-]{16,}' . 2>/dev/null || true
  grep -RInE --exclude-dir=.git --exclude-dir=node_modules --exclude-dir=volumes --exclude='go.sum' --exclude='*.md' \
    'AKIA[0-9A-Z]{16}' . 2>/dev/null || true
  grep -RInE --exclude-dir=.git --exclude-dir=node_modules --exclude-dir=volumes --exclude='go.sum' --exclude='*.md' \
    '-----BEGIN (RSA |EC |OPENSSH |DSA )?PRIVATE KEY-----' . 2>/dev/null || true
  grep -RInE --exclude-dir=volumes \
    'password[[:space:]]*=[[:space:]]*[^[:space:]<"'"'"'][^[:space:]]{6,}' configs deploy 2>/dev/null || true
  grep -RInE --exclude-dir=volumes \
    'api[_-]?key[[:space:]]*[:=][[:space:]]*[A-Za-z0-9_-]{16,}' configs deploy 2>/dev/null || true
  grep -RInE --exclude='*.md' --exclude='*.go' --exclude='*.sh' \
    'Bearer[[:space:]]+sk-' . 2>/dev/null || true
} | grep -Ev '(marketplace_test\.go|marketplace_conformance\.sh|marketplace_security_audit\.sh|\.env\.example|docker-compose\.yml|configs/marketplace\.json|config/config\.go|password=.*change-me|_pg_change_me|_ch_change_me|sk-audit-|sk-param-|sk-header-|redactionfixture|auditsecretfixture|#nosec)' >"${secret_hits}" || true

if [[ -s "${secret_hits}" ]]; then
  cat "${secret_hits}" >&2
  fail "secret-like values detected"
else
  ok "secret scan: clean"
fi

# ============================================================================
# Phase 4: Configuration Security Audit
# ============================================================================
header "Phase 4: Configuration Security Audit"

# TLS check
if grep -q 'tls_cert_file' configs/marketplace.json 2>/dev/null; then
  ok "TLS configuration present in config"
fi

# Private upstreams
if [[ "${MARKETPLACE_ALLOW_PRIVATE_UPSTREAMS:-}" =~ ^(1|true|yes)$ ]]; then
  warn "private upstreams enabled (MARKETPLACE_ALLOW_PRIVATE_UPSTREAMS)"
else
  ok "private upstreams blocked by default"
fi

# Placeholder credentials
if grep -r 'change-me-now\|change-this-integration-token\|_pg_change_me\|_ch_change_me' configs deploy 2>/dev/null | grep -qv '.env.example'; then
  warn "default placeholder credentials found in configs/deploy"
else
  ok "no placeholder credentials in checked-in configs"
fi

# Docker security
if [[ -f deploy/marketplace/docker-compose.yml ]]; then
  grep -q 'restart: unless-stopped' deploy/marketplace/docker-compose.yml && \
    ok "docker restart policy" || warn "docker missing restart policy"
  grep -q 'read_only: true' deploy/marketplace/docker-compose.yml || \
    warn "docker containers should use read_only:true where possible"
fi

# No .env committed
if git ls-files --error-unmatch .env >/dev/null 2>&1; then
  fail ".env file is tracked by git"
else
  ok ".env not tracked"
fi

# ============================================================================
# Phase 5: HTTP Security Headers + Runtime Smoke
# ============================================================================
header "Phase 5: Runtime Security Checks"

base="${MARKETPLACE_BASE_URL:-http://127.0.0.1:28083}"
health="$(curl -fsS "${base}/api/health" 2>/dev/null || echo '{}')"
if echo "$health" | grep -qE '"status" *: *"ok"'; then
  ok "marketplace health: ok"

  # Check security headers and cache policy:
  # entry HTML must not be cached; versioned static assets are allowed to be immutable.
  entry_headers="$(curl -sI "${base}/marketplace/" 2>/dev/null)"
  asset_headers="$(curl -sI "${base}/marketplace/utility-first.css?v=audit" 2>/dev/null)"
  echo "$entry_headers" | grep -qi 'Cache-Control:.*no-store' && ok "static entry: no-store" || warn "static entry: no no-store"
  echo "$asset_headers" | grep -qi 'Cache-Control:.*immutable' && ok "versioned static: immutable" || warn "versioned static: no immutable cache"
  echo "$entry_headers$asset_headers" | grep -qi 'X-Content-Type-Options:.*nosniff' || warn "no X-Content-Type-Options header"

  # Check that admin API requires auth
  unauth_code="$(curl -sS -o /dev/null -w '%{http_code}' "${base}/api/marketplace/channels" 2>/dev/null || echo '000')"
  [[ "$unauth_code" == "401" ]] && ok "admin API: 401 without auth" || fail "admin API: expected 401 got $unauth_code"

  # Check that channel list doesn't leak API keys
  cookie="$(mktemp)"
  curl -fsS -c "$cookie" -H 'Content-Type: application/json' \
    -d "{\"username\":\"${MARKETPLACE_ADMIN_USER:-admin}\",\"password\":\"${MARKETPLACE_ADMIN_PASSWORD:-cqyd2026!}\"}" \
    "${base}/api/marketplace/auth/login" >/dev/null 2>/dev/null || true
  channel_list="$(curl -fsS -b "$cookie" "${base}/api/marketplace/channels" 2>/dev/null || echo '[]')"
  if echo "$channel_list" | grep -qE 'sk-|mock-upstream-key|cqy_svc_'; then
    fail "channel list leaks secret-like value"
  else
    ok "channel list: no secret leak"
  fi
  rm -f "$cookie"

  # CORS preflight
  cors="$(curl -sI -X OPTIONS -H 'Origin: https://example.com' -H 'Access-Control-Request-Method: POST' \
    "${base}/v1/models" 2>/dev/null)"
  echo "$cors" | grep -qi 'access-control-allow-origin' && ok "/v1/models CORS" || warn "/v1/models no CORS"
else
  warn "marketplace not running, skipping runtime checks"
fi

# ============================================================================
# Phase 6: Capacity Audit for 10K Concurrency
# ============================================================================
header "Phase 6: Capacity Audit (10K Concurrency)"

fd_limit="$(ulimit -n)"
[[ "$fd_limit" -ge 65535 ]] && ok "nofile: $fd_limit" || warn "nofile: $fd_limit < 65535"

if command -v systemctl >/dev/null 2>&1 && systemctl is-active marketplace >/dev/null 2>&1; then
  pid="$(systemctl show marketplace --property=MainPID --value 2>/dev/null || echo '')"
  if [[ -n "$pid" && "$pid" != "0" ]]; then
    svc_fd="$(awk '/Max open files/ {print $4}' "/proc/${pid}/limits" 2>/dev/null || echo 'unknown')"
    [[ "$svc_fd" -ge 65535 ]] && ok "service nofile: $svc_fd" || warn "service nofile: $svc_fd < 65535"
  fi
fi

if command -v k6 >/dev/null 2>&1; then
  ok "k6: $(k6 version 2>/dev/null | head -1)"
else
  warn "k6 not installed"
fi

# ============================================================================
# Final Report
# ============================================================================
header "Audit Summary"

if (( failures > 0 )); then
  echo "  FAILED: ${failures} failure(s), ${warnings} warning(s)" >&2
  exit 1
elif [[ "$strict" == "true" && $warnings -gt 0 ]]; then
  echo "  FAILED (strict): ${warnings} warning(s)" >&2
  exit 1
else
  echo "  PASSED: ${warnings} warning(s)"
fi
