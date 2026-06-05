# Marketplace Interface Audit Task

Purpose: keep one auditable inventory for every HTTP surface registered by `internal/control/server.go`, then drive repeated full-interface logic checks from this file.

Audit checklist for every route:
- 认证/权限: public, user session, admin session, Casbin, integration token, API key, or callback signature must match the route purpose.
- 输入校验: required fields, type ranges, enum values, IDs, query pagination, request body size, upstream URL safety, and duplicate-name/race protection.
- 事务/幂等: write paths must be transactional when multiple tables change; payment/callback/redeem/delete/import/batch routes must be idempotent or reject unsafe repeats.
- 敏感字段: API keys, marketplace keys, passwords, tokens, upstream headers, internal IDs, and billing internals must not leak to unauthorized users or logs.
- 错误码: validation 400, auth 401, permission 403, missing 404, duplicate/conflict 409, rate limit 429, upstream 502/504, server 500.
- 缓存/刷新: public/static routes must use intended cache headers; frontend callers must refresh only the changed module.
- 审计状态: `待审计`, `已审计`, or `需修复:<issue>`.

## Immediate High-Risk Audit Queue

1. Marketplace external gateway: `/v1/*`, `/v1/ws`, API key auth, model mapping, quota, billing, settlement, request logs, upstream header/body passthrough.
2. Money and credit: recharge plans/orders/callback, redeem codes, balance transactions, bills, usage settlement.
3. Admin write surfaces: users, groups, keys, models, channels, providers, system settings, risk settings, imports, batches.
4. Integration surfaces: CQYD publish/published/unpublish and pool enroll/task-result.
5. Debug/static surfaces: pprof, downloads, static caching, auth wrapping.

## Marketplace Runtime Routes

