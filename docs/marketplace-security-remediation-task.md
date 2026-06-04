# Marketplace 安全扫描遗留项逐项修复任务

更新时间：2026-06-04

## 背景

上一轮已完成基础安全门禁和运行时加固：

- `govulncheck` 使用 Go `1.25.11` 扫描，结果为 `No vulnerabilities found`。
- 已移除生产路径 `InsecureSkipVerify`。
- 渠道加权随机已从 `math/rand` 改为 `crypto/rand`。
- 会话 Cookie 已补 `HttpOnly`、`SameSite` 和基于 HTTPS / `X-Forwarded-Proto` 的 `Secure` 判定。
- env 文件写入权限已改为 `0600`。
- `scripts/marketplace_security_audit.sh` 已覆盖测试、静态检查、漏洞扫描、密钥扫描、配置扫描和 smoke。

当前默认安全审计通过，但 `gosec -severity=medium ./...` 仍报告 57 个中高风险静态告警。本文按风险类型拆成可领取任务，后续必须逐项 TDD 修复并复测。

## 执行规则

- 每个任务先补测试或安全回归断言，再改生产代码。
- 每个任务完成后必须运行相关单测，并至少运行一次完整安全审计。
- 不允许用 `// #nosec` 直接压掉告警，除非能在任务文档里写清业务边界、不可利用原因和已有测试证据。
- 涉及接口行为、鉴权、路由、SQL、文件路径的修复，必须补单元测试或 conformance 断言。
- 每个批次独立提交，保持工作区干净。

## 全量验收命令

每个批次完成后至少执行：

```bash
GOTOOLCHAIN=go1.25.11 go test ./cmd/marketplace ./internal/...
scripts/marketplace_static_check.sh
shellcheck scripts/*.sh
scripts/marketplace_security_audit.sh
scripts/marketplace_capacity_check.sh
```

最终清零时执行严格模式：

```bash
MARKETPLACE_SECURITY_STRICT=true scripts/marketplace_security_audit.sh
# 或
scripts/marketplace_security_audit.sh --strict
```

## 状态说明

- `todo`：尚未开始。
- `in_progress`：正在修。
- `blocked`：需要业务边界或外部配置确认。
- `done`：代码、测试、审计均通过。

## P0：必须先清的真实高风险

| 编号 | 状态 | gosec | 位置 | 问题 | 修复任务 | 验收 |
|---|---|---|---|---|---|---|
| S01 | done | G704 SSRF | `internal/control/gateway.go:672,682` | 网关代理到资源池 endpoint，静态分析认为 endpoint 可被污染 | 建立资源池 endpoint 校验器：只允许已入库 managed pool endpoint，禁止用户请求直接覆盖 host/scheme；`poolAIProxyEndpoint` 只拼固定 path 和原始 query；补单元测试覆盖恶意 host、scheme-relative URL、path traversal、query 注入 | `go test ./internal/control -run 'PoolAIProxy|SSRF|ManagedPoolEndpoint'`；`gosec -include=G704 ./internal/control/...` |
| S02 | done | G704 SSRF | `internal/control/server.go:1196,1203` | 拉取 pool operation logs 使用 pool endpoint | 复用 S01 的 endpoint 校验器；对 dashboard/log 拉取路径固定化，禁止 endpoint 带 query/fragment；补 pool endpoint normalize/validate 测试 | 同 S01，并覆盖 `/pool/operation-logs` |
| S03 | done | G704 SSRF | `internal/control/server.go:2494` | dispatch task 到 pool endpoint | dispatch 前校验 pool endpoint；禁止私自注册指向 metadata/loopback 的 endpoint，或明确限定只能管理员配置且保存时校验；补任务分发 endpoint 测试 | `go test ./internal/control -run 'Dispatch.*Endpoint|ManagedPool'` |
| S04 | done | G704 SSRF | `internal/control/workspace.go:1913,1919` | workspace AI JSON 调用 pool endpoint | `callPoolAIJSON` 统一走安全 endpoint builder；path 必须以允许列表前缀开头，禁止调用者传完整 URL；补 path allowlist 和 raw query 测试 | `go test ./internal/control -run 'Workspace.*Pool.*Endpoint|CallPoolAIJSON'` |
| S05 | done | G101 hardcoded credentials | `internal/control/workspace.go:105-121` | `SecretKeyHint` 文案触发硬编码凭据告警 | 不返回疑似 secret 字段名或将 hint 字段改成非敏感命名；确认 API 响应不包含真实 password/secret；补 JSON 响应不含 `password`/`secret` 明文字段测试 | `go test ./internal/control -run 'Workspace.*ResourceInfo.*Secret'`；secret scan 通过 |

