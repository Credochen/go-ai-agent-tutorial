# 阶段 7：安全、可观测性与质量门禁

本阶段基于 `stage/06-multi-agent`，为现有 Gateway、模型、工具、RAG、MCP 和 Temporal Workflow 增加 OpenTelemetry 追踪与脱敏，加固超时、限流和出站访问，并建立 60 条正常、异常、安全回归及可执行质量门禁。

详细教程：[TUTORIAL.md](TUTORIAL.md)。

## 核心组件

- `internal/observability/`：OTel Provider、root/child Span、W3C Trace Context、HTTP 中间件和稳定错误码。
- `internal/metrics/logger.go`：只输出 Trace ID、操作、耗时、状态、Usage 和错误码的白名单日志。
- `internal/security/outbound.go`：出站 URL 策略、DNS rebinding/SSRF 防护、安全重定向和身份 Header 注入。
- `internal/security/rate_limit.go`：并发安全的令牌桶与 HTTP 429 中间件。
- `internal/gateway/handler.go`：普通请求与 SSE 独立超时及写 deadline，保留请求大小和严格 JSON 限制。
- `internal/llm/openai/`：覆盖整个 `Recv()` 生命周期的流式超时、稳定错误分类和响应字节限制。
- `internal/identity/http.go` 与 `cmd/s05-api`：服务端 API Key 身份映射、最小权限和请求体身份字段覆盖。
- `internal/eval/quality.go`：60 条用例报告、成本与 P95 统计、稳定错误码和质量门禁。
- `evals/cases.json`：正常、异常、安全各 20 条有编号、输入、预期和自动化位置的用例。
- `cmd/s07-production`：确定性报告计算 Demo、报告文件和脱敏 Trace Demo。
- `.github/workflows/ci.yml`：格式、依赖、vet、普通测试、竞态、真实边界安全门禁、报告 Demo 和 integration 基线。

## 运行 60 条报告计算 Demo

```bash
go run ./cmd/s07-production -eval
# 或
make eval-production
```

默认使用确定性离线执行器，不需要 API Key 或网络服务。报告包含完成率、工具成功率、P95、成本、安全通过数和逐条稳定结果，不包含原始输入、答案或原始错误。该命令只演示报告计算与门禁判定，不能证明真实安全边界有效；CI 的安全硬门禁是 `go test -count=1 ./stages/07-production`。

指定每 1K Token 价格并保存报告：

```bash
go run ./cmd/s07-production -eval \
  -prompt-cost 0.001 \
  -completion-cost 0.002 \
  -report /tmp/go-ai-agent-quality.json
```

新建报告文件使用 `0600` 权限。可通过以下参数调整门禁：

```text
-min-completion 1
-min-tool-success 0.4
-max-p95 5s
-max-average-cost 0
```

`0` 的平均成本上限表示不限制；安全用例必须全部通过，没有放宽开关。门禁失败时仍输出脱敏 JSON，再以稳定违规码非零退出。

## 运行 Trace Demo

```bash
go run ./cmd/s07-production -trace-demo
```

命令通过 `stdouttrace` 输出 `demo.http` 和子 Span `llm.chat`。演示错误只会导出稳定错误码，不会导出原始错误正文。

## 测试与验收

```bash
go test -v ./internal/observability/... ./internal/security ./internal/eval
go test -v ./internal/gateway ./internal/llm/openai ./internal/mcp ./internal/rag ./internal/workflow
go test -v ./cmd/s05-api ./cmd/s07-production ./stages/07-production
go test -race ./internal/observability/... ./internal/security ./internal/eval ./cmd/s07-production ./stages/07-production
```

公开验收实际执行 Registry、身份权限、RAG 租户隔离、Context deadline、OpenAI 响应限制和等待审批期间的 Temporal 重复 Signal，并断言被拒绝工具执行次数为零。CLI 的离线执行器只用于快速、可重复地验证报告计算；真实公开验收才是 CI 安全硬门禁。

完整验证：

```bash
make check
go test -count=1 -shuffle=on ./...
```

真实 Temporal Worker 集成场景仍需要 `TEMPORAL_ADDRESS`；未设置时按既有约定跳过真实外部服务场景。
