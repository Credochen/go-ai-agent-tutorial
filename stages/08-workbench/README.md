# 阶段 8：智能工作台（Run 编排、审批与全栈交付）

本阶段基于 `stage/07-production`，把前面七个阶段的模型、Agent Loop、RAG、工具治理与 Temporal 变更编排成一个默认离线可运行的智能工作台：Run/Step/Event/Approval 持久化状态机、三条应用路径（知识问答、只读诊断、模拟变更）、Gin REST + 持久化 SSE、Vue 3 中文前端，以及 Compose/K8s 两套部署编排。

详细教程：[TUTORIAL.md](TUTORIAL.md)。

## 核心组件

- `internal/store/`：Run/Step/Event/Approval 状态机接口，事务边界、CAS 版本、幂等键和稳定错误。
- `internal/store/memory/`：默认内存实现（深拷贝、CAS、幂等重放回填既有实体、分页恢复）。
- `internal/store/mysql/`：MySQL 实现（条件更新、租户过滤、基于 golang-migrate 的版本化迁移——`schema_migrations` 只记录 version/dirty、无校验和字段、多语句拆分驱动、JSON 语义幂等比较）。
- `internal/store/qdrant/`：向量库实现（upsert/delete/search、租户与 subject ACL、部署引导 `EnsureCollection`）。
- `internal/workbench/`：三条应用服务、审批时序、失败证据保留（`WithoutCancel`）、重启恢复与 HTTP/SSE 层。
- `cmd/workbench-api|worker|migrate|web/`：四个进程入口，显式环境变量启用真实适配器。
- `web/`：Vue 3 + Vite 中文工作台（API Key 仅存页面内存、SSE 断线自动重连重放、模拟变更双重确认）。
- `deploy/compose/`、`deploy/k8s/`：一键全栈编排与最小权限 K8s 清单。
- `test/e2e/`、`stages/08-workbench/acceptance_test.go`：三条离线主路径 + 故障/注入/并发压力验收。
- `test/integration/`：真实 MySQL 迁移/回滚/仓库合约、Qdrant ACL、Temporal ChangeClient 契约（显式 env）。

## 架构与并发时序

```mermaid
sequenceDiagram
    participant U as 浏览器/CLI
    participant W as workbench-web
    participant A as workbench-api
    participant S as Service
    participant R as Repository(MySQL/Memory)
    participant T as Temporal Worker

    U->>W: POST /api/runs (X-API-Key)
    W->>A: 反向代理（同源）
    A->>S: CreateRun（幂等键）
    S->>R: 事务写入 Run+Approval+run.created
    S-->>A: 真实 Run/Approval ID
    A-->>U: 202 {run_id, status}
    U->>A: GET /api/runs/:id/events (SSE)
    A->>R: 轮询 ListEvents(after)
    Note over A,U: 空闲心跳 : ping，断线按 Last-Event-ID 重放
    par 异步执行
        A->>S: ExecuteRun（WithoutCancel+超时）
        S->>S: 知识问答/只读诊断/变更编排
        S->>R: run.started / run.succeeded / 事件
    and 变更审批
        S->>T: Start(change-<runID>)
        T-->>S: State=waiting_approval
        U->>A: POST /api/approvals/:id/decision（approver）
        A->>S: DecideApproval（版本 CAS）
        S->>T: Signal(approved)
        T->>T: Authorize→Execute→Verify
        S->>T: 轮询至终态（有界 waitChange）
        S->>R: run.succeeded + 版本结果
    end
    A-->>U: event: run.succeeded（SSE 终态关闭）
    U->>A: GET /api/runs/:id（Steps/证据/Usage/失败原因）
```

**关键并发约束**：

- 幂等重放返回既有 Run/Approval（存储层回填）；重复审批（同一审批人、同一决定）返回既有审批，Run 已终态后不再重发 Signal（执行期间并发重复提交由 Workflow 只消费首个决策信号约束）。
- 事件序号（`agent_events.sequence`）由存储层在事务内单调分配；SSE `id:` 即持久化序号。
- 失败终态通过 `context.WithoutCancel` + 5s 超时落库，避免请求取消吞掉失败证据。
- 恢复先分页快照全部活跃 Run 再逐个恢复，避免执行中状态变化导致分页跳过。

