#!/usr/bin/env bash
set -euo pipefail

base_url="${MARKETPLACE_BASE_URL:-http://127.0.0.1:28083}"
admin_user="${MARKETPLACE_ADMIN_USER:-admin}"
admin_pass="${MARKETPLACE_ADMIN_PASSWORD:-cqyd2026!}"
upstream_base="${MARKETPLACE_UPSTREAM_BASE_URL:-http://140.245.56.25:28080/v1}"
upstream_key="${MARKETPLACE_UPSTREAM_API_KEY:-}"
model_name="${MARKETPLACE_TEST_MODEL:-qwen3-4b}"
cookie_file="$(mktemp)"
user_cookie_file="$(mktemp)"
mock_server_file="$(mktemp)"
mock_server_log="$(mktemp)"
mock_server_pid=""
tmp_key_id=""
tmp_quota_id=""
tmp_refund_key_id=""
tmp_refund_channel_id=""
tmp_refund_model_id=""
tmp_refund_user_id=""
tmp_refund_credited=""
tmp_concurrency_key_id=""
tmp_concurrency_channel_id=""
tmp_concurrency_model_id=""
tmp_balance_key_id=""
tmp_balance_channel_id=""
tmp_balance_model_id=""
tmp_balance_user_id=""
tmp_multikey_key_id=""
tmp_multikey_channel_id=""
tmp_multikey_model_id=""
tmp_singlekey_key_id=""
tmp_singlekey_channel_id=""
tmp_singlekey_model_id=""
tmp_ability_key_id=""
tmp_ability_channel_id=""
tmp_ability_model_id=""
tmp_matrix_key_id=""
tmp_matrix_channel_id=""
tmp_matrix_model_ids=""
tmp_provider_key_id=""
tmp_provider_channel_ids=""
tmp_provider_model_ids=""
tmp_disabled_key_id=""
tmp_expired_key_id=""
tmp_ip_key_id=""
tmp_allow_key_id=""
tmp_user_id=""
tmp_group_key_ids=""
tmp_group_user_ids=""
tmp_group_ids=""
tmp_group_channel_ids=""
tmp_group_model_ids=""
tmp_import_export_channel_ids=""
tmp_import_export_model_ids=""
tmp_audit_channel_id=""
tmp_registered_user_ids=""
saved_registration_json=""
saved_risk_json=""
registration_cookie_file="$(mktemp)"
group_cookie_file="$(mktemp)"


load_marketplace_env_file() {
  local env_file="$1"
  [[ -f "${env_file}" ]] || return 0
  local line key value
  while IFS= read -r line || [[ -n "${line}" ]]; do
    line="${line%$'\r'}"
    [[ -z "${line}" || "${line}" == \#* ]] && continue
    [[ "${line}" == *"="* ]] || continue
    key="${line%%=*}"
    value="${line#*=}"
    key="$(printf '%s' "${key}" | xargs)"
    [[ "${key}" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]] || continue
    if [[ "${value}" == \"*\" && "${value}" == *\" ]]; then
      value="${value:1:${#value}-2}"
    elif [[ "${value}" == \'*\' && "${value}" == *\' ]]; then
      value="${value:1:${#value}-2}"
    fi
    export "${key}=${value}"
  done < "${env_file}"
}

cleanup_conformance_sql() {
  local env_file="${MARKETPLACE_ENV_FILE:-/opt/marketplace/deploy/.env}"
  load_marketplace_env_file "${env_file}"

  local sql
  sql=$(cat <<'SQL'
WITH conformance_users AS (
  SELECT id FROM marketplace_users
  WHERE username LIKE 'conformance-%' OR username LIKE 'conformance %'
),
conformance_channels AS (
  SELECT id FROM marketplace_channels
  WHERE name LIKE 'conformance-%' OR name LIKE 'conformance %' OR name LIKE 'CQYD conformance%'
),
conformance_models AS (
  SELECT id, name FROM marketplace_models
  WHERE name LIKE 'conformance-%'
     OR display_name LIKE 'conformance-%'
     OR upstream_model_name LIKE 'conformance-%'
),
conformance_keys AS (
  SELECT id FROM marketplace_keys
  WHERE user_id IN (SELECT id FROM conformance_users)
     OR name LIKE 'conformance-%'
     OR name LIKE 'conformance %'
)
DELETE FROM marketplace_usage
WHERE user_id IN (SELECT id FROM conformance_users)
   OR key_id IN (SELECT id FROM conformance_keys)
   OR channel_id IN (SELECT id FROM conformance_channels)
   OR model LIKE 'conformance-%';

WITH conformance_users AS (
  SELECT id FROM marketplace_users
  WHERE username LIKE 'conformance-%' OR username LIKE 'conformance %'
),
conformance_channels AS (
  SELECT id FROM marketplace_channels
  WHERE name LIKE 'conformance-%' OR name LIKE 'conformance %' OR name LIKE 'CQYD conformance%'
),
conformance_keys AS (
  SELECT id FROM marketplace_keys
  WHERE user_id IN (SELECT id FROM conformance_users)
     OR name LIKE 'conformance-%'
     OR name LIKE 'conformance %'
)
DELETE FROM marketplace_request_logs
WHERE user_id IN (SELECT id FROM conformance_users)
   OR key_id IN (SELECT id FROM conformance_keys)
   OR channel_id IN (SELECT id FROM conformance_channels)
   OR model LIKE 'conformance-%';

WITH conformance_users AS (
  SELECT id FROM marketplace_users
  WHERE username LIKE 'conformance-%' OR username LIKE 'conformance %'
)
DELETE FROM marketplace_bills WHERE user_id IN (SELECT id FROM conformance_users);

WITH conformance_users AS (
  SELECT id FROM marketplace_users
  WHERE username LIKE 'conformance-%' OR username LIKE 'conformance %'
)
DELETE FROM marketplace_balance_transactions
WHERE user_id IN (SELECT id FROM conformance_users)
   OR kind LIKE 'conformance%';

WITH conformance_users AS (
  SELECT id FROM marketplace_users
  WHERE username LIKE 'conformance-%' OR username LIKE 'conformance %'
),
conformance_models AS (
  SELECT id FROM marketplace_models
  WHERE name LIKE 'conformance-%'
     OR display_name LIKE 'conformance-%'
     OR upstream_model_name LIKE 'conformance-%'
)
DELETE FROM marketplace_quotas
WHERE user_id IN (SELECT id FROM conformance_users)
   OR model_id IN (SELECT id FROM conformance_models);

WITH conformance_models AS (
  SELECT id FROM marketplace_models
  WHERE name LIKE 'conformance-%'
     OR display_name LIKE 'conformance-%'
     OR upstream_model_name LIKE 'conformance-%'
),
conformance_channels AS (
  SELECT id FROM marketplace_channels
  WHERE name LIKE 'conformance-%' OR name LIKE 'conformance %' OR name LIKE 'CQYD conformance%'
)
DELETE FROM marketplace_channel_models
WHERE model_id IN (SELECT id FROM conformance_models)
   OR provider_id IN (SELECT id FROM conformance_channels);

WITH conformance_channels AS (
  SELECT id FROM marketplace_channels
  WHERE name LIKE 'conformance-%' OR name LIKE 'conformance %' OR name LIKE 'CQYD conformance%'
)
DELETE FROM marketplace_abilities
WHERE model_name LIKE 'conformance-%'
   OR channel_id IN (SELECT id FROM conformance_channels);

WITH conformance_users AS (
  SELECT id FROM marketplace_users
  WHERE username LIKE 'conformance-%' OR username LIKE 'conformance %'
)
DELETE FROM marketplace_keys
WHERE user_id IN (SELECT id FROM conformance_users)
   OR name LIKE 'conformance-%'
   OR name LIKE 'conformance %';

DELETE FROM marketplace_channels
WHERE name LIKE 'conformance-%' OR name LIKE 'conformance %' OR name LIKE 'CQYD conformance%';

DELETE FROM marketplace_models
WHERE name LIKE 'conformance-%'
   OR display_name LIKE 'conformance-%'
   OR upstream_model_name LIKE 'conformance-%';

DELETE FROM marketplace_user_groups
WHERE name LIKE 'conformance-%' OR name LIKE 'conformance %';

DELETE FROM marketplace_users
WHERE username LIKE 'conformance-%' OR username LIKE 'conformance %';

DELETE FROM marketplace_invite_codes
WHERE code LIKE 'CONF-%';

DELETE FROM marketplace_redeem_codes
WHERE code LIKE 'RC-%';

DELETE FROM marketplace_recharge_plans
WHERE name LIKE 'conformance-%' OR name LIKE 'conformance %';

DELETE FROM audit_events
WHERE resource_id LIKE 'mktc-%'
  AND detail_json::text LIKE '%conformance%';
SQL
)

  if [[ -n "${MARKETPLACE_POSTGRES_DSN:-}" ]] && command -v psql >/dev/null 2>&1; then
    printf '%s\n' "${sql}" | psql "${MARKETPLACE_POSTGRES_DSN}" >/dev/null 2>&1 || true
    return
  fi

  local pg_user="${MARKETPLACE_PG_USER:-}"
  local pg_pass="${MARKETPLACE_PG_PASSWORD:-}"
  local pg_port="${MARKETPLACE_PG_PORT:-5432}"
  local pg_db="${MARKETPLACE_PG_DATABASE:-cqyd_marketplace}"
  if [[ -n "${pg_user}" && -n "${pg_pass}" ]] && command -v psql >/dev/null 2>&1; then
    printf '%s\n' "${sql}" | PGPASSWORD="${pg_pass}" psql -h 127.0.0.1 -p "${pg_port}" -U "${pg_user}" -d "${pg_db}" >/dev/null 2>&1 || true
    return
  fi

  if [[ -n "${pg_user}" && -n "${pg_pass}" ]] && command -v docker >/dev/null 2>&1 && docker ps --format '{{.Names}}' | grep -qx 'cqyd-marketplace-postgres'; then
    printf '%s\n' "${sql}" | docker exec -i -e PGPASSWORD="${pg_pass}" cqyd-marketplace-postgres psql -U "${pg_user}" -d "${pg_db}" >/dev/null 2>&1 || true
  fi
}

cleanup() {
  if [[ -n "${saved_registration_json}" ]]; then
    printf '%s' "${saved_registration_json}" | curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT --data-binary @- "${base_url}/api/marketplace/registration" >/dev/null || true
  fi
  if [[ -n "${saved_risk_json}" ]]; then
    printf '%s' "${saved_risk_json}" | curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT --data-binary @- "${base_url}/api/marketplace/risk-settings" >/dev/null || true
  fi
  if [[ -n "${tmp_quota_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/quotas/${tmp_quota_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_key_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${tmp_key_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_refund_key_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${tmp_refund_key_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_refund_channel_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/channels/${tmp_refund_channel_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_refund_model_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/models/${tmp_refund_model_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_refund_user_id}" && -n "${tmp_refund_credited}" ]]; then
    curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
      -d '{"amount":-1,"kind":"conformance_cleanup","description":"conformance refund smoke cleanup"}' \
      "${base_url}/api/marketplace/users/${tmp_refund_user_id}/balance" >/dev/null || true
  fi
  if [[ -n "${tmp_concurrency_key_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${tmp_concurrency_key_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_concurrency_channel_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/channels/${tmp_concurrency_channel_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_concurrency_model_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/models/${tmp_concurrency_model_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_balance_key_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${tmp_balance_key_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_balance_channel_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/channels/${tmp_balance_channel_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_balance_model_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/models/${tmp_balance_model_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_balance_user_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/users/${tmp_balance_user_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_multikey_key_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${tmp_multikey_key_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_multikey_channel_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/channels/${tmp_multikey_channel_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_multikey_model_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/models/${tmp_multikey_model_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_singlekey_key_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${tmp_singlekey_key_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_singlekey_channel_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/channels/${tmp_singlekey_channel_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_singlekey_model_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/models/${tmp_singlekey_model_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_ability_key_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${tmp_ability_key_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_ability_channel_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/channels/${tmp_ability_channel_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_ability_model_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/models/${tmp_ability_model_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_matrix_key_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${tmp_matrix_key_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_matrix_channel_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/channels/${tmp_matrix_channel_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_matrix_model_ids}" ]]; then
    for model_id in ${tmp_matrix_model_ids}; do
      curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/models/${model_id}" >/dev/null || true
    done
  fi
  if [[ -n "${tmp_provider_key_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${tmp_provider_key_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_provider_channel_ids}" ]]; then
    for channel_id in ${tmp_provider_channel_ids}; do
      curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/channels/${channel_id}" >/dev/null || true
    done
  fi
  if [[ -n "${tmp_provider_model_ids}" ]]; then
    for model_id in ${tmp_provider_model_ids}; do
      curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/models/${model_id}" >/dev/null || true
    done
  fi
  if [[ -n "${tmp_disabled_key_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${tmp_disabled_key_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_expired_key_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${tmp_expired_key_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_ip_key_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${tmp_ip_key_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_allow_key_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${tmp_allow_key_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_user_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/users/${tmp_user_id}" >/dev/null || true
  fi
  if [[ -n "${tmp_registered_user_ids}" ]]; then
    for user_id in ${tmp_registered_user_ids}; do
      curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/users/${user_id}" >/dev/null || true
    done
  fi
  if [[ -n "${tmp_group_key_ids}" ]]; then
    for key_id in ${tmp_group_key_ids}; do
      curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${key_id}" >/dev/null || true
    done
  fi
  if [[ -n "${tmp_group_user_ids}" ]]; then
    for user_id in ${tmp_group_user_ids}; do
      curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/users/${user_id}" >/dev/null || true
    done
  fi
  if [[ -n "${tmp_group_ids}" ]]; then
    for group_id in ${tmp_group_ids}; do
      curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/user-groups/${group_id}" >/dev/null || true
    done
  fi
  if [[ -n "${tmp_group_channel_ids}" ]]; then
    for channel_id in ${tmp_group_channel_ids}; do
      curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/channels/${channel_id}" >/dev/null || true
    done
  fi
  if [[ -n "${tmp_group_model_ids}" ]]; then
    for model_id in ${tmp_group_model_ids}; do
      curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/models/${model_id}" >/dev/null || true
    done
  fi
  if [[ -n "${tmp_import_export_channel_ids}" ]]; then
    for channel_id in ${tmp_import_export_channel_ids}; do
      curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/channels/${channel_id}" >/dev/null || true
    done
  fi
  if [[ -n "${tmp_import_export_model_ids}" ]]; then
    for model_id in ${tmp_import_export_model_ids}; do
      curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/models/${model_id}" >/dev/null || true
    done
  fi
  if [[ -n "${tmp_audit_channel_id}" ]]; then
    curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/channels/${tmp_audit_channel_id}" >/dev/null || true
  fi
  if [[ -n "${mock_server_pid}" ]]; then
    kill "${mock_server_pid}" >/dev/null 2>&1 || true
  fi
  cleanup_conformance_sql
  rm -f "${cookie_file}"
  rm -f "${user_cookie_file}"
  rm -f "${registration_cookie_file}"
  rm -f "${group_cookie_file}"
  rm -f "${mock_server_file}"
  rm -f "${mock_server_log}"
}
trap cleanup EXIT

json_field() {
  python3 -c 'import json,sys; data=json.load(sys.stdin); print(data'"$1"')'
}

json_model_id() {
  MODEL_NAME="$1" python3 -c 'import json,os,sys; data=json.load(sys.stdin); name=os.environ["MODEL_NAME"]; print(next(x["id"] for x in data.get("items", []) if x["name"] == name))'
}

require_status() {
  local want="$1"
  local got="$2"
  local label="$3"
  if [[ "${got}" != "${want}" ]]; then
    echo "FAIL ${label}: status ${got}, want ${want}" >&2
    exit 1
  fi
}

if [[ -z "${upstream_key}" ]]; then
  echo "MARKETPLACE_UPSTREAM_API_KEY is required" >&2
  exit 2
fi

curl -fsS "${base_url}/api/health" >/dev/null

curl -fsS -c "${cookie_file}" \
  -H 'Content-Type: application/json' \
  -d "{\"username\":\"${admin_user}\",\"password\":\"${admin_pass}\"}" \
  "${base_url}/api/marketplace/auth/login" >/dev/null

saved_registration_json="$(curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/registration")"
saved_risk_json="$(curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/risk-settings")"

audit_suffix="$(date +%s)"
audit_channel_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-audit-${audit_suffix}\",\"provider_type\":\"openai\",\"base_url\":\"http://127.0.0.1:9/v1\",\"api_key\":\"sk-audit-create-secret\",\"api_keys\":[\"sk-audit-create-secret\",\"sk-audit-create-backup\"],\"models\":[\"conformance-audit-${audit_suffix}\"],\"param_override\":{\"temperature\":0.2,\"api_key\":\"sk-param-secret\"},\"header_override\":{\"X-Audit\":\"ok\",\"Authorization\":\"Bearer sk-header-secret\"},\"weight\":1,\"priority\":1,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels")"
tmp_audit_channel_id="$(printf '%s' "${audit_channel_json}" | json_field '["id"]')"
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"name\":\"conformance-audit-${audit_suffix}\",\"provider_type\":\"openai\",\"base_url\":\"http://127.0.0.1:9/v1\",\"api_key\":\"sk-audit-update-secret\",\"api_keys\":[\"sk-audit-update-secret\",\"sk-audit-update-backup\"],\"models\":[\"conformance-audit-${audit_suffix}\"],\"param_override\":{\"temperature\":0.3,\"nested\":{\"token\":\"cqy_svc_auditsecretfixture\"}},\"header_override\":{\"X-Audit\":\"updated\",\"X-Token\":\"Bearer cqyd-mkt-auditsecretfixture\"},\"weight\":2,\"priority\":2,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels/${tmp_audit_channel_id}" >/dev/null
audit_logs_json="$(curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/audit-events?limit=40")"
printf '%s' "${audit_logs_json}" | AUDIT_CHANNEL_ID="${tmp_audit_channel_id}" python3 -c '
import json, os, sys
rows=json.load(sys.stdin)
hits=[x for x in rows if x.get("resource_id")==os.environ["AUDIT_CHANNEL_ID"] and x.get("action") in ("marketplace.channel.create","marketplace.channel.update")]
if len(hits) < 2:
    raise SystemExit(f"FAIL audit events missing channel create/update: {hits!r}")
text=json.dumps(hits, ensure_ascii=False)
for leaked in ("sk-audit-create-secret","sk-audit-create-backup","sk-param-secret","sk-header-secret","sk-audit-update-secret","sk-audit-update-backup","cqy_svc_auditsecretfixture","cqyd-mkt-auditsecretfixture"):
    if leaked in text:
        raise SystemExit(f"FAIL audit event leaked secret {leaked}: {text}")
for required in ("param_override","header_override","api_key_set","[REDACTED]","X-Audit"):
    if required not in text:
        raise SystemExit(f"FAIL audit event missing sanitized context {required}: {text}")
'

registration_suffix="$(date +%s)"
registration_group_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance registration ${registration_suffix}\",\"description\":\"registration conformance\",\"price_ratio\":1,\"default_balance\":3,\"enabled\":true}" \
  "${base_url}/api/marketplace/user-groups")"
registration_group_id="$(printf '%s' "${registration_group_json}" | json_field '["id"]')"
tmp_group_ids="${tmp_group_ids} ${registration_group_id}"

curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d '{"register_enabled":false,"invite_required":false,"default_balance":0,"default_group_id":""}' \
  "${base_url}/api/marketplace/registration" >/dev/null
registration_closed_status="$(curl -sS -o /tmp/mkt-register-closed.json -w '%{http_code}' -H 'Content-Type: application/json' \
  -d "{\"username\":\"conformance-closed-${registration_suffix}\",\"password\":\"pass-${registration_suffix}\",\"display_name\":\"Closed Register\"}" \
  "${base_url}/api/marketplace/auth/register")"
require_status "403" "${registration_closed_status}" "registration disabled rejected"
grep -q 'registration disabled' /tmp/mkt-register-closed.json

curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"register_enabled\":true,\"invite_required\":true,\"default_balance\":7,\"default_group_id\":\"${registration_group_id}\"}" \
  "${base_url}/api/marketplace/registration" >/dev/null
registration_missing_invite_status="$(curl -sS -o /tmp/mkt-register-invite-required.json -w '%{http_code}' -H 'Content-Type: application/json' \
  -d "{\"username\":\"conformance-noinvite-${registration_suffix}\",\"password\":\"pass-${registration_suffix}\",\"display_name\":\"No Invite\"}" \
  "${base_url}/api/marketplace/auth/register")"
require_status "403" "${registration_missing_invite_status}" "registration invite required"
grep -q 'invite code required' /tmp/mkt-register-invite-required.json

invite_code="CONF-${registration_suffix}"
invite_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"code\":\"${invite_code}\",\"max_uses\":1,\"enabled\":true}" \
  "${base_url}/api/marketplace/invites")"
echo "${invite_json}" | grep -q "${invite_code}"
registered_user="conformance-registered-${registration_suffix}"
registered_pass="conformance-pass-${registration_suffix}"
register_json="$(curl -fsS -c "${registration_cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"username\":\"${registered_user}\",\"password\":\"${registered_pass}\",\"display_name\":\"Registered User\",\"invite_code\":\"${invite_code}\"}" \
  "${base_url}/api/marketplace/auth/register")"
echo "${register_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data.get("username") and abs(float(data.get("balance",0))-7) < 0.000001, data'
registered_session="$(curl -fsS -b "${registration_cookie_file}" "${base_url}/api/marketplace/auth/session")"
registered_user_id="$(printf '%s' "${registered_session}" | json_field '["user_id"]')"
tmp_registered_user_ids="${tmp_registered_user_ids} ${registered_user_id}"
printf '%s' "${registered_session}" | REG_GROUP="${registration_group_id}" python3 -c 'import json,os,sys; data=json.load(sys.stdin); assert data.get("user_id"), data'
curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/users" | REG_USER="${registered_user}" REG_GROUP="${registration_group_id}" python3 -c 'import json,os,sys; data=json.load(sys.stdin); user=next(x for x in data if x.get("username")==os.environ["REG_USER"]); assert user.get("group_id")==os.environ["REG_GROUP"] and abs(float(user.get("balance",0))-7) < 0.000001, user'
invite_reuse_status="$(curl -sS -o /tmp/mkt-register-invite-reuse.json -w '%{http_code}' -H 'Content-Type: application/json' \
  -d "{\"username\":\"conformance-reuse-${registration_suffix}\",\"password\":\"pass-${registration_suffix}\",\"display_name\":\"Reuse Invite\",\"invite_code\":\"${invite_code}\"}" \
  "${base_url}/api/marketplace/auth/register")"
require_status "403" "${invite_reuse_status}" "invite max uses rejected"
grep -q 'invalid invite code' /tmp/mkt-register-invite-reuse.json

printf '%s' "${saved_registration_json}" | curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT --data-binary @- "${base_url}/api/marketplace/registration" >/dev/null
saved_registration_json=""

normal_user="conformance-user-$(date +%s)"
normal_pass="conformance-pass-$(date +%s)"
normal_user_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"username\":\"${normal_user}\",\"password\":\"${normal_pass}\",\"display_name\":\"Conformance User\"}" \
  "${base_url}/api/marketplace/users")"
tmp_user_id="$(printf '%s' "${normal_user_json}" | json_field '["id"]')"
curl -fsS -c "${user_cookie_file}" \
  -H 'Content-Type: application/json' \
  -d "{\"username\":\"${normal_user}\",\"password\":\"${normal_pass}\"}" \
  "${base_url}/api/marketplace/auth/login" >/dev/null
for path in \
  "/api/marketplace/channels" \
  "/api/marketplace/system-settings" \
  "/api/marketplace/risk-settings" \
  "/api/marketplace/users" \
  "/api/marketplace/providers" \
  "/api/marketplace/stats" \
  "/api/marketplace/user-groups" \
  "/api/marketplace/rate-groups" \
  "/api/marketplace/quotas"; do
  status="$(curl -sS -o /tmp/mkt-user-forbidden.json -w '%{http_code}' -b "${user_cookie_file}" "${base_url}${path}")"
  require_status "403" "${status}" "normal user forbidden ${path}"
done
for path in "/api/marketplace/models" "/api/marketplace/keys" "/api/marketplace/usage" "/api/marketplace/bills" "/api/marketplace/recharge/plans" "/api/marketplace/recharge/orders" "/api/marketplace/request-logs"; do
  status="$(curl -sS -o /tmp/mkt-user-allowed.json -w '%{http_code}' -b "${user_cookie_file}" "${base_url}${path}")"
  require_status "200" "${status}" "normal user allowed ${path}"
done
python3 -c 'import json; data=json.load(open("/tmp/mkt-user-allowed.json")); assert isinstance(data, list), data'

commerce_suffix="$(date +%s)"
recharge_plan_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance recharge ${commerce_suffix}\",\"description\":\"recharge conformance\",\"amount\":10,\"bonus_amount\":2,\"price\":9.9,\"currency\":\"CNY\",\"enabled\":true}" \
  "${base_url}/api/marketplace/recharge/plans")"
