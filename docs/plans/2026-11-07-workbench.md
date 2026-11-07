# 阶段 8：企业级 Agent Workbench 实施计划

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** 交付可运行、可追踪、可恢复的 Workbench，完成知识库问答、只读运维诊断和需审批模拟变更三条端到端路径，并提供 MySQL/Qdrant、Vue 3、Compose/K8s 和运维文档。

**Architecture:** 采用模块化单体。Gin API 只处理可信身份、校验和应用服务；复用现有 RAG、Agent/Registry、Temporal Workflow，不重写领域 Loop。新增 Run/Step/Event/Approval Repository，内存实现用于默认测试，MySQL 实现用于部署；事件持久化并通过 SSE 按序号重放。Qdrant 保存向量和受控 Chunk payload，检索后仍执行现有租户/Subject ACL。默认不执行真实生产写操作。

**Tech Stack:** Go 1.26、Gin、database/sql + MySQL 驱动、Qdrant HTTP API、Temporal SDK、Vue 3 + Vite、Docker Compose、Kubernetes、OpenTelemetry、Go `httptest`/Temporal Test Suite。

---

## 不可破坏的约束

- 请求体不得授予 tenant/user/approver 权限；所有权查询必须带 tenant ID，审批人来自服务端 Identity。
- 只读诊断不得创建 Approval 或调用 ChangeWorkflow；变更只调用现有模拟器。
- 不开放任意工具执行 HTTP API；`GET /api/tools` 只返回当前身份可见的元数据。
- Run 状态与事件在 MySQL 同一事务更新，使用版本 CAS 防止覆盖；事件序号按 Run 单调递增，SSE 支持 `Last-Event-ID`。
- 大文本不进入 Trace/日志；数据库输入/输出有大小限制。Qdrant 返回结果不能绕过 ACL。
- 默认 `go test ./...` 离线；MySQL/Qdrant/Temporal/Compose 测试由显式环境变量和 build tag 开启。
- 保留 `SESSION_HANDOFF.md` 未跟踪；不合并 main、不推送远端。

## Task 1：领域模型、Repository 与内存实现

**Files:**
- Create: `internal/store/types.go`, `repository.go`, `errors.go`
- Create: `internal/store/memory/store.go`, `store_test.go`
- Create: `internal/tools/catalog.go`, `catalog_test.go`

**契约：**
- Run kind：`knowledge_qa`、`ops_diagnosis`、`simulated_change`；状态：`queued/running/waiting_approval/succeeded/failed/rejected/cancelled`。
- Run 保存 ID、租户、用户、kind/status、幂等键、受限 Input/Output、Steps、Usage、版本和时间；Step 保存稳定类型、延迟、Usage、脱敏错误码和受控证据。
- Approval 保存 ID/RunID/TenantID、pending/approved/rejected/expired、ExpectedVersion、决策人、过期时间。
- Repository 提供 Create/Get/Save Run、Append/List Events、Create/Get/Decide Approval；CreateRun 在 `(tenant,idempotency_key)` 上幂等，SaveRun 使用版本 CAS，重复相同审批幂等，冲突决策返回稳定冲突错误。
- 内存实现深拷贝，防调用方修改和竞态；事件 ID/序号原子递增。
- `Registry.Catalog(identity)` 返回 name/description/schema/read_only/required_permission，并复用 RBAC 过滤。

**TDD：**
1. 先写租户隔离、幂等创建、CAS、事件重放、重复/冲突审批、深拷贝和竞态测试并确认失败。
2. 实现最小内存 Store 和 Catalog，运行 `go test -race ./internal/store/... ./internal/tools`。
3. 运行 gopls diagnostics，修复新增错误。

## Task 2：MySQL、迁移与 Qdrant 适配器

**Files:**
- Create: `internal/store/mysql/store.go`, `migrate.go`, `store_test.go`
- Create: `internal/store/qdrant/store.go`, `store_test.go`
- Create: `migrations/001_workbench.up.sql`, `migrations/001_workbench.down.sql`
- Modify: `internal/security/outbound.go`, `outbound_test.go`（仅为显式内部服务增加同等 DNS 防护的私网策略）
- Modify: `go.mod`, `go.sum`

