# 阶段 0：工程骨架与统一模型契约

> 本文是阶段 1 详细教程的第一部分。先建立可测试的工程边界，再进入真实 HTTP 与 SSE 开发。

## 1. 学习目标

完成后应能回答：

1. 为什么应用需要自己的 Provider 抽象，而不是让业务代码直接依赖某个模型 SDK？
2. 为什么 Chat、Stream、Embedding 和 Rerank 要拆成小接口？
3. 离线 Mock 如何让 Agent 测试可重复？
4. 为什么密钥必须由环境注入，且不能出现在错误和日志里？

前置知识：Go Module、接口、结构体、`context.Context` 和基础单元测试。

## 2. 本阶段实现了什么

```text
环境变量 → config.Load → 启动校验 → Config
                                  │
业务请求 → llm.ChatModel ← mock.ChatModel（离线脚本与固定回答）
```

当前没有真实网络请求。`openai` 只作为已识别的 Provider 名称，HTTP Client 在阶段 1 实现。

## 3. 配置加载与校验

实现位于 `internal/config/config.go`。

`Load` 先填默认值，再读取环境变量，最后调用 `Validate`。这样启动时能立即发现错误，而不是等第一次模型请求才失败。

关键点：

- 默认 Provider 是 `mock`，所以新克隆项目即可运行测试。
- `LLM_TIMEOUT` 使用 `time.ParseDuration`，支持 `500ms`、`30s` 等格式。
- `LLM_MAX_RETRIES` 表示最大额外重试次数，不是总请求次数。
- OpenAI 模式必须有密钥、模型名和绝对 HTTP(S) Base URL。
- 校验错误不包含 `APIKey` 的值，避免把秘密写进日志。

注意：`config.Load` 不读取 `.env` 文件。这是刻意保持边界简单；Shell、IDE 或容器负责注入环境变量。

## 4. 统一模型契约

实现位于 `internal/llm/model.go`。

### Message 与 ToolCall

`Message` 不只保存文本，还预留 `ToolCalls` 和 `ToolCallID`。阶段 2 的 Agent Loop 会使用它们把模型发起的调用与工具结果一一对应。

### ChatModel 与 StreamChatModel

非流式和流式是不同能力：

- `ChatModel.Chat` 一次返回完整答案。
- `StreamChatModel.Stream` 返回 `ChatStream`，调用方通过 `Recv` 持续读取增量，并负责 `Close`。

拆开后，只支持非流式的模型不必实现无意义的流式方法。流式响应的错误、取消和重试语义也不同，将在 SSE 部分详细讨论。

### Embedder 与 Reranker

`Embedder` 把文本转换为向量，`Reranker` 对候选文档重新评分。它们不是聊天模型的附属方法，因此独立定义，阶段 3 可分别替换实现。

## 5. 离线 Mock

实现位于 `internal/llm/mock/chat.go`。

`NewChatModel` 接收一组 `ChatStep`，每次 `Chat` 消费一步。每一步可以返回正常响应或错误，因此能精确模拟“第一次失败、第二次成功”等场景。

`Requests` 返回已接收请求的副本，测试可以验证业务层有没有传对模型名、消息和工具定义。互斥锁保护脚本和请求记录，避免并发测试产生数据竞争。

`DefaultChatModel` 提供固定中文回答，是最小离线 Demo。脚本耗尽会返回 `ErrNoResponse`，不会悄悄联网或生成随机结果。

运行：

```bash
go test ./internal/llm/mock -run ExampleDefaultChatModel -v
```

## 6. 测试如何证明行为

- `internal/config/config_test.go`：验证默认值、合法真实配置、非法 Provider、超时、重试和缺失凭据。
- `internal/llm/mock/chat_test.go`：验证固定回答、脚本顺序、错误传播、脚本耗尽、取消传播和请求记录。

测试使用 `t.Setenv` 隔离环境，不依赖开发者机器上的真实配置；错误断言只检查稳定的错误类别或关键文字，不比较整个错误字符串。

## 7. 常见错误

### “项目不用真实模型，为什么还要定义这么多类型？”

统一契约不是为了模仿某个厂商，而是隔离后续 Agent、RAG 与传输协议。当前只实现 Mock，其他实现按需添加，不提前创建空 Provider。

### “mock-model 是真实模型吗？”

不是。它只是离线默认标识，不会发起网络请求。

### “为什么测试找不到 Go 包？”