**重启恢复时序**：

```mermaid
sequenceDiagram
    participant K as 启动/调用 Recover
    participant R as Repository
    K->>R: ListActive(offset, limit) 分页快照
    K->>K: 对每个活跃 Run 判定 kind
    alt 知识/诊断
        K->>R: ExecuteRun 重新执行并落终态（失败时 failRun 写稳定 failure_kind）
    else 变更
        K->>K: State 查询 Workflow
        alt 已终态
            K->>R: syncChange 落对应终态（run.succeeded / run.failed）
        else 仍在等待审批
            K->>R: 保持 waiting_approval（审批人仍可决策）
        else 审批已过期（APPROVAL_EXPIRED）
            K->>R: syncChange 落 run.failed（failure_kind=workflow_failed）
        end
    end
```

## 水平扩展

| 组件 | 扩展方式 | 说明 |
| --- | --- | --- |
| api | 多副本 + HPA | 同时配置 `MYSQL_DSN` 与 `QDRANT_URL` 时无本地持久状态；默认内存存储仅适合单副本。幂等与 CAS 由存储层保证，SSE 断线重连按事件序号重放 |
| worker | 多副本 + HPA | Temporal 任务队列天然分片，模拟变更 Activity 幂等（执行一次语义由 Workflow 保证） |
| mysql | 单实例（演示） | 生产换托管 MySQL/读写分离；迁移幂等可重复执行 |
| qdrant | 单实例（演示） | 生产可换 Qdrant Cloud/集群；`EnsureCollection` 幂等 |
| web | 多副本 + HPA | 纯静态 + 反代，无状态 |

## 两套部署路径

### 1) 离线单进程（默认，无任何外部依赖）

```bash
go run ./cmd/workbench-api        # 默认内存存储 + Mock 模型 + OfflineChanges
go run ./cmd/workbench-web        # 打开 http://127.0.0.1:8090（需先构建 web/dist）
```

显式环境变量才启用真实适配器：`MYSQL_DSN`、`QDRANT_URL`、`TEMPORAL_ADDRESS`（缺省即离线模式，不做静默降级——Qdrant 单独设置也生效）。

### 2) Compose 一键全栈

```bash
cp deploy/compose/.env.example deploy/compose/.env   # 填 MYSQL_ROOT_PASSWORD
make compose-up     # 构建 linux/amd64 二进制与统一镜像，启动全部 8 个服务
make compose-logs   # 跟随 api/worker/migrate 日志
make compose-down   # 停止（保留卷）
```

服务：mysql、qdrant、temporal(auto-setup)、temporal-ui(:8081)、migrate（一次性引导：MySQL 迁移 + Qdrant 建集合）、api(:8080)、worker、web(:8090)。

> 本机验证记录（2026-11-07）：Compose 全栈冒烟通过——知识问答经 web 反代返回真实引用；模拟变更走真实 Temporal Workflow（Authorize→Execute→Verify 三个 Activity），审批后 `old_version:1 → new_version:2`。

K8s 示例清单在 `deploy/k8s/`（最小权限 NetworkPolicy、HPA、非 root 安全上下文、迁移 Job、OTel Collector）；`test/deploy_test.go` 在默认测试中静态校验其结构。

## 教学实现的边界

