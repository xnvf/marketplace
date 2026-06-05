#!/usr/bin/env bash
set -euo pipefail

env_file="${MARKETPLACE_ENV_FILE:-/opt/marketplace/deploy/.env}"
pg_container="${MARKETPLACE_PG_CONTAINER:-cqyd-marketplace-postgres}"

if [[ -f "${env_file}" ]]; then
  set -a
  # shellcheck disable=SC1090
  source "${env_file}"
  set +a
fi

pg_user="${MARKETPLACE_PG_USER:-${MARKETPLACE_CLICKHOUSE_USER:-marketplace}}"
pg_db="${MARKETPLACE_PG_DATABASE:-${MARKETPLACE_PG_DB:-cqyd_marketplace}}"
pg_password="${MARKETPLACE_PG_PASSWORD:-}"

if ! docker ps --format '{{.Names}}' | grep -qx "${pg_container}"; then
  echo "postgres container not running: ${pg_container}" >&2
  exit 1
fi

docker exec -i -e PGPASSWORD="${pg_password}" "${pg_container}" psql -v ON_ERROR_STOP=1 -U "${pg_user}" -d "${pg_db}" <<'SQL'
BEGIN;

CREATE TEMP TABLE repair_orphan_models ON COMMIT DROP AS
WITH model_refs AS (
  SELECT id AS model_id, lower(btrim(name)) AS ref
    FROM marketplace_models
   WHERE btrim(COALESCE(name, '')) <> ''
  UNION
  SELECT id AS model_id, lower(btrim(display_name)) AS ref
    FROM marketplace_models
   WHERE btrim(COALESCE(display_name, '')) <> ''
  UNION
  SELECT id AS model_id, lower(btrim(upstream_model_name)) AS ref
    FROM marketplace_models
   WHERE btrim(COALESCE(upstream_model_name, '')) <> ''
  UNION
  SELECT m.id AS model_id, lower(btrim(alias.value)) AS ref
    FROM marketplace_models m
    CROSS JOIN LATERAL jsonb_array_elements_text(COALESCE(NULLIF(m.aliases_json, ''), '[]')::jsonb) AS alias(value)
   WHERE btrim(alias.value) <> ''
),
served AS (
  SELECT DISTINCT r.model_id
    FROM model_refs r
   WHERE EXISTS (
     SELECT 1
       FROM marketplace_channels c
      WHERE EXISTS (
        SELECT 1
          FROM jsonb_array_elements_text(COALESCE(NULLIF(c.models_json, ''), '[]')::jsonb) AS cm(value)
         WHERE lower(btrim(cm.value)) = r.ref
      )
      OR EXISTS (
        SELECT 1
          FROM jsonb_each_text(COALESCE(NULLIF(c.model_mapping_json, ''), '{}')::jsonb) AS mp(key, value)
         WHERE lower(btrim(mp.key)) = r.ref OR lower(btrim(mp.value)) = r.ref
      )
   )
)
SELECT m.id, m.name, m.display_name, m.upstream_model_name, m.aliases_json
  FROM marketplace_models m
 WHERE COALESCE(NULLIF(m.provider_id, ''), '') = ''
   AND COALESCE(NULLIF(m.capability_tags_json, ''), '[]')::jsonb ? 'api'
   AND NOT EXISTS (SELECT 1 FROM served s WHERE s.model_id = m.id);

CREATE TEMP TABLE repair_orphan_refs ON COMMIT DROP AS
  SELECT lower(btrim(name)) AS ref FROM repair_orphan_models WHERE btrim(COALESCE(name, '')) <> ''
  UNION
  SELECT lower(btrim(display_name)) AS ref FROM repair_orphan_models WHERE btrim(COALESCE(display_name, '')) <> ''
  UNION
  SELECT lower(btrim(upstream_model_name)) AS ref FROM repair_orphan_models WHERE btrim(COALESCE(upstream_model_name, '')) <> ''
  UNION
  SELECT lower(btrim(alias.value)) AS ref
    FROM repair_orphan_models m
    CROSS JOIN LATERAL jsonb_array_elements_text(COALESCE(NULLIF(m.aliases_json, ''), '[]')::jsonb) AS alias(value)
   WHERE btrim(alias.value) <> '';

