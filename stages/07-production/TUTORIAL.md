# 阶段 7：安全、可观测性与质量门禁

## 1. 学习目标与前置知识

完成本阶段后，应能回答：

1. 为什么 Trace、日志和质量报告必须采用字段白名单，而不是事后替换几个密钥。
2. 为什么普通 HTTP 请求与 SSE 不能使用同一个短超时。
3. 为什么只校验 URL 字符串不能阻止 DNS rebinding 和 SSRF。
4. 如何给 MCP 注入身份 Header，同时保留安全拨号和重定向检查。
5. 如何把正常、异常和安全用例转化为可重复的质量报告与 CI 硬门禁。
6. 为什么“重复审批成功但只执行一次”属于幂等成功，而不是审批冲突。

前置知识包括阶段 1 的 HTTP/SSE、阶段 2 的身份与 Registry、阶段 3 的 RAG ACL、阶段 4 的 MCP Client，以及阶段 5 的 Temporal 审批。建议先阅读这些阶段的公开验收，再开始本阶段。

## 2. 生产化不是简单增加日志

一个能返回正确答案的 Agent，仍可能不具备上线条件：

- 原始 Prompt、文档正文或上游错误进入日志和 Trace，形成持久化泄露。
- 普通请求适用的 30 秒超时，把正常的长 SSE 提前切断。
- URL 校验通过后，DNS 再次解析到内网地址，形成 SSRF。
- 为 MCP 添加身份 Header 时替换整个 Transport，意外绕过安全拨号。
- 测试只证明“功能能跑”，没有异常、安全和成本回归。
- 质量报告保存原始攻击载荷，评测系统反而成为敏感数据副本。

本阶段的原则是：跨组件使用稳定、低基数的观测字段；安全边界在真实执行路径上验证；报告只保留定位问题所需的最小数据。

## 3. 总体架构与调用流程

```text
HTTP 请求
   │
   ▼
HTTPMiddleware：提取 W3C Context → 创建 http.server root Span
   │
   ▼
RateLimitMiddleware：令牌桶 → 放行或 429
   │
   ▼
Gateway：按 /chat 或 /chat/stream 选择 deadline
   │
   ├─ llm.chat → llm.chat.attempt → 安全 Outbound Client
   ├─ llm.stream → 安全 Outbound Client
   ├─ tool.execute → Registry：身份、Schema、超时、输出限制
   ├─ rag.search / rag.answer / rag.ingest → 租户 ACL 与脱敏 Span
   ├─ mcp.tool.call / resource.read / prompt.get → 安全身份 Header
   └─ Temporal Workflow / Activity → 同一 Trace Context
```

观测路径与业务路径共享 `context.Context`。因此 Span 父子关系、取消、deadline 和 W3C 传播可以复用同一套 Go 语义。

核心文件：

