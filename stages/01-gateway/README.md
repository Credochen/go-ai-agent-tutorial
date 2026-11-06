# 阶段 1：LLM Gateway

本分支同时承载阶段 0 的工程骨架和阶段 1 的 Gateway 实现。

## 状态

- [x] 阶段 0：Go Module、配置、统一模型契约、离线 Mock、测试
- [x] 阶段 1：OpenAI 兼容 HTTP Client、SSE、重试、会话和 Gateway API

详细学习文档：[TUTORIAL.md](TUTORIAL.md)。

## 离线启动

```bash
export LLM_PROVIDER=mock
go run ./cmd/s01-gateway
```

默认监听 `:8080`，可通过 `HTTP_ADDR` 修改。

非流式请求：

```bash
curl -s http://localhost:8080/chat \
  -H 'Content-Type: application/json' \
  -d '{"message":"你好"}'
```

响应包含 `session_id` 和 `trace_id`。把 `session_id` 带入下一次请求即可保留历史：

```bash
curl -s http://localhost:8080/chat \
  -H 'Content-Type: application/json' \
  -d '{"session_id":"替换为上次返回值","message":"继续上一轮"}'
```

流式请求：

```bash
curl -N http://localhost:8080/chat/stream \
  -H 'Content-Type: application/json' \
  -d '{"message":"请流式回答"}'
```

## 真实模型

设置 `LLM_PROVIDER=openai`、`LLM_BASE_URL`、`LLM_API_KEY` 和 `LLM_MODEL` 后使用同一启动命令。Base URL 填到 `/v1` 等 API 前缀即可，Client 会追加 `/chat/completions`。

## 验证

```bash
go test ./internal/llm/openai ./internal/llm ./internal/session ./internal/gateway ./internal/metrics
go test ./stages/01-gateway
go test -race ./...
go vet ./...
```

测试覆盖 200、400、401、429、503、非法 JSON、响应过大、超时/取消、SSE 分片与中断、多轮会话、裁剪和 Usage 日志。真实 API 测试需显式使用 `-tags=live` 并配置环境变量，默认不会运行。
