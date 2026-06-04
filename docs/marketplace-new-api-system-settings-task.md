# Marketplace 对齐 new-api 改造任务

更新时间：2026-06-04

## 结论

当前 marketplace 不能继续靠旧的 `system-settings` 单对象表单扩字段。new-api 的后台核心是：

- 系统设置按 option key 存储，`GET /api/option/` 返回 `{key,value}` 列表，`PUT /api/option/` 单 key 增量保存。
- 前端系统设置按七大类组织：Site / Auth / Content / Model / Billing / Operations / Security。
- 每个大类下面是 section registry，不是一个巨大的混合表单。
- 渠道 `models` 决定用户能看到和调用什么；`model_mapping` 只在渠道选中后把请求模型改成上游模型。
- 渠道编辑里模型映射必须有 guardrail：mapping source 未加入 Models 时要提示并可一键加入。

## 已阅读 new-api 源码锚点

- 系统设置类型：`/root/new-api/web/default/src/features/system-settings/types.ts`
- 系统设置页面：`/root/new-api/web/default/src/features/system-settings/components/settings-page.tsx`
- Content section registry：`/root/new-api/web/default/src/features/system-settings/content/section-registry.tsx`
- option API 前端：`/root/new-api/web/default/src/features/system-settings/api.ts`
- option API 后端：`/root/new-api/controller/option.go`
- option 存储：`/root/new-api/model/option.go`
- Console setting：`/root/new-api/setting/console_setting/config.go`
- Model global setting：`/root/new-api/setting/model_setting/global.go`
- Operation general setting：`/root/new-api/setting/operation_setting/general_setting.go`
- 映射 relay：`/root/new-api/relay/helper/model_mapped.go`
- 映射编辑器：`/root/new-api/web/default/src/features/channels/components/model-mapping-editor.tsx`
- 映射校验：`/root/new-api/web/default/src/features/channels/lib/model-mapping-validation.ts`
- 渠道抽屉 guardrail：`/root/new-api/web/default/src/features/channels/components/drawers/channel-mutate-drawer.tsx`
- 获取模型弹窗：`/root/new-api/web/default/src/features/channels/components/dialogs/fetch-models-dialog.tsx`

## P0 当前批次

### 1. 后端 option key 基座

目标：补齐 new-api 风格的增量系统配置接口，并继续兼容现有 `system-settings`。

接口：

- `GET /api/marketplace/system-options`
- `PUT /api/marketplace/system-options`
- `PATCH /api/marketplace/system-options/:key`

响应格式：

```json
{
  "success": true,
  "message": "",
  "data": [
    { "key": "SystemName", "value": "模型市场" },
    { "key": "console_setting.announcements_enabled", "value": "true" }
  ]
}
```

规则：

- `PUT` 保存单 key：`{"key":"SystemName","value":"模型市场"}`
- bool、number 保存为字符串，JSON 配置保存为 JSON 字符串。
- 对敏感 key 的 GET 返回脱敏值，空值不伪装成已配置。
- 保存后同步写入现有 runtime values，保证旧接口和热路径继续可用。
- 保存动作写审计日志。

本批必须落地的 key 映射：

- `SystemName` -> `marketplace_platform_name`
- `Logo` -> `marketplace_logo_url`
- `Footer` -> `marketplace_footer_text`
- `ServerAddress` -> `marketplace_support_url`
- `HomePageContent` -> `marketplace_home_subtitle`
- `Notice` -> `marketplace_announcement`
- `console_setting.announcements` -> `marketplace_announcements`
- `console_setting.announcements_enabled` -> `marketplace_announcements_enabled`
- `console_setting.api_info` -> `marketplace_api_info`
- `console_setting.api_info_enabled` -> `marketplace_api_info_enabled`
- `console_setting.faq` -> `marketplace_faq`
- `console_setting.faq_enabled` -> `marketplace_faq_enabled`
- `global.pass_through_request_enabled` -> 新增 runtime key
- `global.thinking_model_blacklist` -> 新增 runtime key
- `global.chat_completions_to_responses_policy` -> 新增 runtime key
- `general_setting.ping_interval_enabled` -> 新增 runtime key
- `general_setting.ping_interval_seconds` -> 新增 runtime key

