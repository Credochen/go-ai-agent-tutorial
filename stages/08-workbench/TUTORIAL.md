# 阶段 8 教程：智能工作台实战

本教程演示三条路径的完整数据流：知识问答、只读诊断、模拟变更（审批）。所有示例默认离线可复现；Compose 全栈模式见 [README.md](README.md)。

## 数据流与状态机

```mermaid
stateDiagram-v2
    [*] --> queued: CreateRun（幂等键）
    queued --> running: ExecuteRun
    running --> waiting_approval: 变更等待人工审批
    running --> succeeded: 知识/诊断完成
    running --> failed: 模型/工具/上下文失败（保留证据）
    waiting_approval --> succeeded: approver 批准→Signal→终态
    waiting_approval --> rejected: approver 拒绝
    waiting_approval --> failed: 审批超时（Workflow=APPROVAL_EXPIRED，failure_kind=workflow_failed）
    queued --> failed: 请求取消/上下文失败
    succeeded --> [*]
    failed --> [*]
    rejected --> [*]
```

> 审批超时的完整链路分两处：Temporal 定时器（5 分钟）触发时把 Workflow 状态置为 `APPROVAL_EXPIRED`，`syncChange`（由 `GetRun`/`Recover` 触发）再把它映射为 Run `failed` + `failure_kind=workflow_failed`；如果超过审批记录 `ExpiresAt` 后还调用决策接口，存储层会写 `approval.expired` 事件并返回 409 `approval_expired`。两处不会自动联动，因此“审批过期”后应重新发起变更。

事件流（`agent_events`，append-only，`sequence` 单调）：

```text
1 run.created       {"run_id":...,"kind":"knowledge_qa"}
2 run.started
3 run.succeeded     {"answer":...,"citations":[...]}
```

模拟变更多两类事件：`approval.required`、`change.state`（EXECUTING→SUCCEEDED 等状态迁移）。SSE `id:` 即该序号，断线重连带 `Last-Event-ID` 从下一序号重放。

## 准备

```bash
go run ./cmd/workbench-api        # 终端 1：默认 8080，内存存储 + Mock
go run ./cmd/workbench-web        # 终端 2：http://127.0.0.1:8090（需 web/dist）

# 演示身份（离线默认）：
#   X-API-Key: local-requester  → alice，knowledge:query / ops:read / change:request
#   X-API-Key: local-approver   → senior-oncall，change:approve
```

## 路径一：知识问答（检索 + 真实引用）

**Web**：输入 API Key `local-requester` → 选择“知识问答” → 输入 `CPU throttling 怎么处理` → 创建 → 事件流滚动至 `run.succeeded` → 详情显示引用（`cpu:v1:0000`）与 Usage。

**CLI**：

```bash
RUN=$(curl -s -X POST http://127.0.0.1:8090/api/runs \
  -H 'X-API-Key: local-requester' -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: demo-knowledge' \
  -d '{"kind":"knowledge_qa","input":{"query":"CPU throttling 怎么处理","top_k":5}}')
RUN_ID=$(echo "$RUN" | python3 -c 'import json,sys;print(json.load(sys.stdin)["run_id"])')

# 消费 SSE 到终态
curl -N http://127.0.0.1:8090/api/runs/$RUN_ID/events -H 'X-API-Key: local-requester'

# 最终结果（answer + citations + usage）
curl -s http://127.0.0.1:8090/api/runs/$RUN_ID -H 'X-API-Key: local-requester' | python3 -m json.tool

# 幂等重放：同 Idempotency-Key 再 POST 一次 → 相同 run_id，事件不重复
```

要点：引用来自真实 Ingest 的租户文档（`tenant-a` 只见 `tenant-a` 语料），租户隔离在存储层强制。

## 路径二：只读诊断（三个模拟工具 + Usage）

```bash
curl -s -X POST http://127.0.0.1:8090/api/runs \
  -H 'X-API-Key: local-requester' -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: demo-diagnosis' \
  -d '{"kind":"ops_diagnosis","input":{"scenario":"cpu"}}'
```

结果 `output.tool_traces` 含 `query_prometheus`、`search_logs`、`get_deployment_status`，每条带 `simulated:true` 证据；`steps` 逐步展示工具轨迹与错误分类；`usage` 汇总 token 与成本。**无审批、无 Workflow 启动**（E2E 断言 starts==0）。

## 路径三：模拟变更（人工审批 + 真实 Workflow 语义）

```bash
CHANGE=$(curl -s -X POST http://127.0.0.1:8090/api/runs \
  -H 'X-API-Key: local-requester' -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: demo-change' \
  -d '{"kind":"simulated_change","input":{"resource_id":"pod/api","action":"restart-pod","expected_version":1}}')
APPROVAL=$(echo "$CHANGE" | python3 -c 'import json,sys;print(json.load(sys.stdin)["approval_id"])')

# requester 无 change:approve → 403；版本不匹配 → 409
curl -s -X POST http://127.0.0.1:8090/api/approvals/$APPROVAL/decision \
  -H 'X-API-Key: local-approver' -H 'Content-Type: application/json' \
  -d '{"approved":true,"expected_version":1}'
```

