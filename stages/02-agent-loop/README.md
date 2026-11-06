# 阶段 2：Tool Calling 与 Agent Loop

本阶段基于 `stage/01-gateway`，复用统一模型消息和 OpenAI Client，新增受控工具执行与只读运维诊断。

## 交付内容

- 工具 Registry、JSON Schema 参数校验、RBAC、超时、输出限制和审计
- Agent Loop 状态机、`tool_call_id` 回填、只读工具并行
- 最大步数、Token、耗时预算和重复调用检测
- CPU、Pod 重启、conntrack、DB 连接、指标缺失五类模拟场景
- 单元测试和阶段公开行为验收

详细教程：[TUTORIAL.md](TUTORIAL.md)。

## 离线 Demo

```bash
go run ./cmd/s02-ops-agent cpu
go run ./cmd/s02-ops-agent pod-restart
go run ./cmd/s02-ops-agent conntrack
go run ./cmd/s02-ops-agent db-connections
go run ./cmd/s02-ops-agent missing-metrics
```

输出包含完成状态、证据摘要、模型步数和 Token 使用量。所有数据来自 `internal/simulators`，不会访问 Prometheus、日志平台、Kubernetes 或真实生产资源。

## 真实模型

配置 `LLM_PROVIDER=openai`、`LLM_BASE_URL`、`LLM_API_KEY` 和 `LLM_MODEL` 后运行同一命令。模型必须支持 Tool Calling。真实模型仍只能调用本阶段注册的三个只读模拟工具。

## 验证

```bash
go test ./internal/tools ./internal/agent ./internal/simulators
go test ./stages/02-agent-loop
go test -race ./...
go vet ./...
```

重点覆盖越权、未知工具、错误参数、恶意 JSON、超时、输出超限、工具 panic、Tool Call ID、并行/顺序执行、三类预算和循环检测。