| Route | Auth Surface | Expected Methods | Main Logic Risk | 审计状态 |
|---|---|---:|---|---|
| `/` | Public page | GET/HEAD | root/static fallback correctness | 待审计 |
| `/api/health` | Public health | GET | no sensitive internals | 待审计 |
| `/marketplace/` | Public static | GET | cache policy, path traversal | 待审计 |
| `/debug/pprof/` | Debug | GET | production exposure | 已移除 |
| `/debug/pprof/cmdline` | Debug | GET | production exposure | 已移除 |
| `/debug/pprof/profile` | Debug | GET | production exposure, CPU load | 已移除 |
| `/debug/pprof/symbol` | Debug | GET/POST | production exposure | 已移除 |
| `/debug/pprof/trace` | Debug | GET | production exposure, CPU/load | 已移除 |
| `/v1/models` | Marketplace API key | GET/OPTIONS | key auth, user/model group visibility, mapping aliases, policy read fail-closed | 已审计 |
| `/v1/models/` | Marketplace API key | GET/OPTIONS | model detail visibility, mapping aliases, policy read fail-closed | 已审计 |
| `/v1/chat/completions` | Marketplace API key | POST/OPTIONS | routing, quota, billing, streaming settlement, policy read fail-closed | 部分审计 |
| `/v1/completions` | Marketplace API key | POST/OPTIONS | routing, quota, billing, legacy payloads, policy read fail-closed | 部分审计 |
| `/v1/embeddings` | Marketplace API key | POST/OPTIONS | modality, token estimate, billing, policy read fail-closed | 部分审计 |
| `/v1/responses` | Marketplace API key | POST/OPTIONS | OpenAI compatibility, reasoning params, billing, policy read fail-closed | 部分审计 |
| `/v1/images/` | Marketplace API key | POST/OPTIONS | image modality, non-token billing, policy read fail-closed | 部分审计 |
| `/v1/audio/` | Marketplace API key | POST/OPTIONS | audio modality, upload/body limit, policy read fail-closed | 部分审计 |
| `/v1/rerank` | Marketplace API key | POST/OPTIONS | rerank modality, billing, policy read fail-closed | 部分审计 |
| `/v1/reranks` | Marketplace API key | POST/OPTIONS | rerank alias compatibility, policy read fail-closed | 部分审计 |
| `/v1/ws` | Marketplace API key / WS auth setting | GET | WebSocket auth, key expiry/IP allowlist, user state, upgrade limits | 已审计 |
| `/api/marketplace/auth/login` | Public auth | POST | brute force guard, bcrypt/legacy password verify, session persistence | 已审计 |
| `/api/marketplace/auth/logout` | Session optional | POST | session cleanup | 已审计 |
| `/api/marketplace/auth/session` | Cookie session | GET | disabled user invalidation | 已审计 |
| `/api/marketplace/auth/register` | Public auth | POST | registration settings fail-closed, invite transaction, password validation, session persistence | 已审计 |
| `/api/marketplace/auth/profile` | Marketplace session | GET/PUT | user-only fields, settings validation, settings read errors | 已审计 |
| `/api/marketplace/auth/password` | Marketplace session | PUT | old password check, password validation, bcrypt write | 已审计 |
| `/api/marketplace/public-settings` | Public | GET | public payload only, no payment/routing setting leak | 已审计 |
| `/api/marketplace/models` | Session, admin for POST | GET/POST | user visibility, duplicate models, modality validation, commercial values, policy read fail-closed | 已审计 |
| `/api/marketplace/models/` | Admin | DELETE | user cannot delete, cleanup refs, rows affected | 已审计 |
| `/api/marketplace/models/export` | Admin | GET/POST | export no secrets/internal-only data | 待审计 |
| `/api/marketplace/models/import` | Admin | POST | duplicate/race, malformed import, commercial values | 已审计 |
| `/api/marketplace/models/mapping-test` | Admin | POST | mapping resolution correctness | 待审计 |
| `/api/marketplace/models/batch` | Admin | POST | all-or-none, rows affected, commercial values | 已审计 |
| `/api/marketplace/models/update` | Admin | POST | update identity, duplicate prevention, commercial values | 已审计 |
| `/api/marketplace/keys` | Marketplace session | GET/POST | owner scoping, one-time secret, atomic create, allowlist JSON shape | 已审计 |
| `/api/marketplace/keys/` | Marketplace session/admin | GET/PUT/DELETE | owner scoping, reveal, rate-window cleanup, allowlist JSON shape | 已审计 |
| `/api/marketplace/usage` | Marketplace session | GET | user/admin filtering, no cross-user leak | 已审计 |
| `/api/marketplace/request-logs` | Marketplace session | GET | user/admin filtering, request detail redaction | 已审计 |
| `/api/marketplace/audit-events` | Admin | GET | admin-only, detail redaction | 待审计 |
| `/api/marketplace/risk-settings` | Admin | GET/PUT | attack thresholds, invalid values, runtime read fail-closed | 已审计 |
| `/api/marketplace/risk/ip-bans` | Admin | GET/DELETE | ban list cleanup, validation | 待审计 |
| `/api/marketplace/system-options` | Admin | GET/PUT/PATCH | option key allowlist, types, no unsafe defaults | 已审计 |
| `/api/marketplace/system-options/` | Admin | GET/PUT/PATCH | option key path handling | 已审计 |
| `/api/marketplace/system-settings` | Admin | GET/PUT | public/private setting separation, runtime read fail-closed | 已审计 |
| `/api/marketplace/registration` | Admin | GET/PUT | invite-required logic, defaults, settings read fail-closed, default balance validation | 已审计 |
| `/api/marketplace/invites` | Admin | GET/POST | duplicate invite, max uses, expiry, create starts unused | 已审计 |
| `/api/marketplace/invites/` | Admin | DELETE | id validation, rows affected | 已审计 |
| `/api/marketplace/users` | Admin | GET/POST | duplicate username, group refs, initial balance transaction | 部分审计 |
| `/api/marketplace/users/` | Admin | PUT/DELETE plus subroutes | strict child paths, update refs, last admin guard, cleanup, rows affected | 已审计 |
| `/api/marketplace/providers` | Admin | GET/POST | API key redaction, duplicate names | 已审计 |
| `/api/marketplace/providers/` | Admin | PUT/DELETE | secret preservation, model/channel cleanup | 已审计 |
| `/api/marketplace/stats` | Marketplace session | GET | user/admin data split, chart data correctness | 已审计 |
| `/api/marketplace/stats/revenue` | Admin | GET | admin-only revenue, date filters | 待审计 |
| `/api/marketplace/playground/run` | Marketplace session | POST | user model permission, billing bypass, request body redaction | 待审计 |
| `/api/marketplace/channels` | Admin | GET/POST | secret redaction, create models, duplicate/race | 待审计 |
| `/api/marketplace/channels/` | Admin | PUT/DELETE/POST copy | secret preservation, orphan model cleanup, copy no secrets, rows affected | 部分审计 |
| `/api/marketplace/channels/export` | Admin | GET/POST | export no secrets/internal IDs | 待审计 |
| `/api/marketplace/channels/import` | Admin | POST | malformed import, duplicate, secret handling | 待审计 |
| `/api/marketplace/channels/batch` | Admin | POST | all IDs affected, enabled-only patch | 待审计 |
| `/api/marketplace/channels/batch-check` | Admin | POST | upstream load, timeout, health state, all requested IDs must exist | 已审计 |
| `/api/marketplace/channels/sync-models` | Admin | POST | fetched models, mapping a->a, cleanup, all requested IDs must exist | 已审计 |
| `/api/marketplace/channels/check` | Admin | POST | secret use, no leak, timeout | 已审计 |
| `/api/marketplace/channels/fetch-models` | Admin | POST | private upstream guard, no persistence unless requested, no URL secret leak | 已审计 |
| `/api/marketplace/user-groups` | Session, admin for POST | GET/POST | normal-user visibility, group validation | 待审计 |
| `/api/marketplace/user-groups/` | Admin | PUT/DELETE | default guard, assigned-user cleanup | 待审计 |
| `/api/marketplace/rate-groups` | Session, admin for POST | GET/POST | normal-user visibility, non-negative ratios, default normalization | 已审计 |
| `/api/marketplace/rate-groups/` | Admin | PUT/DELETE | default guard, assigned-user fallback, non-negative ratios | 已审计 |
| `/api/marketplace/quotas` | Admin | GET/POST | user/model refs, non-negative limits | 已审计 |
| `/api/marketplace/quotas/` | Admin | DELETE | rows affected, id validation | 已审计 |
| `/api/marketplace/bills` | Marketplace session | GET | user/admin scope, method guard, date validation | 部分审计 |
| `/api/marketplace/recharge/plans` | Session, admin for POST | GET/POST | public visibility, duplicate, negative/NaN/Inf money values | 部分审计 |
| `/api/marketplace/recharge/orders` | Marketplace session | GET/POST | owner scope, pending idempotency, payment method normalization | 部分审计 |
| `/api/marketplace/recharge/orders/` | Admin | POST confirm | strict path, admin-only, idempotent payment | 已审计 |
| `/api/marketplace/recharge/callback` | External callback | POST | signature/auth, idempotent payment, replay | 已审计 |
| `/api/marketplace/redeem-codes` | Session, admin for POST | GET/POST | normal user redeem only, admin create validation, create starts unused | 已审计 |
| `/api/integrations/cqyd/publish` | Integration | POST | service key auth, secret handling | 已审计 |
| `/api/integrations/cqyd/published` | Integration | GET | auth, no private leak | 待审计 |
| `/api/integrations/cqyd/unpublish` | Integration | POST | auth, cleanup | 待审计 |