recharge_plan_id="$(printf '%s' "${recharge_plan_json}" | json_field '["id"]')"
printf '%s' "${recharge_plan_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["credit_amount"] == 12 and data["status"] == "enabled", data'
user_recharge_before="$(curl -fsS -b "${user_cookie_file}" "${base_url}/api/marketplace/auth/session" | json_field '["balance"]')"
recharge_order_json="$(curl -fsS -b "${user_cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"plan_id\":\"${recharge_plan_id}\",\"payment_method\":\"manual\"}" \
  "${base_url}/api/marketplace/recharge/orders")"
recharge_order_id="$(printf '%s' "${recharge_order_json}" | json_field '["id"]')"
printf '%s' "${recharge_order_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["status"] == "pending" and data["credit_amount"] == 12 and data["payment_method"] == "manual", data'
curl -fsS -b "${user_cookie_file}" "${base_url}/api/marketplace/recharge/orders" | ORDER_ID="${recharge_order_id}" python3 -c 'import json,os,sys; data=json.load(sys.stdin); assert any(x.get("id")==os.environ["ORDER_ID"] and x.get("status")=="pending" for x in data), data'
confirmed_order_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X POST "${base_url}/api/marketplace/recharge/orders/${recharge_order_id}/confirm")"
printf '%s' "${confirmed_order_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["status"] == "paid" and data.get("paid_at"), data'
user_recharge_after="$(curl -fsS -b "${user_cookie_file}" "${base_url}/api/marketplace/auth/session" | json_field '["balance"]')"
python3 - "${user_recharge_before}" "${user_recharge_after}" <<'PY'
import sys
before=float(sys.argv[1])
after=float(sys.argv[2])
if abs((after-before)-12) > 0.000001:
    raise SystemExit(f"FAIL recharge balance delta: before={before} after={after}")
PY
reconfirm_status="$(curl -sS -o /tmp/mkt-recharge-reconfirm.json -w '%{http_code}' -b "${cookie_file}" -H 'Content-Type: application/json' -X POST "${base_url}/api/marketplace/recharge/orders/${recharge_order_id}/confirm")"
require_status "400" "${reconfirm_status}" "recharge order double confirm rejected"

redeem_code="RC-${commerce_suffix}"
redeem_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"code\":\"${redeem_code}\",\"credit_amount\":3,\"max_uses\":1,\"enabled\":true}" \
  "${base_url}/api/marketplace/redeem-codes")"
printf '%s' "${redeem_json}" | REDEEM_CODE="${redeem_code}" python3 -c 'import json,os,sys; data=json.load(sys.stdin); assert data["code"] == os.environ["REDEEM_CODE"] and data["max_uses"] == 1 and data["status"] == "enabled", data'
redeem_before="$(curl -fsS -b "${user_cookie_file}" "${base_url}/api/marketplace/auth/session" | json_field '["balance"]')"
redeem_tx_json="$(curl -fsS -b "${user_cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"code\":\"${redeem_code}\"}" \
  "${base_url}/api/marketplace/redeem-codes")"
printf '%s' "${redeem_tx_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["kind"] == "redeem" and data["amount"] == 3, data'
redeem_after="$(curl -fsS -b "${user_cookie_file}" "${base_url}/api/marketplace/auth/session" | json_field '["balance"]')"
python3 - "${redeem_before}" "${redeem_after}" <<'PY'
import sys
before=float(sys.argv[1])
after=float(sys.argv[2])
if abs((after-before)-3) > 0.000001:
    raise SystemExit(f"FAIL redeem balance delta: before={before} after={after}")
PY
redeem_reuse_status="$(curl -sS -o /tmp/mkt-redeem-reuse.json -w '%{http_code}' -b "${user_cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"code\":\"${redeem_code}\"}" \
  "${base_url}/api/marketplace/redeem-codes")"
require_status "400" "${redeem_reuse_status}" "redeem max uses rejected"

expired_redeem_code="RC-EXPIRED-${commerce_suffix}"
expired_redeem_at="$(python3 - <<'PY'
from datetime import datetime, timezone, timedelta
print((datetime.now(timezone.utc)-timedelta(minutes=5)).isoformat())
PY
)"
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"code\":\"${expired_redeem_code}\",\"credit_amount\":3,\"max_uses\":1,\"enabled\":true,\"expires_at\":\"${expired_redeem_at}\"}" \
  "${base_url}/api/marketplace/redeem-codes" >/dev/null
