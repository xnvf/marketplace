# Marketplace 对标 New API / One API 前后端优化任务

更新时间：2026-05-30

## 目标

把 Marketplace 做成真正可商用的 AI API 转发网关，而不是“能跑的单页控制台”。本轮任务覆盖旧版 `docs/marketplace-new-api-gap-task.md`，以后按本文领取任务。

参考 New API / One API 的方向不是照搬代码，而是复用成熟产品逻辑：渠道能力表、relay/adaptor 分层、模型与渠道映射、Key/用户组权限、预扣结算、日志归因、运营配置、前端信息架构和交互密度。

## 已审视参考项目

### New API 重点能力

- 后端按 `controller / model / relay / relay/channel / setting / service` 分层，relay 主链路通过 `RelayInfo` 传递用户、模型、渠道、分组、上游 key、stream、路径等上下文。
- `Channel` 拥有类型、Key、多 Key 信息、模型、分组、模型映射、状态码映射、优先级、权重、自动禁用、参数覆盖、Header 覆盖、测试模型、余额、响应时间、标签、备注。
- `Ability` 表把 `group + model + channel + priority + weight` 独立出来，路由不再每次扫全部渠道并临时判断。
- Adapter 接口覆盖 chat、completion、embedding、image、audio、rerank、Claude、Gemini、Responses API、任务类接口，并处理请求转换、响应转换、usage 和错误归一。
- 设置不是散字段，而是站点、认证、计费、模型、运营、性能、比例、推理等分组配置。
- 前端按 feature 拆分：channels、usage-logs、wallet、pricing、system-settings、playground 等，页面内再做 section/tab，不把所有二级功能塞进侧边栏。

### One API 重点能力

- 明确渠道状态：未知、启用、手动禁用、自动禁用。
- relay `Meta` 持有 mode、channel type、channel id、token id、user id、group、model mapping、base url、api key、origin/actual model、stream、forced system prompt、start time。
- Adapter 接口统一处理 URL、Header、请求转换、响应转换和 usage。
- 支持用户额度、Token 管理、兑换码、充值、分组、渠道分组、模型映射、失败重试、绘图/音频等 OpenAI 兼容入口。
- 前端列表、日志、Token、渠道、设置页面均按“列表主视图 + 编辑页/弹窗 + 筛选分页”组织。

## 本项目当前主要缺陷

### 架构缺陷

- `internal/control/server.go` 已超过 200KB，Marketplace HTTP handler、认证、用户、渠道、计费、设置、Playground 都混在一个大文件中，长期不可维护。
- `internal/control/gateway.go` 的 Marketplace 代理主流程仍是长函数，认证、风控、模型映射、预扣、候选上游、adapter、请求执行、日志、结算耦合在一起。
- 没有等价 New API `Ability` 的持久化能力索引，路由每次从模型和渠道列表动态推断，无法稳定支持渠道组、优先级、权重、健康状态、批量模型能力和快速查询。
- Adapter 还只是简化版，接口能力覆盖不全，且 OpenAI/Claude/Gemini 外的供应商多数只是名字兼容，没有完整请求/响应/usage 转换。
- 多 Key 只有保存和随机/轮询雏形，缺少单 key 失败自动禁用、禁用原因、冷却恢复、按 key 统计。

### 后端产品缺陷

- `/v1/images/*`、`/v1/audio/*`、`rerank` 目前返回 unsupported，尚未形成商业化网关应有的多能力入口。
- 缺少 `/v1/models` 对用户组、Key 白名单、模型可见范围的严格综合过滤与一致展示。
- 预扣/结算已有基础，但并发一致性、失败回补、流式 usage、非 token 单位计费、缓存 token 计费仍需系统化测试和补齐。
- 请求日志仍缺少部分维度：分组、IP、stream、provider 名称、是否重试、重试次数、最终上游、预扣/回补状态。
- 审计日志覆盖不完整，敏感字段脱敏需持续压测：Authorization、api_key、token、password、header override、param override。
- 管理员能力缺少导入/导出、批量渠道创建、批量模型同步、批量用户组调整、批量 Key 管理。

### 前端产品缺陷

- `web/marketplace/index.html` 仍是 120KB 级内联 SPA，82 个函数集中在一个文件，缺少 feature 组件边界；后续 UI 审查和交互改造成本高。
- 部分模块虽然已改为一级侧边栏 + 二级 tab，但功能层级仍不够产品化：高级配置和低频表单还常驻页面，列表、详情、编辑、诊断没有稳定模式。
- 渠道、模型资产、账单、日志的表格密度已改善，但全平台仍需系统检查：按钮换行、长 ID、字段贴边、第二行孤立卡片、异常深色小框、选择框样式。
- Playground 需要继续按商业产品做：首屏对话、右侧调用设置、模型/Key/余额/错误归因、示例代码、历史请求，不应只是一个表单。
- 系统设置缺少高级折叠、配置说明的产品化表达、保存局部反馈和脏状态提示。

## 执行原则