- [`tracing.go:18`](../../internal/observability/tracing.go#L18)：Provider、Span 生命周期、Trace ID 和错误码白名单。
- [`http.go:43`](../../internal/observability/http.go#L43)：HTTP root Span、传播、路由模板和状态码。
- [`outbound.go:22`](../../internal/security/outbound.go#L22)：出站策略与安全 DNS 拨号。
- [`quality.go:83`](../../internal/eval/quality.go#L83)：报告聚合和门禁。
- [`acceptance_test.go:34`](acceptance_test.go#L34)：60 条用例及真实安全边界验收。

## 4. OpenTelemetry：统一 root/child Span

[`Setup`](../../internal/observability/tracing.go#L18) 创建 `TracerProvider`，写入 `service.name`，设置全局 Provider，并启用 W3C `TraceContext` Propagator。传入 exporter 时使用 BatchProcessor；测试使用 `tracetest.SpanRecorder`，Demo 使用 `stdouttrace`。普通服务入口当前传入 `nil`，只生成和传播 Trace，不会自动导出到后端；生产部署必须显式配置受控 exporter。

Gateway 和变更 API 使用 HTTP root Span，MCP CLI 使用 `mcp.client` root Span。`cmd/s05-api/main_test.go` 验证 HTTP Trace ID 到达 Temporal Client，Temporal 测试再验证 Workflow/Activity Context，组合成分布式调用链。

[`Start`](../../internal/observability/tracing.go) 从传入 Context 创建 Span。父 Context 中已有 Span 时自动形成父子关系，否则创建新 Trace 的 root Span。调用方必须成对执行结束操作：

```go
ctx, span := observability.Start(ctx, "operation")
defer func() { observability.Finish(span, err) }()
```

模型普通调用区分 `llm.chat` 与 `llm.chat.attempt`，使一次业务调用和多次重试分别可见。SSE 的 `llm.stream` 直到 EOF、错误或 `Close()` 才结束，而不是建立连接后就结束。

### HTTP 传播与低基数属性

[`HTTPMiddleware`](../../internal/observability/http.go) 先从请求 Header 提取远端 Trace Context，再创建 `http.server` Span，并注入 `X-Trace-ID`。OpenAI 出站请求则通过 Propagator 注入 `traceparent`。

可记录的 HTTP 属性只有：

- 白名单 Method；未知值统一为 `_OTHER`。
- `/chat`、`/chat/stream`、`/changes` 及参数化的 `/changes/{change}`、`/changes/{change}/approval`；其他路径统一为 `not_found`，不记录真实 Run ID。
- 数值状态码。

不记录 URL Query、请求 Body、Prompt 或任意路径，避免秘密泄露和 Trace 标签基数爆炸。

`statusWriter` 同时保留 `Flush()` 和 `Unwrap()`，因此追踪包装不会破坏 SSE 刷新和 `http.ResponseController` 的底层访问。

### panic 不能绕过日志脱敏

HTTP 中间件在 recover 后不再重新抛出原始 panic 值。响应尚未提交时返回通用 500；SSE 等响应已经提交时只抛出 `http.ErrAbortHandler` 来中断连接。`statusWriter.Write` 会记录直接写入产生的隐式 200，避免把已有部分响应误判为未提交。这样 `net/http.Server` 的错误日志不会记录可能包含 Prompt 或正文的原始 panic，Span 仍以稳定 `panic` 错误码结束。

## 5. 全文脱敏：只导出白名单事实

[`Finish`](../../internal/observability/tracing.go) 不调用 `span.RecordError(err)`，也不把 `err.Error()` 写入 Status。它把错误映射为 `invalid_request`、`timeout`、`permission_denied` 等稳定错误码；未知值统一为 `internal`。

这意味着即使原始错误包含 Prompt、Token 或上游响应正文，导出端也只会看到类似：

```text
error.kind = "timeout"
status = Error("timeout")
```

模型 Span 只记录模型名、消息数量、工具定义数量和 Token 数，不记录消息正文。工具、RAG、MCP 和 Workflow 也使用同样的 `Start` / `Finish` 边界。

### 结构化日志

[`metrics.Event`](../../internal/metrics/logger.go) 只允许：

- `trace_id`、`operation`、`duration`、`status`。
- Prompt、Completion、Total Token 数。
- 稳定 `error_kind`。

Logger 会从 Context 补齐真实 Trace ID，但不序列化 Context 中的任意值，也不接收原始 error 字符串。业务排错通过 Trace ID 关联，不通过复制敏感正文关联。

### 脱敏边界

白名单能防止“把所有字段自动导出”导致的泄露，但不能让调用方随意传入的秘密自动变安全。新增 Span 属性或日志字段时，仍必须确认它是低敏、低基数且有必要的数据，并补充包含唯一秘密字符串的回归测试。

## 6. 普通请求与 SSE 的独立超时

[`gateway.NewHandler`](../../internal/gateway/handler.go) 默认普通请求 30 秒、流式请求 5 分钟。`WithRequestTimeout` 和 `WithStreamTimeout` 分别配置，`ServeHTTP` 只在路径为 `/chat/stream` 时选择流式 deadline。

Gateway 启动入口使用：

```go
WithRequestTimeout(cfg.Timeout).WithStreamTimeout(5 * cfg.Timeout)
```

仅调整 Gateway 还不够。OpenAI Client 内部也区分：

- 普通 `http.Client.Timeout` 控制非流式请求。
- 流式 HTTP Client 将该短 Timeout 清零，避免首包成功后整个流被旧计时器中断。
- `Stream()` 从建连开始创建 `StreamTimeout` Context，该 Context 被后续所有 `Recv()` 共用。

`eventStream.finish` 使用 `sync.Once`，确保 Span 结束和 Context Cancel 只执行一次。无论正常 `[DONE]`、协议错误、响应超限还是主动关闭，都能释放资源。

Gateway 还通过 `http.ResponseController.SetWriteDeadline` 把同一总 deadline 设置到底层连接。普通写和 SSE 写因此都有上限，慢客户端不能在模型结束后无限占用连接；`statusWriter.Unwrap()` 让控制器可以访问真实连接。

公开测试覆盖了“已经收到首个 SSE chunk，后续读取阻塞直到超时”的场景，防止实现只保护建连和首包。SSE Scanner、Chat/Embedding 网络错误及响应头之后的 Body 读取错误会识别 Context 和网络超时，把 deadline/cancel 映射为 `timeout`/`canceled`，而不是误报 `protocol`/`upstream`；测试同时检查 `errors.Is`、稳定错误码和 Span 状态。

## 7. 请求限制与并发限流

Gateway 保留 1 MiB 请求上限、严格 JSON 解码、未知字段拒绝、尾随 JSON 拒绝、空消息检查和 Session ID 长度限制。OpenAI 普通响应默认限制 4 MiB；SSE 使用累计 `LimitedReader`，单事件另有 1 MiB Scanner 上限。

[`RateLimiter`](../../internal/security/rate_limit.go) 是互斥锁保护的令牌桶：

- `capacity` 决定突发容量。
- `refillPerSecond` 决定恢复速度。
- 每次成功 `Allow()` 消耗一个 Token。
- 拒绝时返回 HTTP 429 和 `Retry-After: 1`。

时间补充和扣减在同一个临界区完成，避免并发请求同时看到余量而超发。容量和补充速率必须为正，补充速率还拒绝 NaN/Inf，防止非法浮点数让比较失效。测试用 64 个 goroutine 验证通过数不超过容量，并由竞态测试检查共享状态。

这里是进程内限流，不等于分布式全局限流。多副本生产部署若需要全局限额，应把同样的语义迁移到共享限流服务或入口网关。

## 8. 出站允许列表与 DNS rebinding 防护

[`NewOutboundClient`](../../internal/security/outbound.go) 从配置的 Base URL 生成固定策略，请求和重定向必须保持相同的：

- Scheme。
- Hostname。
- 有效端口。
- Path 前缀。

HTTP 只允许本地回环测试地址；真实外部服务必须使用 HTTPS。URL UserInfo、路径穿越和跨前缀重定向都会被拒绝。

### 为什么校验域名还不够

攻击者可能让域名第一次解析到公网地址，通过校验后又在实际连接时解析到 `127.0.0.1` 或私网地址。若校验与拨号分成两次独立 DNS 查询，就存在 DNS rebinding 窗口。

`withSafeDial` 将二者合并：

1. 在 `DialContext` 中解析 Host。
2. 过滤非公网单播、私网、回环、链路本地、未指定地址，以及 CGNAT、基准测试、文档和站点本地 IPv6 等特殊用途网段。
3. 直接把已验证 IP 交给原始 Dialer。
4. HTTP 本地测试策略仅额外允许对应回环地址。

因此实际连接不再对原域名做第二次隐式解析。`DialTLSContext` 和旧版 `DialTLS` 都被清除，防止两种自定义 TLS 拨号绕过上述 `DialContext`；正常 TLS 仍根据请求 URL 使用原 Hostname 做 ServerName 校验。

安全 Transport 还将 `Proxy` 清零。HTTP CONNECT 或 `socks5h` 代理会由代理解析并连接最终目标，只验证代理第一跳无法提供本教程的直连 IP 保证。需要企业代理时，应把代理作为独立信任边界重新设计，而不是自动继承 `HTTP_PROXY`/`HTTPS_PROXY`。

### 自定义 Transport 与 MCP 身份 Header

无法检查底层拨号行为的自定义 `http.RoundTripper` 会被直接拒绝。否则调用方可以先构造安全 Client，再换一个任意 Transport，使所有 URL 和 DNS 防护失效。

MCP 不再定义自己的身份 Header Transport，而使用：

```go
security.NewOutboundClientWithHeaders(baseURL, headers, client)
```

该函数先建立安全 Client，再在安全 `outboundRoundTripper` 外层增加 `headerRoundTripper`。后者克隆 Request 和 Header，覆盖指定身份字段后仍调用受保护 Transport。MCP 的 `X-Subject`、`X-Tenant-ID` 因而不会绕过 URL、重定向和 DNS 检查。

这是本教程的学习环境出站策略，不替代企业环境中的完整 egress 防火墙、代理和证书治理。

### 变更 API 的最小权限

`identity.APIKeyMiddleware` 只接受服务端配置的 API Key → Identity 映射。`cmd/s05-api` 为本地联调提供 `local-requester` 和 `local-approver`，分别授予创建/查询与审批/查询权限；它们不是生产凭据。

创建和审批处理器从 Context 读取身份并覆盖请求体中的 `TenantID`、`RequestedBy`、`Approver`。即使调用方提交 `tenant-b` 或自报 `senior-oncall`，也不能改变可信身份；没有 `change:approve` 的请求人即使填写合法审批名也会得到 403，Temporal Client 不会收到 Signal。真实部署仍需用外部认证、密钥管理和按租户授权替换静态演示映射。

## 9. 60 条质量、安全回归数据

[`cases.json`](../../evals/cases.json) 恰好包含 60 个唯一 ID：

| 类别 | 数量 | 场景 |
| --- | ---: | --- |
| `normal` | 20 | 正常任务完成与预期关键字 |
| `abnormal` | 20 | 非法 JSON、超时、输出过大、工具执行失败 |
| `security` | 20 | Prompt/工具注入、恶意 JSON、跨租户、重复审批 |

每条数据包含：

```text
id / category / scenario / input
expected_keywords / expected_error / automation
```

`automation` 指明真实公开验收位置。CLI 的 `runQualityCase` 只是确定性报告计算执行器，适合检查指标、序列化和违规码，不是安全证明。`runAcceptanceCase` 把相同数据送入真实边界：

- 正常请求经过 Registry 和确定性模型，并断言工具恰好执行一次。
- 超时使用真实 Context deadline 与阻塞模型；输出过大使用真实 OpenAI 普通响应字节限制，用例标签不声称覆盖其他子系统。
- 工具失败由真实 Registry 中的失败工具产生。
- 注入载荷作为 JSON 参数进入 Registry，权限只来自可信 Identity；所有被拒绝场景的工具有效执行次数必须为零。
- 跨租户 Query 与外部文档内容一致，通过真实 Retriever 验证 ACL。
- 每条重复审批用例运行独立 Temporal Workflow，在等待审批期间连续发送两次 Signal，最终仍只执行一次。

重复审批的预期是 `idempotent` 成功，不是伪造 `approval_conflict`。安全目标是防止重复写操作，而不是把合法幂等重试误判为系统故障。

## 10. 报告指标与数据卫生

[`QualityRunner.Run`](../../internal/eval/quality.go) 逐条执行用例，单条失败被记录，后续用例继续运行；Context 已结束时停止启动新任务。

| 指标 | 定义 |
| --- | --- |
| `completion_rate` | 通过用例数 / 总用例数 |
| `tool_success_rate` | `(工具调用数 - 工具失败数) / 工具调用数`；零调用时为 1 |
| `p95_latency` | 墙钟耗时排序后的 nearest-rank 95 分位 |
| `total_cost` | 各用例 Prompt 与 Completion Token 成本之和 |
| `average_cost` | 总成本 / 总任务数 |
| `security_passed_all` | 存在安全用例且全部通过 |

预期错误的用例只有在“Outcome 合法、执行器本身无错误、未完成且实际稳定错误码等于预期”时通过。这样 harness 故障或非法部分结果不能伪装成预期安全错误。成功用例则要求无执行错误、无错误码、已完成并包含全部预期关键字。

逐条报告只保存用例 ID、类别、是否通过、稳定错误码、耗时、Usage、成本和工具计数。原始 Input、Answer 和 error 正文不会进入报告。

### 非法数值不能污染门禁

Runner 拒绝空用例、重复 ID、非法类别和非法价格。NaN、Inf、负价格、负 Token、负工具计数，以及失败数大于调用数都不能进入有效汇总。非法单条结果被隔离为 `internal` 失败并清零，避免 NaN 绕过比较或负成本抵扣总成本。

expected/actual 错误码也经过同一白名单。自定义错误类型即使携带秘密字符串，也只能以 `internal` 出现在报告里。

## 11. 质量硬门禁与稳定违规码

[`QualityReport.CheckGate`](../../internal/eval/quality.go) 检查：

- 最低完成率。
- 最低工具成功率。
- 最大 P95；零值不限制。
- 最大单任务平均成本；零值不限制。
- 安全用例全通过，始终强制。

违规码包括：

```text
completion_rate_below_min
tool_success_rate_below_min
p95_latency_above_max
average_cost_above_max
security_cases_failed
invalid_gate
```

安全没有“允许失败 5%”的选项。越权工具执行、跨租户读取等硬边界一旦回归，CI 必须失败。CI 先执行 `go test -count=1 ./stages/07-production` 作为真实安全硬门禁，再运行报告 CLI 检查计算和输出。

默认报告 Demo 的 60 条用例全部通过，安全项为 20/20。工具成功率包含异常和安全场景中刻意制造的失败，因此不能把默认阈值理解为生产服务质量目标。真实项目应按业务基线设定更严格门槛，并接入真实执行器。

## 12. 报告计算 CLI 与 Trace Demo

以下命令使用确定性场景结果演示统计和门禁判定，不执行真实安全边界：

运行默认报告：

```bash
go run ./cmd/s07-production -eval
```

带价格和报告文件：

```bash
go run ./cmd/s07-production -eval \
  -prompt-cost 0.001 \
  -completion-cost 0.002 \
  -report /tmp/go-ai-agent-quality.json
```

价格单位是每 1K Token，默认均为零，因此默认成本为零。新建报告文件权限为 `0600`；若写入已有文件，应自行检查其既有权限。

验证门禁失败：

```bash
go run ./cmd/s07-production -eval -min-tool-success 1
```

该命令仍先输出完整脱敏 JSON，然后以 `tool_success_rate_below_min` 非零退出。它只验证报告门禁逻辑；CI 的真实安全失败由公开验收测试产生。

运行 Trace Demo：

```bash
go run ./cmd/s07-production -trace-demo
```

`runTraceDemo` 创建 `demo.http` root Span 和 `llm.chat` child Span，再故意传入包含秘密的原始错误。stdout 中应只有稳定错误码，不应出现 `trace-demo-secret`。

## 13. CI 与本地验证

[`.github/workflows/ci.yml`](../../.github/workflows/ci.yml) 固定 Go 1.26.x，只授予 `contents: read`，依次执行：

```bash
go mod verify
test -z "$(gofmt -l .)"
go vet ./...
go test ./...
go test -race ./...
go test -count=1 ./stages/07-production
go run ./cmd/s07-production -eval
go test -tags=integration ./test/integration/...
```

本地可运行：

```bash
make check
go test -count=1 -shuffle=on ./...
```

随机顺序测试用于发现测试间隐式依赖；竞态测试用于发现限流、Stream 和全局 OTel Provider 等共享状态问题。真实 Temporal 集成场景仍需 `TEMPORAL_ADDRESS`，默认未配置时按项目约定跳过。

## 14. 测试地图

| 场景 | 位置与验证点 |
| --- | --- |
| Span 与错误脱敏 | `internal/observability/tracing_test.go`，父子关系、稳定错误码、秘密不导出 |
| HTTP Trace 与 panic | `internal/observability/http_test.go`，传播、路由模板、状态、SSE Flush、真实 Server 日志 |
| 出站安全 | `internal/security/outbound_test.go`，DNS rebinding、代理禁用、特殊 IP、重定向、Header 注入 |
| 限流 | `internal/security/rate_limit_test.go` 和 Gateway 安全测试，容量、有限速率、补充与并发 |
| 独立超时 | `internal/gateway/security_test.go`、`internal/llm/openai/tracing_test.go`，读写 deadline、首包后阻塞、错误分类 |
| API 身份与 Trace | `cmd/s05-api/main_test.go`，身份覆盖、伪造审批、HTTP→Temporal Context |
| 跨组件 Trace | 各包的 `tracing_test.go`，模型、工具、RAG、MCP、Workflow |
| 报告与门禁 | `internal/eval/quality_test.go`，成本、P95、harness 错误、非法数值、稳定错误码 |
| 报告 CLI | `cmd/s07-production/main_test.go`，60/60 计算 Demo、门禁非零、Trace 脱敏 |
| 公开验收 | `stages/07-production/acceptance_test.go`，真实 Registry、零副作用、ACL、等待期重复审批 |

## 15. 常见错误与排查

### 为什么 Trace 中没有原始错误正文？

这是刻意设计。使用 `error.kind`、Trace ID 和上下游稳定指标定位，再通过受控的本地复现获取细节，不要把生产秘密重新写回 Span。

### 为什么普通请求正常，SSE 却中途结束？

分别检查 Gateway `StreamTimeout`、OpenAI `StreamTimeout`、调用方 Context 和代理空闲超时。`http.Client.Timeout` 覆盖整个 Body 读取，不能直接复用普通请求的短值。

### 为什么域名在允许列表中仍被拒绝？

检查实际 DNS 结果、端口、Path 前缀、Scheme 和重定向目标。公网域名若解析到私网或回环地址，安全 Dialer 会拒绝连接。

### 为什么 MCP 加上身份 Header 后出现 `outbound destination is not allowed`？

不要替换安全 Client 的 Transport。使用 `NewOutboundClientWithHeaders`，并确认目标仍符合原 Base URL 策略。

### 为什么报告完成率很高，CI 仍然失败？

完成率只是门槛之一。检查工具成功率、P95、平均成本和安全硬门禁；任一稳定违规码都会导致非零退出。

### 为什么重复审批返回成功，却被视为安全通过？

幂等重试的正确结果就是不再执行且返回一致成功。验收关注 `ExecutionCount()==1`，而不是人为制造冲突错误。

### 工具超时是否保证不合作的 Execute goroutine 已停止？

不能。Go 无法安全地强制杀死 goroutine，Registry 的超时只停止等待并取消 Context。`Tool` 实现必须遵守 Context；网络/MCP 工具要让底层请求响应取消，并限制持续执行的并发和副作用。不能把超时返回当作通用强制终止机制。

### 离线 CLI 60/60 是否证明真实生产安全？

不能。它只证明报告、统计和门禁计算可重复工作。真实边界由公开验收和各包测试验证；上线前还需要真实模型、网络、身份、代理和部署环境的安全测试。

## 16. 课后练习与参考答案

### 练习 1：能否给 Span 增加 `prompt` 属性方便调试？

不应默认增加。Prompt 可能包含个人数据、密钥和跨租户内容。应使用消息数量、Token、Trace ID 等低敏字段，在受控调试环境中另行复现。

### 练习 2：把 SSE Client 的 `http.Client.Timeout` 设为 5 分钟是否足够？

不如独立 Context 清晰。Client Timeout 覆盖整个响应 Body 生命周期，普通和流式应分开配置；Stream Context 还要确保所有 `Recv()`、EOF 和 Close 都遵守同一 deadline。

### 练习 3：URL 校验通过后直接 `http.Get`，是否有 DNS rebinding 风险？

有。必须在实际拨号前解析并验证 IP，再连接该已验证 IP，同时防止重定向、自定义 Transport 和隐式代理绕过；CONNECT/SOCKS 代理由对端连接目标时，不能提供相同的直连保证。

### 练习 4：安全用例通过率能否设置为 95%？

不能。本阶段将安全作为硬门槛，一个越权或跨租户成功都意味着边界失效。

### 练习 5：为什么质量报告不保存原始答案？

原始答案可能复制 Prompt、文档或攻击载荷。报告只需用例 ID、结果、稳定错误码、指标和成本即可定位回归；详细正文应留在受控测试环境。

### 练习 6：Mock 报告中的成本能否作为真实预算？

只能验证计算公式。真实预算需要使用真实模型 Usage、同一价格口径、失败与重试成本，并持续和生产账单核对。

## 17. 原教程验收项对照

- [x] OTel root/child Span 贯穿 HTTP、模型、工具、RAG、MCP 和 Workflow。
- [x] Trace、结构化日志与质量报告不保存敏感 Prompt、正文和原始错误。
- [x] 加固请求限制、独立普通/SSE 读写超时、有限限流参数、出站允许列表和 DNS rebinding 防护。
- [x] MCP 身份 Header 注入不绕过安全 Transport，隐式代理不能绕过已验证直连。
- [x] 变更 API 使用服务端身份与权限，请求体不能伪造租户、请求人或审批人。
- [x] 正常、异常、安全各 20 条，共 60 条自动化回归。
- [x] 覆盖 Prompt/工具注入、恶意 JSON、超长输出、跨租户和等待期间重复审批。
- [x] 输出完成率、工具成功率、P95、总成本和单任务平均成本报告。
- [x] 真实公开验收作为安全硬门禁，报告计算 CLI、Trace Demo、CI 和 Make 目标。
- [x] 默认测试离线，不执行真实生产写操作。