expired_redeem_status="$(curl -sS -o /tmp/mkt-redeem-expired.json -w '%{http_code}' -b "${user_cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"code\":\"${expired_redeem_code}\"}" \
  "${base_url}/api/marketplace/redeem-codes")"
require_status "400" "${expired_redeem_status}" "expired redeem rejected"

fetch_payload="{\"base_url\":\"${upstream_base}\",\"api_key\":\"${upstream_key}\",\"provider_type\":\"openai\"}"
fetch_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -d "${fetch_payload}" "${base_url}/api/marketplace/channels/fetch-models")"
echo "${fetch_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["total"] >= 1 and data["url"].endswith("/v1/models"), data'
echo "${fetch_json}" | grep -q "\"${model_name}\""

check_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -d "${fetch_payload}" "${base_url}/api/marketplace/channels/check")"
echo "${check_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["status"] == "healthy" and data["http_status"] == 200, data'

channels_json="$(curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/channels")"
if ! echo "${channels_json}" | grep -q "\"${model_name}\""; then
  curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
    -d "{\"name\":\"CQYD conformance\",\"provider_type\":\"openai\",\"base_url\":\"${upstream_base}\",\"api_key\":\"${upstream_key}\",\"models\":[\"${model_name}\"],\"weight\":1,\"priority\":20,\"enabled\":true}" \
    "${base_url}/api/marketplace/channels" >/dev/null
fi

key_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d '{"name":"conformance-temp","token_quota":1000000,"rate_limit_per_min":60,"tpm":60000}' \
  "${base_url}/api/marketplace/keys")"
tmp_key_id="$(printf '%s' "${key_json}" | json_field '["id"]')"
tmp_key="$(printf '%s' "${key_json}" | json_field '["key_value"]')"

models_json="$(curl -fsS -H "Authorization: Bearer ${tmp_key}" "${base_url}/v1/models")"
echo "${models_json}" | grep -q "\"${model_name}\""
model_id="$(curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/models" | MODEL_NAME="${model_name}" python3 -c 'import json,os,sys; name=os.environ["MODEL_NAME"]; data=json.load(sys.stdin); print(next(x["id"] for x in data if x["name"] == name or x.get("display_name") == name))')"

chat_resp_file="$(mktemp)"
chat_request_id="$(curl -fsS -D /tmp/mkt-chat-headers.txt -o "${chat_resp_file}" -w '%{header_json}' -H "Authorization: Bearer ${tmp_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${model_name}\",\"messages\":[{\"role\":\"user\",\"content\":\"你好，回复ok\"}],\"max_tokens\":8}" \
  "${base_url}/v1/chat/completions" | python3 -c 'import json,sys; h=json.load(sys.stdin); v=h.get("x-request-id") or h.get("X-Request-Id") or []; print(v[0] if v else "")')"
python3 -c 'import json,sys; data=json.load(open(sys.argv[1])); assert data["choices"] and data["usage"]["total_tokens"] > 0, data' "${chat_resp_file}"
rm -f "${chat_resp_file}"
if [[ -n "${chat_request_id}" ]]; then
  curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/request-logs?request_id=${chat_request_id}&limit=10" | python3 -c 'import json,sys; data=json.load(sys.stdin); phases={x.get("phase") for x in data}; attempts=[x for x in data if x.get("phase")=="attempt"]; finals=[x for x in data if x.get("phase")=="final"]; assert attempts and finals, data; assert attempts[0].get("attempt_index",0) >= 1 and attempts[0].get("route_reason") and attempts[0].get("upstream_status_code",0) >= 200, attempts[0]'
  future_from="$(python3 - <<'PY'
from datetime import datetime, timezone, timedelta
print((datetime.now(timezone.utc)+timedelta(days=1)).isoformat().replace("+00:00", "Z"))
PY
)"
  future_to="$(python3 - <<'PY'
from datetime import datetime, timezone, timedelta
print((datetime.now(timezone.utc)+timedelta(days=2)).isoformat().replace("+00:00", "Z"))
PY
)"
  past_from="$(python3 - <<'PY'
from datetime import datetime, timezone, timedelta
print((datetime.now(timezone.utc)-timedelta(days=1)).isoformat().replace("+00:00", "Z"))
PY
)"
  past_to="$(python3 - <<'PY'
from datetime import datetime, timezone, timedelta
print((datetime.now(timezone.utc)+timedelta(days=1)).isoformat().replace("+00:00", "Z"))
PY
)"
  curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/request-logs?request_id=${chat_request_id}&created_from=${future_from}&created_to=${future_to}&limit=10" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data == [], data'
  curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/request-logs?request_id=${chat_request_id}&created_from=${past_from}&created_to=${past_to}&limit=10" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data, data'
  csv_channel_id="$(curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/request-logs?request_id=${chat_request_id}&limit=10" | python3 -c 'import json,sys; data=json.load(sys.stdin); print(next((x.get("channel_id","") for x in data if x.get("phase")=="final"), ""))')"
  csv_user_id="$(printf '%s' "${key_json}" | json_field '["user_id"]')"
  bill_csv_file="$(mktemp)"
  curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/bills?export=csv" > "${bill_csv_file}"
  python3 - "${bill_csv_file}" "${csv_user_id}" "${tmp_key_id}" "${csv_channel_id}" <<'PY'
import sys
text=open(sys.argv[1], encoding="utf-8").read()
if "date,user_id,username,key_id,model,channel_id,requests,total_tokens,total_cost,total_revenue,profit" not in text:
    raise SystemExit(f"FAIL bill csv header missing: {text[:200]}")
for leaked in sys.argv[2:]:
    if leaked and leaked in text:
        raise SystemExit(f"FAIL bill csv leaked identifier {leaked}: {text[:500]}")
PY
  rm -f "${bill_csv_file}"
fi

missing_status="$(curl -sS -o /tmp/mkt-missing-bearer.json -w '%{http_code}' -H 'Content-Type: application/json' \
  -d "{\"model\":\"${model_name}\",\"messages\":[{\"role\":\"user\",\"content\":\"x\"}]}" \
  "${base_url}/v1/chat/completions")"
require_status "401" "${missing_status}" "missing bearer"
grep -q 'missing bearer token' /tmp/mkt-missing-bearer.json

not_found_status="$(curl -sS -o /tmp/mkt-model-not-found.json -w '%{http_code}' -H "Authorization: Bearer ${tmp_key}" -H 'Content-Type: application/json' \
  -d '{"model":"definitely-missing-model","messages":[{"role":"user","content":"x"}]}' \
  "${base_url}/v1/chat/completions")"
require_status "404" "${not_found_status}" "model not found"
grep -q 'model not found' /tmp/mkt-model-not-found.json

curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d '{"enabled":true,"ip_blacklist":["127.0.0.1"],"sensitive_words":[],"failure_window_minutes":10,"max_failures_per_window":0,"user_request_window_minutes":5,"max_user_requests_per_window":0}' \
  "${base_url}/api/marketplace/risk-settings" >/dev/null
risk_ip_status="$(curl -sS -o /tmp/mkt-risk-ip.json -w '%{http_code}' -H "Authorization: Bearer ${tmp_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${model_name}\",\"messages\":[{\"role\":\"user\",\"content\":\"x\"}],\"max_tokens\":1}" \
  "${base_url}/v1/chat/completions")"
require_status "403" "${risk_ip_status}" "risk ip blacklist rejected"
grep -q 'ip blocked by risk control' /tmp/mkt-risk-ip.json

curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d '{"enabled":true,"ip_blacklist":[],"sensitive_words":["conformance-blocked-word"],"failure_window_minutes":10,"max_failures_per_window":0,"user_request_window_minutes":5,"max_user_requests_per_window":0}' \
  "${base_url}/api/marketplace/risk-settings" >/dev/null
risk_word_status="$(curl -sS -o /tmp/mkt-risk-word.json -w '%{http_code}' -H "Authorization: Bearer ${tmp_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${model_name}\",\"messages\":[{\"role\":\"user\",\"content\":\"conformance-blocked-word\"}],\"max_tokens\":1}" \
  "${base_url}/v1/chat/completions")"
require_status "403" "${risk_word_status}" "risk sensitive word rejected"
grep -q 'request blocked by sensitive word' /tmp/mkt-risk-word.json

curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d '{"enabled":true,"ip_blacklist":[],"sensitive_words":[],"failure_window_minutes":10,"max_failures_per_window":1,"user_request_window_minutes":5,"max_user_requests_per_window":0}' \
  "${base_url}/api/marketplace/risk-settings" >/dev/null
risk_failure_status="$(curl -sS -o /tmp/mkt-risk-failure.json -w '%{http_code}' -H "Authorization: Bearer ${tmp_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${model_name}\",\"messages\":[{\"role\":\"user\",\"content\":\"x\"}],\"max_tokens\":1}" \
  "${base_url}/v1/chat/completions")"
require_status "429" "${risk_failure_status}" "risk recent failure rejected"
grep -q 'too many recent failures' /tmp/mkt-risk-failure.json

printf '%s' "${saved_risk_json}" | curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT --data-binary @- "${base_url}/api/marketplace/risk-settings" >/dev/null
saved_risk_json=""

disabled_key_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d '{"name":"conformance-disabled-key","token_quota":1000000,"rate_limit_per_min":60,"tpm":60000}' \
  "${base_url}/api/marketplace/keys")"
tmp_disabled_key_id="$(printf '%s' "${disabled_key_json}" | json_field '["id"]')"
disabled_key="$(printf '%s' "${disabled_key_json}" | json_field '["key_value"]')"
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d '{"name":"conformance-disabled-key","enabled":false,"token_quota":1000000,"rate_limit_per_min":60,"tpm":60000}' \
  "${base_url}/api/marketplace/keys/${tmp_disabled_key_id}" >/dev/null
disabled_key_status="$(curl -sS -o /tmp/mkt-disabled-key.json -w '%{http_code}' -H "Authorization: Bearer ${disabled_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${model_name}\",\"messages\":[{\"role\":\"user\",\"content\":\"x\"}],\"max_tokens\":8}" \
  "${base_url}/v1/chat/completions")"
require_status "401" "${disabled_key_status}" "disabled key rejected"
grep -q 'invalid key' /tmp/mkt-disabled-key.json

expired_at="$(python3 - <<'PY'
from datetime import datetime, timezone, timedelta
print((datetime.now(timezone.utc)-timedelta(minutes=5)).isoformat())
PY
)"
expired_key_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-expired-key\",\"token_quota\":1000000,\"rate_limit_per_min\":60,\"tpm\":60000,\"expires_at\":\"${expired_at}\"}" \
  "${base_url}/api/marketplace/keys")"
tmp_expired_key_id="$(printf '%s' "${expired_key_json}" | json_field '["id"]')"
expired_key="$(printf '%s' "${expired_key_json}" | json_field '["key_value"]')"
expired_key_status="$(curl -sS -o /tmp/mkt-expired-key.json -w '%{http_code}' -H "Authorization: Bearer ${expired_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${model_name}\",\"messages\":[{\"role\":\"user\",\"content\":\"x\"}],\"max_tokens\":8}" \
  "${base_url}/v1/chat/completions")"
require_status "403" "${expired_key_status}" "expired key rejected"
grep -q 'key expired' /tmp/mkt-expired-key.json

ip_key_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d '{"name":"conformance-ip-key","ip_allowlist":["203.0.113.9"],"token_quota":1000000,"rate_limit_per_min":60,"tpm":60000}' \
  "${base_url}/api/marketplace/keys")"
tmp_ip_key_id="$(printf '%s' "${ip_key_json}" | json_field '["id"]')"
ip_key="$(printf '%s' "${ip_key_json}" | json_field '["key_value"]')"
ip_key_status="$(curl -sS -o /tmp/mkt-ip-key.json -w '%{http_code}' -H "Authorization: Bearer ${ip_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${model_name}\",\"messages\":[{\"role\":\"user\",\"content\":\"x\"}],\"max_tokens\":8}" \
  "${base_url}/v1/chat/completions")"
require_status "403" "${ip_key_status}" "ip allowlist rejected"
grep -q 'ip not allowed' /tmp/mkt-ip-key.json

allow_key_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d '{"name":"conformance-allow-key","model_allowlist":["not-the-live-model"],"token_quota":1000000,"rate_limit_per_min":60,"tpm":60000}' \
  "${base_url}/api/marketplace/keys")"
tmp_allow_key_id="$(printf '%s' "${allow_key_json}" | json_field '["id"]')"
allow_key="$(printf '%s' "${allow_key_json}" | json_field '["key_value"]')"
allow_key_status="$(curl -sS -o /tmp/mkt-allow-key.json -w '%{http_code}' -H "Authorization: Bearer ${allow_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${model_name}\",\"messages\":[{\"role\":\"user\",\"content\":\"x\"}],\"max_tokens\":8}" \
  "${base_url}/v1/chat/completions")"
require_status "403" "${allow_key_status}" "model allowlist rejected"
grep -q 'model not allowed' /tmp/mkt-allow-key.json

curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"id\":\"${tmp_user_id}\",\"username\":\"${normal_user}\",\"display_name\":\"Conformance User\",\"disabled\":true}" \
  "${base_url}/api/marketplace/users/${tmp_user_id}" >/dev/null
disabled_user_key_json="$(curl -fsS -b "${user_cookie_file}" -H 'Content-Type: application/json' \
  -d '{"name":"conformance-disabled-user-key","token_quota":1000000,"rate_limit_per_min":60,"tpm":60000}' \
  "${base_url}/api/marketplace/keys")"
disabled_user_key_id="$(printf '%s' "${disabled_user_key_json}" | json_field '["id"]')"
disabled_user_key="$(printf '%s' "${disabled_user_key_json}" | json_field '["key_value"]')"
disabled_user_status="$(curl -sS -o /tmp/mkt-disabled-user.json -w '%{http_code}' -H "Authorization: Bearer ${disabled_user_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${model_name}\",\"messages\":[{\"role\":\"user\",\"content\":\"x\"}],\"max_tokens\":8}" \
  "${base_url}/v1/chat/completions")"
require_status "403" "${disabled_user_status}" "disabled user rejected"
grep -q 'marketplace user disabled' /tmp/mkt-disabled-user.json
curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${disabled_user_key_id}" >/dev/null || true
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"id\":\"${tmp_user_id}\",\"username\":\"${normal_user}\",\"display_name\":\"Conformance User\",\"disabled\":false}" \
  "${base_url}/api/marketplace/users/${tmp_user_id}" >/dev/null

small_key_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d '{"name":"conformance-small-quota","token_quota":1,"rate_limit_per_min":60,"tpm":60000}' \
  "${base_url}/api/marketplace/keys")"