UPDATE marketplace_user_groups g
   SET model_allowlist_json = COALESCE((
     SELECT jsonb_agg(v.value)
       FROM jsonb_array_elements_text(COALESCE(NULLIF(g.model_allowlist_json, ''), '[]')::jsonb) AS v(value)
      WHERE lower(btrim(v.value)) NOT IN (SELECT ref FROM repair_orphan_refs)
   ), '[]'::jsonb)::text
 WHERE EXISTS (
   SELECT 1
     FROM jsonb_array_elements_text(COALESCE(NULLIF(g.model_allowlist_json, ''), '[]')::jsonb) AS v(value)
    WHERE lower(btrim(v.value)) IN (SELECT ref FROM repair_orphan_refs)
 );

UPDATE marketplace_keys k
   SET model_allowlist_json = COALESCE((
     SELECT jsonb_agg(v.value)
       FROM jsonb_array_elements_text(COALESCE(NULLIF(k.model_allowlist_json, ''), '[]')::jsonb) AS v(value)
      WHERE lower(btrim(v.value)) NOT IN (SELECT ref FROM repair_orphan_refs)
   ), '[]'::jsonb)::text
 WHERE EXISTS (
   SELECT 1
     FROM jsonb_array_elements_text(COALESCE(NULLIF(k.model_allowlist_json, ''), '[]')::jsonb) AS v(value)
    WHERE lower(btrim(v.value)) IN (SELECT ref FROM repair_orphan_refs)
 );

DELETE FROM marketplace_quotas q
 WHERE q.model_id IN (SELECT id FROM repair_orphan_models)
    OR NOT EXISTS (SELECT 1 FROM marketplace_models m WHERE m.id = q.model_id);

DELETE FROM marketplace_abilities a
 WHERE a.model_name IN (SELECT name FROM repair_orphan_models)
    OR NOT EXISTS (SELECT 1 FROM marketplace_channels c WHERE c.id = a.channel_id)
    OR (a.group_id <> '' AND NOT EXISTS (SELECT 1 FROM marketplace_user_groups g WHERE g.id = a.group_id));

DELETE FROM marketplace_models m
 WHERE m.id IN (SELECT id FROM repair_orphan_models);

UPDATE marketplace_models m
   SET provider_id = '', updated_at = NOW()
 WHERE provider_id <> ''
   AND NOT EXISTS (SELECT 1 FROM marketplace_providers p WHERE p.id = m.provider_id);

UPDATE marketplace_users u
   SET group_id = 'default'
 WHERE group_id <> ''
   AND group_id <> 'default'
   AND NOT EXISTS (SELECT 1 FROM marketplace_user_groups g WHERE g.id = u.group_id);

UPDATE marketplace_users u
   SET rate_group_id = 'default'
 WHERE rate_group_id <> ''
   AND rate_group_id <> 'default'
   AND NOT EXISTS (SELECT 1 FROM marketplace_rate_groups rg WHERE rg.id = u.rate_group_id);

UPDATE marketplace_models m
   SET rate_group_id = 'default', updated_at = NOW()
 WHERE rate_group_id <> ''
   AND rate_group_id <> 'default'
   AND NOT EXISTS (SELECT 1 FROM marketplace_rate_groups rg WHERE rg.id = m.rate_group_id);

UPDATE marketplace_users u
   SET model_group_ids_json = COALESCE((
     SELECT jsonb_agg(v.value)
       FROM jsonb_array_elements_text(COALESCE(NULLIF(u.model_group_ids_json, ''), '[]')::jsonb) AS v(value)
      WHERE EXISTS (SELECT 1 FROM marketplace_user_groups g WHERE g.id = v.value)
   ), '[]'::jsonb)::text
 WHERE EXISTS (
   SELECT 1
     FROM jsonb_array_elements_text(COALESCE(NULLIF(u.model_group_ids_json, ''), '[]')::jsonb) AS v(value)
    WHERE NOT EXISTS (SELECT 1 FROM marketplace_user_groups g WHERE g.id = v.value)
 );

SELECT COUNT(*) AS orphan_models_removed FROM repair_orphan_models;

COMMIT;
SQL