必须在包含 `go.mod` 的仓库根目录执行命令，导入路径以 `go-ai-agent` 开头。

## 8. 练习与参考答案

### 练习 1：如何让重试次数为零？

设置 `LLM_MAX_RETRIES=0`。这表示首次请求失败后不再额外重试。

### 练习 2：如何模拟两次调用都成功但内容不同？

用两个 `mock.ChatStep` 创建模型，分别设置 `Response.Message.Content`，然后连续调用两次 `Chat`。

### 练习 3：为什么不在 Config 上添加打印全部字段的 String 方法？

因为结构体含 `APIKey`，完整打印容易让密钥进入终端、日志或错误报告。需要观测时只打印 Provider、Model、Timeout 等非敏感字段。

## 9. 阶段验收对照

- [x] 项目可以编译，无第三方依赖。
- [x] Mock 能返回固定结果，也能按脚本返回错误。
- [x] 配置错误有明确提示且不泄露密钥。
- [x] 默认测试不访问互联网、不需要 Docker 或 API Key。
- [x] OpenAI HTTP、SSE、重试、会话和 Gateway：见下文阶段 1。

---

# 阶段 1：LLM Gateway

## 10. 一次请求的完整链路

非流式调用的数据流如下：

```text
curl → Gateway.decodeRequest
     → Memory.Messages + 新用户消息
     → session.Trim
     → ChatModel.Chat
     → OpenAI Client → /chat/completions
     → choices[0] 转为统一 ChatResponse
     → Memory.Append + Usage 日志 + JSON 响应
```

流式调用复用相同的会话和配置，但把 `ChatModel` 换成 `StreamChatModel`。Gateway 逐块读取 `ChatChunk`，每块编码成一个 SSE `data` 事件；收到正常结束后发送 `data: [DONE]`。

## 11. OpenAI 兼容 HTTP Client

核心实现：

- `internal/llm/openai/client.go`：`Client.Chat` 和请求/响应转换。
- `internal/llm/errors.go`：统一的错误种类与可重试判断。

每次请求都重新创建 `http.Request` 和 Body，因此重试不会遇到“请求体已经读完”的问题。Header 中包含 Bearer 密钥，但错误和日志不会输出这个 Header。

真实服务响应通常是 `choices[0].message`，统一契约则是 `ChatResponse.Message`。Client 在边界完成转换，Gateway 不需要了解厂商响应形状。没有 choices、非法 JSON 都属于协议错误，不会因为重试而自动修复。

非流式响应使用 `LimitReader(limit+1)`：读到第 `limit+1` 字节就能确定超限，而不是先把任意大的响应载入内存。默认上限为 4 MiB。

## 12. 超时、取消、重试与抖动

`internal/llm/retry.go` 的 `RetryPolicy.Do` 只重试限流、超时和上游错误。400、401、协议错误和响应超限会立即返回。

第 n 次退避从 `BaseDelay × 2^n` 开始，并限制到 `MaxDelay`，再加随机抖动。抖动让多个客户端不要在同一时刻集中重试。如果服务端提供 `Retry-After`，优先使用服务端等待时间。

`MaxRetries=3` 表示首次请求之外最多再试三次，总尝试次数最多为四。每次等待都可被 `context` 取消。

**流式请求不自动重试。** 已经向调用方输出部分内容后重放，可能产生重复文本和重复副作用。本实现直接不重试 Stream，行为更容易推理。

## 13. SSE 为什么不是“按行返回 JSON”

实现位于 `internal/llm/openai/sse.go`。

SSE 事件由一个或多个 `data:` 行和末尾空行组成。TCP 读取边界与事件边界无关：一个事件可能被拆到多次网络读取，也可能一次读到多个事件。

`bufio.Scanner` 负责按行重组；`Recv` 累积 data 行，遇到空行才解析 JSON。单行和单事件都有大小限制。收到 `[DONE]` 返回 `io.EOF`；如果连接先结束，则返回包装 `io.ErrUnexpectedEOF` 的协议错误，不能把半截响应当作成功。

Usage 可能出现在没有 choices 的最后一个数据事件中，所以解析器允许 choices 为空，并单独保留 Usage。

## 14. 多轮会话与上下文裁剪

- `internal/session/memory.go`：按 session ID 保存消息，读写时复制切片，避免调用方意外修改存储内容。
- `internal/session/token.go`：估算 Token 并裁剪历史。

