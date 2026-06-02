# Marketplace 对标 New API / One API 全量功能测试与修复任务

更新时间：2026-06-02

## 任务目标

本文件覆盖旧版 gap task。目标不是只做一轮 smoke，而是按 New API / One API 的商业化网关逻辑，对 Marketplace 做全量功能测试，逐项记录、逐项修复、逐项复测，直到形成可重复执行的 conformance 体系。

参考项目用于功能逻辑对标，不复制第三方代码：

- New API：`controller/*`、`model/ability.go`、`model/channel.go`、`model/token.go`、`model/log.go`、`relay/common/relay_info.go`、`relay/*_handler.go`、`relay/channel/*`、`setting/*`、`web/default/src/*`
- One API：`router/relay.go`、`controller/channel.go`、`controller/token.go`、`controller/log.go`、`controller/billing.go`、`model/ability.go`、`model/channel.go`、`model/token.go`、`model/log.go`

## 执行规则

- 严格按“测试先行”：发现缺口先补测试或 conformance 断言，再修生产代码。
- 每个切片必须至少经过：单元测试、服务构建、接口冒烟中的两类；涉及前端必须跑 JS 语法检查。
- 能用 fake/mock upstream 验证的能力必须自动化；Anthropic/Gemini/Ollama 真实 key 暂不要求，但 fake provider 必须覆盖请求转换、鉴权、响应转换、错误归一。
- 失败项直接修，不只记录。修复后更新本文件状态和 conformance 文档。
- 工作区保持干净：完成一个切片就测试、部署、提交。
- 密钥、Authorization、Bearer、password、token、api_key 不能在响应、日志、审计、CSV、前端 title 中明文泄漏。

## 全量执行命令

每轮完整交付前必须执行：

```bash
bash -n scripts/marketplace_conformance.sh
awk '/^<script>$/{flag=1;next} /^<\/script>$/{if(flag)exit} flag' web/marketplace/index.html > /tmp/marketplace-inline.js
node --check /tmp/marketplace-inline.js
go test ./cmd/marketplace ./internal/...
go build -buildvcs=false -o /tmp/marketplace-standalone ./cmd/marketplace
systemctl stop marketplace
cp /tmp/marketplace-standalone /opt/marketplace/marketplace
chmod +x /opt/marketplace/marketplace
systemctl start marketplace
curl -fsS http://127.0.0.1:28083/api/health
MARKETPLACE_ADMIN_PASSWORD='cqyd2026!' \
MARKETPLACE_UPSTREAM_BASE_URL='http://140.245.56.25:28080/v1' \
MARKETPLACE_UPSTREAM_API_KEY='<redacted>' \
MARKETPLACE_TEST_MODEL='qwen3-4b' \
./scripts/marketplace_conformance.sh
```

## 测试矩阵

状态说明：`pass` 已自动化并通过；`partial` 有部分测试但仍缺关键场景；`todo` 尚未形成完整自动化；`blocked` 需要真实外部 key 或外部支付环境。

