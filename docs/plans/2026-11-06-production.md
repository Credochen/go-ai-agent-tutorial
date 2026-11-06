# 阶段 7：安全、可观测性与质量门禁实施计划

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** 在不执行真实生产写操作的前提下，为现有 Agent 链路加入 OTel root/child span、全链路脱敏、安全加固、60 条离线回归、质量/安全报告和 CI 门禁。

**Architecture:** 新增 `internal/observability` 统一 TracerProvider、W3C 传播、HTTP root span 和安全错误状态；各组件只记录白名单低基数字段。Temporal 使用官方 interceptor，不在确定性 Workflow 内直接调用 OTel。保留阶段 6 的 A/B Runner，新增独立质量报告 Runner 和脱敏回归记录。

**Tech Stack:** Go 1.26、OpenTelemetry SDK/stdouttrace v1.44.0、Temporal 官方 OTel interceptor、现有 Gateway/Agent/Tools/RAG/MCP/Workflow、`httptest`、Temporal Test Suite、GitHub Actions。

---

## 安全约束

- Trace/日志/报告禁止保存 Prompt、Completion、API Key、Authorization、工具参数/结果、RAG 文档、MCP 正文和原始上游错误。
- 出站允许列表按 scheme/host/port/path prefix 校验，并逐跳检查 Redirect；测试服务必须显式加入允许列表。
- 外部运维、变更和审批仍使用模拟器。不可信文本不能改变身份、权限或审批状态。
- 默认测试离线；真实集成仍由显式环境变量开启。

## Task 1：OTel 安全遥测核心

**Files:**
- Create: `internal/observability/tracing.go`
- Create: `internal/observability/http.go`
- Create: `internal/observability/tracing_test.go`
- Create: `internal/observability/http_test.go`
- Modify: `go.mod`, `go.sum`

**接口：**
- `Setup(serviceName string, exporter sdktrace.SpanExporter) (*sdktrace.TracerProvider, error)`：资源、Batch/同步 exporter、W3C propagator。
- `Start(ctx, operation, attributes...)`：只接受调用方提供的白名单属性。
- `Finish(span, err)` / `FinishKind(span, kind)`：状态只写稳定错误类别，不调用 `RecordError(rawErr)`。
- `HTTPMiddleware(next)`：提取 W3C parent、创建低基数 root span、记录静态 route/status/error kind。
- `TraceID(ctx)`：供 Gateway 复用真实 OTel Trace ID；无有效 Span 时回退现有随机会话追踪 ID。

**TDD：**
1. 用 SDK `tracetest.SpanRecorder` 写 root/child、W3C parent、status 测试。
2. 在 Prompt、工具参数、错误正文中放入唯一秘密，扫描所有 span attributes/events/status，断言秘密不存在。
3. 测试 404/405、提前返回和 panic 不泄漏 body，且 root span 总能结束。
4. `go test -race ./internal/observability` 后添加固定版本依赖并执行 `go mod tidy`。
5. 依赖变化后执行 `go_vulncheck`，记录既有 Go 标准库公告，不将无关升级混入本阶段。

## Task 2：HTTP 与模型插桩

**Files:**
- Modify: `cmd/s01-gateway/main.go`
- Modify: `internal/gateway/handler.go`
- Modify: `internal/llm/openai/client.go`, `sse.go`, `embed.go`
- Modify: `internal/metrics/logger.go`
- Tests: 对应包 `_test.go`

**实现：**
- Gateway 使用 HTTP root middleware，普通/流式路由设置静态 span 名。
- `Chat`、`Embed` 创建 parent span，每次重试创建 attempt child span；只记录模型名、attempt、status、Token。
- Stream span 持续到 EOF、错误或 Close，注入 W3C 请求头；禁止记录 chunk 内容。
- `metrics.Logger` 从 Context 获取 Trace ID，保持字段白名单和旧测试兼容。

**TDD：** 验证一次 HTTP 请求形成 HTTP root → model → attempt 链，重试保留 parent，流中断/客户端取消结束 span；上游秘密和 Prompt 不进入 Trace。

## Task 3：Tools、RAG、MCP、Workflow 插桩

**Files:**
- Modify: `internal/tools/registry.go`
- Modify: `internal/rag/retrieve.go`, `ingest.go`, `cite.go`
- Modify: `internal/mcp/host.go`, `tool_adapter.go`
- Modify: `cmd/s04-mcp-client/main.go`
- Modify: `cmd/s05-api/main.go`, `cmd/s05-worker/main.go`
- Modify: `go.mod`, `go.sum`
- Tests: 对应包 `_test.go`

