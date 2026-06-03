#!/usr/bin/env bash
set -euo pipefail
base_url="${MARKETPLACE_BASE_URL:-http://127.0.0.1:28083}"
admin_user="${MARKETPLACE_ADMIN_USER:-admin}"
admin_pass="${MARKETPLACE_ADMIN_PASSWORD:-cqyd2026!}"
mock_port="${MOCK_OPENAI_PORT:-19080}"
model="${MARKETPLACE_SMOKE_MODEL:-qwen-test}"
upstream_key="${MOCK_OPENAI_API_KEY:-mock-upstream-key}"
cookie_file="$(mktemp)"
mock_log="$(mktemp)"
mock_pid=""
channel_id=""
model_id=""
key_id=""
service_key=""
cleanup() {
  if [[ -n "${key_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${key_id}" >/dev/null 2>&1 || true
  fi
  if [[ -n "${channel_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/channels/${channel_id}" >/dev/null 2>&1 || true
  fi
  if [[ -n "${model_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/models/${model_id}" >/dev/null 2>&1 || true
  fi
  if [[ -n "${mock_pid}" ]]; then
    kill "${mock_pid}" >/dev/null 2>&1 || true
  fi
  rm -f "${cookie_file}" "${mock_log}"
}
trap cleanup EXIT
json_get() { python3 -c 'import json,sys; data=json.load(sys.stdin); print(data.get(sys.argv[1], ""))' "$1"; }
MOCK_OPENAI_PORT="${mock_port}" MOCK_OPENAI_MODELS="${model}" MOCK_OPENAI_API_KEY="${upstream_key}" python3 "$(dirname "$0")/mock_openai_upstream.py" >"${mock_log}" 2>&1 & mock_pid=$!
sleep 0.5
curl -fsS -c "${cookie_file}" -H 'Content-Type: application/json' -d "{\"username\":\"${admin_user}\",\"password\":\"${admin_pass}\"}" "${base_url}/api/marketplace/auth/login" >/dev/null
channel_json=$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -d "{\"name\":\"delivery-smoke-channel\",\"provider_type\":\"openai\",\"base_url\":\"http://127.0.0.1:${mock_port}/v1\",\"api_key\":\"${upstream_key}\",\"models\":[\"${model}\"],\"enabled\":true}" "${base_url}/api/marketplace/channels")
channel_id=$(printf '%s' "${channel_json}" | json_get id)
models_json=$(curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/models")
model_id=$(printf '%s' "${models_json}" | MKT_MODEL="${model}" python3 -c 'import json,sys,os; items=json.load(sys.stdin); name=os.environ["MKT_MODEL"]; print(next((x.get("id","") for x in items if x.get("name")==name), ""))')
key_json=$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -d '{"name":"delivery-smoke-key","money_quota":100,"rate_limit_per_min":120}' "${base_url}/api/marketplace/keys")
key_id=$(printf '%s' "${key_json}" | json_get id)
service_key=$(printf '%s' "${key_json}" | json_get key_value)
call_json=$(curl -fsS -H "Authorization: Bearer ${service_key}" -H 'Content-Type: application/json' -d "{\"model\":\"${model}\",\"messages\":[{\"role\":\"user\",\"content\":\"hello\"}]}" "${base_url}/v1/chat/completions")
printf '%s' "${call_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data.get("choices"), data; assert data.get("usage",{}).get("total_tokens",0)>0, data'
echo "marketplace delivery smoke passed"