small_key_id="$(printf '%s' "${small_key_json}" | json_field '["id"]')"
small_key="$(printf '%s' "${small_key_json}" | json_field '["key_value"]')"
quota_status="$(curl -sS -o /tmp/mkt-quota.json -w '%{http_code}' -H "Authorization: Bearer ${small_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${model_name}\",\"messages\":[{\"role\":\"user\",\"content\":\"this should exceed one token\"}],\"max_tokens\":8}" \
  "${base_url}/v1/chat/completions")"
curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/keys/${small_key_id}" >/dev/null || true
require_status "429" "${quota_status}" "key token quota"
grep -q 'quota exceeded' /tmp/mkt-quota.json

quota_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"user_id\":\"$(printf '%s' "${key_json}" | json_field '["user_id"]')\",\"model_id\":\"${model_id}\",\"token_limit\":1,\"enabled\":true}" \
  "${base_url}/api/marketplace/quotas")"
tmp_quota_id="$(printf '%s' "${quota_json}" | json_field '["id"]')"
model_quota_status="$(curl -sS -o /tmp/mkt-model-quota.json -w '%{http_code}' -H "Authorization: Bearer ${tmp_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${model_name}\",\"messages\":[{\"role\":\"user\",\"content\":\"this should exceed the model quota before upstream\"}],\"max_tokens\":8}" \
  "${base_url}/v1/chat/completions")"
require_status "429" "${model_quota_status}" "model token quota"
grep -q 'model quota exceeded' /tmp/mkt-model-quota.json
curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/quotas/${tmp_quota_id}" >/dev/null || true
tmp_quota_id=""

refund_model="conformance-refund-$(date +%s)"
refund_channel_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-refund\",\"provider_type\":\"openai\",\"base_url\":\"http://127.0.0.1:9/v1\",\"api_key\":\"sk-bad\",\"models\":[\"${refund_model}\"],\"weight\":1,\"priority\":200,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels")"
tmp_refund_channel_id="$(printf '%s' "${refund_channel_json}" | json_field '["id"]')"
tmp_refund_model_id="$(curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/models" | REFUND_MODEL="${refund_model}" python3 -c 'import json,os,sys; name=os.environ["REFUND_MODEL"]; data=json.load(sys.stdin); print(next(x["id"] for x in data if x["name"] == name))')"
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"id\":\"${tmp_refund_model_id}\",\"name\":\"${refund_model}\",\"display_name\":\"${refund_model}\",\"upstream_model_name\":\"${refund_model}\",\"type\":\"LLM\",\"billing_unit\":\"token\",\"input_price_per_1k\":0.01,\"output_price_per_1k\":0.01,\"supports_stream\":true,\"enabled\":true}" \
  "${base_url}/api/marketplace/models/update" >/dev/null
refund_key_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-refund-key\",\"model_allowlist\":[\"${refund_model}\"],\"token_quota\":1000000,\"rate_limit_per_min\":60,\"tpm\":60000}" \
  "${base_url}/api/marketplace/keys")"
tmp_refund_key_id="$(printf '%s' "${refund_key_json}" | json_field '["id"]')"
refund_key="$(printf '%s' "${refund_key_json}" | json_field '["key_value"]')"
refund_user_id="$(printf '%s' "${refund_key_json}" | json_field '["user_id"]')"
tmp_refund_user_id="${refund_user_id}"
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d '{"amount":1,"kind":"conformance_credit","description":"conformance refund smoke"}' \
  "${base_url}/api/marketplace/users/${refund_user_id}/balance" >/dev/null
tmp_refund_credited="1"
before_balance="$(curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/auth/session" | json_field '["balance"]')"
refund_status="$(curl -sS -o /tmp/mkt-precharge-refund.json -w '%{http_code}' -H "Authorization: Bearer ${refund_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${refund_model}\",\"messages\":[{\"role\":\"user\",\"content\":\"this upstream should fail after precharge\"}],\"max_tokens\":128}" \
  "${base_url}/v1/chat/completions")"
require_status "502" "${refund_status}" "precharge refund upstream failure"
after_balance="$(curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/auth/session" | json_field '["balance"]')"
python3 - "$before_balance" "$after_balance" <<'PY'
import sys
before=float(sys.argv[1])
after=float(sys.argv[2])
if abs(after-before) > 0.000001:
    raise SystemExit(f"FAIL precharge refund: balance before={before} after={after}")
PY

cat > "${mock_server_file}" <<'PY'
import json
import sys
import time
from threading import Lock
from urllib.parse import parse_qs, urlparse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

REQUEST_COUNTS = {}
LAST_REQUESTS = {}
COUNT_LOCK = Lock()