## Legacy Control Plane Routes

| Route | Auth Surface | Expected Methods | Main Logic Risk | 审计状态 |
|---|---|---:|---|---|
| `/login` | Public page | GET | auth page cache | 待审计 |
| `/admin/` | Admin page | GET | auth wrapping, static path | 待审计 |
| `/dashboard/` | Admin page | GET | auth wrapping, static path | 待审计 |
| `/workspace/` | Admin page | GET | auth wrapping, static path | 待审计 |
| `/downloads/` | Admin page | GET | download exposure/path traversal | 待审计 |
| `/api/auth/login` | Public auth | POST | brute force, session cookie | 待审计 |
| `/api/auth/logout` | Admin session | POST | session cleanup | 待审计 |
| `/api/auth/session` | Admin session | GET | session validation | 待审计 |
| `/api/auth/roles` | Admin session | GET | role leak | 待审计 |
| `/api/auth/oidc/callback` | Public callback | GET | state validation | 待审计 |
| `/api/admin/summary` | Admin session | GET | no secret leak | 待审计 |
| `/api/admin/settings` | Admin session | GET/PUT | setting validation | 待审计 |
| `/api/admin/env-file` | Admin session | GET/PUT | secret exposure/write safety | 待审计 |
| `/api/admin/pools` | Admin session | GET/POST | pool validation | 待审计 |
| `/api/admin/pools/` | Admin session | GET/PUT/DELETE | pool cleanup | 待审计 |
| `/api/admin/enroll/pools` | Admin session | POST | token generation | 待审计 |
| `/api/admin/install-packages` | Admin session | POST | command/input safety | 待审计 |
| `/api/enroll/pool` | Pool enrollment | POST | enrollment token auth | 待审计 |
| `/api/pools/task-result` | Pool agent | POST | agent auth, replay | 待审计 |
| `/api/admin/tenants` | Admin session | GET/POST | duplicate refs | 待审计 |
| `/api/admin/tenants/` | Admin session | GET/PUT/DELETE | cleanup refs | 待审计 |
| `/api/admin/projects` | Admin session | GET/POST | tenant refs | 待审计 |
| `/api/admin/projects/` | Admin session | GET/PUT/DELETE | cleanup refs | 待审计 |
| `/api/admin/users` | Casbin user write | GET/POST | admin-only, duplicate user | 待审计 |
| `/api/admin/users/` | Casbin user write | PUT/DELETE | last admin guard | 待审计 |
| `/api/admin/roles` | Casbin role write | GET/POST | permission validation | 待审计 |
| `/api/admin/roles/` | Casbin role write | PUT/DELETE | assigned-user cleanup | 待审计 |
| `/api/admin/audit-events` | Casbin audit read | GET | audit detail redaction | 待审计 |
| `/api/admin/operation-logs` | Casbin audit read | GET | log redaction | 待审计 |
| `/api/admin/diagnostics` | Admin session | GET | system info leak | 待审计 |
| `/api/admin/connections` | Admin session | GET | connection info leak | 待审计 |
| `/api/admin/policies` | Admin session | GET/PUT | policy escalation | 待审计 |
| `/api/admin/restart` | Admin session | POST | restart protection | 待审计 |
| `/api/admin/api-keys` | Admin session | GET/POST/DELETE | one-time secret, owner scope | 待审计 |
| `/api/admin/quotas` | Admin session | GET/POST | quota validation | 待审计 |
| `/api/admin/quotas/` | Admin session | DELETE | rows affected | 待审计 |
| `/api/admin/workloads` | Admin session | GET | workload info leak | 待审计 |
| `/api/admin/organizations` | Admin session | GET/POST | duplicate org | 待审计 |
| `/api/admin/organizations/` | Admin session | GET/PUT/DELETE | refs cleanup | 待审计 |
| `/api/admin/pool-grants` | Admin session | GET/POST | pool access grants | 待审计 |
| `/api/admin/compute-classes` | Admin session | GET/POST | compute validation | 待审计 |
| `/api/admin/compute-classes/` | Admin session | PUT/DELETE | refs cleanup | 待审计 |
| `/api/admin/project-spaces` | Admin session | GET/POST | project refs | 待审计 |
| `/api/admin/project-spaces/` | Admin session | GET/PUT/DELETE | refs cleanup | 待审计 |
| `/api/admin/ai/model-releases` | Admin session | GET/POST | file/import validation | 待审计 |
| `/api/admin/ai/model-releases/` | Admin session | GET/PUT/DELETE | cleanup artifacts | 待审计 |
| `/api/admin/ai/templates` | Admin session | GET/POST | template validation | 待审计 |
| `/api/admin/ai/templates/` | Admin session | GET/PUT/DELETE | assigned service refs | 待审计 |
| `/api/admin/ai/gateway-services` | Admin session | GET | upstream info leak | 待审计 |
| `/api/admin/ai/services` | Admin session | GET/POST | service deploy validation | 待审计 |
| `/api/admin/ai/services/` | Admin session | GET/PUT/DELETE | lifecycle cleanup | 待审计 |
| `/api/admin/ai/usage` | Admin session | GET | usage scope | 待审计 |
| `/api/admin/ai/organization-quotas` | Admin session | GET/PUT | org quota validation | 待审计 |
| `/api/admin/ai/deploy-specs` | Admin session | GET/POST | deploy spec safety | 待审计 |
| `/api/admin/ai/deployments` | Admin session | GET/POST | deployment lifecycle | 待审计 |
| `/api/admin/marketplace/status` | Admin session | GET | publish status | 待审计 |
| `/api/admin/marketplace/publish` | Admin session | POST | publish auth, secret handling | 待审计 |
| `/api/admin/marketplace/published` | Admin session | GET | published data redaction | 待审计 |
| `/api/admin/marketplace/unpublish` | Admin session | POST | unpublish cleanup | 待审计 |
| `/api/workspace/context` | Admin session | GET | workspace info leak | 待审计 |
| `/api/workspace/resource-password` | Admin session | GET/POST | secret exposure | 待审计 |
| `/api/workspace/storage-quota` | Admin session | GET/POST | quota validation | 待审计 |
| `/api/workspace/model-releases/upload-session` | Admin session | POST | upload auth/size | 待审计 |
| `/api/workspace/model-releases/import-url` | Admin session | POST | SSRF/private URL guard | 待审计 |
| `/api/workspace/model-releases/` | Admin session | GET/POST/DELETE | release detail cleanup | 待审计 |
| `/api/workspace/images` | Admin session | GET/POST | image validation | 待审计 |
| `/api/workspace/images/` | Admin session | GET/DELETE | image cleanup | 待审计 |
| `/api/workspace/startup-scripts` | Admin session | GET/POST | script content safety | 待审计 |
| `/api/workspace/startup-scripts/` | Admin session | GET/PUT/DELETE | script cleanup | 待审计 |
| `/api/workspace/model-square` | Admin session | GET | model catalog visibility | 待审计 |
| `/api/workspace/model-square/` | Admin session | GET/POST | publish/import safety | 待审计 |
| `/api/workspace/registry-info` | Admin session | GET | credential redaction | 待审计 |
| `/api/workspace/storage-usage` | Admin session | GET | usage correctness | 待审计 |
| `/api/workspace/deployment-preflight` | Admin session | POST | validation only, no side effect | 待审计 |
| `/api/workspace/services` | Admin session | GET/POST | service lifecycle | 待审计 |
| `/api/workspace/services/` | Admin session | GET/PUT/DELETE | lifecycle cleanup | 待审计 |
| `/api/dashboard/pools` | Admin session | GET | dashboard data scope | 待审计 |
| `/api/dashboard/pools/` | Admin session | GET | pool detail scope | 待审计 |