| 编号 | 对标能力 | New API / One API 逻辑 | 当前状态 | 下一步测试与修复 |
|---|---|---|---|---|
| T01 | 登录 / 会话 / 管理员边界 | 管理员与普通用户 API 权限隔离 | pass | 保持 conformance：普通用户禁止 channels/users/settings，允许 keys/usage/bills/request-logs |
| T02 | 注册 / 邀请码 / 用户状态 | 注册配置、邀请码、禁用用户不可调用 | pass | 保持注册开关、邀请码、默认用户组/余额、禁用用户网关拒绝 conformance |
| T03 | Token / API Key 生命周期 | 名称、过期、额度、RPM、TPM、IP、模型白名单、启停、最近使用 | pass | 保持禁用/过期/IP/model allowlist/quota/RPM/TPM conformance |
| T04 | 用户组 | group 模型/渠道 allowlist、倍率、默认余额、RPM/TPM | pass | 保持用户组 model/channel allowlist、默认余额、倍率、组 RPM/TPM conformance |
| T05 | 渠道创建 / 编辑 | 类型、BaseURL、Key、多 Key、模型、映射、状态码映射、参数/Header 覆盖 | partial | 已覆盖渠道编辑不丢 key、多 key 状态保存；下一步补参数/Header 覆盖生效测试 |
| T06 | 渠道检测 / 获取模型 | provider-specific model endpoint、auth、错误归一 | pass | 保持 OpenAI/Anthropic/Gemini/Ollama fake + CQYD live fetch/check |
| T07 | 渠道状态 / 自动禁用 | unknown、enabled、manual、auto_disabled、circuit_open、cooldown | pass | 保持单 key 401 自动禁用、不可路由 404、多 key key-level 隔离、circuit cooldown 单元测试 |
| T08 | Ability 能力索引 | group + model + channel + priority + weight 路由 | pass | 保持 ability 禁用/恢复端到端、group channel/model allowlist、priority/weight 单元测试 |
| T09 | 模型资产治理 | 内部名、展示名、上游名、别名、能力、价格、可见范围 | partial | 补同名/别名冲突、可见范围、批量导入保留价格测试 |
| T10 | 模型映射 | public model -> internal -> upstream，链式映射与环检测 | pass | 保持模型映射单元测试与 conformance |
| T11 | `/v1/models` | 只返回 key/user group 可见且可路由模型 | pass | 保持普通 key 模型可见范围测试 |
| T12 | `/v1/chat/completions` | OpenAI 兼容、stream、usage、错误格式、日志、计费 | pass | 保持非流式和 Anthropic/Gemini stream usage 结算 conformance |
| T13 | `/v1/completions` | legacy completion 转发与 usage | pass | 保持 fake upstream completion 端到端 conformance |
| T14 | `/v1/embeddings` | embedding 转发、usage、计费、日志 | pass | 保持 endpoint matrix smoke |
| T15 | `/v1/images/generations` | 图片生成转发、非 token 计费、日志 | pass | 保持 fake endpoint matrix、image 单位计费、成本收入落账 conformance |
| T16 | `/v1/audio/speech` | TTS 转发、字符/秒计费、multipart/二进制响应 | pass | 保持 fake speech 响应、second 单位计费、成本收入落账 conformance |
| T17 | `/v1/audio/transcriptions` | multipart 保留、model 字段改写、usage/单位计费 | pass | 保持 multipart model rewrite conformance |
| T18 | `/v1/rerank` | rerank 转发、usage 估算、错误归一 | pass | 保持 endpoint matrix smoke |
| T19 | Responses API | `/v1/responses` / compaction 等 | pass | 保持 fake upstream responses 路由、OpenAI-style 响应和 input/output token usage conformance |
| T20 | Anthropic adapter | `/v1/messages` 模型/鉴权/请求响应转换/stream | pass | 保持 fake model fetch/chat/stream/error 归一 conformance |
| T21 | Gemini adapter | generateContent 模型/鉴权/请求响应转换/stream/safety | pass | 保持 fake fetch/chat/error/stream/safety finish reason conformance |
| T22 | Ollama adapter | `/api/tags`、`/api/chat` 与 OpenAI chat 转换 | pass | 保持 fake conformance |
| T23 | 其他供应商 | OpenRouter、DeepSeek、Moonshot、通义、智谱、火山、Cohere | pass | 保持商业 OpenAI-compatible 类型列表、模型拉取、DeepSeek-compatible fake 渠道调用 conformance |
| T24 | 预扣 / 结算 / 退款 | 成功按实际结算，失败回补，免费模型不要求余额 | pass | 保持失败退款、非 token 单位扣费、Anthropic/Gemini stream usage 结算；余额并发 conformance 覆盖只允许一次预扣成功并进入上游 |
| T25 | 模型 quota | 请求前估算拦截，成功后扣减，不足回滚 | pass | 已改为上游调用前原子预占 quota，上游失败释放，成功后按实际 usage 差额结算；conformance 覆盖并发请求只允许一次打到上游 |
| T26 | RPM / TPM / 风控 | key/user/model/IP 限速、失败封禁、敏感词 | pass | 保持 key/user-group RPM/TPM、IP 黑名单、敏感词、失败次数封禁 conformance |
| T27 | 请求日志 | request id、attempt/final、上游 id、渠道、provider、group、stream、重试、预扣、错误归因 | pass | 保持 attempt/final、时间范围筛选、普通用户隔离 conformance |
| T28 | 审计日志 | 管理操作、敏感字段脱敏、IP/user agent | pass | 已覆盖 Marketplace 独立审计接口、审计表初始化、渠道 create/update 的 key/header override/param override 脱敏端到端 |
| T29 | 使用记录 / 账单 | 按用户/key/model/channel/date 聚合，CSV，利润 | pass | 保持账单明细聚合、CSV secret/内部 ID 脱敏、利润按收入减成本计算测试 |
| T30 | 充值 / 兑换码 | 套餐、订单、确认、兑换码、回调 token | pass | 保持普通用户下单、管理员确认入账且二次确认拒绝、兑换码次数/过期 conformance；回调 token 缺失拒绝单元测试 |
| T31 | Playground | 首屏对话走同一网关，错误中文化，保留 request id | pass | 已补成功响应 request_id/upstream_request_id、结果卡片定位请求日志、stream/tool_test request body contract 和错误诊断保留 |
| T32 | 前端 IA / UI | 一级/二级层级、列表主视图 + 抽屉、筛选分页、按钮不换行、长 ID 不撑开 | pass | Chromium headless 已抽查 workbench/channels/pricing/playground/request-logs/account/bills/usage/system-settings：新版本生效、无旧页面文本、780px 下无文档级横向溢出；账户页和使用记录 layout hook 生效 |
| T33 | 前端静态资源和缓存 | 登录后不闪旧页，脚本版本和 no-cache 正确 | pass | 已移除登录前 stats 探测脚本，静态版本升级到 20260602-batch-f，服务端 index/css/js 均返回 no-store |
| T34 | 独立部署鲁棒性 | 独立 Marketplace 端口、老库迁移、服务重启、配置缺省 | pass | 保持独立启动迁移测试，避免再缺列 |
| T35 | 数据导入导出 / 批量操作 | 批量渠道、批量模型、批量启停、导入导出 | pass | 已覆盖模型批量启停/改价、渠道批量启停、模型导出、渠道导出脱敏、渠道导入闭环和自动补模型资产 |