验收：

- 普通 `system-settings` 保存仍可用。
- 新 `system-options` 单 key 保存后，`system-settings` 和公开首页内容能立即读到。
- `go test ./...` 通过。

### 2. 前端系统设置按 new-api 重做

目标：系统设置页面明显变成 new-api 风格，不再是旧的一层 tab。

结构：

- 顶层七类：站点 / 认证 / 内容 / 模型 / 计费 / 运维 / 安全。
- 每类左侧或顶部 section 切换。
- 每个 section 自己保存对应 option key，保存后只刷新当前 section。
- JSON 类配置提供“可视化/JSON”双模式，至少 Content 的公告/API/FAQ 和 Channel 的 model_mapping 先落地。

本批前端必做：

- 加载 `systemOptions`。
- 系统设置改为七大类布局。
- Site：系统名称、Logo、页脚、首页内容、服务地址、Notice。
- Content：Dashboard、Announcements、API Addresses、FAQ、Uptime Kuma 占位。
- Model：请求透传、thinking 黑名单、ChatCompletions->Responses 策略、ping interval。
- Billing / Auth / Operations / Security 先给出 new-api 对齐 section 和当前已实现字段，不做假入口。
- 保存单项用 `/api/marketplace/system-options`。

验收：

- 用户刷新前端能明显看到七大类 + section 结构。
- 保存任意单项不触发整站 reload。
- 工作台首页读取 Site/Content 配置。

### 3. 渠道模型映射按 new-api UI/逻辑重做

目标：模型映射不能再是自由文本“规则”。要像 new-api 一样是可视化表格 + JSON 双模式。

逻辑：

- `models` 是用户可见模型列表。
- `model_mapping` 是 `{source: target}`。
- 添加 mapping source 时，如果 source 不在 `models`，显示黄色提示并提供“加入 Models”按钮。
- 保存前如果仍缺 source，弹出确认：取消 / 自动加入后保存。
- 获取上游模型时，一张紧凑列表，点击模型加入 `models`，天然是 `a -> a`。
- mapping target 下拉来自当前 models 和已获取模型。
- mapping source alias 不应在“上游缺失模型”里被当成 removed upstream。

验收：

- `gpt-5.5 -> MiniMax-M2.7`：只有把 `gpt-5.5` 加入 Models 才会出现在 `/models`。
- 如果另一个渠道也有 `gpt-5.5`，两个渠道都作为候选，按健康、优先级、权重选渠道，选中哪个渠道就用哪个渠道的映射。
- 普通用户看不到 `MiniMax-M2.7` 这类上游细节。

## P1 下一批

### Auth

- 密码登录/注册开关拆到 Auth。
- 邮箱验证、邮箱域名白名单、邮箱别名限制。
- GitHub/Discord/OIDC/Telegram/LinuxDO/WeChat OAuth 配置。
- Turnstile 配置。
- Passkey/WebAuthn 配置和登录链路。

### Billing

- 额度展示类型：USD/CNY/TOKENS/CUSTOM。
- 自定义货币符号和汇率。
- 新用户额度、邀请奖励。
- 支付渠道细化：Stripe/Epay/自定义支付。
- 计费表达式、工具价格、模型倍率表和分组倍率。

### Model

- 请求透传热路径实际接入。
- thinking 参数兼容：DeepSeek/OpenAI/Gemini/Claude。
- Responses 兼容策略接入代理层。
- Gemini safety/version/thinking adapter。
- Claude headers/default max tokens/thinking adapter。
- 渠道亲和性策略。

### Operations / Security

- SMTP、监控告警、Worker、自动禁用/启用渠道。
- 日志保留、数据导出、自动清理。
- SSRF 防护。
- IP 访问频控、自动封禁、敏感词策略。
- 性能缓存、pprof/指标开关。

## 当前不可接受的实现方式

- 只在旧表单里继续堆输入框。
- 前端保存后 `load()+r()` 整站刷新。
- mapping key 不在 Models 里却能出现在 `/models`。
- 普通用户看到上游模型名、渠道内部名、mapping target。
- 明明没有实现的 OAuth/Passkey/支付渠道在前端假装可用。
