# Marketplace New API / One API Conformance 追踪

更新时间：2026-06-02

本文记录 `docs/marketplace-new-api-gap-task.md` 中全量测试矩阵的自动化覆盖状态。状态以最近一次本地执行为准。

## 最近一次完整通过基线

已通过：

- `bash -n scripts/marketplace_conformance.sh`
- `scripts/marketplace_static_check.sh`
- `go test ./cmd/marketplace ./internal/...`
- `go build -buildvcs=false -o /tmp/marketplace-standalone ./cmd/marketplace`
- `curl -fsS http://127.0.0.1:28083/api/health`
- `MARKETPLACE_ADMIN_PASSWORD='cqyd2026!' MARKETPLACE_UPSTREAM_BASE_URL='http://140.245.56.25:28080/v1' MARKETPLACE_UPSTREAM_API_KEY='<redacted>' MARKETPLACE_TEST_MODEL='qwen3-4b' ./scripts/marketplace_conformance.sh`
- `/marketplace/` 静态文件已部署到 `28083`，`index.html`、CSS、JS 均返回 `no-store`，版本标记为 `20260602-batch-g`。

## 自动化覆盖摘要

### Gateway / Relay

- [x] `/v1/models` 需要 Marketplace key。
- [x] `/v1/models` 只返回 enabled、allowed、routable 模型。
- [x] `/v1/chat/completions` 缺 bearer 返回 OpenAI-style 401。
- [x] 模型不存在返回 OpenAI-style 404。
- [x] CQYD live `qwen3-4b` chat 成功。
- [x] 请求日志包含同一 request id 下的 `attempt` 与 `final`。
- [x] request log attempt 包含 `attempt_index`、`route_reason`、`upstream_status_code`、`api_key_index`。
- [x] Anthropic/Gemini stream usage 结算测试，覆盖 SSE chunk 捕获和 usage 落账。
- [x] `/v1/responses` fake endpoint matrix，覆盖 input_tokens/output_tokens usage 记账。

### Adapter / Endpoint Matrix

- [x] OpenAI-compatible model fetch/check/chat。
- [x] Anthropic fake model fetch/chat/stream/error 归一。
- [x] Gemini fake model fetch/chat/error 归一/stream/safety finish reason。
- [x] Ollama fake model fetch/chat。
- [x] `/v1/completions` fake endpoint matrix。
- [x] `/v1/embeddings` fake endpoint matrix。
- [x] `/v1/images/generations` fake endpoint matrix，覆盖 image 单位计费、成本收入落账。
- [x] `/v1/audio/speech` fake endpoint matrix，覆盖 second 单位计费、成本收入落账。
- [x] `/v1/audio/transcriptions` multipart fake endpoint matrix。
- [x] `/v1/rerank` fake endpoint matrix，覆盖 request 单位计费、成本收入落账。
- [ ] Anthropic/Gemini/Ollama real key live tests 暂不要求。
- [x] OpenRouter/DeepSeek/Moonshot/通义/智谱/火山/Cohere OpenAI-compatible fake model fetch；DeepSeek-compatible 渠道调用闭环。

### Channel / Ability / Routing

- [x] 渠道 fetch-models 使用 provider adapter。
- [x] 渠道 check 使用 provider adapter。
- [x] 模型导入不覆盖已有价格。
- [x] 模型资产治理覆盖：同名/展示名/别名冲突拒绝、`visibility_scope` 参与普通用户目录过滤、重复导入保留已有价格/成本/可见范围。
- [x] 模型映射支持 alias/display/internal/upstream。
- [x] mapping chain 和 cycle protection 单元测试。
- [x] ability 表存在并参与候选渠道查询。
- [x] disabled/manual/auth_failed/circuit_open 渠道从候选排除。
- [x] priority/weight 路由单元测试。
- [x] 多 key 跳过 disabled key。
- [x] 多 key auth failure isolation smoke。
- [x] ability 禁用/恢复后 `/v1/models` 可见性和 chat 路由一致。
- [x] 单 key 401 自动禁用、不可路由模型 404 端到端 conformance；cooldown 后恢复由 channel/key 单元测试覆盖。
- [x] 渠道编辑不丢 key、多 key 状态保存 conformance。
- [x] 模型批量启停/改价 conformance。
- [x] 渠道批量启停 conformance。
- [x] 模型导出支持筛选且不携带内部 provider/rate group ID。
- [x] 渠道导出支持筛选且不泄露 API key / 多 key secret。
- [x] 渠道导入闭环，导入后自动补缺模型资产并可继续参与路由治理。
- [x] 渠道参数/Header 覆盖端到端：mock upstream 观测到 `param_override` 覆盖请求参数、`header_override` 到达上游，且不能替换 Authorization。