## P1：SQL 注入和动态查询专项

这些告警大多来自固定列清单函数或固定 SQL 片段拼接，不一定可利用，但必须逐项证明或改造。

| 编号 | 状态 | gosec | 位置 | 问题 | 修复任务 | 验收 |
|---|---|---|---|---|---|---|
| S06 | todo | G202 SQL concat | `internal/serverdb/store.go:5234,5335,5354,5380,5492,5547,5549,6082,6273,6296` | marketplace model/channel/key 查询拼接固定列清单 | 把固定列清单集中为 `const` 或不可变 builder；对所有用户输入保持参数化；为 `modelName` JSON containment 改成 `json.Marshal([]string{modelName})` 参数，禁止手拼 JSON | `go test ./internal/serverdb -run 'Marketplace.*SQL|EnabledChannels|Models|Keys'`；`gosec -include=G202 ./internal/serverdb` |
| S07 | todo | G202 SQL concat | `internal/serverdb/store.go:5681` | request logs 条件动态拼接 | 建立条件 builder：条件片段枚举化、参数递增由 helper 管理；补筛选字段 fuzz/表驱动测试，验证输入不会进入 SQL 字符串 | `go test ./internal/serverdb -run 'MarketplaceRequestLogs.*Filter'` |
| S08 | todo | G202 SQL concat | `internal/serverdb/store.go:6786,6806` | quota 扣减/释放表达式拼接 | 将扣减条件和释放表达式改成固定 `const`，或封装为不可接收外部输入的私有常量；补并发 quota 测试保持通过 | `go test ./internal/serverdb -run 'MarketplaceQuota'` |
| S09 | todo | G202 SQL concat | `internal/serverdb/store.go:6877,7048` | bill 分页排序、批量模型 update 拼接 | 排序字段使用 allowlist；update set 片段使用固定字段枚举；补恶意 sort/update 字段不进入 SQL 测试 | `go test ./internal/serverdb -run 'MarketplaceBill|BatchModel'` |

## P1：goroutine 生命周期和资源消耗

`G118` 当前集中在长期后台任务、任务分发、进度轮询和服务 shutdown goroutine。目标不是简单把 request context 传进去，而是区分“请求取消应取消”和“后台任务必须脱离请求继续跑”。

| 编号 | 状态 | gosec | 位置 | 问题 | 修复任务 | 验收 |
|---|---|---|---|---|---|---|
| S10 | todo | G118 | `internal/control/server.go:208,209,316,362` | 服务级后台 goroutine 生命周期 | 给 `Server` 增加 server root context / task context；启动循环明确绑定服务 ctx；补 shutdown 测试或至少单元测试 helper | `go test ./internal/control -run 'Server.*Context|Shutdown'` |
| S11 | todo | G118 | `internal/control/server.go:617,728,747,3036` | image/model progress 和 precache 使用 `context.Background()` | 改为服务级后台 context，避免请求结束取消任务，同时服务 shutdown 可停止；补进度轮询 context 取消测试 | `go test ./internal/control -run 'Progress|Precache.*Context'` |
| S12 | todo | G118 | `internal/control/server.go:2958,3131,3159,3177,3192,3208,3483` | AI service task dispatch 直接 `go s.dispatchTask` | 建立 `dispatchTaskAsync(ctx, task)`，限制并发、记录 panic、使用服务级 context；补并发上限和任务状态测试 | `go test ./internal/control -run 'DispatchTask.*Async|Task.*Context'` |
| S13 | todo | G118 | `internal/control/workspace.go:1158,1615,2151,2174,2186,2330,2345` | workspace 导入/部署/delete 任务异步启动 | 与 S12 共用 async task runner；workspace 导入 URL 任务不得持有原始 request body 或 request context；补取消请求后任务仍按预期入队测试 | `go test ./internal/control -run 'Workspace.*Async|Workspace.*Import'` |

