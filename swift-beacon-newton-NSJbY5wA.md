# Go AI Agent 分阶段学习项目开发计划

## Context

当前目录只有 `Go_AI_Agent开发-从入门到生产级实战.html`，没有 Go 工程。教程包含 8 章、16 周学习路线，但只有少量代码片段，无法直接运行。目标是在保留教程原文件的前提下，逐阶段补齐可运行代码、中文功能释义、Demo、测试和验收说明，最终集成为企业级 Agent Workbench。

已确认：
- 使用 **OpenAI 兼容 API + 离线确定性 Mock**，真实密钥仅通过环境变量提供。
- **逐阶段实现与讲解**：每阶段交付代码、详细 Markdown 教程、Demo 和测试，验收后再继续。
- **每阶段独立 Git 分支、顺序累积开发**：阶段 2 基于阶段 1，后续依此类推；阶段完成后提交，再从该分支创建下一阶段。
- 前期使用内存实现；最终 Workbench 使用 **MySQL + Qdrant**。
- 外部 Prometheus、日志、工单和变更系统使用模拟器；只允许模拟变更，不连接真实生产写接口。

## 总体设计

采用**单仓库、单 Go Module、共享 internal 包、每阶段独立入口**。避免多 Module 的版本同步和重复实现，也避免一开始搭建完整毕业项目。

```text
go.mod / go.sum / Makefile / README.md
cmd/
  s01-gateway/             # 阶段 1 HTTP 服务
  s02-ops-agent/           # 阶段 2 运维诊断
  s03-rag/                 # 阶段 3 RAG CLI/服务
  s04-mcp-server/          # 阶段 4 MCP Server
  s04-mcp-client/          # 阶段 4 MCP Client
  s05-api/ s05-worker/     # 阶段 5 API 与 Temporal Worker
  s06-multi-agent/         # 阶段 6 协作与评估
  workbench-api/           # 阶段 8 集成 API
  workbench-worker/        # 阶段 8 集成 Worker
internal/
  config/ llm/ session/    # 配置、模型接口、会话
  agent/ tools/ identity/  # Loop、工具治理、可信身份
  simulators/              # 可重复故障注入的外部系统模拟器
  rag/ mcp/ workflow/      # 各阶段核心能力
  multiagent/ observability/ eval/
  store/                   # Repository、内存实现、MySQL/Qdrant 实现
stages/01-gateway ... 08-workbench/
  README.md                # 阶段导航、运行步骤、验收结果和教程链接
  TUTORIAL.md              # 详细中文教程：原理、逐段代码、流程、练习与排错
  acceptance_test.go       # 面向公开行为的阶段验收（按需拆分）
  testdata/                # 阶段专用数据（按需）
test/integration/ test/e2e/
evals/ migrations/ web/ deploy/ docs/
```

核心原则：
- `cmd` 只负责依赖组装，业务逻辑放入 `internal`，阶段目录只放讲解、验收和数据，不复制核心代码。
- 模型拆分为小接口：`ChatModel`、`StreamChatModel`、`Embedder`、`Reranker`；统一 Message、ToolCall、Usage、错误分类和 `context.Context`。
- `LLM_PROVIDER=mock|openai` 只替换依赖注入；默认测试不联网、不需要 Docker 或 API Key。
- 依赖按阶段引入并锁定版本，不在骨架阶段预装 Gin、Temporal、Qdrant 和前端依赖。
- 每阶段必须分别维护 `README.md` 和 `TUTORIAL.md`：前者用于快速运行和验收，后者用于系统学习；根 README 维护所有阶段与分支的导航。
- 详细教程与当阶段代码同步提交，不用笼统概述代替代码讲解。

## Git 分支与提交策略

当前目录尚不是 Git 仓库。首次实施时初始化仓库，在 `main` 建立仅包含原始教程和基础说明的初始提交，然后按以下线性顺序开发：

```text
main
  └─ stage/01-gateway       # 包含阶段 0 工程骨架和阶段 1 Gateway
      └─ stage/02-agent-loop
          └─ stage/03-rag
              └─ stage/04-mcp
                  └─ stage/05-workflow
                      └─ stage/06-multi-agent
                          └─ stage/07-production
                              └─ stage/08-workbench
```

- 每个分支必须基于上一阶段最新提交创建，保证后续分支包含此前全部代码、测试和教程。
- 每阶段至少形成“可运行实现”和“测试与详细教程”两类语义清晰的提交；提交前通过本阶段及受影响包测试。
- 阶段完成后保留分支作为学习快照，再创建下一分支；不并行建设后续阶段，不用后续代码回填旧分支。
- 不自动合并到 `main`、不推送远端、不打标签；这些操作需要用户另行明确要求。若后续需要修正旧阶段，先说明影响并单独确认同步策略。

## 实施阶段

### 阶段 0：最小工程骨架与统一契约

首次交付先完成本阶段和阶段 1，不提前实现后续模块。