### Auth / Users / Keys / Groups

- [x] admin/user API 边界 smoke。
- [x] 普通用户可查看自己的 keys/usage/bills/request-logs。
- [x] 普通用户禁止 channels/users/settings/stats 等管理 API。
- [x] key token quota preflight。
- [x] model quota preflight。
- [x] key RPM/TPM/IP/expiry 单元测试存在。
- [x] 禁用用户网关调用 conformance。
- [x] 过期 key / 禁用 key / IP allowlist 端到端 conformance。
- [x] key model_allowlist 端到端 conformance。
- [x] 用户组 model/channel allowlist、默认余额、倍率、组 RPM/TPM 端到端 conformance。
- [x] RPM 令牌桶按时间渐进补充的单元测试。
- [x] 注册开关、邀请码必填、邀请码 max uses、默认用户组/余额 conformance。
- [x] 风控 IP 黑名单、敏感词、失败次数封禁端到端 conformance。

### Billing / Wallet / Quota

- [x] 免费模型不要求正余额。
- [x] 收费模型正余额检查。
- [x] 余额并发预扣一致性测试：两个并发收费请求在余额只够一次时只允许一次进入 fake upstream，另一次网关侧 402，用户余额不为负。
- [x] 失败上游预扣退款 smoke。
- [x] unlimited model quota deduct consistency 单元测试。
- [x] usage/bill 基础写入。
- [x] 模型 quota 并发一致性测试：上游调用前原子预占，两个并发请求在 quota 只够一次时只允许一次打到 fake upstream，另一次网关侧 429。
- [x] 图片/音频/rerank 非 token 单位扣费 conformance。
- [x] Anthropic/Gemini stream usage 结算 conformance。
- [x] 账单 CSV secret/内部 ID 脱敏和利润一致性：CSV 不原样导出长内部 ID，账单明细 profit 按 total_revenue-total_cost 聚合。
- [x] 充值/兑换码端到端：普通用户下单、管理员确认入账且二次确认拒绝、兑换码次数上限和过期拒绝。

### Logs / Audit / Security

- [x] request logs 包含 request/upstream id、channel/provider、group、stream、retry、attempt/final、precharge/settlement、error_type。
- [x] request logs 普通用户只能查自己。
- [x] request logs 支持 `created_from` / `created_to` 时间范围筛选，前端请求日志页已接入开始/结束时间控件。
- [x] key list 不返回完整 key。
- [x] 常见 secret redaction helper 单元测试。
- [x] audit logs 对 channel key/header override/param override 脱敏端到端；独立 Marketplace 自动初始化 `audit_events`，前端审计页读取 `/api/marketplace/audit-events`。
- [x] CSV 导出脱敏接口级 conformance：账单明细 CSV 不导出完整 user/key/channel 长内部 ID。
- [x] request logs 时间范围筛选。

### Frontend / Product

- [x] 登录页和主 SPA JS 语法检查。
- [x] 普通用户 request-logs 入口和筛选降级。
- [x] 请求日志显示 attempt/final、上游状态、Key index。
- [x] Playground 成功结果保留平台 request id 和 upstream request id，结果卡片可直接跳转请求日志。
- [x] 静态资源不再登录前探测 `/api/marketplace/stats`，避免旧页面闪现；资源版本和 no-cache/no-store 响应头已验证。
- [x] 账户页改为紧凑 account shell；使用记录表格补 `usage-table` layout hook 且空态 colspan 与 11 列一致。
- [x] Chromium headless 抽查 workbench/channels/pricing/playground/request-logs/account/bills/usage/system-settings：版本 `20260602-batch-f` 生效、无旧页面文本、780px 下无文档级横向溢出；账户页和使用记录 layout hook 生效。
- [x] index.html feature 拆分：主应用脚本已迁移到 `marketplace-app.js`，入口页只保留版本标记和外部资源引用，静态检查覆盖外部 JS 语法。
- [x] 登录后旧页面闪现静态回归：移除 `_mkt_new` 预探测脚本，部署后页面不再返回旧版本静态标记。

## 下一批执行

已完成：注册开关、邀请码必填/次数、默认用户组/余额、禁用用户、禁用 key、过期 key、IP allowlist、key model_allowlist、用户组 channel/model allowlist、用户组倍率、用户组 RPM/TPM、风控 IP 黑名单/敏感词、失败封禁、渠道编辑保密、多 key 状态保存、单 key 自动禁用、ability 禁用/恢复、Batch E 计费/账单/充值、Batch F Playground traceability 和静态缓存修复、T35 批量导入导出 / 批量操作、T28 审计日志脱敏端到端、T27 请求日志时间范围筛选。

下一步：

- 继续全量回归和残余缺口审查。