审批后：`waiting_approval → EXECUTING → SUCCEEDED`（SSE 可见 `change.state`），最终 `old_version:1 → new_version:2`、`simulated:true`。重复提交相同审批（同一审批人、同一决定）幂等：Run 已终态时返回 200 且不重发 Signal；首次审批执行期间的并发重复提交由 Workflow 只消费首个决策信号兜底。Compose 全栈模式下，worker 日志可见 `AuthorizeApproval → ExecuteChange → VerifyChange` 三个真实 Activity。

**Web**：审批面板要求先勾选“我已知晓这是模拟变更”才能点批准——双重防误操作。

## 错误对照

| HTTP | error | 含义 / 处置 |
| --- | --- | --- |
| 401 | unauthenticated | 缺失/错误 X-API-Key |
| 400 | invalid_request | JSON 不合法、未知字段、kind/input 不匹配、input 超过 64KiB、`Last-Event-ID`/`?after` 非非负整数 |
| 403 | forbidden | 身份缺少该 kind 权限（如 requester 审批、approver 创建 Run） |
| 404 | not_found | Run/Approval 不存在，或**跨租户访问**（不泄露存在性） |
| 409 | conflict / approval_expired | conflict：版本 CAS 失败、同幂等键不同输入、审批已被其他决定/审批人更改；approval_expired：审批超过 `ExpiresAt` 后决策 |
| 413 | request_too_large | HTTP 请求体超过 70KiB |
| 504 | timeout | 请求上下文被取消或超时（`context.Canceled`/`context.DeadlineExceeded`） |
| 500 | internal | 未分类错误（如数据库不可用；响应不含内部细节） |

## REST / SSE 速查

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/api/runs` | `{kind, input}` + `Idempotency-Key` → 202 `{run_id, approval_id?, status}` |
| GET | `/api/runs/:id` | 最终状态、Steps、证据、Usage、稳定失败原因 |
| GET | `/api/runs/:id/events` | SSE；`Last-Event-ID` 或 `?after=` 重放；空闲发 `: ping` 心跳 |
| POST | `/api/approvals/:id/decision` | `{approved, expected_version}`；仅 `change:approve` |
| GET | `/api/tools` | 当前身份 RBAC 过滤后的工具目录 |
| GET | `/healthz` `/readyz` | 存活 / 就绪 |

Trace 路由为参数化模板（`/api/runs/{run}` 等），Span 不含真实 Run/Approval ID。

## 常见问题

**Q：刷新页面后 API Key 没了？**
设计如此：密钥只存当前页面内存（不进 localStorage/URL），防泄漏。

**Q：SSE 连接断了会丢事件吗？**
不会。前端 `runEventLoop` 自动重连并带 `after=<最后事件序号>`，服务端从持久化事件重放；空闲心跳 `: ping` 用于区分死连接。

**Q：为什么本地连 Qdrant 报“拒绝连接”而 curl 能通？**
出站安全策略（阶段 7）在 internal 私网模式下拒绝 loopback；本地联调用主机局域网 IP（如 `192.168.x.x:6333`），容器/集群内用服务名。

**Q：MySQL 幂等重放为什么要求输入完全一致？**
同 `Idempotency-Key` 但不同输入视为冲突（409）；一致性比较是 JSON 语义级的（MySQL 会规范化键序/空格）。

**Q：迁移失败提示 dirty database？**
MySQL DDL 非事务，多语句迁移部分失败会停在出错语句并标记 dirty；修复数据后删除 `schema_migrations` 中该行重跑。迁移命令现在会输出具体错误原因。

**Q：worker 起不来？**
`cmd/workbench-worker` 缺 `TEMPORAL_ADDRESS` 会快速失败（设计如此）；离线演示不需要 worker（OfflineChanges），只有启用真实 Temporal 时才运行。

**Q：如何验证真实持久化？**
`docker exec mysql mysql -uroot -p workbench -e "SELECT run_id,kind,status FROM agent_runs;"`；Qdrant `POST /collections/workbench/points/scroll`。

**Q：Qdrant 存了向量，为什么检索不是在 Qdrant 里做 ANN？**
本教学实现中 `KnowledgeService.Ask` 先用 `ListChunks`（`/points/scroll`）把租户可见的 chunk 拉回进程内，再用混合 RAG 在 Go 里打分；Qdrant 充当带租户/ACL 过滤的 chunk 存储。语料变大后应改为服务端向量搜索。另外只有设置 `QDRANT_URL` 时 chunk 才持久化；只配 `MYSQL_DSN` 时 chunk 仍只在内存。

**Q：配置了 `OTEL_EXPORTER_OTLP_ENDPOINT`，为什么 Collector 收不到数据？**
两个进程调用的是 `observability.Setup(name, nil)`，没有挂 OTLP exporter；Compose 传入的该环境变量当前未被代码读取。当前 trace 只在进程内创建并通过 W3C TraceContext 传播（响应头 `X-Trace-ID`），要导出需自行构造 OTLP exporter 传入 `Setup`。

**Q：Redis 在哪里？**
没有。Compose 只包含 8 个服务（mysql、qdrant、temporal、temporal-ui、migrate、api、worker、web），本阶段未集成 Redis，也没有启用依赖 Redis 的限流实现。