## Full-Audit Pass Log

| Pass | Scope | Result |
|---|---|---|
| 2026-06-05 pass-0 | Inventory created from `mux.HandleFunc` plus static/debug routes | 待审计 |
| 2026-06-05 pass-1 | Debug surface `/debug/pprof/*` | 修复: removed raw pprof registration from marketplace runtime |
| 2026-06-05 pass-2 | Money surface recharge callback/redeem/recharge plan values | 修复: reject negative recharge plan amounts and non-positive credit |
| 2026-06-05 pass-3 | Integration CQYD publish | 修复: validate gateway URL before storing provider/channel upstream |
| 2026-06-05 pass-4 | System options registration sync | 修复: handle registration settings read failures before writing mirrored settings |
| 2026-06-05 pass-5 | Model visibility and route-source reads | 修复: return errors when channel/provider/settings reads fail instead of computing with empty sources |
| 2026-06-05 pass-6 | Provider create/update | 修复: validate provider base URL and preserve stored API key when edit omits/empties secret |
| 2026-06-05 pass-7 | Model asset writes and import/batch update | 修复: reject negative or non-finite pricing/cost values across model create/import/update/batch and CQYD publish upsert path |
| 2026-06-05 pass-8 | Auth profile settings | 修复: return 500 on profile settings read failure instead of silently returning empty settings |
| 2026-06-05 pass-9 | Marketplace key create/update | 修复: validate model/IP allowlist raw JSON as string arrays and normalize before storing |
| 2026-06-05 pass-10 | Usage/request logs and bills scope | 修复: enforce GET-only on bills; verified normal user log/usage queries force session user scope |
| 2026-06-05 pass-11 | Invite/redeem code creation | 修复: ignore client-supplied used_count so new invite/redeem codes always start unused |
| 2026-06-05 pass-12 | User update/delete writes | 修复: require rows affected for admin user update/delete so missing users do not return false success |
| 2026-06-05 pass-13 | Rate groups and quotas | 修复: reject negative rate ratios and quota token limits; centralize rate-group default normalization |
| 2026-06-05 pass-14 | WebSocket auth | 修复: when websocket auth is enabled, validate key expiry/IP allowlist and owning user state before upgrade handling |
| 2026-06-05 pass-15 | Effective user policy reads | 修复: return and handle policy read errors so model catalog, gateway proxy, and stats fail closed instead of using an empty policy |
| 2026-06-05 pass-16 | Risk settings | 修复: propagate runtime read/parse errors and reject negative attack thresholds instead of silently disabling risk controls |
| 2026-06-05 pass-17 | Channel lookup SQL parameter | 修复: build model JSON containment parameter via `json.Marshal` instead of hand-concatenating model names |
| 2026-06-05 pass-18 | Deploy configuration hardening | 修复: remove checked-in placeholder secrets, require explicit deploy secrets, and set marketplace container `read_only: true` with `/tmp` tmpfs |
| 2026-06-05 pass-19 | Security scanner remediation | 修复: clear gosec medium+ findings through real fixes and reviewed `#nosec` annotations; full security audit passes with 0 warnings |
| 2026-06-05 pass-20 | Model pricing/cache contract and channel fetch/check URLs | 修复: collapse pricing to input/input-cache-hit/output only, ignore legacy cache-write price fields, and remove sensitive query params from returned upstream URLs |
| 2026-06-05 pass-21 | Channel batch check/sync ID handling | 修复: explicit channel ID batches now require every requested ID to exist instead of silently skipping missing IDs |
| 2026-06-05 pass-22 | Post-fix security regression | 验证: `go test ./...`, `scripts/marketplace_security_audit.sh`, and `scripts/marketplace_security_smoke.sh` pass after pricing and channel batch fixes |
| 2026-06-05 pass-23 | Marketplace scoped stats | 修复: channel health distribution and top-channel rankings are admin-only, preventing normal users from seeing global channel operation data |
| 2026-06-05 pass-24 | Post-stats security regression | 验证: `scripts/marketplace_security_audit.sh` passes with 0 warnings after scoped stats fix |
