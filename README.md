# Go AI Agent：从入门到生产级实战

本仓库把原始 HTML 教程落地为可运行、可测试的 Go 学习项目。采用单 Go Module，八个阶段按 Git 分支顺序累积开发。

## 当前进度

- 当前分支：`stage/08-workbench`（基于 `stage/07-production`）
- 阶段 0：工程骨架、环境配置、模型统一契约、离线 Mock（已完成）
- 阶段 1：OpenAI 兼容 Client、SSE、重试、会话和 Gateway API（已完成）
- 阶段 2：Tool Calling、工具治理、Agent Loop 和只读运维诊断（已完成）
- 阶段 3：Embedding、混合检索、Rerank、引用和分层记忆（已完成）
- 阶段 4：MCP Server、Client、Tools、Resources、Prompts 与双传输（已完成）
- 阶段 5：Temporal Workflow、Activity、Signal/Update、审批与幂等模拟变更（已完成）
- 阶段 6：Router、结构化 Handoff、Supervisor、冲突裁决与 A/B 评测（已完成）
- 阶段 7：安全加固、OpenTelemetry、60 条质量回归与 CI 门禁（已完成）
- 阶段 8：智能工作台（Run 状态机、审批、三条路径、REST/SSE、Vue 前端与 Compose/K8s 部署）（已完成）
- 完整计划：[swift-beacon-newton-NSJbY5wA.md](swift-beacon-newton-NSJbY5wA.md)
- 阶段 1 教程：[stages/01-gateway/TUTORIAL.md](stages/01-gateway/TUTORIAL.md)
- 阶段 2 教程：[stages/02-agent-loop/TUTORIAL.md](stages/02-agent-loop/TUTORIAL.md)
- 阶段 3 教程：[stages/03-rag/TUTORIAL.md](stages/03-rag/TUTORIAL.md)
- 阶段 4 教程：[stages/04-mcp/TUTORIAL.md](stages/04-mcp/TUTORIAL.md)
- 阶段 5 教程：[stages/05-workflow/TUTORIAL.md](stages/05-workflow/TUTORIAL.md)
- 阶段 6 教程：[stages/06-multi-agent/TUTORIAL.md](stages/06-multi-agent/TUTORIAL.md)
- 阶段 7 教程：[stages/07-production/TUTORIAL.md](stages/07-production/TUTORIAL.md)
- 阶段 8 教程：[stages/08-workbench/TUTORIAL.md](stages/08-workbench/TUTORIAL.md)

## 环境要求

- Go 1.26 或更新稳定版（Temporal Go SDK v1.50.0 的最低要求）
- 默认使用离线 Mock，不需要 API Key、Docker 或网络服务
- 首次阶段 0 没有第三方 Go 依赖
- 工作台前端（可选）：Node 22+ 与 npm；`make web-build` 构建到 `web/dist`

## 验证与离线 Demo

```bash
go test ./...
go test -race ./...
go vet ./...

# 运行真实安全验收、60 条报告计算 Demo 和脱敏 Trace Demo
go test -count=1 ./stages/07-production
go run ./cmd/s07-production -eval
go run ./cmd/s07-production -trace-demo

# 运行固定回答示例
go test ./internal/llm/mock -run ExampleDefaultChatModel -v

# 启动离线 Gateway（另一个终端执行 curl）
go run ./cmd/s01-gateway
curl -s http://localhost:8080/chat -H 'Content-Type: application/json' -d '{"message":"你好"}'
curl -N http://localhost:8080/chat/stream -H 'Content-Type: application/json' -d '{"message":"请流式回答"}'

# 启动阶段 8 智能工作台（默认内存存储 + Mock + 模拟变更）
go run ./cmd/workbench-api
curl -s http://localhost:8080/healthz
curl -s -X POST http://localhost:8080/api/runs \
  -H 'X-API-Key: local-requester' -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: demo-1' \
  -d '{"kind":"ops_diagnosis","input":{"scenario":"cpu"}}'

# 工作台前端 + Compose 全栈（MySQL/Qdrant/Temporal）
make web-build
make compose-up
```

也可以使用 `make check` 执行默认验证（含前端测试与构建），使用 `make fmt` 格式化代码。

## 配置