- **Qdrant 当前只充当 chunk 存储**：`internal/store/qdrant` 提供 upsert/delete/scroll 与租户/ACL 过滤；`KnowledgeService` 通过 `ListChunks`（`/points/scroll`）把 chunk 拉回进程内，再用混合 RAG 检索打分，并未调用 Qdrant 的向量 ANN 搜索接口。生产规模应改为服务端向量检索，否则内存占用与延迟随语料线性增长。
- **chunk 的持久化取决于 `QDRANT_URL`**：只设置 `MYSQL_DSN` 时 Run/Approval/Event 落 MySQL，但 chunk 仍在内存（进程启动时重新 Ingest 内置 `tenant-a` CPU 手册）；同时设置 `QDRANT_URL` 才会持久化 chunk。embedder 为 `mock.Embedder`，仅用于离线演示。
- **Redis 未部署也未接入**：Compose 只有 8 个服务，无 Redis；限流等能力不属于本阶段实现，不应在部署说明中宣称已启用。
- **OTLP 导出未接线**：`cmd/workbench-api` 与 `cmd/workbench-worker` 调用 `observability.Setup(name, nil)`（无 exporter），Compose 传入的 `OTEL_EXPORTER_OTLP_ENDPOINT` 当前没有被代码读取。实际生效的是进程内 TracerProvider、W3C TraceContext 传播与响应头 `X-Trace-ID`；要发送到 OTel Collector 需显式构造 OTLP exporter 传给 `Setup`（`deploy/k8s/observability.yaml` 中的 Collector 目前只提供部署示例）。

## 故障模式与处置

| 故障 | 行为 | 恢复 |
| --- | --- | --- |
| 模型超时/断连 | Run 落 `failed` + 稳定 `failure_kind`（`timeout`/`canceled`/LLM 错误分类，未知归 `internal`），保留已产生的部分 Steps/Usage | 客户端可用同幂等键重试 |
| 工具错误 | Step 落 `failed` + `error_kind=execution`，Run 仍可成功 | 查看步骤证据定位 |
| 请求取消 | `WithoutCancel` 持久化失败终态 | 无需人工介入 |
| api 崩溃 | 事件已持久化；SSE 客户端自动重连重放 | 重启后 `Recover` 收敛活跃 Run |
| worker 停机 | Workflow 挂起等待；恢复后继续执行 | Temporal 可靠性语义 |
| MySQL 短暂不可用 | 数据库错误统一映射 500 `internal`（仅请求上下文取消/超时才映射 504 `timeout`）；api 进程保持存活；异步 Run 落 `failed(internal)` 或停留在活跃态 | 依赖恢复后 `Recover` 重新收敛活跃 Run |
| 审批超时 | Temporal 定时器将 Workflow 置为 `APPROVAL_EXPIRED`；`syncChange`/`Recover`/查询 Run 将其收敛为 `failed`，`failure_kind=workflow_failed`；超过审批 `ExpiresAt` 后再调用决策接口，存储层额外写 `approval.expired` 并返回 409 `approval_expired` | 重新发起变更 |
| Qdrant 集合缺失 | migrate 引导幂等创建；未迁移时知识路径 `ListChunks` 报错，Run 落 `failed(internal)`（POST 已异步返回 202） | 重跑 migrate Job |

## 启动路径与默认说明

- `cmd/workbench-api`：装配存储（memory→mysql 显式）、知识（Qdrant 显式）、诊断（Mock 模型）、变更（Offline→Temporal 显式）、启动时 `Recover`、优雅关闭。
- `cmd/workbench-worker`：注册 `ChangeWorkflow` 与模拟 Activities；缺 `TEMPORAL_ADDRESS` 快速失败。
- `cmd/workbench-migrate`：`MYSQL_DSN` 必填；默认前进迁移，`-rollback` 单步回滚；`QDRANT_URL` 存在时顺带 `EnsureCollection`。
- `cmd/workbench-web`：静态托管 `DIST_DIR` + `/api` 同源反代（安全响应头、SPA fallback）。

## 遗留风险（不可再降低）

1. 本机 Go 1.26.8 标准库存在已知安全公告（阶段 7 已记录），需升级含修复的 Go 工具链；CI 使用 `1.26.x` 浮动版本跟进补丁。
2. K8s 清单为演示级静态校验（未在真实集群 apply 过）；Temporal auto-setup 单副本不符合生产 HA 要求，生产应使用 Temporal Cloud 或运维良好的集群。
3. 演示身份 `local-requester`/`local-approver` 固定于 API 代码内；生产需接入真实身份源（SSO/OIDC→API Key 映射）。
4. MySQL JSON 列规范化已由语义比较兜底，但 `agent_runs.input_json` 存储的是规范化形式，与原始请求字节不同（排查时注意）。
