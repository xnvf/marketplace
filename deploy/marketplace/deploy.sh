#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENV_FILE="${MARKETPLACE_ENV_FILE:-${ROOT_DIR}/.env}"
COMPOSE_FILE="${MARKETPLACE_COMPOSE_FILE:-${ROOT_DIR}/docker-compose.yml}"
GHCR_USERNAME="${GHCR_USERNAME:-xnvf}"

APP_IMAGE_DEFAULT="ghcr.io/xnvf/marketplace:1.0.1"
POSTGRES_IMAGE_DEFAULT="ghcr.io/xnvf/marketplace-postgres:16-alpine"
CLICKHOUSE_IMAGE_DEFAULT="ghcr.io/xnvf/marketplace-clickhouse:24-alpine"

log() {
  printf '[marketplace-deploy] %s\n' "$*"
}

die() {
  printf '[marketplace-deploy] ERROR: %s\n' "$*" >&2
  exit 1
}

need_cmd() {
  command -v "$1" >/dev/null 2>&1 || die "missing command: $1"
}

read_env_value() {
  local key="$1" fallback="${2:-}"
  if [[ -f "${ENV_FILE}" ]]; then
    local line
    line="$(grep -E "^${key}=" "${ENV_FILE}" | tail -n 1 || true)"
    if [[ -n "${line}" ]]; then
      printf '%s' "${line#*=}"
      return 0
    fi
  fi
  printf '%s' "${fallback}"
}

ensure_files() {
  [[ -f "${COMPOSE_FILE}" ]] || die "docker-compose.yml not found: ${COMPOSE_FILE}"
  if [[ ! -f "${ENV_FILE}" ]]; then
    [[ -f "${ROOT_DIR}/.env.example" ]] || die ".env.example not found: ${ROOT_DIR}/.env.example"
    cp "${ROOT_DIR}/.env.example" "${ENV_FILE}"
    log "created ${ENV_FILE} from .env.example"
    die "edit ${ENV_FILE} first, especially MARKETPLACE_AUTH_PASSWORD, then rerun deploy.sh"
  fi
}

validate_env() {
  local admin_password app_image pg_image ch_image
  admin_password="$(read_env_value MARKETPLACE_AUTH_PASSWORD)"
  app_image="$(read_env_value MARKETPLACE_IMAGE "${APP_IMAGE_DEFAULT}")"
  pg_image="$(read_env_value MARKETPLACE_POSTGRES_IMAGE "${POSTGRES_IMAGE_DEFAULT}")"
  ch_image="$(read_env_value MARKETPLACE_CLICKHOUSE_IMAGE "${CLICKHOUSE_IMAGE_DEFAULT}")"

  [[ -n "${admin_password}" ]] || die "MARKETPLACE_AUTH_PASSWORD is required in ${ENV_FILE}"
  [[ "${admin_password}" != "replace-with-long-random-admin-password" ]] || die "replace MARKETPLACE_AUTH_PASSWORD with a strong password in ${ENV_FILE}"
  [[ "${app_image}" == ghcr.io/xnvf/marketplace:* ]] || die "MARKETPLACE_IMAGE must use ghcr.io/xnvf/marketplace, got ${app_image}"
  [[ "${pg_image}" == ghcr.io/xnvf/marketplace-postgres:* ]] || die "MARKETPLACE_POSTGRES_IMAGE must use ghcr.io/xnvf/marketplace-postgres, got ${pg_image}"
  [[ "${ch_image}" == ghcr.io/xnvf/marketplace-clickhouse:* ]] || die "MARKETPLACE_CLICKHOUSE_IMAGE must use ghcr.io/xnvf/marketplace-clickhouse, got ${ch_image}"
}

login_ghcr() {
  if [[ "${MARKETPLACE_SKIP_GHCR_LOGIN:-}" == "1" ]]; then
    log "skip GHCR login because MARKETPLACE_SKIP_GHCR_LOGIN=1"
    return 0
  fi
  if [[ -n "${GHCR_TOKEN:-}" ]]; then
    printf '%s' "${GHCR_TOKEN}" | docker login ghcr.io -u "${GHCR_USERNAME}" --password-stdin >/dev/null
    log "logged in to ghcr.io as ${GHCR_USERNAME}"
    return 0
  fi
  log "GHCR_TOKEN is not set; using existing Docker login or public package access"
}

compose() {
  docker compose --env-file "${ENV_FILE}" -f "${COMPOSE_FILE}" "$@"
}

wait_health() {
  local port url deadline now
  port="$(read_env_value MARKETPLACE_PORT 28083)"
  url="http://127.0.0.1:${port}/api/health"
  deadline=$((SECONDS + ${MARKETPLACE_HEALTH_TIMEOUT_SECONDS:-120}))
  log "waiting for ${url}"
  while true; do
    if command -v curl >/dev/null 2>&1; then
      if curl -fsS "${url}" >/dev/null 2>&1; then
        log "health check passed: ${url}"
        return 0
      fi
    elif command -v wget >/dev/null 2>&1; then
      if wget -q -O- "${url}" >/dev/null 2>&1; then
        log "health check passed: ${url}"
        return 0
      fi
    else
      log "curl/wget not found; skip HTTP health polling"
      return 0
    fi
    now=${SECONDS}
    if (( now >= deadline )); then
      compose ps || true
      compose logs --tail=120 marketplace || true
      die "health check timed out: ${url}"
    fi
    sleep 3
  done
}

main() {
  need_cmd docker
  docker compose version >/dev/null 2>&1 || die "docker compose plugin is required"
  ensure_files
  validate_env
  login_ghcr
  log "rendering compose config"
  compose config >/dev/null
  log "pulling runtime images"
  # Equivalent direct command: docker compose pull
  compose pull
  log "starting marketplace stack"
  # Equivalent direct command: docker compose up -d
  compose up -d
  compose ps
  wait_health
  log "deployment complete"
}

main "$@"