程序只读取环境变量，不自动加载 `.env`。`.env.example` 仅提供安全示例，真实密钥写入本地 `.env` 后由 shell 或启动工具注入，不要提交。

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `LLM_PROVIDER` | `mock` | `mock` 或 `openai` |
| `LLM_BASE_URL` | 空 | OpenAI 兼容服务地址，真实模式必填 |
| `LLM_API_KEY` | 空 | API 密钥，真实模式必填 |
| `LLM_MODEL` | `mock-model` | 生成模型名称 |
| `LLM_EMBEDDING_MODEL` | `mock-embedding` | Embedding 模型名称，真实模式建议显式设置 |
| `LLM_TIMEOUT` | `30s` | 请求超时，必须大于零 |
| `LLM_MAX_RETRIES` | `3` | 最大额外重试次数，范围 0–10 |
| `MYSQL_DSN` | 空 | 工作台 MySQL（含 `parseTime=true`）；空则内存存储 |
| `QDRANT_URL` | 空 | 工作台向量库；空则内存 Chunk 存储 |
| `QDRANT_COLLECTION` | `workbench` | 向量集合名（migrate 时幂等创建） |
| `TEMPORAL_ADDRESS` | 空 | 工作台真实 Temporal；空则离线 OfflineChanges |
| `PORT` | `8080` | 工作台 API 端口 |

真实 OpenAI 兼容模式示例：

```bash
export LLM_PROVIDER=openai
export LLM_BASE_URL='https://你的服务地址/v1'
export LLM_API_KEY='你的真实密钥'
export LLM_MODEL='你的模型名'
```

## 当前结构

```text
internal/
  config/       # 环境变量加载与启动校验
  llm/
    model.go    # Chat、Stream、Embedding、Rerank 小接口
    openai/     # OpenAI 兼容 HTTP Client 与 SSE
    mock/       # 可脚本化、可记录请求的离线模型
  session/      # 内存会话与上下文裁剪
  metrics/      # 脱敏结构化请求日志
  observability/ # OpenTelemetry、HTTP Trace 与 Temporal 拦截器
  security/     # 出站 SSRF 防护与并发限流
  gateway/      # /chat 与 /chat/stream
  identity/     # 可信用户、租户和权限上下文
  tools/        # Registry、Schema、RBAC、超时和审计
  agent/        # Agent Loop、预算和循环检测
  simulators/   # 五类只读运维场景
  rag/          # 切块、混合检索、引用和记忆
  eval/         # RAG、多 Agent A/B 与 60 条质量评测
  mcp/          # MCP Server、Host 和 Tool 适配
  workflow/     # Temporal 审批状态机、Activity 和模拟变更
  multiagent/   # Router、Handoff、专家和 Supervisor
cmd/s01-gateway/ # 可启动的离线/真实模型服务
cmd/s02-ops-agent/ # 只读运维诊断 CLI
cmd/s03-rag/       # RAG 问答与评测 CLI
cmd/s04-mcp-server/ # MCP stdio/HTTP Server
cmd/s04-mcp-client/ # MCP 能力发现与调用 Client
cmd/s05-api/       # 变更创建、查询和审批 API
cmd/s05-worker/    # Temporal Worker
cmd/s06-multi-agent/ # 多专家协作与 30 任务 A/B 评测
cmd/s07-production/ # 60 条质量报告、质量门禁与 Trace Demo
cmd/workbench-api/    # 工作台 REST/SSE API（默认离线装配）
cmd/workbench-worker/ # Temporal Change Worker（显式 TEMPORAL_ADDRESS）
cmd/workbench-migrate/ # MySQL 迁移 + Qdrant 集合引导
cmd/workbench-web/   # 前端静态托管 + /api 同源反代
web/                  # Vue 3 中文工作台前端
deploy/compose/       # 一键全栈 Compose（MySQL/Qdrant/Temporal）
deploy/k8s/           # 最小权限 K8s 清单（HPA/NetworkPolicy/迁移 Job）
test/e2e/             # 三条路径离线 E2E 与故障/压力验收
stages/
  01-gateway/   # 各阶段说明、公开验收和中文详细教程
```

后续阶段会复用这些契约，不另写一套不兼容的模型消息结构。