- 先修真实调用链路和架构分层，再堆 UI。
- 每个任务要能验证：测试、构建、API 调用、浏览器页面至少覆盖其中两类。
- 参考项目只复用思路、字段和交互，不直接复制第三方代码。
- 密钥永不在列表、日志、审计、错误提示中明文出现。
- 前端主操作在首屏，低频配置进入抽屉/弹窗/二级页；长列表必须分页筛选。
- 工作区保持干净：完成一个切片就测试、部署、提交。

## P0：真实调用链路和安全基线

### P0.1 Playground 与网关一致性

任务：
- Playground 必须走同一 Marketplace 网关链路，不允许绕过导致 token/header 丢失。
- 调用错误转中文产品提示，并保留 request_id / upstream_request_id。
- Playground 响应指标显示业务名称，不显示内部 ID。

验收：
- 使用已保存渠道 key 调用 qwen3-4b 成功。
- 上游 401/403/404/429/5xx 分别能看到可执行提示。

### P0.2 密钥和敏感信息压测

任务：
- API 响应、请求日志、审计日志、前端 title、CSV 导出统一脱敏。
- Header/参数覆盖中的敏感字段禁止保存或保存前脱敏。
- 增加测试覆盖：api_key、Authorization、Bearer、sk-、cqyd-mkt-、password、token。

验收：
- `go test ./internal/control ./internal/shared ./internal/serverdb` 覆盖脱敏用例。
- 页面和 CSV 不出现完整密钥。

### P0.3 网关失败归因闭环

任务：
- 请求日志补齐 error_type、provider_id/name、channel name、user group、stream、retry_count、precharge/refund 状态。
- 失败时能用 request_id 查到平台鉴权、模型映射、余额配额、渠道认证、上游错误、风控限速。

验收：
- 任意失败请求在请求日志中有中文归因和最终上游。

## P1：后端架构拆分

### P1.1 Marketplace gateway runtime 分层

任务：
- 从 `gateway.go` 抽出 Marketplace runtime：认证上下文、请求上下文、模型解析、路由候选、预扣、执行、结算、日志。
- 引入类似 One API `Meta` 的 `marketplaceRelayContext`，贯穿一次请求。
- 保持外部行为不变，先做纯重构和测试。

验收：
- 网关相关测试通过。
- `gateway.go` Marketplace 主流程减少分支和局部变量堆积。

### P1.2 HTTP handler 拆分

任务：
- 从 `server.go` 拆 Marketplace handlers 到独立文件：auth/users/keys/channels/models/billing/logs/settings/playground。
- 不改变路由和 API 响应。

验收：
- 构建测试通过；每个 handler 文件有清晰职责。

### P1.3 能力索引 Ability

任务：
- 设计 `marketplace_abilities`：group_id、model_name、channel_id、enabled、priority、weight、provider_type、tags。
- 渠道创建/更新/删除、模型导入/更新时同步能力索引。
- 路由从 ability 取候选，再回表渠道。

验收：
- 一个模型在多个渠道/用户组下能按优先级和权重路由。
- 禁用渠道或模型后 ability 不再可用。

## P2：渠道运营能力

### P2.1 渠道状态模型

任务：
- 状态区分：unknown、enabled、manually_disabled、auto_disabled、circuit_open、degraded。
- 批量启停必须记录手动状态，不与自动熔断混淆。
- 自动禁用/冷却恢复使用系统设置阈值。

验收：
- 401/403 自动标记认证失败，不盲目重试同 key。
- 5xx/429 按策略降级到下一个渠道。

### P2.2 多 Key 完整生命周期

任务：
- 多 Key 保存为结构化状态：索引、脱敏预览、启用状态、失败次数、禁用原因、禁用时间、最近使用。
- 随机/轮询只选可用 key。
- 单 key 失败达到阈值只禁用该 key；全部 key 不可用才禁用渠道。

验收：
- 一个 key 401 不影响同渠道其他 key。
- 前端能看到多 Key 数量、可用数、禁用原因。

### P2.3 渠道抽屉产品化

任务：
- 添加/编辑渠道继续用抽屉，但按基础连接、认证、多 Key、模型与映射、路由策略、覆盖参数、健康检测分 step。
- 获取模型不丢草稿；获取结果可以筛选、选择、导入模型资产并设置默认售价。
- 支持测试模型、余额查询、标签、备注、导入导出。

验收：
- 填一半点获取模型后所有字段保留。
- 批量导入模型后进入模型资产定价，不默认散落在页面底部。

## P3：Adapter 和多能力入口

### P3.1 Adapter 接口升级

任务：
- Adapter 接口覆盖：模型拉取、余额查询、chat、completion、embedding、image、audio、rerank、responses、stream 转换、错误归一、usage 提取。
- OpenAI compatible、Anthropic、Gemini、Ollama、OpenRouter、DeepSeek、Moonshot、通义、智谱、火山、Cohere 逐步落地。

验收：
- 不支持能力返回 OpenAI 格式错误，不出现 404 page not found。