模型服务不会因为 HTTP 请求里带了 session ID 就自动记住历史。Gateway 读取历史、加入新消息，再把裁剪后的完整消息数组发送给模型。

`Trim` 保留 System 和最新一条非 System 消息，然后从近到远选择能放进预算的历史。即使最新一条单独超过预算，也不会把当前问题完全丢掉。

`EstimateTokens` 只是工程估算：ASCII 约四字符一个 Token，非 ASCII 字符采用更保守估算，再加消息开销。它不能替代模型返回的真实 Usage，也不能用于计费。

内存 Store 适合学习和单进程 Demo；进程重启后历史消失。后续生产阶段会通过 Repository 换成持久化实现。

## 15. Gateway API 与错误边界

`internal/gateway/handler.go` 提供两个端点，请求均为：

```json
{"session_id":"可选","message":"用户问题"}
```

Handler 使用 `http.MaxBytesReader` 把请求限制为 1 MiB，使用 `DisallowUnknownFields` 拒绝未知字段，并确保 Body 中只有一个 JSON 对象。

Provider 错误被映射为有限的 HTTP 状态和错误种类。调用方看到 `trace_id`，可用它关联结构化日志；内部堆栈、密钥和完整 Prompt 不会写入错误响应。

流式响应开始后再失败，无法把 HTTP 状态改成 500，因为 200 和响应头已经发出。这时发送 `event: error`，客户端必须同时处理 HTTP 层错误和流内错误。

## 16. 可观测性：记录什么，不记录什么

`internal/metrics/logger.go` 记录：

- trace ID、操作类型、耗时和 HTTP 状态
- Prompt、Completion、Total Token 数量
- 统一错误种类

它不记录 API Key、Authorization Header、完整 Prompt 或完整答案。阶段 7 会把同一调用链升级为 OpenTelemetry Trace；本阶段的 trace ID 是轻量关联标识，不是完整分布式追踪。

## 17. 测试与验收地图

| 验收主题 | 测试位置 |
| --- | --- |
| 200、400、401、429、503 | `internal/llm/openai/client_test.go` |
| 非法 JSON、空 choices、响应限制 | `internal/llm/openai/client_test.go` |
| 超时与取消 | `internal/llm/openai/client_test.go` |
| SSE 分片、Usage、正常结束和流中断 | `internal/llm/openai/client_test.go` |
| 重试次数与永久错误不重试 | `internal/llm/retry_test.go` |
| System/最新消息保留与 Token 估算 | `internal/session/token_test.go` |
| 多轮会话、参数校验、SSE API | `internal/gateway/handler_test.go` |
| 离线端到端公开入口 | `stages/01-gateway/acceptance_test.go` |

`test/integration/openai_live_test.go` 使用 `live` Build Tag，只有显式指定标签才参与测试。没有真实环境变量时会跳过，不会把开发者密钥写进测试。

## 18. 练习与参考答案

### 练习 1：为什么不能在每次 Chat 调用前只重用一个 bytes.Reader？

网络请求会消费 Reader。重试时必须重新 Marshal 或重新创建 Reader，否则后续请求可能发送空 Body。本实现每次调用 `do` 都重新创建请求。

### 练习 2：收到 200 后开始 SSE，第二条事件 JSON 损坏，应该重试吗？

不应该自动重放。已经输出的内容可能重复。当前行为是结束流并报告协议错误，让上层决定是否开启一个全新的任务。

### 练习 3：为什么裁剪历史时不能简单保留数组最后 N 条？

可能丢掉 System 指令，也无法控制 Token 成本。不同消息长度差异很大，应按预算选择并明确保留 System 与当前问题。

### 练习 4：如何验证第二次请求确实携带历史？

读取 `mock.ChatModel.Requests()`。第二次请求应包含第一轮 User、第一轮 Assistant 和第二轮 User 三条消息。

## 19. 最终验收清单

- [x] 非流式和 SSE 流式调用使用同一模型契约。
- [x] Bearer 认证、超时、取消和响应大小限制生效。
- [x] 429/503 可重试，永久错误不重试，退避包含抖动。
- [x] 流式响应不自动重放，中断不会被误判为成功。
- [x] 多轮历史、System 保留、预算裁剪和 Usage 日志可用。
- [x] 默认全部测试离线运行，真实 API 测试显式隔离。
- [x] 提供可启动服务、curl Demo、单元测试和阶段验收测试。