## 执行批次

### Batch A：当前自动化全量基线

- 跑全量命令。
- 更新 `docs/marketplace-new-api-one-api-conformance.md`，记录已覆盖和失败项。
- 任一失败立即修复并提交。

### Batch B：权限、Key、用户组、风控

- T02、T03、T04、T26。
- 先补 conformance：禁用用户、过期 key、禁用 key、IP allowlist、模型白名单、用户组渠道 allowlist、用户组 RPM/TPM。
- 失败后按 One API token/group 逻辑修。

### Batch C：渠道、Ability、多 Key

- T05、T07、T08。
- 补渠道编辑保密逻辑、多 Key 单 key 禁用、cooldown、ability 同步和禁用路由测试。
- 失败后按 New API channel ability 与 multi-key 状态逻辑修。

### Batch D：端点矩阵和 Adapter

- T13、T15、T16、T19、T20、T21、T23。
- 对每个端点验证：鉴权、model rewrite、provider request conversion、response conversion、usage、billing、logs、OpenAI-style error。
- 失败后按 New API relay adaptor 分层修。

### Batch E：计费、账单、充值

- T24、T25、T29、T30。
- 验证余额、usage、bill、profit、refund、quota 在成功/失败/并发下保持一致。

### Batch F：前端产品测试

- T31、T32、T33。
- 使用浏览器抽查主要模块，修复明显 IA/UI 问题。

## 当前最近一次已知通过项

- `go test ./cmd/marketplace ./internal/...` 通过。
- `bash -n scripts/marketplace_conformance.sh`、Marketplace 内联 JS `node --check`、`go build -buildvcs=false -o /tmp/marketplace-standalone ./cmd/marketplace` 通过。
- `scripts/marketplace_conformance.sh` 通过，覆盖 CQYD live qwen3-4b、注册/邀请码/默认用户组、mock provider、endpoint matrix、quota/refund、多 key、单 key 自动禁用、ability 禁用/恢复、用户组 model/channel allowlist、用户组倍率、RPM/TPM、风控 IP/敏感词/失败封禁、request log attempt/final、模型/渠道批量与导入导出。
- Marketplace 独立服务 `28083` 已部署最新二进制和静态文件，健康检查通过；`/marketplace/`、`utility-first.css?v=20260602-batch-f`、`utility-ui.js?v=20260602-batch-f` 均返回 `Cache-Control: no-store, no-cache, must-revalidate, max-age=0`。

## 下一步领取

Batch F 已完成 T31、T32、T33；T35 批量导入导出 / 批量操作已完成；T28 审计日志脱敏端到端已完成；T27 请求日志时间范围筛选已完成；CSV 导出脱敏接口级 conformance 已完成。下一步继续 index.html feature 拆分。