## P1：Cookie、跳转和 XSS 静态告警

上一轮已补 Cookie 属性，但 `gosec` 仍因 `Secure` 是动态值而报警。这里需要补强测试和必要时做配置化策略。

| 编号 | 状态 | gosec | 位置 | 问题 | 修复任务 | 验收 |
|---|---|---|---|---|---|---|
| S14 | todo | G124 Cookie | `internal/webauth/auth.go:135,162,193`、`internal/control/server.go:4482,4519` | Cookie `Secure` 动态判定仍触发静态告警 | 增加 `Config.ForceSecureCookie` / marketplace runtime 配置，生产建议默认可由 env 开启；补 HTTP 本地和 HTTPS/反代场景 Cookie 属性测试；若保留动态值，需局部 `#nosec` 并写明测试证据 | `go test ./internal/webauth -run 'Cookie.*Secure'`; `go test ./internal/control -run 'Marketplace.*Cookie'` |
| S15 | todo | G710 Open redirect | `internal/webauth/auth.go:95` | 登录页 authenticated 后按 `next` 跳转 | 抽出 `safeLocalRedirectPath`：只允许单斜杠相对路径，拒绝 `//`、`/\\`、包含控制字符、绝对 URL；补完整表驱动测试 | `go test ./internal/webauth -run 'Safe.*Redirect|LoginPage'` |
| S16 | todo | G203 XSS | `internal/webauth/auth.go:102` | `template.JS(nextJSON)` 静态分析认为可能 XSS | 改为 `<script type="application/json">` 或 data attribute，并由前端读取 JSON；避免直接 `template.JS`；补特殊字符 nextURL 渲染测试 | `go test ./internal/webauth -run 'LoginPage.*Escap'` |
| S17 | todo | G705 XSS | `internal/control/server.go:2037` | fallback 直接写 pool enroll payload | fallback 改为 `json.Valid` 时只按 `application/json` 回传，否则包装成 JSON string/error；不直接写远端 payload；补恶意 HTML payload 测试 | `go test ./internal/control -run 'PoolEnroll.*Payload|XSS'` |

## P2：文件路径和配置读取

| 编号 | 状态 | gosec | 位置 | 问题 | 修复任务 | 验收 |
|---|---|---|---|---|---|---|
| S18 | todo | G304 file inclusion | `internal/config/config.go:326` | 配置路径由启动参数/env 提供 | 明确这是本地运维信任边界；可选：限制必须是普通文件、拒绝目录、拒绝 symlink；补 loadJSON 路径测试 | `go test ./internal/config -run 'LoadJSON|ConfigPath'` |
| S19 | todo | G304 file inclusion | `cmd/marketplace/main.go:24` | 读取二进制同目录 `VERSION` | 改成只读 `filepath.Base("VERSION")` 的固定文件，或嵌入构建版本；补不可通过外部输入影响路径说明 | `go test ./cmd/marketplace` 或构建验证 |
| S20 | todo | G304 file inclusion | `internal/control/server.go:1599` | 管理端 env 文件 path 可配置 | 限制 `EnvFilePath` 到允许目录或要求绝对路径 allowlist；保留管理员能力但防误配读取任意文件；补拒绝 `/etc/shadow` 等路径测试 | `go test ./internal/control -run 'AdminEnvFile.*Path'` |