**实现：**
- MySQL 表：`agent_runs`、`agent_steps`、`agent_events`、`tool_approvals`、`knowledge_documents`、`schema_migrations`；所有 Run/Approval/Event 查询带 tenant。
- Run 更新、Steps 和事件追加使用事务及版本 CAS；唯一键处理幂等与事件去重，禁止用应用层“先查再插”代替数据库约束。
- 提供显式 migrate/rollback，记录版本；DDL 非事务性及部分失败必须 documented/tested。
- Qdrant 使用有界 HTTP 请求和显式超时的 Upsert/Scroll/Delete；payload 只存受控 Chunk 与 ACL，Scroll 限制数量，返回后再次 ACL 过滤。
- 内部 HTTP 服务使用精确 scheme/host/port/path 策略、直接连接已验证 IP；只有显式 internal 策略允许私网，仍拒绝 loopback/link-local/unspecified 和重定向逃逸。
- MySQL 凭据只从 DSN/env 注入，不进入错误、日志或文档。

**TDD：**
- Qdrant 用 `httptest` 验证请求、分页上限、超时、错误脱敏和 ACL；内部拨号验证公网策略不被放宽。
- MySQL 用 sqlmock 覆盖 SQL/事务/CAS；真实迁移、回滚和 Repository 合约测试用 `integration` tag + `MYSQL_DSN`，未配置时明确 skip。
- 依赖更新后执行 `go mod tidy`、`go_vulncheck`。

## Task 3：三条应用服务与 Workflow Client

**Files:**
- Create: `internal/workbench/service.go`, `knowledge.go`, `diagnostics.go`, `changes.go`, `runner.go`
- Create: `internal/workbench/temporal.go`, `service_test.go`, `changes_test.go`
- Modify: `internal/observability/http.go`（增加 `/api/runs`、`/api/approvals`、`/api/tools` 参数化路由）

**实现：**
- `KnowledgeEngine` 复用 `rag.Ingest/Retriever.Search/Answerer.Answer`，从 ChunkStore 加载候选并输出真实 Citation。
- `DiagnosticsEngine` 复用三个只读模拟工具、`OpsDemoModel`/真实模型和同一个 Agent Loop；持久化 Steps、Usage 和证据。
- `ChangeClient` 定义 Start/State/Signal；Temporal 实现复用 `change-<runID>`、TaskQueue、Signal/Query 和 OTel interceptor。
- Service 创建 Run/Approval，异步执行知识/诊断并追加领域事件；变更进入等待审批，审批发送 Signal 并同步最终状态。重复审批不重复执行。
- API 重启可恢复 queued/running 的非 Workflow Run；Temporal Run 按持久化 RunID 查询，不另造业务 Workflow。

**TDD：**
- 用确定性 Mock、真实 Registry/ACL 和 fake ChangeClient 验证三条服务最终状态与证据，不只检查“无 error”。
- 覆盖模型 timeout、工具 500、断网/取消、非法输入、跨租户、注入文本、重复审批和重启恢复。
- 验证 Workflow 仍只在 Activity 产生模拟副作用。

## Task 4：Gin API、SSE 与可执行入口

**Files:**
- Create: `internal/workbench/http.go`, `http_test.go`, `sse.go`
- Create: `cmd/workbench-api/main.go`, `main_test.go`
- Create: `cmd/workbench-worker/main.go`
- Create: `cmd/workbench-migrate/main.go`

**API：**
- `POST /api/runs`：kind + 对应输入，支持 `Idempotency-Key`，返回 202 和真实 Run/Approval ID。
- `GET /api/runs/:id`：返回最终状态、Steps、证据、Citation、Usage、成本、稳定失败原因。
- `GET /api/runs/:id/events`：SSE `id:` 为持久化序号，支持 `Last-Event-ID`/`after`、心跳、断连、写 deadline。
- `POST /api/approvals/:id/decision`：只接收 approved/expected_version；要求 `change:approve`。
- `GET /api/tools`：RBAC 过滤的 Catalog。
- `/healthz` 与 `/readyz`；请求体大小、严格 JSON、普通/SSE 独立 deadline、安全响应和 Trace 脱敏复用阶段 7。
- API/Worker 支持 mock 默认组装；MySQL/Qdrant/Temporal 由显式 env 启用，缺配置时快速失败且不泄露 DSN。

**TDD：**
- `httptest` 验证 401/403/404/409/413、严格 JSON、Idempotency-Key、SSE 重放和断连。
- 验证 requester 不能审批，tenant-b 不能读 Run/Event/Approval，原始 panic/上游错误不进响应或日志。

## Task 5：三条离线 E2E 与故障/压力验收

**Files:**
- Create: `test/e2e/workbench_test.go`
- Create: `stages/08-workbench/acceptance_test.go`
- Create: `test/integration/workbench_store_test.go`, `workbench_temporal_test.go`

