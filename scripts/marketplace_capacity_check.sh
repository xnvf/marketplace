#!/usr/bin/env bash
set -euo pipefail

base_url="${MARKETPLACE_BASE_URL:-http://127.0.0.1:28083}"
env_file="${MARKETPLACE_ENV_FILE:-/opt/marketplace/deploy/.env}"
pg_container="${MARKETPLACE_PG_CONTAINER:-cqyd-marketplace-postgres}"

load_env_file() {
  local file="$1"
  [[ -f "${file}" ]] || return 0
  local line key value
  while IFS= read -r line || [[ -n "${line}" ]]; do
    line="${line%$'\r'}"
    [[ -z "${line}" || "${line}" == \#* || "${line}" != *=* ]] && continue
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
  done < "${file}"
}

load_systemd_environment() {
  command -v systemctl >/dev/null 2>&1 || return 0
  systemctl is-active marketplace >/dev/null 2>&1 || return 0
  local env_text token key value
  env_text="$(systemctl show marketplace --property=Environment --value 2>/dev/null || true)"
  [[ -n "${env_text}" ]] || return 0
  for token in ${env_text}; do
    [[ "${token}" == MARKETPLACE_*"="* ]] || continue
    key="${token%%=*}"
    value="${token#*=}"
    [[ "${key}" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]] || continue
    export "${key}=${value}"
  done
}

get_env_value() {
  local name="$1" def="$2" value=""
  value="${!name:-}"
  if [[ -z "${value}" ]]; then
    value="${def}"
  fi
  printf '%s' "${value}"
}

print_kv() { printf '%-34s %s\n' "$1" "$2"; }
warn() { printf 'WARN  %s\n' "$1" >&2; }
ok() { printf 'OK    %s\n' "$1"; }

load_env_file "${env_file}"
load_systemd_environment

status="$(curl -fsS "${base_url}/api/health" 2>/dev/null || true)"
if [[ "${status}" == *'"status": "ok"'* || "${status}" == *'"status":"ok"'* ]]; then
  ok "marketplace health ${base_url}"
else
  warn "marketplace health check failed for ${base_url}"
fi

max_open="$(get_env_value MARKETPLACE_POSTGRES_MAX_OPEN_CONNS 64)"
max_idle="$(get_env_value MARKETPLACE_POSTGRES_MAX_IDLE_CONNS 32)"
max_life="$(get_env_value MARKETPLACE_POSTGRES_CONN_MAX_LIFETIME_MINUTES 30)"
upstream_idle="$(get_env_value MARKETPLACE_UPSTREAM_MAX_IDLE_CONNS 20000)"
upstream_idle_host="$(get_env_value MARKETPLACE_UPSTREAM_MAX_IDLE_CONNS_PER_HOST 10000)"
upstream_max_host="$(get_env_value MARKETPLACE_UPSTREAM_MAX_CONNS_PER_HOST 0)"
upstream_idle_timeout="$(get_env_value MARKETPLACE_UPSTREAM_IDLE_CONN_TIMEOUT_SECONDS 90)"
print_kv "MARKETPLACE_POSTGRES_MAX_OPEN_CONNS" "${max_open}"
print_kv "MARKETPLACE_POSTGRES_MAX_IDLE_CONNS" "${max_idle}"
print_kv "MARKETPLACE_POSTGRES_CONN_MAX_LIFETIME" "${max_life} min"
print_kv "MARKETPLACE_UPSTREAM_MAX_IDLE_CONNS" "${upstream_idle}"
print_kv "MARKETPLACE_UPSTREAM_MAX_IDLE_CONNS_PER_HOST" "${upstream_idle_host}"
print_kv "MARKETPLACE_UPSTREAM_MAX_CONNS_PER_HOST" "${upstream_max_host}"
print_kv "MARKETPLACE_UPSTREAM_IDLE_CONN_TIMEOUT" "${upstream_idle_timeout} sec"

if [[ "${upstream_idle}" =~ ^[0-9]+$ ]] && (( upstream_idle < 20000 )); then
  warn "MARKETPLACE_UPSTREAM_MAX_IDLE_CONNS is below the 10k concurrency baseline of 20000"
fi
if [[ "${upstream_idle_host}" =~ ^[0-9]+$ ]] && (( upstream_idle_host < 10000 )); then
  warn "MARKETPLACE_UPSTREAM_MAX_IDLE_CONNS_PER_HOST is below the 10k concurrency baseline of 10000"
fi

fd_limit="$(ulimit -n)"
print_kv "shell nofile limit" "${fd_limit}"
if [[ "${fd_limit}" =~ ^[0-9]+$ ]] && (( fd_limit < 65535 )); then
  warn "nofile is below 65535; 10k concurrency usually needs 65535+ on service and proxy"
fi

svc_pid=""
if command -v systemctl >/dev/null 2>&1 && systemctl is-active marketplace >/dev/null 2>&1; then
  svc_pid="$(systemctl show marketplace --property=MainPID --value 2>/dev/null || true)"
  if [[ "${svc_pid}" =~ ^[0-9]+$ && "${svc_pid}" != "0" ]]; then
    proc_limit="$(awk '/Max open files/ {print $4}' "/proc/${svc_pid}/limits" 2>/dev/null || true)"
    print_kv "marketplace service nofile" "${proc_limit:-unknown}"
    if [[ "${proc_limit:-}" =~ ^[0-9]+$ ]] && (( proc_limit < 65535 )); then
      warn "marketplace systemd nofile is below 65535; add LimitNOFILE=1048576"
    fi
  fi
fi

pg_max="unknown"
pg_used="unknown"
if command -v docker >/dev/null 2>&1 && docker ps --format '{{.Names}}' | grep -qx "${pg_container}"; then
  pg_user="${MARKETPLACE_PG_USER:-${MARKETPLACE_CLICKHOUSE_USER:-marketplace}}"
  pg_pass="${MARKETPLACE_PG_PASSWORD:-}"
  pg_db="${MARKETPLACE_PG_DATABASE:-${MARKETPLACE_CLICKHOUSE_DB:-marketplace}}"
  if [[ -n "${pg_user}" && -n "${pg_pass}" ]]; then
    pg_max="$(docker exec -i -e PGPASSWORD="${pg_pass}" "${pg_container}" psql -U "${pg_user}" -d "${pg_db}" -Atc "SHOW max_connections" 2>/dev/null || echo unknown)"
    pg_used="$(docker exec -i -e PGPASSWORD="${pg_pass}" "${pg_container}" psql -U "${pg_user}" -d "${pg_db}" -Atc "SELECT count(*) FROM pg_stat_activity" 2>/dev/null || echo unknown)"
  fi
elif [[ -n "${MARKETPLACE_POSTGRES_DSN:-}" ]] && command -v psql >/dev/null 2>&1; then
  pg_max="$(psql "${MARKETPLACE_POSTGRES_DSN}" -Atc "SHOW max_connections" 2>/dev/null || echo unknown)"
  pg_used="$(psql "${MARKETPLACE_POSTGRES_DSN}" -Atc "SELECT count(*) FROM pg_stat_activity" 2>/dev/null || echo unknown)"
fi
print_kv "postgres max_connections" "${pg_max}"
print_kv "postgres active connections" "${pg_used}"
if [[ "${pg_max}" =~ ^[0-9]+$ && "${max_open}" =~ ^[0-9]+$ ]]; then
  reserve=$(( max_open + 20 ))
  if (( pg_max < reserve )); then
    warn "postgres max_connections (${pg_max}) is close to app pool (${max_open}); keep app pool plus admin/headroom below DB max"
  fi
fi

if command -v k6 >/dev/null 2>&1; then
  ok "k6 installed: $(k6 version | head -1)"
else
  warn "k6 is not installed; install k6 before running gateway load tests"
fi

cat <<'EOF'

Recommended staged load command:
  MARKETPLACE_BASE_URL=http://127.0.0.1:28083 \
  MARKETPLACE_API_KEY=<user-created-key> \
  MARKETPLACE_MODEL=<enabled-model> \
  K6_VUS_1=500 K6_VUS_2=2000 K6_STAGE_1=2m K6_STAGE_2=5m \
  k6 run load/marketplace_k6.js

10k target command after 2k is stable:
  MARKETPLACE_BASE_URL=http://127.0.0.1:28083 \
  MARKETPLACE_API_KEY=<user-created-key> \
  MARKETPLACE_MODEL=<enabled-model> \
  K6_VUS_1=3000 K6_VUS_2=10000 K6_STAGE_1=5m K6_STAGE_2=15m \
  k6 run load/marketplace_k6.js

Watch during load:
  journalctl -u marketplace -f
  docker stats cqyd-marketplace-postgres
  docker exec -it cqyd-marketplace-postgres psql -U <user> -d <db> -c "select count(*), state from pg_stat_activity group by state;"
EOF

cat <<'EOF'

Recommended systemd service hardening/capacity override:
  systemctl edit marketplace

  [Service]
  LimitNOFILE=1048576
  TasksMax=65535
  Environment=MARKETPLACE_POSTGRES_MAX_OPEN_CONNS=512
  Environment=MARKETPLACE_POSTGRES_MAX_IDLE_CONNS=256
  Environment=MARKETPLACE_UPSTREAM_MAX_IDLE_CONNS=20000
  Environment=MARKETPLACE_UPSTREAM_MAX_IDLE_CONNS_PER_HOST=10000
  Environment=MARKETPLACE_UPSTREAM_MAX_CONNS_PER_HOST=0

Then reload and restart:
  systemctl daemon-reload
  systemctl restart marketplace
EOF