class Handler(BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        return

    def _json(self, status, payload):
        body = json.dumps(payload).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        parsed = urlparse(self.path)
        if parsed.path.rstrip("/") == "/__counts":
            with COUNT_LOCK:
                self._json(200, dict(REQUEST_COUNTS))
            return
        if parsed.path.rstrip("/") == "/__last":
            model = parse_qs(parsed.query).get("model", [""])[0]
            with COUNT_LOCK:
                self._json(200, LAST_REQUESTS.get(model, {}))
            return
        if self.path.rstrip("/") == "/v1/models":
            self._json(200, {"object":"list","data":[
                {"id":"conformance-multikey","object":"model"},
                {"id":"conformance-concurrency","object":"model"},
                {"id":"conformance-embedding","object":"model"},
                {"id":"conformance-image","object":"model"},
                {"id":"conformance-audio","object":"model"},
                {"id":"conformance-rerank","object":"model"}
            ]})
            return
        if parsed.path.rstrip("/") == "/v1beta/models":
            if parse_qs(parsed.query).get("key", [""])[0] != "gemini-fake-key":
                self._json(401, {"error":{"message":"missing gemini key"}})
                return
            self._json(200, {"models":[{"name":"models/conformance-gemini"}]})
            return
        if self.path.rstrip("/") == "/api/tags":
            self._json(200, {"models":[{"name":"conformance-ollama"}]})
            return
        if self.path.rstrip("/") == "/anthropic/v1/models":
            if self.headers.get("x-api-key") != "anthropic-fake-key":
                self._json(401, {"error":{"message":"missing anthropic key"}})
                return
            self._json(200, {"data":[{"id":"conformance-claude"}]})
            return
        self._json(404, {"error":{"message":"not found"}})

    def do_POST(self):
        auth = self.headers.get("Authorization", "")
        length = int(self.headers.get("Content-Length", "0") or "0")
        body = self.rfile.read(length)
        parsed = urlparse(self.path)
        if parsed.path.rstrip("/") == "/anthropic/v1/messages":
            if self.headers.get("x-api-key") != "anthropic-fake-key" or not self.headers.get("anthropic-version"):
                self._json(401, {"error":{"message":"missing anthropic auth"}})
                return
            payload = json.loads(body.decode() or "{}")
            if payload.get("model") != "conformance-claude":
                self._json(400, {"error":{"message":"wrong anthropic model"}})
                return
            prompt_text = " ".join(str(m.get("content", "")) for m in payload.get("messages", []))
            if "provider error" in prompt_text:
                self._json(400, {"type":"error","error":{"type":"invalid_request_error","message":"anthropic provider error"}})
                return
            if payload.get("stream"):
                events = [
                    ("message_start", {"type":"message_start","message":{"id":"msg_stream","usage":{"input_tokens":5,"output_tokens":0}}}),
                    ("content_block_delta", {"type":"content_block_delta","delta":{"type":"text_delta","text":"claude stream ok"}}),
                    ("message_delta", {"type":"message_delta","usage":{"output_tokens":4}}),
                    ("message_stop", {"type":"message_stop"}),
                ]
                chunks = []
                for event, payload in events:
                    chunks.append(f"event: {event}\n")
                    chunks.append("data: " + json.dumps(payload) + "\n\n")
                data = "".join(chunks).encode()
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)
                return
            self._json(200, {"id":"msg_mock","model":"conformance-claude","content":[{"type":"text","text":"claude ok"}],"usage":{"input_tokens":4,"output_tokens":3},"stop_reason":"end_turn"})
            return
        if parsed.path.rstrip("/") == "/v1beta/models/conformance-gemini:generateContent":
            if parse_qs(parsed.query).get("key", [""])[0] != "gemini-fake-key":
                self._json(401, {"error":{"message":"missing gemini key"}})
                return
            payload = json.loads(body.decode() or "{}")
            prompt_text = " ".join(part.get("text", "") for item in payload.get("contents", []) for part in item.get("parts", []))
            if "provider error" in prompt_text:
                self._json(400, {"error":{"code":400,"message":"gemini provider error","status":"INVALID_ARGUMENT"}})
                return
            self._json(200, {"candidates":[{"content":{"parts":[{"text":"gemini ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":6,"candidatesTokenCount":2,"totalTokenCount":8}})
            return
        if parsed.path.rstrip("/") == "/v1beta/models/conformance-gemini:streamGenerateContent":
            if parse_qs(parsed.query).get("key", [""])[0] != "gemini-fake-key" or parse_qs(parsed.query).get("alt", [""])[0] != "sse":
                self._json(401, {"error":{"message":"missing gemini stream key"}})
                return
            chunks = [
                {"candidates":[{"content":{"parts":[{"text":"gemini stream ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":6,"candidatesTokenCount":3,"totalTokenCount":9}},
                {"candidates":[{"finishReason":"SAFETY"}]},
            ]
            data = "".join("data: " + json.dumps(chunk) + "\n\n" for chunk in chunks).encode()
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
            return
        if parsed.path.rstrip("/") == "/api/chat":
            self._json(200, {"model":"conformance-ollama","message":{"role":"assistant","content":"ollama ok"},"done":True,"prompt_eval_count":5,"eval_count":2})
            return
        if auth == "Bearer sk-bad":
            self._json(401, {"error":{"message":"invalid api key","type":"invalid_request_error"}})
            return
        if auth == "Bearer sk-good":
            if self.path.rstrip("/") == "/v1/responses":
                self._json(200, {"id":"resp-mock","object":"response","model":"conformance-response","output":[{"type":"message","content":[{"type":"output_text","text":"responses ok"}]}],"usage":{"input_tokens":3,"output_tokens":4,"total_tokens":7}})
                return
            if self.path.rstrip("/") == "/v1/completions":
                self._json(200, {"id":"cmpl-mock","object":"text_completion","choices":[{"index":0,"text":"completion ok","finish_reason":"stop"}],"model":"conformance-completion","usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}})
                return
            if self.path.rstrip("/") == "/v1/embeddings":
                self._json(200, {"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1,0.2]}],"model":"conformance-embedding","usage":{"prompt_tokens":3,"total_tokens":3}})
                return
            if self.path.rstrip("/") == "/v1/images/generations":
                self._json(200, {"created": 1710000000, "data":[{"url":"https://example.invalid/image.png"}]})
                return
            if self.path.rstrip("/") == "/v1/audio/speech":
                self._json(200, {"object":"audio.speech","duration":2.5,"data":"mock-audio"})
                return
            if self.path.rstrip("/") == "/v1/audio/transcriptions":
                if "multipart/form-data" not in self.headers.get("Content-Type", ""):
                    self._json(415, {"error":{"message":"multipart content type was not preserved","type":"invalid_request_error"}})
                    return
                if b"conformance-audio" not in body:
                    self._json(400, {"error":{"message":"multipart model missing","type":"invalid_request_error"}})
                    return
                self._json(200, {"text":"ok","duration":1.5})
                return
            if self.path.rstrip("/") in ("/v1/rerank", "/v1/reranks"):
                self._json(200, {"results":[{"index":0,"relevance_score":0.99},{"index":1,"relevance_score":0.12}],"usage":{"prompt_tokens":5,"total_tokens":5}})
                return
            payload = json.loads(body.decode() or "{}")
            upstream_model = payload.get("model", "")
            if upstream_model:
                with COUNT_LOCK:
                    REQUEST_COUNTS[upstream_model] = REQUEST_COUNTS.get(upstream_model, 0) + 1
                    LAST_REQUESTS[upstream_model] = {
                        "path": self.path,
                        "headers": {k: v for k, v in self.headers.items()},
                        "body": payload,
                    }
            if upstream_model in ("conformance-concurrency", "conformance-balance"):
                time.sleep(0.5)
            self._json(200, {"id":"chatcmpl-mock","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}})
            return
        self._json(403, {"error":{"message":"unexpected key","type":"invalid_request_error"}})

server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
print(server.server_port, flush=True)
server.serve_forever()
PY
python3 "${mock_server_file}" > "${mock_server_log}" 2>&1 &
mock_server_pid=$!
mock_port=""
for _ in $(seq 1 50); do
  if [[ -s "${mock_server_log}" ]]; then
    mock_port="$(cat "${mock_server_log}")"
    break
  fi
  sleep 0.1
done
if [[ -z "${mock_port}" ]]; then
  echo "FAIL mock upstream did not start" >&2
  exit 1
fi

import_export_suffix="$(date +%s)"
import_export_model_a="conformance-import-export-a-${import_export_suffix}"
import_export_model_b="conformance-import-export-b-${import_export_suffix}"
import_export_channel_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-import-export\",\"provider_type\":\"openai\",\"base_url\":\"http://127.0.0.1:${mock_port}/v1\",\"api_key\":\"sk-good\",\"api_keys\":[\"sk-good\",\"sk-backup\"],\"api_key_mode\":\"polling\",\"models\":[\"${import_export_model_a}\",\"${import_export_model_b}\"],\"model_mapping\":{\"${import_export_model_a}\":\"conformance-multikey\"},\"status_code_mapping\":{\"429\":503},\"param_override\":{\"temperature\":0.2},\"header_override\":{\"X-Conformance\":\"on\"},\"tags\":[\"conformance\",\"batch\"],\"weight\":2,\"priority\":217,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels")"
import_export_channel_id="$(printf '%s' "${import_export_channel_json}" | json_field '["id"]')"
tmp_import_export_channel_ids="${tmp_import_export_channel_ids} ${import_export_channel_id}"
import_export_models_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"models\":[\"${import_export_model_a}\",\"${import_export_model_b}\"],\"type\":\"LLM\",\"billing_unit\":\"token\",\"input_price_per_1k\":0.011,\"output_price_per_1k\":0.022,\"input_cost_per_1k\":0.003,\"output_cost_per_1k\":0.006,\"capability_tags\":[\"chat\",\"batch\"],\"visibility_scope\":\"public\"}" \
  "${base_url}/api/marketplace/models/import")"
import_export_model_ids="$(printf '%s' "${import_export_models_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); print(" ".join(x["id"] for x in data.get("items", [])))')"
tmp_import_export_model_ids="${tmp_import_export_model_ids} ${import_export_model_ids}"
import_export_model_a_id="$(printf '%s' "${import_export_models_json}" | json_model_id "${import_export_model_a}")"
import_export_model_b_id="$(printf '%s' "${import_export_models_json}" | json_model_id "${import_export_model_b}")"

curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"ids\":[\"${import_export_model_a_id}\",\"${import_export_model_b_id}\"],\"enabled\":false,\"input_price_per_1k\":0.12,\"output_price_per_1k\":0.34}" \
  "${base_url}/api/marketplace/models/batch" >/dev/null
curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/models" | MODEL_A="${import_export_model_a}" MODEL_B="${import_export_model_b}" python3 -c '
import json, os, sys
rows=json.load(sys.stdin)
want={os.environ["MODEL_A"], os.environ["MODEL_B"]}
hits=[x for x in rows if x.get("name") in want]
assert len(hits)==2, hits
for row in hits:
    assert row.get("enabled") is False, row
    assert abs(float(row.get("input_price_per_1k",0))-0.12)<1e-9, row
    assert abs(float(row.get("output_price_per_1k",0))-0.34)<1e-9, row
'
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"ids\":[\"${import_export_model_a_id}\",\"${import_export_model_b_id}\"],\"enabled\":true}" \
  "${base_url}/api/marketplace/models/batch" >/dev/null
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"models\":[\"${import_export_model_a}\"],\"type\":\"LLM\",\"billing_unit\":\"token\",\"input_price_per_1k\":9.99,\"output_price_per_1k\":8.88,\"input_cost_per_1k\":7.77,\"output_cost_per_1k\":6.66,\"visibility_scope\":\"private\"}" \
  "${base_url}/api/marketplace/models/import" >/dev/null
curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/models" | MODEL_A="${import_export_model_a}" python3 -c '
import json, os, sys
row=next(x for x in json.load(sys.stdin) if x.get("name")==os.environ["MODEL_A"])
assert abs(float(row.get("input_price_per_1k",0))-0.12)<1e-9, row
assert abs(float(row.get("output_price_per_1k",0))-0.34)<1e-9, row
assert abs(float(row.get("input_cost_per_1k",0))-0.003)<1e-9, row
assert abs(float(row.get("output_cost_per_1k",0))-0.006)<1e-9, row
assert row.get("visibility_scope")=="public", row
'
override_key_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-channel-overrides\",\"model_allowlist\":[\"${import_export_model_a}\"],\"token_quota\":1000000,\"rate_limit_per_min\":60,\"tpm\":60000}" \
  "${base_url}/api/marketplace/keys")"
tmp_group_key_ids="${tmp_group_key_ids} $(printf '%s' "${override_key_json}" | json_field '["id"]')"
override_key="$(printf '%s' "${override_key_json}" | json_field '["key_value"]')"
curl -fsS -H "Authorization: Bearer ${override_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${import_export_model_a}\",\"messages\":[{\"role\":\"user\",\"content\":\"check channel overrides\"}],\"temperature\":0.9,\"max_tokens\":9}" \
  "${base_url}/v1/chat/completions" >/dev/null
override_last_file="$(mktemp)"
curl -fsS "http://127.0.0.1:${mock_port}/__last?model=conformance-multikey" > "${override_last_file}"
python3 - "${override_last_file}" <<'PY'
import json, sys
data=json.load(open(sys.argv[1]))
body=data.get("body") or {}
headers=data.get("headers") or {}
if abs(float(body.get("temperature", -1))-0.2) > 1e-9:
    raise SystemExit(f"FAIL channel param override temperature not applied: {body}")
if int(body.get("max_tokens", 0)) != 9:
    raise SystemExit(f"FAIL channel param override changed caller max_tokens unexpectedly: {body}")
if headers.get("X-Conformance") != "on":
    raise SystemExit(f"FAIL channel header override not applied: {headers}")
if str(headers.get("Authorization", "")).strip() != "Bearer sk-good":
    raise SystemExit(f"FAIL channel header override must not replace Authorization: {headers.get('Authorization')}")
PY
rm -f "${override_last_file}"

curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"ids\":[\"${import_export_channel_id}\"],\"enabled\":false}" \
  "${base_url}/api/marketplace/channels/batch" >/dev/null
curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/channels" | CHANNEL_ID="${import_export_channel_id}" python3 -c 'import json,os,sys; rows=json.load(sys.stdin); row=next(x for x in rows if x["id"]==os.environ["CHANNEL_ID"]); assert row.get("enabled") is False and row.get("health_status")=="manually_disabled", row'
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"ids\":[\"${import_export_channel_id}\"],\"enabled\":true}" \
  "${base_url}/api/marketplace/channels/batch" >/dev/null

models_export_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"ids\":[\"${import_export_model_a_id}\"]}" \
  "${base_url}/api/marketplace/models/export")"
printf '%s' "${models_export_json}" | MODEL_A="${import_export_model_a}" MODEL_B="${import_export_model_b}" python3 -c '
import json, os, sys
data=json.load(sys.stdin)
assert data.get("total")==1 and len(data.get("items",[]))==1, data
item=data["items"][0]
assert item.get("name")==os.environ["MODEL_A"], item
assert not item.get("id") and not item.get("provider_id") and not item.get("rate_group_id"), item
assert os.environ["MODEL_B"] not in json.dumps(data), data
'

channels_export_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"ids\":[\"${import_export_channel_id}\"]}" \
  "${base_url}/api/marketplace/channels/export")"
printf '%s' "${channels_export_json}" | CHANNEL_NAME="conformance-import-export" python3 -c '
import json, os, sys
data=json.load(sys.stdin)
text=json.dumps(data)
for leaked in ("sk-good", "sk-backup"):
    assert leaked not in text, text
assert data.get("total")==1 and len(data.get("items",[]))==1, data
item=data["items"][0]
assert item.get("name")==os.environ["CHANNEL_NAME"], item
assert not item.get("id") and not item.get("api_key") and not item.get("api_keys"), item
assert item.get("api_key_set") is True, item
assert item.get("model_mapping", {}).get(next(iter(item.get("model_mapping", {})), "")) == "conformance-multikey", item
'

imported_channel_name="conformance-import-export-copy-${import_export_suffix}"
channel_import_json="$(printf '%s' "${channels_export_json}" | IMPORTED_CHANNEL_NAME="${imported_channel_name}" python3 -c '
import json, os, sys
data=json.load(sys.stdin)
items=data.get("items", [])
for item in items:
    item["name"]=os.environ["IMPORTED_CHANNEL_NAME"]
    item["api_key"]="sk-good"
print(json.dumps({"channels": items}))
' | curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' --data-binary @- "${base_url}/api/marketplace/channels/import")"
imported_channel_id="$(printf '%s' "${channel_import_json}" | json_field '["items"][0]["id"]')"
tmp_import_export_channel_ids="${tmp_import_export_channel_ids} ${imported_channel_id}"
curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/channels" | IMPORTED_CHANNEL_ID="${imported_channel_id}" python3 -c 'import json,os,sys; rows=json.load(sys.stdin); row=next(x for x in rows if x["id"]==os.environ["IMPORTED_CHANNEL_ID"]); assert row.get("enabled") is True and row.get("api_key_set") is True and row.get("models"), row'
curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/models" | MODEL_A="${import_export_model_a}" MODEL_B="${import_export_model_b}" python3 -c 'import json,os,sys; rows=json.load(sys.stdin); names={x.get("name") for x in rows}; assert os.environ["MODEL_A"] in names and os.environ["MODEL_B"] in names, names'

concurrency_suffix="$(date +%s)"
concurrency_model="conformance-concurrency-${concurrency_suffix}"
concurrency_channel_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-quota-concurrency\",\"provider_type\":\"openai\",\"base_url\":\"http://127.0.0.1:${mock_port}/v1\",\"api_key\":\"sk-good\",\"models\":[\"${concurrency_model}\"],\"model_mapping\":{\"${concurrency_model}\":\"conformance-concurrency\"},\"weight\":1,\"priority\":260,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels")"
tmp_concurrency_channel_id="$(printf '%s' "${concurrency_channel_json}" | json_field '["id"]')"
tmp_concurrency_model_id="$(curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/models" | CONCURRENCY_MODEL="${concurrency_model}" python3 -c 'import json,os,sys; name=os.environ["CONCURRENCY_MODEL"]; data=json.load(sys.stdin); print(next(x["id"] for x in data if x["name"] == name))')"
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"id\":\"${tmp_concurrency_model_id}\",\"name\":\"${concurrency_model}\",\"display_name\":\"${concurrency_model}\",\"upstream_model_name\":\"conformance-concurrency\",\"type\":\"LLM\",\"billing_unit\":\"token\",\"input_price_per_1k\":0,\"output_price_per_1k\":0,\"supports_stream\":true,\"enabled\":true}" \
  "${base_url}/api/marketplace/models/update" >/dev/null
concurrency_key_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-quota-concurrency-key\",\"model_allowlist\":[\"${concurrency_model}\"],\"token_quota\":1000000,\"rate_limit_per_min\":60,\"tpm\":60000}" \
  "${base_url}/api/marketplace/keys")"
tmp_concurrency_key_id="$(printf '%s' "${concurrency_key_json}" | json_field '["id"]')"
concurrency_key="$(printf '%s' "${concurrency_key_json}" | json_field '["key_value"]')"
concurrency_user_id="$(printf '%s' "${concurrency_key_json}" | json_field '["user_id"]')"
quota_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"user_id\":\"${concurrency_user_id}\",\"model_id\":\"${tmp_concurrency_model_id}\",\"token_limit\":2,\"enabled\":true}" \
  "${base_url}/api/marketplace/quotas")"
tmp_quota_id="$(printf '%s' "${quota_json}" | json_field '["id"]')"
concurrency_status_a="$(mktemp)"
concurrency_status_b="$(mktemp)"
concurrency_body_a="$(mktemp)"
concurrency_body_b="$(mktemp)"
(curl -sS -o "${concurrency_body_a}" -w '%{http_code}' -H "Authorization: Bearer ${concurrency_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${concurrency_model}\",\"messages\":[{\"role\":\"user\",\"content\":\"x\"}],\"max_tokens\":1}" \
  "${base_url}/v1/chat/completions" > "${concurrency_status_a}") &
concurrency_pid_a=$!
sleep 0.05
(curl -sS -o "${concurrency_body_b}" -w '%{http_code}' -H "Authorization: Bearer ${concurrency_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${concurrency_model}\",\"messages\":[{\"role\":\"user\",\"content\":\"x\"}],\"max_tokens\":1}" \
  "${base_url}/v1/chat/completions" > "${concurrency_status_b}") &
concurrency_pid_b=$!
wait "${concurrency_pid_a}"
wait "${concurrency_pid_b}"
python3 - "${concurrency_status_a}" "${concurrency_status_b}" <<'PY'
import sys
statuses=[open(sys.argv[1]).read().strip(), open(sys.argv[2]).read().strip()]
if sorted(statuses) != ["200", "429"]:
    raise SystemExit(f"FAIL quota concurrency status: {statuses}, want one 200 and one 429")
PY
concurrency_counts_file="$(mktemp)"
curl -fsS "http://127.0.0.1:${mock_port}/__counts" > "${concurrency_counts_file}"
python3 - "${concurrency_counts_file}" <<'PY'
import json,sys
data=json.load(open(sys.argv[1]))
count=int(data.get("conformance-concurrency", 0))
if count != 1:
    raise SystemExit(f"FAIL quota concurrency upstream count: {count}, want 1")
PY
rm -f "${concurrency_status_a}" "${concurrency_status_b}" "${concurrency_body_a}" "${concurrency_body_b}" "${concurrency_counts_file}"
curl -fsS -b "${cookie_file}" -X DELETE "${base_url}/api/marketplace/quotas/${tmp_quota_id}" >/dev/null || true
tmp_quota_id=""

balance_suffix="$(date +%s)"
balance_model="conformance-balance-${balance_suffix}"
balance_channel_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-balance-concurrency\",\"provider_type\":\"openai\",\"base_url\":\"http://127.0.0.1:${mock_port}/v1\",\"api_key\":\"sk-good\",\"models\":[\"${balance_model}\"],\"model_mapping\":{\"${balance_model}\":\"conformance-balance\"},\"weight\":1,\"priority\":259,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels")"
tmp_balance_channel_id="$(printf '%s' "${balance_channel_json}" | json_field '["id"]')"
tmp_balance_model_id="$(curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/models" | BALANCE_MODEL="${balance_model}" python3 -c 'import json,os,sys; name=os.environ["BALANCE_MODEL"]; data=json.load(sys.stdin); print(next(x["id"] for x in data if x["name"] == name))')"
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"id\":\"${tmp_balance_model_id}\",\"name\":\"${balance_model}\",\"display_name\":\"${balance_model}\",\"upstream_model_name\":\"conformance-balance\",\"type\":\"LLM\",\"billing_unit\":\"token\",\"input_price_per_1k\":500,\"output_price_per_1k\":500,\"supports_stream\":true,\"enabled\":true}" \
  "${base_url}/api/marketplace/models/update" >/dev/null
balance_user="conformance-balance-user-${balance_suffix}"
balance_pass="conformance-balance-pass-${balance_suffix}"
balance_user_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"username\":\"${balance_user}\",\"password\":\"${balance_pass}\",\"display_name\":\"Conformance Balance User\"}" \
  "${base_url}/api/marketplace/users")"
tmp_balance_user_id="$(printf '%s' "${balance_user_json}" | json_field '["id"]')"
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d '{"amount":1,"kind":"conformance_credit","description":"conformance balance concurrency"}' \
  "${base_url}/api/marketplace/users/${tmp_balance_user_id}/balance" >/dev/null
curl -fsS -c "${user_cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"username\":\"${balance_user}\",\"password\":\"${balance_pass}\"}" \
  "${base_url}/api/marketplace/auth/login" >/dev/null
balance_key_json="$(curl -fsS -b "${user_cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-balance-concurrency-key\",\"model_allowlist\":[\"${balance_model}\"],\"token_quota\":1000000,\"rate_limit_per_min\":60,\"tpm\":60000}" \
  "${base_url}/api/marketplace/keys")"
tmp_balance_key_id="$(printf '%s' "${balance_key_json}" | json_field '["id"]')"
balance_key="$(printf '%s' "${balance_key_json}" | json_field '["key_value"]')"
balance_status_a="$(mktemp)"
balance_status_b="$(mktemp)"
balance_body_a="$(mktemp)"
balance_body_b="$(mktemp)"
(curl -sS -o "${balance_body_a}" -w '%{http_code}' -H "Authorization: Bearer ${balance_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${balance_model}\",\"messages\":[{\"role\":\"user\",\"content\":\"x\"}],\"max_tokens\":1}" \
  "${base_url}/v1/chat/completions" > "${balance_status_a}") &
balance_pid_a=$!
sleep 0.05
(curl -sS -o "${balance_body_b}" -w '%{http_code}' -H "Authorization: Bearer ${balance_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${balance_model}\",\"messages\":[{\"role\":\"user\",\"content\":\"x\"}],\"max_tokens\":1}" \
  "${base_url}/v1/chat/completions" > "${balance_status_b}") &
balance_pid_b=$!
wait "${balance_pid_a}"
wait "${balance_pid_b}"
python3 - "${balance_status_a}" "${balance_status_b}" <<'PY'
import sys
statuses=[open(sys.argv[1]).read().strip(), open(sys.argv[2]).read().strip()]
if sorted(statuses) != ["200", "402"]:
    raise SystemExit(f"FAIL balance concurrency status: {statuses}, want one 200 and one 402")
PY
balance_counts_file="$(mktemp)"
curl -fsS "http://127.0.0.1:${mock_port}/__counts" > "${balance_counts_file}"
python3 - "${balance_counts_file}" <<'PY'
import json,sys
data=json.load(open(sys.argv[1]))
count=int(data.get("conformance-balance", 0))
if count != 1:
    raise SystemExit(f"FAIL balance concurrency upstream count: {count}, want 1")
PY
curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/users" | BALANCE_USER_ID="${tmp_balance_user_id}" python3 -c 'import json,os,sys; data=json.load(sys.stdin); user=next(x for x in data if x["id"]==os.environ["BALANCE_USER_ID"]); assert float(user.get("balance", 0)) >= -0.000001, user'
rm -f "${balance_status_a}" "${balance_status_b}" "${balance_body_a}" "${balance_body_b}" "${balance_counts_file}"

group_suffix="$(date +%s)"
group_model="conformance-group-${group_suffix}"
group_bad_channel_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-group-blocked\",\"provider_type\":\"openai\",\"base_url\":\"http://127.0.0.1:${mock_port}/v1\",\"api_key\":\"sk-bad\",\"models\":[\"${group_model}\"],\"model_mapping\":{\"${group_model}\":\"conformance-multikey\"},\"weight\":1,\"priority\":240,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels")"
group_good_channel_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-group-allowed\",\"provider_type\":\"openai\",\"base_url\":\"http://127.0.0.1:${mock_port}/v1\",\"api_key\":\"sk-good\",\"models\":[\"${group_model}\"],\"model_mapping\":{\"${group_model}\":\"conformance-multikey\"},\"weight\":1,\"priority\":230,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels")"
group_bad_channel_id="$(printf '%s' "${group_bad_channel_json}" | json_field '["id"]')"
group_good_channel_id="$(printf '%s' "${group_good_channel_json}" | json_field '["id"]')"
tmp_group_channel_ids="${tmp_group_channel_ids} ${group_bad_channel_id} ${group_good_channel_id}"
group_models_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"models\":[\"${group_model}\"],\"type\":\"LLM\",\"billing_unit\":\"token\",\"input_price_per_1k\":1,\"output_price_per_1k\":1,\"input_cost_per_1k\":0.25,\"output_cost_per_1k\":0.25}" \
  "${base_url}/api/marketplace/models/import")"