**E2E：**
1. 知识问答：创建 Run → 消费 SSE 到 succeeded → 查询最终 Answer/Citation，断言真实文档证据和 tenant ACL。
2. 只读诊断：断言三个只读工具轨迹、simulated 证据、Usage，无 Approval/ChangeWorkflow。
3. 模拟变更：等待审批 → approver 决策 → succeeded，断言 Old/NewVersion、Simulated、执行一次；重复审批不增加副作用。
- 增加模型 timeout、工具 500、断网、越权、Prompt/工具注入、恶意 JSON、重复审批和并发创建/事件顺序压力测试。
- 真实 MySQL 迁移/回滚、Qdrant 和 Temporal Worker 重启测试仅在显式 env 下执行，默认离线 E2E 不得 skip 三条主路径。

## Task 6：Vue 3 工作台

**Files:**
- Create: `web/package.json`, `web/vite.config.*`, `web/index.html`, `web/src/main.*`, `web/src/App.vue`, `web/src/api.*`, `web/src/style.*`
- Create: `web/src/components/RunForm.vue`, `RunDetail.vue`, `ApprovalPanel.vue`
- Test: `web/src/*.test.*`

**实现：**
- 仅三条路径；API Key 只保存在当前页面内存，使用带 Header 的 `fetch` 读取 SSE，不把密钥放 URL/localStorage。
- 展示工具轨迹、证据引用、Usage/成本、审批状态和稳定失败原因；危险操作必须有明确“模拟变更”标识和人工审批。
- 处理断线重放、空状态、错误和移动端布局；不执行任意 HTML/Markdown，防 XSS。
- 运行 npm test、npm run build；若无 Node，明确记录未执行而不是声称通过。

## Task 7：Compose、K8s 与可观测部署

**Files:**
- Create: `deploy/compose/docker-compose.yaml`, `.env.example`, Dockerfiles、Web 配置
- Create: `deploy/k8s/namespace.yaml`, `secret.example.yaml`, `mysql.yaml`, `redis.yaml`, `qdrant.yaml`, `temporal.yaml`, `api.yaml`, `worker.yaml`, `web.yaml`, `networkpolicy.yaml`, `hpa.yaml`, `observability.yaml`
- Modify: `.github/workflows/ci.yml`, `Makefile`

**实现：**
- Compose 一键启动 API/Worker/Web/MySQL/Redis/Qdrant/Temporal，包含 healthcheck、持久卷、初始化迁移和启动依赖。
- Redis 只用于缓存/限流；不作为 Run/Event 主存储。若启用 Redis 限流，提供离线 fake/集成测试；否则不得虚假宣称已启用。
- K8s 使用示例 Secret（无真实凭据）、资源 request/limit、HPA、默认拒绝 NetworkPolicy、readiness/liveness、非 root、安全 Context 和 OTel 配置。
- CI 增加 Go/Web 构建和配置静态校验；实际 Compose/E2E 由显式命令执行。

## Task 8：教程与交付文档

**Files:**
- Create: `stages/08-workbench/README.md`, `TUTORIAL.md`
- Create: `docs/adr-workbench.md`, `docs/api.md`, `docs/threat-model.md`
- Create: `docs/deployment.md`, `docs/rollback.md`, `docs/backup-restore.md`
- Create: `docs/slo-alerts.md`, `docs/capacity-load.md`, `docs/workflow-compatibility.md`, `docs/demo-script.md`
- Modify: `README.md`

**内容：**
- 中文教程包含架构图、三条调用链、源码文件:行号、Repository/CAS/事件序号、ACL、Temporal 确定性、离线/真实部署、测试地图、排错、练习与答案、原教程验收对照。
- API 文档给真实请求/响应和错误码；部署文档不提交真实 Secret。
- 回滚区分应用回滚、MySQL migration rollback、Temporal 已运行 Workflow 兼容；备份恢复包含 MySQL/Qdrant 一致性和演练证据。
- SLO/告警、容量/压测记录实际测量环境与结果；未执行的真实压测明确标为待执行，不伪造数字。
- 10 分钟演示脚本覆盖三条路径、故障和证据。

## Task 9：最终验证、独立审查与提交

**验证：**
```bash
go mod verify
gofmt -w .
go test ./...
go test -race ./...
go vet ./...
go test -count=1 -shuffle=on ./...
go test -tags=integration ./test/integration/...
npm --prefix web test
npm --prefix web run build
docker compose -f deploy/compose/docker-compose.yaml config
```

有条件时执行真实 MySQL/Qdrant/Temporal、Compose 和 `go test -tags=e2e ./test/e2e/...`；未配置时记录 skip。检查敏感信息、文档链接、gopls/IDE 诊断和 Git diff，独立规格/质量审查清零 Critical/Important 后，分别提交实现/测试与文档。不合并、不推送。