### P3.2 OpenAI 兼容端点矩阵

任务：
- `/v1/models`、`/v1/chat/completions`、`/v1/completions`、`/v1/embeddings` 作为 P0 能力保持稳定。
- `/v1/images/generations`、`/v1/audio/transcriptions`、`/v1/audio/speech`、`/v1/rerank` 进入 P1/P2 分批。
- 每个端点建立 capability、billing_unit、usage 解析和日志字段。

验收：
- SDK 兼容测试覆盖至少 OpenAI chat/models/embeddings。

## P4：模型资产和商业化

### P4.1 模型目录治理

任务：
- 模型资产字段继续完善：内部名、展示名、上游名、别名、供应商、能力、上下文、默认参数、可见范围、成本/售价。
- 加冲突检测：同名、同别名、同上游不同供应商。
- 模型目录支持搜索、过滤、批量改价、批量可见范围。

验收：
- 从渠道同步模型能批量导入、补价格、补能力，并可映射测试。

### P4.2 模型广场逻辑

任务：
- 模型广场区分 API 模型、平台本地运行模板、资源池部署模板。
- 运行运维成功实例发布为模板时保留模型、镜像、启动参数、端口、资源规格、环境变量，不删除运行实例。
- 同资源池项目空间用户可复用模板进入部署页。

验收：
- “发布”文案和数据落点明确。

## P5：Key、用户组、权限

任务：
- Key 支持名称、过期预设、额度、RPM/TPM、模型白名单、IP 白名单、用户组、启停、最近访问、可复制脱敏值。
- 用户组支持模型/渠道 allowlist、倍率、默认余额、每日/月额度、是否允许充值/邀请、跨组重试。
- 普通用户只能看自己的 key、账单、用量。

验收：
- Key 的模型/IP/额度限制真实生效，并写请求日志。

## P6：计费、钱包、支付

任务：
- 预扣 + 结算 + 回补覆盖 token、缓存 token、图片、音频秒数、字符、rerank 单位。
- 账单按用户/Key/模型/渠道/日期聚合，支持明细展开、CSV、利润分析。
- 支付回调从 manual 预留升级到可插拔 provider：人工、微信、支付宝、Stripe。

验收：
- 成功调用后余额、usage、bill、profit 一致；失败请求不误扣。

## P7：日志、监控、风控

任务：
- 请求日志筛选支持时间范围、用户、Key、模型、渠道、状态、错误归因、stream。
- 健康页显示渠道可用率、错误分布、延迟分位、成本收入、Top 用户/模型/渠道。
- 风控支持 IP 黑名单、敏感词、失败次数封禁、用户/Key/模型级限速。

验收：
- 一次失败可以从 request_id 追到上游和原因。

## P8：前端架构和 UI 全平台审查

### P8.1 前端拆分

任务：
- 把 `web/marketplace/index.html` 的内联脚本逐步拆成 feature 文件：shell、api、components、channels、models、playground、wallet、logs、settings。
- 保持静态部署方式可用。

验收：
- 单文件不再继续膨胀；新增功能必须进对应 feature。

### P8.2 UI 审查清单

任务：
- 全页面检查：卡片内边距、按钮换行、长 ID、选择框样式、异常深色小框、表格密度、第二行孤立卡片、主操作首屏、弹窗/抽屉层级。
- 增加统一视觉资产层：常见模型厂商、渠道供应商、模型卡片使用稳定的品牌头像/图标；常见操作使用一致的功能图标，不再全靠文字堆叠。
- 每次修复用浏览器实际抽查。

验收：
- 渠道、模型资产、Playground、账户、账单、日志、设置随机抽查无明显产品级 UI 问题。
- 模型广场、模型资产、渠道列表、请求日志中能用品牌视觉快速识别 OpenAI、Anthropic、Gemini、Qwen、DeepSeek、OpenRouter、Ollama 等常见来源。

## P9：验收矩阵

每个切片完成必须执行：

- `go test ./internal/control ./internal/shared ./internal/serverdb`
- `awk '/^<script>$/{flag=1;next} /^<\/script>$/{if(flag)exit} flag' web/marketplace/index.html > /tmp/marketplace-inline.js && node --check /tmp/marketplace-inline.js`
- `go build -buildvcs=false -o /tmp/cqyd-server ./cmd/server`
- `git diff --check`
- 需要前端时，用浏览器抽查对应页面。
- 需要部署时，复制静态文件/二进制并重启 `cqyd-server`。

## 当前领取顺序

1. P1.1：抽出 Marketplace relay context / route candidate，降低网关主流程复杂度。
2. P0.2：补敏感信息脱敏测试和 CSV/日志脱敏检查。
3. P2.1：渠道状态模型手动/自动禁用拆开。
4. P8.2：继续全平台 UI 审查并修高频页面。
5. P1.3：设计并实现 marketplace ability 表。
6. P3.1/P3.2：Adapter 和 OpenAI 兼容端点矩阵逐步补齐。
