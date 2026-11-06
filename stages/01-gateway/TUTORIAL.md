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
- [ ] OpenAI HTTP、SSE、重试、会话和 Gateway：属于后续阶段 1。