## P2：敏感字段传输和误报归档

| 编号 | 状态 | gosec | 位置 | 问题 | 修复任务 | 验收 |
|---|---|---|---|---|---|---|
| S21 | todo | G117 | `internal/control/workspace.go:900` | marshaled struct 含 `Password` 字段 | 确认该请求只发往受信任 pool，且不进入日志/审计；改字段命名不可行则补日志脱敏测试；必要时局部 `#nosec` 加业务说明 | `go test ./internal/control -run 'ProjectResourcePassword.*Redact|Audit.*Secret'` |
| S22 | done | G101 | `internal/control/workspace.go:118` | 中文 hint 含“密码” | 与 S05 合并处理；避免响应字段或文案被误判为凭据 | 同 S05 |

## 推荐执行批次

### Batch 1：SSRF 统一 endpoint 防线

覆盖 S01-S04。目标是建立统一的 pool endpoint validator/builder，所有资源池调用只能从已验证 endpoint + 固定 path 生成。当前已完成，`gosec -include=G704 ./internal/control/...` 为 `Issues: 0`。

交付后运行：

```bash
GOTOOLCHAIN=go1.25.11 go test ./internal/control -run 'Pool|Endpoint|SSRF|Dispatch|Workspace'
scripts/marketplace_security_audit.sh
```

### Batch 2：SQL builder 清债

覆盖 S06-S09。目标是把动态 SQL 拼接收敛为固定片段枚举 + 参数化输入，消除可疑拼接点。

交付后运行：

```bash
GOTOOLCHAIN=go1.25.11 go test ./internal/serverdb -run 'Marketplace'
env GOTOOLCHAIN=go1.25.11 gosec -include=G202 ./internal/serverdb
scripts/marketplace_security_audit.sh
```

### Batch 3：后台任务生命周期

覆盖 S10-S13。目标是给异步任务统一 runner、并发限制、panic 防护、服务级 context 和 shutdown 行为。

交付后运行：

```bash
GOTOOLCHAIN=go1.25.11 go test ./internal/control -run 'Task|Async|Context|Progress|Precache|Workspace'
scripts/marketplace_security_audit.sh
```

### Batch 4：Cookie / Redirect / XSS

覆盖 S14-S17。目标是消除会话和页面输出相关告警，保留本地 HTTP 开发体验。

交付后运行：

```bash
GOTOOLCHAIN=go1.25.11 go test ./internal/webauth ./internal/control -run 'Cookie|Redirect|LoginPage|XSS|PoolEnroll'
scripts/marketplace_security_audit.sh
```

### Batch 5：文件路径和敏感字段归档

覆盖 S18-S22。目标是把运维信任边界写进代码和测试，能修则修，确认为误报的才带证据抑制。

交付后运行严格模式：

```bash
MARKETPLACE_SECURITY_STRICT=true scripts/marketplace_security_audit.sh
```

## 当前基线

最近一次已知结果：

- `GOTOOLCHAIN=go1.25.11 go test ./cmd/marketplace ./internal/...` 通过。
- `scripts/marketplace_security_audit.sh` 通过；Batch 1 后 `G101/G704` 专项清零，默认审计剩余 `gosec` 中高风险告警为 49 个，需以后续批次继续清理。
- `govulncheck`：`No vulnerabilities found`。
- `shellcheck scripts/*.sh`：通过。
- `secret pattern scan`：通过。
- `marketplace_security_smoke.sh`：通过。
- `scripts/marketplace_capacity_check.sh`：通过，当前运行时容量参数为：应用 DB pool `512/256`，上游连接池 `20000/10000`，service nofile `1048576`，Postgres `max_connections=700`，`k6 v1.7.1` 已安装。

