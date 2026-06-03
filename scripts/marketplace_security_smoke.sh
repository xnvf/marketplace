#!/usr/bin/env bash
set -euo pipefail
base_url="${MARKETPLACE_BASE_URL:-http://127.0.0.1:28083}"
admin_user="${MARKETPLACE_ADMIN_USER:-admin}"
admin_pass="${MARKETPLACE_ADMIN_PASSWORD:-cqyd2026!}"
cookie_file="$(mktemp)"
cleanup_ids=""
cleanup() {
  for id in ${cleanup_ids}; do
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/channels/${id}" >/dev/null 2>&1 || true
  done
  rm -f "${cookie_file}"
}
trap cleanup EXIT
json_get() { python3 -c 'import json,sys; data=json.load(sys.stdin); print(data.get(sys.argv[1], ""))' "$1"; }
status=$(curl -sS -o /tmp/mkt_unauth.$$ -w '%{http_code}' "${base_url}/api/marketplace/channels" || true)
if [[ "${status}" != "401" ]]; then echo "expected unauthenticated admin API 401, got ${status}" >&2; exit 1; fi
curl -fsS -c "${cookie_file}" -H 'Content-Type: application/json' -d "{\"username\":\"${admin_user}\",\"password\":\"${admin_pass}\"}" "${base_url}/api/marketplace/auth/login" >/dev/null
status=$(curl -sS -b "${cookie_file}" -o /tmp/mkt_ssrf.$$ -w '%{http_code}' -H 'Content-Type: application/json' -d '{"name":"security-ssrf-localhost","provider_type":"openai","base_url":"http://127.0.0.1:19080/v1","api_key":"x","models":["qwen-test"],"enabled":true}' "${base_url}/api/marketplace/channels" || true)
if [[ "${MARKETPLACE_ALLOW_PRIVATE_UPSTREAMS:-}" =~ ^(1|true|yes)$ ]]; then
  if [[ "${status}" != "200" ]]; then echo "private upstreams are allowed by env but channel create failed: ${status} $(cat /tmp/mkt_ssrf.$$)" >&2; exit 1; fi
  id=$(cat /tmp/mkt_ssrf.$$ | json_get id); cleanup_ids="${cleanup_ids} ${id}"
else
  if [[ "${status}" != "400" ]]; then echo "expected SSRF private base_url rejection 400, got ${status} $(cat /tmp/mkt_ssrf.$$)" >&2; exit 1; fi
fi
status=$(curl -sS -b "${cookie_file}" -o /tmp/mkt_secret.$$ -w '%{http_code}' "${base_url}/api/marketplace/channels" || true)
if [[ "${status}" != "200" ]]; then echo "channel list failed: ${status}" >&2; exit 1; fi
if grep -Eq 'sk-|mock-upstream-key|cqy_svc_' /tmp/mkt_secret.$$; then echo "channel list exposed secret-like value" >&2; exit 1; fi
rm -f /tmp/mkt_unauth.$$ /tmp/mkt_ssrf.$$ /tmp/mkt_secret.$$
echo "marketplace security smoke passed"