group_model_id="$(printf '%s' "${group_models_json}" | json_model_id "${group_model}")"
tmp_group_model_ids="${tmp_group_model_ids} ${group_model_id}"
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"id\":\"${group_model_id}\",\"name\":\"${group_model}\",\"display_name\":\"${group_model}\",\"upstream_model_name\":\"conformance-multikey\",\"type\":\"LLM\",\"billing_unit\":\"token\",\"input_price_per_1k\":1,\"output_price_per_1k\":1,\"input_cost_per_1k\":0.25,\"output_cost_per_1k\":0.25,\"supports_stream\":true,\"enabled\":true}" \
  "${base_url}/api/marketplace/models/update" >/dev/null

group_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance group policy ${group_suffix}\",\"description\":\"group policy conformance\",\"price_ratio\":2,\"model_allowlist\":[\"${group_model}\"],\"channel_allowlist\":[\"${group_good_channel_id}\"],\"rate_limit_per_min\":60,\"tpm\":60000,\"default_balance\":5,\"enabled\":true}" \
  "${base_url}/api/marketplace/user-groups")"
group_id="$(printf '%s' "${group_json}" | json_field '["id"]')"
tmp_group_ids="${tmp_group_ids} ${group_id}"
group_user="conformance-group-user-${group_suffix}"
group_pass="conformance-group-pass-${group_suffix}"
group_user_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"username\":\"${group_user}\",\"password\":\"${group_pass}\",\"display_name\":\"Conformance Group User\",\"group_id\":\"${group_id}\"}" \
  "${base_url}/api/marketplace/users")"
group_user_id="$(printf '%s' "${group_user_json}" | json_field '["id"]')"
tmp_group_user_ids="${tmp_group_user_ids} ${group_user_id}"
curl -fsS -c "${group_cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"username\":\"${group_user}\",\"password\":\"${group_pass}\"}" \
  "${base_url}/api/marketplace/auth/login" >/dev/null
group_key_json="$(curl -fsS -b "${group_cookie_file}" -H 'Content-Type: application/json' \
  -d '{"name":"conformance-group-key","token_quota":1000000,"rate_limit_per_min":60,"tpm":60000}' \
  "${base_url}/api/marketplace/keys")"
group_key_id="$(printf '%s' "${group_key_json}" | json_field '["id"]')"
group_key="$(printf '%s' "${group_key_json}" | json_field '["key_value"]')"
tmp_group_key_ids="${tmp_group_key_ids} ${group_key_id}"

group_models_visible="$(curl -fsS -H "Authorization: Bearer ${group_key}" "${base_url}/v1/models")"
echo "${group_models_visible}" | GROUP_MODEL="${group_model}" LIVE_MODEL="${model_name}" python3 -c 'import json,os,sys; data=json.load(sys.stdin); ids=[x.get("id","") for x in data.get("data",[])]; assert os.environ["GROUP_MODEL"] in ids, data; assert os.environ["LIVE_MODEL"] not in ids, ids'
group_block_status="$(curl -sS -o /tmp/mkt-group-model-block.json -w '%{http_code}' -H "Authorization: Bearer ${group_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${model_name}\",\"messages\":[{\"role\":\"user\",\"content\":\"x\"}],\"max_tokens\":1}" \
  "${base_url}/v1/chat/completions")"
require_status "403" "${group_block_status}" "user group model allowlist rejected"
grep -q 'model not allowed by user group' /tmp/mkt-group-model-block.json
group_chat_json="$(curl -fsS -H "Authorization: Bearer ${group_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${group_model}\",\"messages\":[{\"role\":\"user\",\"content\":\"ok\"}],\"max_tokens\":1}" \
  "${base_url}/v1/chat/completions")"
echo "${group_chat_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["choices"] and data["usage"]["total_tokens"] == 2, data'
curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/usage?user_id=${group_user_id}" | GROUP_MODEL="${group_model}" GOOD_CHANNEL="${group_good_channel_id}" python3 -c 'import json,os,sys; data=json.load(sys.stdin); rows=[x for x in data if x.get("model")==os.environ["GROUP_MODEL"]]; assert rows, data; row=rows[0]; assert row.get("channel_id")==os.environ["GOOD_CHANNEL"], row; assert abs(float(row.get("total_revenue",0))-0.004) < 0.000001, row'

rpm_group_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance group rpm ${group_suffix}\",\"price_ratio\":1,\"model_allowlist\":[\"${group_model}\"],\"channel_allowlist\":[\"${group_good_channel_id}\"],\"rate_limit_per_min\":1,\"tpm\":60000,\"default_balance\":5,\"enabled\":true}" \
  "${base_url}/api/marketplace/user-groups")"
rpm_group_id="$(printf '%s' "${rpm_group_json}" | json_field '["id"]')"
tmp_group_ids="${tmp_group_ids} ${rpm_group_id}"
rpm_user="conformance-rpm-user-${group_suffix}"
rpm_pass="conformance-rpm-pass-${group_suffix}"
rpm_user_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"username\":\"${rpm_user}\",\"password\":\"${rpm_pass}\",\"display_name\":\"Conformance RPM User\",\"group_id\":\"${rpm_group_id}\"}" \
  "${base_url}/api/marketplace/users")"
rpm_user_id="$(printf '%s' "${rpm_user_json}" | json_field '["id"]')"
tmp_group_user_ids="${tmp_group_user_ids} ${rpm_user_id}"
curl -fsS -c "${group_cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"username\":\"${rpm_user}\",\"password\":\"${rpm_pass}\"}" \
  "${base_url}/api/marketplace/auth/login" >/dev/null
rpm_key_json="$(curl -fsS -b "${group_cookie_file}" -H 'Content-Type: application/json' \
  -d '{"name":"conformance-rpm-key","token_quota":1000000,"rate_limit_per_min":60,"tpm":60000}' \
  "${base_url}/api/marketplace/keys")"
rpm_key_id="$(printf '%s' "${rpm_key_json}" | json_field '["id"]')"
rpm_key="$(printf '%s' "${rpm_key_json}" | json_field '["key_value"]')"
tmp_group_key_ids="${tmp_group_key_ids} ${rpm_key_id}"
curl -fsS -H "Authorization: Bearer ${rpm_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${group_model}\",\"messages\":[{\"role\":\"user\",\"content\":\"one\"}],\"max_tokens\":1}" \
  "${base_url}/v1/chat/completions" >/dev/null
rpm_status="$(curl -sS -o /tmp/mkt-group-rpm.json -w '%{http_code}' -H "Authorization: Bearer ${rpm_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${group_model}\",\"messages\":[{\"role\":\"user\",\"content\":\"two\"}],\"max_tokens\":1}" \
  "${base_url}/v1/chat/completions")"
require_status "429" "${rpm_status}" "user group rpm rejected"
grep -q 'rate limit exceeded' /tmp/mkt-group-rpm.json

tpm_group_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance group tpm ${group_suffix}\",\"price_ratio\":1,\"model_allowlist\":[\"${group_model}\"],\"channel_allowlist\":[\"${group_good_channel_id}\"],\"rate_limit_per_min\":60,\"tpm\":1,\"default_balance\":5,\"enabled\":true}" \
  "${base_url}/api/marketplace/user-groups")"
tpm_group_id="$(printf '%s' "${tpm_group_json}" | json_field '["id"]')"
tmp_group_ids="${tmp_group_ids} ${tpm_group_id}"
tpm_user="conformance-tpm-user-${group_suffix}"
tpm_pass="conformance-tpm-pass-${group_suffix}"
tpm_user_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"username\":\"${tpm_user}\",\"password\":\"${tpm_pass}\",\"display_name\":\"Conformance TPM User\",\"group_id\":\"${tpm_group_id}\"}" \
  "${base_url}/api/marketplace/users")"
tpm_user_id="$(printf '%s' "${tpm_user_json}" | json_field '["id"]')"
tmp_group_user_ids="${tmp_group_user_ids} ${tpm_user_id}"
curl -fsS -c "${group_cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"username\":\"${tpm_user}\",\"password\":\"${tpm_pass}\"}" \
  "${base_url}/api/marketplace/auth/login" >/dev/null
tpm_key_json="$(curl -fsS -b "${group_cookie_file}" -H 'Content-Type: application/json' \
  -d '{"name":"conformance-tpm-key","token_quota":1000000,"rate_limit_per_min":60,"tpm":60000}' \
  "${base_url}/api/marketplace/keys")"
tpm_key_id="$(printf '%s' "${tpm_key_json}" | json_field '["id"]')"
tpm_key="$(printf '%s' "${tpm_key_json}" | json_field '["key_value"]')"
tmp_group_key_ids="${tmp_group_key_ids} ${tpm_key_id}"
tpm_status="$(curl -sS -o /tmp/mkt-group-tpm.json -w '%{http_code}' -H "Authorization: Bearer ${tpm_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${group_model}\",\"messages\":[{\"role\":\"user\",\"content\":\"this request should exceed one estimated token\"}],\"max_tokens\":8}" \
  "${base_url}/v1/chat/completions")"
require_status "429" "${tpm_status}" "user group tpm rejected"
grep -q 'token rate limit exceeded' /tmp/mkt-group-tpm.json

multikey_model="conformance-multikey-$(date +%s)"
multikey_channel_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-multikey\",\"provider_type\":\"openai\",\"base_url\":\"http://127.0.0.1:${mock_port}/v1\",\"api_keys\":[\"sk-bad\",\"sk-good\"],\"api_key_mode\":\"polling\",\"models\":[\"${multikey_model}\"],\"weight\":1,\"priority\":210,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels")"
tmp_multikey_channel_id="$(printf '%s' "${multikey_channel_json}" | json_field '["id"]')"
tmp_multikey_model_id="$(curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/models" | MULTIKEY_MODEL="${multikey_model}" python3 -c 'import json,os,sys; name=os.environ["MULTIKEY_MODEL"]; data=json.load(sys.stdin); print(next(x["id"] for x in data if x["name"] == name))')"
multikey_key_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-multikey-key\",\"model_allowlist\":[\"${multikey_model}\"],\"token_quota\":1000000,\"rate_limit_per_min\":60,\"tpm\":60000}" \
  "${base_url}/api/marketplace/keys")"
tmp_multikey_key_id="$(printf '%s' "${multikey_key_json}" | json_field '["id"]')"
multikey_key="$(printf '%s' "${multikey_key_json}" | json_field '["key_value"]')"
multikey_first_status="$(curl -sS -o /tmp/mkt-multikey-first.json -w '%{http_code}' -H "Authorization: Bearer ${multikey_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${multikey_model}\",\"messages\":[{\"role\":\"user\",\"content\":\"first should disable bad key\"}],\"max_tokens\":8}" \
  "${base_url}/v1/chat/completions")"
require_status "502" "${multikey_first_status}" "multi-key first auth failure"
curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/channels" | CHANNEL_ID="${tmp_multikey_channel_id}" python3 -c 'import json,os,sys; data=json.load(sys.stdin); ch=next(x for x in data if x["id"]==os.environ["CHANNEL_ID"]); states=ch.get("api_key_states") or []; assert states and states[0]["enabled"] is False and states[1]["enabled"] is True, ch'
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"name\":\"conformance-multikey-edited\",\"provider_type\":\"openai\",\"base_url\":\"http://127.0.0.1:${mock_port}/v1\",\"api_key_mode\":\"polling\",\"models\":[\"${multikey_model}\"],\"weight\":2,\"priority\":211,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels/${tmp_multikey_channel_id}" >/dev/null
curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/channels" | CHANNEL_ID="${tmp_multikey_channel_id}" python3 -c 'import json,os,sys; data=json.load(sys.stdin); ch=next(x for x in data if x["id"]==os.environ["CHANNEL_ID"]); states=ch.get("api_key_states") or []; assert ch.get("name")=="conformance-multikey-edited" and ch.get("weight")==2 and ch.get("priority")==211, ch; assert states and states[0]["enabled"] is False and states[1]["enabled"] is True, ch'
multikey_second_json="$(curl -fsS -H "Authorization: Bearer ${multikey_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${multikey_model}\",\"messages\":[{\"role\":\"user\",\"content\":\"second should use good key\"}],\"max_tokens\":8}" \
  "${base_url}/v1/chat/completions")"