- 新建 `go.mod`、根 `README.md`、`Makefile`、`.gitignore`、`.env.example`（只放变量名和无敏感示例值）。
- 新建 `internal/config/config.go`：环境变量加载、默认值和启动校验，密钥不输出日志。
- 新建 `internal/llm/model.go`、`internal/llm/mock/`：最小消息/工具/Usage 契约和脚本化 Mock。
- 用 `go_workspace` 确认 Go Module；后续 Go 修改遵循读取依赖、诊断和分包测试流程。

**验收**：项目可编译，Mock 可返回固定结果，缺失/非法真实 API 配置有明确错误，默认测试离线通过。

### 阶段 1：LLM API 与 Go 工程基础

对应教程第 1 章，交付 `llm-gateway`。

- `internal/llm/openai/client.go`：原生 HTTP + JSON + Bearer、响应大小限制、Token Usage、错误分类。
- `internal/llm/openai/sse.go`：SSE 跨包解析、`[DONE]`、取消和流中断处理。
- `internal/llm/retry.go`：仅对可重试的非流式请求做指数退避与抖动，尊重 `Retry-After`；已输出流不自动重放。
- `internal/session/`：多轮历史、保留 System 的上下文裁剪、Token 估算与真实 Usage 区分。
- `internal/metrics/`：结构化请求日志，包含 trace ID、时延、Token 和错误分类，不记录密钥。
- `cmd/s01-gateway/`：提供 `POST /chat` 与 `POST /chat/stream`，复用同一 Provider。

**Demo/释义**：非流式、SSE、多轮裁剪、429 重试、超时取消；解释 Token、上下文、HTTP/SSE 层次及流式重试风险。

**验收**：`httptest` 覆盖 200、400、401、429、503、非法 JSON、响应过大、超时/取消、SSE 分片与中断、会话裁剪和 Usage 日志。

### 阶段 2：Tool Calling 与 Agent Loop

- `internal/tools/registry.go`：Tool 接口、JSON Schema 校验、注册/发现、未知工具处理。
- `internal/tools/policy.go`：可信身份、RBAC、超时、输出大小限制和审计；模型传入的 tenant ID 不作为授权依据。
- `internal/agent/loop.go`：明确状态机，匹配 `tool_call_id`，回填工具结果，处理最终答案。
- `internal/agent/budget.go`、`cycle.go`：步数/Token/耗时预算，工具名 + 规范化参数的循环检测。
- 只读独立工具并行；模拟器提供 `query_prometheus`、`search_logs`、`get_deployment_status`。
- `cmd/s02-ops-agent/`：完成 CPU、Pod 重启、conntrack、DB 连接和指标缺失五类诊断。

**Demo/释义**：用一次“网关超时诊断”逐轮展示消息数组、工具调用、证据和停止原因。

**验收**：五类场景及越权、错误参数、未知工具、预算耗尽、重复调用、部分工具失败、ID 对应和审计。

### 阶段 3：RAG、Embedding 与记忆

- `internal/rag/ingest.go`、`chunk.go`：文档导入、标题/段落切块、版本/租户/ACL 元数据。
- `retrieve.go`：向量 + BM25 关键词召回，RRF 融合，Reranker 接口及离线实现。
- `cite.go`：答案引用到 `doc_id/version/section/chunk_id`，无证据拒答、冲突提示、引用校验。
- `memory.go`：区分会话历史、工作记忆、长期偏好和外部知识；长期记忆带来源、租户和删除能力。
- `cmd/s03-rag/`：导入教程配套中文 Runbook，提供检索问答与检索对比 Demo。

**Demo/释义**：同一问题对比纯 LLM、向量、混合检索，解释 Chunk、Embedding、Rerank、引用与记忆层次。

**验收**：30–50 份文档、50 道问答；测试正确率、引用率、延迟、无答案、版本冲突、错误引用、跨租户隔离和记忆删除。前期使用内存/文件索引，第八阶段再接 Qdrant。

### 阶段 4：MCP 标准化工具生态

- 使用与当前 Go 版本兼容的官方 MCP Go SDK，锁定版本，不手写 JSON-RPC。
- `cmd/s04-mcp-server/`：至少 3 个只读工单工具、1 个 Resource、1 个 Prompt，支持 stdio 和 Streamable HTTP。
- `cmd/s04-mcp-client/`：初始化、能力发现、调用、错误处理与断连处理。
- `internal/mcp/tool_adapter.go`：MCP Tool 适配为阶段 2 内部 Tool，复用 Agent Loop。
- stdio stdout 仅传协议，日志走 stderr；HTTP 使用可信身份，工具正文视为不可信输入。

**验收**：能力发现、正常调用、协议/服务错误、未授权、跨租户、断连、能力变更和 stdout 无污染。

### 阶段 5：Temporal Workflow 与人工审批