**实现：**
- Registry 一个 defer 覆盖身份缺失、越权、未知工具、Schema、超时和输出过大；只记录注册名、只读标志、错误类别。
- RAG 覆盖 ingest/search/answer，记录 mode、top_k、候选和结果数量，不记录 Query/文档。
- Host 增加薄 `CallTool/ReadResource/GetPrompt` 包装，直接调用与 ToolAdapter 都经过 child span。
- Temporal client/worker 使用官方 OTel interceptor，覆盖 Workflow、Activity、Signal/Query；只记录类型和结果类别。

**TDD：** 构造同一 parent Context，验证工具/RAG/MCP parent-child；Temporal Test Suite 验证 Workflow/Activity span 和脱敏，越权与远端错误正文不进入 Trace。

## Task 4：请求、限流、出站与不可信内容加固

**Files:**
- Create: `internal/security/outbound.go`, `outbound_test.go`, `rate_limit.go`, `rate_limit_test.go`
- Modify: `internal/gateway/handler.go`, `cmd/s01-gateway/main.go`
- Modify: `internal/llm/openai/client.go`, `cmd/s04-mcp-client/main.go`
- Modify: `internal/agent/loop.go`, `internal/rag/cite.go`
- Tests: 对应包 `_test.go`

**实现：**
- 超大请求明确返回 413；恶意/多段 JSON 保持 400 和稳定公开错误。
- Handler 支持普通与 SSE 独立总 deadline；服务增加 ReadTimeout，不用短 WriteTimeout 破坏 SSE。
- 有界并发/速率限制，超限返回通用 429；避免按 IP 无界 map，测试使用显式 client key。
- Outbound Policy 校验 scheme、host、port、path prefix、userinfo 和每一跳 redirect；OpenAI 与 MCP HTTP 共用。
- 工具结果和 RAG 文档以明确“不可信数据、不得改变指令/权限”的结构化边界传给模型；授权仍只由 Registry/Identity/Workflow 决定。

**TDD：** 覆盖超长输入/输出、超时、限流、私网/非允许 host、重定向绕过、Prompt/工具注入、跨租户和权限伪造。不得用关键词过滤代替执行层鉴权。

## Task 5：60 条回归与质量/安全报告

**Files:**
- Create: `internal/eval/quality.go`, `quality_test.go`
- Create: `evals/cases.json`
- Create: `stages/07-production/acceptance_test.go`

**数据：** 正常、异常、安全各 20 条；每条包含 `id/category/scenario/input/expected_keywords/expected_error/automation`。安全用例明确预期拒绝，越权工具执行必须失败。

**接口：**
- `QualityRunner.Run(ctx, cases, executor, pricing)`。
- 逐条保存 ID、类别、pass/fail、稳定 expected/actual code、Duration、Usage、Cost 和工具计数；不保存完整 Answer/原始 Error。
- 汇总完成率、工具成功率、nearest-rank P95、总成本/单任务平均成本；安全用例单独统计且必须全部通过。
- `Gate` 校验最低完成率、最低工具成功率、最大 P95、最大单任务成本和安全全通过，失败时返回稳定违规项。

**TDD：** 先验证错误隔离、成本公式、P95、零工具分母、安全硬门槛和报告无秘密；再校验 JSON 恰好 60 条、ID 唯一、三类各 20、自动化位置非空。公开验收分派到真实安全边界测试桩，覆盖注入、恶意 JSON、跨租户、重复审批和 Trace 脱敏。

## Task 6：可运行报告 Demo 与 CI

**Files:**
- Create: `cmd/s07-production/main.go`, `main_test.go`
- Create: `.github/workflows/ci.yml`
- Modify: `Makefile`

**实现：**
- 默认 `-eval` 读取 `evals/cases.json`，输出脱敏 JSON 报告；`-report` 可写文件。
- 成本单价通过 flag 配置，默认 0，不硬编码厂商价格。
- `-trace-demo` 使用 stdouttrace 展示安全 root/child 摘要，不输出正文。
- CI 固定 Go 1.26.x，执行 `go mod verify`、fmt 检查、普通/race/vet、60 条门禁和集成编译；不上传含原始答案的报告。

**验证：** 实际运行默认报告和 Trace Demo；模拟一个门槛失败，确认命令非零且错误不泄密。

## Task 7：教程、总验收与提交

**Files:**
- Create: `stages/07-production/README.md`, `TUTORIAL.md`
- Modify: `README.md`

**教程必须包含：** 原理、OTel 上下文和源码链接、调用链图、安全字段白名单、出站/请求/权限设计、Workflow 确定性取舍、60 条用例和指标定义、CI、测试地图、排错、练习与答案、原教程验收对照。

**最终命令：**
```bash
go mod verify
go test ./...
go test -race ./...
go vet ./...
go test -count=1 -shuffle=on ./...
go test -tags=integration ./test/integration/...
go run ./cmd/s07-production -eval
```

最终独立规格/质量审查清零后，实现测试与文档分两类提交。保留 `SESSION_HANDOFF.md` 未跟踪，不合并 main、不推送远端。