echo "${multikey_second_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["choices"] and data["choices"][0]["message"]["content"] == "ok", data'

singlekey_model="conformance-singlekey-auth-$(date +%s)"
singlekey_channel_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-singlekey-auth\",\"provider_type\":\"openai\",\"base_url\":\"http://127.0.0.1:${mock_port}/v1\",\"api_key\":\"sk-bad\",\"models\":[\"${singlekey_model}\"],\"model_mapping\":{\"${singlekey_model}\":\"conformance-multikey\"},\"weight\":1,\"priority\":215,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels")"
tmp_singlekey_channel_id="$(printf '%s' "${singlekey_channel_json}" | json_field '["id"]')"
tmp_singlekey_model_id="$(curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/models" | SINGLEKEY_MODEL="${singlekey_model}" python3 -c 'import json,os,sys; name=os.environ["SINGLEKEY_MODEL"]; data=json.load(sys.stdin); print(next(x["id"] for x in data if x["name"] == name))')"
singlekey_key_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-singlekey-auth-key\",\"model_allowlist\":[\"${singlekey_model}\"],\"token_quota\":1000000,\"rate_limit_per_min\":60,\"tpm\":60000}" \
  "${base_url}/api/marketplace/keys")"
tmp_singlekey_key_id="$(printf '%s' "${singlekey_key_json}" | json_field '["id"]')"
singlekey_key="$(printf '%s' "${singlekey_key_json}" | json_field '["key_value"]')"
singlekey_status="$(curl -sS -o /tmp/mkt-singlekey-auth.json -w '%{http_code}' -H "Authorization: Bearer ${singlekey_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${singlekey_model}\",\"messages\":[{\"role\":\"user\",\"content\":\"single key auth failure should disable channel\"}],\"max_tokens\":8}" \
  "${base_url}/v1/chat/completions")"
require_status "502" "${singlekey_status}" "single-key auth failure proxied"
curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/channels" | CHANNEL_ID="${tmp_singlekey_channel_id}" python3 -c 'import json,os,sys; data=json.load(sys.stdin); ch=next(x for x in data if x["id"]==os.environ["CHANNEL_ID"]); assert ch.get("enabled") is False and ch.get("health_status") == "auto_disabled", ch'
singlekey_models_after="$(curl -fsS -H "Authorization: Bearer ${singlekey_key}" "${base_url}/v1/models")"
echo "${singlekey_models_after}" | SINGLEKEY_MODEL="${singlekey_model}" python3 -c 'import json,os,sys; data=json.load(sys.stdin); ids=[x.get("id") for x in data.get("data", [])]; assert os.environ["SINGLEKEY_MODEL"] not in ids, data'
singlekey_second_status="$(curl -sS -o /tmp/mkt-singlekey-after-disable.json -w '%{http_code}' -H "Authorization: Bearer ${singlekey_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${singlekey_model}\",\"messages\":[{\"role\":\"user\",\"content\":\"disabled channel should not route\"}],\"max_tokens\":8}" \
  "${base_url}/v1/chat/completions")"
require_status "404" "${singlekey_second_status}" "single-key disabled channel not routable"

ability_model="conformance-ability-$(date +%s)"
ability_channel_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-ability\",\"provider_type\":\"openai\",\"base_url\":\"http://127.0.0.1:${mock_port}/v1\",\"api_key\":\"sk-good\",\"models\":[\"${ability_model}\"],\"model_mapping\":{\"${ability_model}\":\"conformance-multikey\"},\"weight\":1,\"priority\":216,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels")"
tmp_ability_channel_id="$(printf '%s' "${ability_channel_json}" | json_field '["id"]')"
tmp_ability_model_id="$(curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/models" | ABILITY_MODEL="${ability_model}" python3 -c 'import json,os,sys; name=os.environ["ABILITY_MODEL"]; data=json.load(sys.stdin); print(next(x["id"] for x in data if x["name"] == name))')"
ability_key_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-ability-key\",\"model_allowlist\":[\"${ability_model}\"],\"token_quota\":1000000,\"rate_limit_per_min\":60,\"tpm\":60000}" \
  "${base_url}/api/marketplace/keys")"
tmp_ability_key_id="$(printf '%s' "${ability_key_json}" | json_field '["id"]')"
ability_key="$(printf '%s' "${ability_key_json}" | json_field '["key_value"]')"
curl -fsS -H "Authorization: Bearer ${ability_key}" "${base_url}/v1/models" | ABILITY_MODEL="${ability_model}" python3 -c 'import json,os,sys; data=json.load(sys.stdin); ids=[x.get("id") for x in data.get("data", [])]; assert os.environ["ABILITY_MODEL"] in ids, data'
ability_first_json="$(curl -fsS -H "Authorization: Bearer ${ability_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${ability_model}\",\"messages\":[{\"role\":\"user\",\"content\":\"ability before disable\"}],\"max_tokens\":8}" \
  "${base_url}/v1/chat/completions")"
echo "${ability_first_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["choices"][0]["message"]["content"] == "ok", data'
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"name\":\"conformance-ability\",\"provider_type\":\"openai\",\"base_url\":\"http://127.0.0.1:${mock_port}/v1\",\"models\":[\"${ability_model}\"],\"model_mapping\":{\"${ability_model}\":\"conformance-multikey\"},\"weight\":1,\"priority\":216,\"enabled\":false}" \
  "${base_url}/api/marketplace/channels/${tmp_ability_channel_id}" >/dev/null
curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/channels" | CHANNEL_ID="${tmp_ability_channel_id}" python3 -c 'import json,os,sys; data=json.load(sys.stdin); ch=next(x for x in data if x["id"]==os.environ["CHANNEL_ID"]); assert ch.get("enabled") is False and ch.get("health_status") == "manually_disabled", ch'
curl -fsS -H "Authorization: Bearer ${ability_key}" "${base_url}/v1/models" | ABILITY_MODEL="${ability_model}" python3 -c 'import json,os,sys; data=json.load(sys.stdin); ids=[x.get("id") for x in data.get("data", [])]; assert os.environ["ABILITY_MODEL"] not in ids, data'
ability_disabled_status="$(curl -sS -o /tmp/mkt-ability-disabled.json -w '%{http_code}' -H "Authorization: Bearer ${ability_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${ability_model}\",\"messages\":[{\"role\":\"user\",\"content\":\"ability disabled should not route\"}],\"max_tokens\":8}" \
  "${base_url}/v1/chat/completions")"
require_status "404" "${ability_disabled_status}" "disabled channel ability not routable"
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"name\":\"conformance-ability\",\"provider_type\":\"openai\",\"base_url\":\"http://127.0.0.1:${mock_port}/v1\",\"models\":[\"${ability_model}\"],\"model_mapping\":{\"${ability_model}\":\"conformance-multikey\"},\"weight\":1,\"priority\":216,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels/${tmp_ability_channel_id}" >/dev/null
curl -fsS -H "Authorization: Bearer ${ability_key}" "${base_url}/v1/models" | ABILITY_MODEL="${ability_model}" python3 -c 'import json,os,sys; data=json.load(sys.stdin); ids=[x.get("id") for x in data.get("data", [])]; assert os.environ["ABILITY_MODEL"] in ids, data'
ability_reenabled_json="$(curl -fsS -H "Authorization: Bearer ${ability_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${ability_model}\",\"messages\":[{\"role\":\"user\",\"content\":\"ability after reenable\"}],\"max_tokens\":8}" \
  "${base_url}/v1/chat/completions")"
echo "${ability_reenabled_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["choices"][0]["message"]["content"] == "ok", data'

matrix_suffix="$(date +%s)"
matrix_completion="conformance-completion-${matrix_suffix}"
matrix_response="conformance-response-${matrix_suffix}"
matrix_embedding="conformance-embedding-${matrix_suffix}"
matrix_image="conformance-image-${matrix_suffix}"
matrix_audio="conformance-audio-${matrix_suffix}"
matrix_rerank="conformance-rerank-${matrix_suffix}"
matrix_channel_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-endpoint-matrix\",\"provider_type\":\"openai\",\"base_url\":\"http://127.0.0.1:${mock_port}/v1\",\"api_key\":\"sk-good\",\"models\":[\"${matrix_completion}\",\"${matrix_response}\",\"${matrix_embedding}\",\"${matrix_image}\",\"${matrix_audio}\",\"${matrix_rerank}\"],\"model_mapping\":{\"${matrix_completion}\":\"conformance-completion\",\"${matrix_response}\":\"conformance-response\",\"${matrix_embedding}\":\"conformance-embedding\",\"${matrix_image}\":\"conformance-image\",\"${matrix_audio}\":\"conformance-audio\",\"${matrix_rerank}\":\"conformance-rerank\"},\"weight\":1,\"priority\":220,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels")"
tmp_matrix_channel_id="$(printf '%s' "${matrix_channel_json}" | json_field '["id"]')"
matrix_models_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"models\":[\"${matrix_completion}\",\"${matrix_response}\",\"${matrix_embedding}\",\"${matrix_image}\",\"${matrix_audio}\",\"${matrix_rerank}\"],\"type\":\"text\",\"billing_unit\":\"token\",\"input_price_per_1k\":0,\"output_price_per_1k\":0,\"unit_price\":0}" \
  "${base_url}/api/marketplace/models/import")"
tmp_matrix_model_ids="$(printf '%s' "${matrix_models_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); print(" ".join(x["id"] for x in data.get("items", [])))')"
matrix_completion_id="$(printf '%s' "${matrix_models_json}" | json_model_id "${matrix_completion}")"
matrix_response_id="$(printf '%s' "${matrix_models_json}" | json_model_id "${matrix_response}")"
matrix_embedding_id="$(printf '%s' "${matrix_models_json}" | json_model_id "${matrix_embedding}")"
matrix_image_id="$(printf '%s' "${matrix_models_json}" | json_model_id "${matrix_image}")"
matrix_audio_id="$(printf '%s' "${matrix_models_json}" | json_model_id "${matrix_audio}")"
matrix_rerank_id="$(printf '%s' "${matrix_models_json}" | json_model_id "${matrix_rerank}")"
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"id\":\"${matrix_completion_id}\",\"name\":\"${matrix_completion}\",\"display_name\":\"${matrix_completion}\",\"upstream_model_name\":\"conformance-completion\",\"type\":\"LLM\",\"billing_unit\":\"token\",\"input_price_per_1k\":0,\"output_price_per_1k\":0,\"enabled\":true}" \
  "${base_url}/api/marketplace/models/update" >/dev/null
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"id\":\"${matrix_response_id}\",\"name\":\"${matrix_response}\",\"display_name\":\"${matrix_response}\",\"upstream_model_name\":\"conformance-response\",\"type\":\"LLM\",\"billing_unit\":\"token\",\"input_price_per_1k\":0,\"output_price_per_1k\":0,\"enabled\":true}" \
  "${base_url}/api/marketplace/models/update" >/dev/null
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"id\":\"${matrix_embedding_id}\",\"name\":\"${matrix_embedding}\",\"display_name\":\"${matrix_embedding}\",\"upstream_model_name\":\"conformance-embedding\",\"type\":\"embedding\",\"billing_unit\":\"token\",\"input_price_per_1k\":0,\"output_price_per_1k\":0,\"enabled\":true}" \
  "${base_url}/api/marketplace/models/update" >/dev/null
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"id\":\"${matrix_image_id}\",\"name\":\"${matrix_image}\",\"display_name\":\"${matrix_image}\",\"upstream_model_name\":\"conformance-image\",\"type\":\"image\",\"billing_unit\":\"image\",\"unit_price\":0.03,\"unit_cost\":0.01,\"enabled\":true}" \
  "${base_url}/api/marketplace/models/update" >/dev/null
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"id\":\"${matrix_audio_id}\",\"name\":\"${matrix_audio}\",\"display_name\":\"${matrix_audio}\",\"upstream_model_name\":\"conformance-audio\",\"type\":\"audio\",\"billing_unit\":\"second\",\"unit_price\":0.02,\"unit_cost\":0.005,\"enabled\":true}" \
  "${base_url}/api/marketplace/models/update" >/dev/null
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"id\":\"${matrix_rerank_id}\",\"name\":\"${matrix_rerank}\",\"display_name\":\"${matrix_rerank}\",\"upstream_model_name\":\"conformance-rerank\",\"type\":\"rerank\",\"billing_unit\":\"request\",\"unit_price\":0.006,\"unit_cost\":0.002,\"enabled\":true}" \
  "${base_url}/api/marketplace/models/update" >/dev/null
matrix_key_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-endpoint-matrix-key\",\"model_allowlist\":[\"${matrix_completion}\",\"${matrix_response}\",\"${matrix_embedding}\",\"${matrix_image}\",\"${matrix_audio}\",\"${matrix_rerank}\"],\"token_quota\":1000000,\"rate_limit_per_min\":60,\"tpm\":60000}" \
  "${base_url}/api/marketplace/keys")"
tmp_matrix_key_id="$(printf '%s' "${matrix_key_json}" | json_field '["id"]')"
matrix_key="$(printf '%s' "${matrix_key_json}" | json_field '["key_value"]')"

completion_json="$(curl -fsS -H "Authorization: Bearer ${matrix_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${matrix_completion}\",\"prompt\":\"complete this\",\"max_tokens\":8}" \
  "${base_url}/v1/completions")"
echo "${completion_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["choices"][0]["text"] == "completion ok" and data["usage"]["total_tokens"] == 5, data'

response_json="$(curl -fsS -H "Authorization: Bearer ${matrix_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${matrix_response}\",\"input\":\"answer with responses api\"}" \
  "${base_url}/v1/responses")"
echo "${response_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["output"][0]["content"][0]["text"] == "responses ok" and data["usage"]["total_tokens"] == 7, data'
curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/usage" | MATRIX_RESPONSE="${matrix_response}" python3 -c 'import json,os,sys; data=json.load(sys.stdin); row=next((x for x in data if x.get("model")==os.environ["MATRIX_RESPONSE"]), None); assert row and row.get("prompt_tokens") == 3 and row.get("completion_tokens") == 4 and row.get("total_tokens") == 7, row or data[:5]'

embedding_json="$(curl -fsS -H "Authorization: Bearer ${matrix_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${matrix_embedding}\",\"input\":\"hello\"}" \
  "${base_url}/v1/embeddings")"
echo "${embedding_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["data"][0]["embedding"] and data["usage"]["total_tokens"] == 3, data'