- `internal/workflow/change.go`：诊断 → 建议 → 审批 → 模拟执行 → 验证 → 审计。
- `activities.go`：网络/模拟变更等副作用仅放 Activity，使用幂等键。
- `state.go`：CREATED、RUNNING、WAITING_APPROVAL、EXECUTING、VERIFYING、SUCCEEDED/FAILED/CANCELLED。
- `cmd/s05-api/`、`s05-worker/`：Signal/Update 审批、二次鉴权、前置条件检查、审批过期。

**验收**：Temporal Test Suite 覆盖批准、拒绝、超时、取消、重试、重复审批和资源变化；integration 测试 Worker 重启恢复且模拟变更不重复执行。

### 阶段 6：Multi-Agent 协作与评估

- `internal/multiagent/router.go`：先确定性规则，再可选模型路由。
- `supervisor.go`、`handoff.go`：全局预算、交接上限、冲突聚合和人工裁决。
- 专家 Agent 复用同一个 Loop，只配置不同 Prompt、工具子集和输出约束，不复制多套 Loop。
- `internal/eval/runner.go`：30 条研发任务对比单 Agent 与多 Agent。

**验收**：结构化交接包含 status/evidence/confidence/artifacts/next_action；比较完成率、人工纠错率、P95、Token 成本和工具失败率。

### 阶段 7：安全、可观测性与质量门禁

- `internal/observability/`：OTel root/child span 贯穿 HTTP、模型、工具、RAG、MCP、Workflow；敏感 Prompt/正文不入 Trace。
- 加固请求限制、超时、限流、最小权限、出站允许列表、错误脱敏和不可信内容隔离。
- `evals/`：正常、异常、安全各 20 条，共 60 条有编号、输入、预期和自动化位置的用例；越权工具执行必须失败。
- 输出质量与安全报告，接入 CI 配置；记录完成率、工具成功率、P95 和单任务成本。

**验收**：普通/race/vet 测试、60 条回归、Prompt/工具注入、恶意 JSON、超长输出、跨租户、重复审批和 Trace 脱敏。

### 阶段 8：企业级 Agent Workbench

- `cmd/workbench-api/`：Gin 实现教程约定的 Runs、Events SSE、Approvals、Tools API。
- `cmd/workbench-worker/`：复用 Temporal Workflow。
- `internal/store/mysql/`、`internal/store/qdrant/`、`migrations/`：实现既有 Repository；MySQL 存 Run/Step/Approval/文档元数据，Qdrant 存向量；Redis 仅作缓存/限流。
- `web/`：Vue 3 工作台，只实现知识库问答、只读运维诊断、需审批模拟变更三条路径。
- `deploy/compose/`：一键启动 API、Worker、Web、MySQL、Redis、Qdrant、Temporal。
- `deploy/k8s/`：Secret、资源限额、HPA、NetworkPolicy、探针与可观测性配置。
- `docs/`：ADR、API、威胁模型、部署/回滚、备份恢复、SLO/告警、容量/压测、Workflow 版本兼容、演示脚本。

**验收**：三条 E2E 路径检查最终状态和证据，不只检查 HTTP 200；执行迁移/回滚、Worker 重启、模型超时、工具 500、断网、越权、注入、重复审批和压力测试。

## 逐阶段交付流程

每个阶段按以下顺序执行：
1. 确认当前位于上一阶段分支的最新提交，创建本阶段分支；对照教程提取本章目标和验收清单。
2. 实现代码与离线 Mock/模拟器，再补异常和安全场景。
3. 编写 `stages/NN-*/README.md`，提供快速导航、环境要求、运行命令和验收结果。
4. 编写独立的 `stages/NN-*/TUTORIAL.md`，至少包含：学习目标与前置知识、核心概念、架构和调用流程、关键源码逐段讲解、重要设计取舍、可运行 Demo、测试解析、常见错误与排查、课后练习及参考答案、原教程验收项对照。引用代码使用相对链接和 `文件:行号`，确保与当阶段实现一致。
5. 运行本阶段测试及受影响包回归，修复诊断后验证文档中的 Demo 命令。
6. 检查变更和敏感信息，将代码、测试、README 与详细教程提交到本阶段分支；记录分支名、提交和测试证据。
7. 汇报已完成内容、教程入口、Git 分支和验证结果；经确认后，从当前提交创建下一阶段分支。

## 验证策略

默认每阶段：
```bash
go test ./<本阶段及受影响包>/...
go test -race ./<本阶段及受影响包>/...
go vet ./<本阶段及受影响包>/...
```

阶段集成或最终全量：
```bash
go mod verify
go test ./...
go test -race ./...
go vet ./...
go test -tags=integration ./test/integration/...
go test -tags=live ./test/integration/...   # 仅显式配置真实 API 时
docker compose -f deploy/compose/docker-compose.yaml up --build
go test -tags=e2e ./test/e2e/...
```

真实 API 测试默认跳过；普通测试不访问网络或外部服务。首次下载 Go/npm 依赖仍需联网。所有外部服务使用本地模拟器或容器，不触碰真实生产资源。