image_json="$(curl -fsS -H "Authorization: Bearer ${matrix_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${matrix_image}\",\"prompt\":\"draw a square\",\"n\":1}" \
  "${base_url}/v1/images/generations")"
echo "${image_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["data"][0]["url"].startswith("https://"), data'

speech_json="$(curl -fsS -H "Authorization: Bearer ${matrix_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${matrix_audio}\",\"input\":\"hello\"}" \
  "${base_url}/v1/audio/speech")"
echo "${speech_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["duration"] == 2.5 and data["data"], data'

transcription_json="$(curl -fsS -H "Authorization: Bearer ${matrix_key}" \
  -F "model=${matrix_audio}" \
  -F "file=@${mock_server_file};filename=audio.wav;type=audio/wav" \
  "${base_url}/v1/audio/transcriptions")"
echo "${transcription_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["text"] == "ok" and data["duration"] == 1.5, data'

rerank_json="$(curl -fsS -H "Authorization: Bearer ${matrix_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${matrix_rerank}\",\"query\":\"hello\",\"documents\":[\"hello world\",\"other\"]}" \
  "${base_url}/v1/rerank")"
echo "${rerank_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert len(data["results"]) == 2 and data["usage"]["total_tokens"] == 5, data'

curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/usage" | MATRIX_IMAGE="${matrix_image}" MATRIX_AUDIO="${matrix_audio}" MATRIX_RERANK="${matrix_rerank}" python3 -c '
import json, os, sys
rows=json.load(sys.stdin)
def row(model):
    hit=next((x for x in rows if x.get("model")==model), None)
    assert hit, {"missing": model, "rows": rows[:8]}
    return hit
def close(a,b):
    return abs(float(a)-float(b)) < 0.000001
image=row(os.environ["MATRIX_IMAGE"])
assert image.get("billing_unit") == "image" and close(image.get("billable_units",0), 1), image
assert close(image.get("unit_revenue",0), 0.03) and close(image.get("total_revenue",0), 0.03), image
assert close(image.get("unit_cost",0), 0.01) and close(image.get("profit",0), 0.02), image
audio=next((x for x in rows if x.get("model")==os.environ["MATRIX_AUDIO"] and close(x.get("billable_units",0), 2.5)), None)
assert audio, {"missing": os.environ["MATRIX_AUDIO"], "want_units": 2.5, "rows": rows[:8]}
assert audio.get("billing_unit") == "second", audio
assert close(audio.get("total_revenue",0), 0.05) and close(audio.get("total_cost",0), 0.0125), audio
rerank=row(os.environ["MATRIX_RERANK"])
assert rerank.get("billing_unit") == "request" and close(rerank.get("billable_units",0), 1), rerank
assert close(rerank.get("total_revenue",0), 0.006) and close(rerank.get("total_cost",0), 0.002), rerank
'

curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/request-logs?model=${matrix_audio}&limit=10" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert any(x.get("status_code")==200 and x.get("model") for x in data), data'

provider_suffix="$(date +%s)"
provider_claude="conformance-claude-${provider_suffix}"
provider_gemini="conformance-gemini-${provider_suffix}"
provider_ollama="conformance-ollama-${provider_suffix}"
provider_commercial="conformance-commercial-${provider_suffix}"
provider_models_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"models\":[\"${provider_claude}\",\"${provider_gemini}\",\"${provider_ollama}\",\"${provider_commercial}\"],\"type\":\"LLM\",\"billing_unit\":\"token\",\"input_price_per_1k\":0,\"output_price_per_1k\":0,\"unit_price\":0}" \
  "${base_url}/api/marketplace/models/import")"
tmp_provider_model_ids="$(printf '%s' "${provider_models_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); print(" ".join(x["id"] for x in data.get("items", [])))')"
provider_claude_id="$(printf '%s' "${provider_models_json}" | json_model_id "${provider_claude}")"
provider_gemini_id="$(printf '%s' "${provider_models_json}" | json_model_id "${provider_gemini}")"
provider_ollama_id="$(printf '%s' "${provider_models_json}" | json_model_id "${provider_ollama}")"
provider_commercial_id="$(printf '%s' "${provider_models_json}" | json_model_id "${provider_commercial}")"
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"id\":\"${provider_claude_id}\",\"name\":\"${provider_claude}\",\"display_name\":\"${provider_claude}\",\"upstream_model_name\":\"conformance-claude\",\"type\":\"LLM\",\"billing_unit\":\"token\",\"input_price_per_1k\":0,\"output_price_per_1k\":0,\"supports_stream\":true,\"enabled\":true}" \
  "${base_url}/api/marketplace/models/update" >/dev/null
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"id\":\"${provider_gemini_id}\",\"name\":\"${provider_gemini}\",\"display_name\":\"${provider_gemini}\",\"upstream_model_name\":\"conformance-gemini\",\"type\":\"LLM\",\"billing_unit\":\"token\",\"input_price_per_1k\":0,\"output_price_per_1k\":0,\"supports_stream\":true,\"enabled\":true}" \
  "${base_url}/api/marketplace/models/update" >/dev/null
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"id\":\"${provider_ollama_id}\",\"name\":\"${provider_ollama}\",\"display_name\":\"${provider_ollama}\",\"upstream_model_name\":\"conformance-ollama\",\"type\":\"LLM\",\"billing_unit\":\"token\",\"input_price_per_1k\":0,\"output_price_per_1k\":0,\"supports_stream\":true,\"enabled\":true}" \
  "${base_url}/api/marketplace/models/update" >/dev/null
curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' -X PUT \
  -d "{\"id\":\"${provider_commercial_id}\",\"name\":\"${provider_commercial}\",\"display_name\":\"${provider_commercial}\",\"upstream_model_name\":\"conformance-multikey\",\"type\":\"LLM\",\"billing_unit\":\"token\",\"input_price_per_1k\":0,\"output_price_per_1k\":0,\"supports_stream\":true,\"enabled\":true}" \
  "${base_url}/api/marketplace/models/update" >/dev/null

anthropic_channel_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-anthropic\",\"provider_type\":\"anthropic\",\"base_url\":\"http://127.0.0.1:${mock_port}/anthropic\",\"api_key\":\"anthropic-fake-key\",\"models\":[\"${provider_claude}\"],\"model_mapping\":{\"${provider_claude}\":\"conformance-claude\"},\"weight\":1,\"priority\":230,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels")"
gemini_channel_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-gemini\",\"provider_type\":\"gemini\",\"base_url\":\"http://127.0.0.1:${mock_port}\",\"api_key\":\"gemini-fake-key\",\"models\":[\"${provider_gemini}\"],\"model_mapping\":{\"${provider_gemini}\":\"conformance-gemini\"},\"weight\":1,\"priority\":230,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels")"
ollama_channel_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-ollama\",\"provider_type\":\"ollama\",\"base_url\":\"http://127.0.0.1:${mock_port}\",\"api_key\":\"ollama-fake-key\",\"models\":[\"${provider_ollama}\"],\"model_mapping\":{\"${provider_ollama}\":\"conformance-ollama\"},\"weight\":1,\"priority\":230,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels")"
commercial_channel_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-deepseek-compatible\",\"provider_type\":\"deepseek\",\"base_url\":\"http://127.0.0.1:${mock_port}/v1\",\"api_key\":\"sk-good\",\"models\":[\"${provider_commercial}\"],\"model_mapping\":{\"${provider_commercial}\":\"conformance-multikey\"},\"weight\":1,\"priority\":230,\"enabled\":true}" \
  "${base_url}/api/marketplace/channels")"
anthropic_channel_id="$(printf '%s' "${anthropic_channel_json}" | json_field '["id"]')"
gemini_channel_id="$(printf '%s' "${gemini_channel_json}" | json_field '["id"]')"
ollama_channel_id="$(printf '%s' "${ollama_channel_json}" | json_field '["id"]')"
commercial_channel_id="$(printf '%s' "${commercial_channel_json}" | json_field '["id"]')"
tmp_provider_channel_ids="${anthropic_channel_id} ${gemini_channel_id} ${ollama_channel_id} ${commercial_channel_id}"

provider_key_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"conformance-provider-key\",\"model_allowlist\":[\"${provider_claude}\",\"${provider_gemini}\",\"${provider_ollama}\",\"${provider_commercial}\"],\"token_quota\":1000000,\"rate_limit_per_min\":60,\"tpm\":60000}" \
  "${base_url}/api/marketplace/keys")"
tmp_provider_key_id="$(printf '%s' "${provider_key_json}" | json_field '["id"]')"
provider_key="$(printf '%s' "${provider_key_json}" | json_field '["key_value"]')"

anthropic_fetch_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"base_url\":\"http://127.0.0.1:${mock_port}/anthropic\",\"api_key\":\"anthropic-fake-key\",\"provider_type\":\"anthropic\"}" \
  "${base_url}/api/marketplace/channels/fetch-models")"
echo "${anthropic_fetch_json}" | grep -q 'conformance-claude'
gemini_fetch_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"base_url\":\"http://127.0.0.1:${mock_port}\",\"api_key\":\"gemini-fake-key\",\"provider_type\":\"gemini\"}" \
  "${base_url}/api/marketplace/channels/fetch-models")"
echo "${gemini_fetch_json}" | grep -q 'conformance-gemini'
ollama_fetch_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
  -d "{\"base_url\":\"http://127.0.0.1:${mock_port}\",\"api_key\":\"ollama-fake-key\",\"provider_type\":\"ollama\"}" \
  "${base_url}/api/marketplace/channels/fetch-models")"
echo "${ollama_fetch_json}" | grep -q 'conformance-ollama'
for commercial_provider in openrouter deepseek moonshot tongyi zhipu volc cohere; do
  commercial_fetch_json="$(curl -fsS -b "${cookie_file}" -H 'Content-Type: application/json' \
    -d "{\"base_url\":\"http://127.0.0.1:${mock_port}/v1\",\"api_key\":\"sk-good\",\"provider_type\":\"${commercial_provider}\"}" \
    "${base_url}/api/marketplace/channels/fetch-models")"
  echo "${commercial_fetch_json}" | grep -q 'conformance-multikey'
done

anthropic_json="$(curl -fsS -H "Authorization: Bearer ${provider_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${provider_claude}\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}],\"max_tokens\":16}" \
  "${base_url}/v1/chat/completions")"
echo "${anthropic_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["choices"][0]["message"]["content"] == "claude ok" and data["usage"]["total_tokens"] == 7, data'
gemini_json="$(curl -fsS -H "Authorization: Bearer ${provider_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${provider_gemini}\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}],\"max_tokens\":16}" \
  "${base_url}/v1/chat/completions")"
echo "${gemini_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["choices"][0]["message"]["content"] == "gemini ok" and data["usage"]["total_tokens"] == 8, data'
ollama_json="$(curl -fsS -H "Authorization: Bearer ${provider_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${provider_ollama}\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}],\"max_tokens\":16}" \
  "${base_url}/v1/chat/completions")"
echo "${ollama_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["choices"][0]["message"]["content"] == "ollama ok" and data["usage"]["total_tokens"] == 7, data'
commercial_json="$(curl -fsS -H "Authorization: Bearer ${provider_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${provider_commercial}\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}],\"max_tokens\":16}" \
  "${base_url}/v1/chat/completions")"
echo "${commercial_json}" | python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["choices"][0]["message"]["content"] == "ok" and data["usage"]["total_tokens"] == 2, data'

anthropic_stream_file="$(mktemp)"
curl -fsS -H "Authorization: Bearer ${provider_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${provider_claude}\",\"messages\":[{\"role\":\"user\",\"content\":\"stream please\"}],\"max_tokens\":16,\"stream\":true}" \
  "${base_url}/v1/chat/completions" > "${anthropic_stream_file}"
grep -q 'data: ' "${anthropic_stream_file}"
grep -q 'claude stream ok' "${anthropic_stream_file}"
grep -q 'data: \[DONE\]' "${anthropic_stream_file}"
rm -f "${anthropic_stream_file}"

gemini_stream_file="$(mktemp)"
curl -fsS -H "Authorization: Bearer ${provider_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${provider_gemini}\",\"messages\":[{\"role\":\"user\",\"content\":\"stream please\"}],\"max_tokens\":16,\"stream\":true}" \
  "${base_url}/v1/chat/completions" > "${gemini_stream_file}"
grep -q 'data: ' "${gemini_stream_file}"
grep -q 'gemini stream ok' "${gemini_stream_file}"
grep -q 'content_filter' "${gemini_stream_file}"
grep -q 'data: \[DONE\]' "${gemini_stream_file}"
rm -f "${gemini_stream_file}"

curl -fsS -b "${cookie_file}" "${base_url}/api/marketplace/usage" | PROVIDER_CLAUDE="${provider_claude}" PROVIDER_GEMINI="${provider_gemini}" python3 -c '
import json, os, sys
rows=json.load(sys.stdin)
def find(model, prompt, completion, total):
    for row in rows:
        if row.get("model") == model and row.get("prompt_tokens") == prompt and row.get("completion_tokens") == completion and row.get("total_tokens") == total:
            return row
    raise AssertionError({"missing": model, "prompt": prompt, "completion": completion, "total": total, "rows": rows[:12]})
find(os.environ["PROVIDER_CLAUDE"], 5, 4, 9)
find(os.environ["PROVIDER_GEMINI"], 6, 3, 9)
'

anthropic_error_status="$(curl -sS -o /tmp/mkt-anthropic-error.json -w '%{http_code}' -H "Authorization: Bearer ${provider_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${provider_claude}\",\"messages\":[{\"role\":\"user\",\"content\":\"provider error\"}],\"max_tokens\":16}" \
  "${base_url}/v1/chat/completions")"
require_status "400" "${anthropic_error_status}" "anthropic provider error normalized"
python3 - /tmp/mkt-anthropic-error.json <<'PYASSERT'
import json,sys
data=json.load(open(sys.argv[1]))
err=data.get("error", {})
assert err.get("message") == "anthropic provider error", data
assert err.get("type") == "invalid_request_error", data
PYASSERT

gemini_error_status="$(curl -sS -o /tmp/mkt-gemini-error.json -w '%{http_code}' -H "Authorization: Bearer ${provider_key}" -H 'Content-Type: application/json' \
  -d "{\"model\":\"${provider_gemini}\",\"messages\":[{\"role\":\"user\",\"content\":\"provider error\"}],\"max_tokens\":16}" \
  "${base_url}/v1/chat/completions")"
require_status "400" "${gemini_error_status}" "gemini provider error normalized"
python3 - /tmp/mkt-gemini-error.json <<'PYASSERT'
import json,sys
data=json.load(open(sys.argv[1]))
err=data.get("error", {})
assert err.get("message") == "gemini provider error", data
assert err.get("type") == "invalid_request_error", data
PYASSERT

echo "marketplace conformance smoke passed: ${base_url} model=${model_name}"
