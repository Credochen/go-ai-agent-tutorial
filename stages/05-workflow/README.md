# 阶段 5：Temporal Workflow 与人工审批

本阶段基于 `stage/04-mcp`，使用 Temporal Go SDK v1.50.0，实现持久化 Workflow、Activity、Signal 审批、Update/Query 状态读取和幂等模拟变更。

## 核心流程

```text
CREATED → RUNNING → WAITING_APPROVAL → EXECUTING → VERIFYING → SUCCEEDED
                         ├→ REJECTED
                         ├→ APPROVAL_EXPIRED
                         └→ CANCELLED
任意 Activity 失败 → FAILED
```

- `approval` Signal 传递批准或拒绝。
- `get_state` Update 在运行中读取状态。
- `get_state_query` Query 供 API 在运行中或完成后读取状态。
- Activity 重试最多三次；模拟变更按 IdempotencyKey 去重。
- 执行前重新鉴权并检查资源版本，结果明确 `simulated=true`。

详细教程：[TUTORIAL.md](TUTORIAL.md)。

## 离线验证

```bash
go test -v ./internal/workflow
go test ./stages/05-workflow
```

Temporal Test Suite 使用虚拟时间，覆盖批准、拒绝、审批过期、未授权审批、资源变化、Activity 重试、取消和重复执行，不需要 Temporal 服务。

## 真实服务运行

先启动 Temporal 开发服务（默认 `127.0.0.1:7233`），然后：

```bash
go run ./cmd/s05-worker
go run ./cmd/s05-api
```

创建模拟变更（阶段 5 分支的 API 还没有认证层，身份字段由请求体传入；从 `stage/07-production` 起改用 `X-API-Key` 并由服务端覆盖这些字段）：

```bash
curl -s http://localhost:8082/changes \
  -H 'Content-Type: application/json' \
  -d '{"tenant_id":"tenant-a","resource_id":"pod/api","action":"restart-pod","expected_version":1,"requested_by":"alice"}'
```

审批：

```bash
curl -s http://localhost:8082/changes/替换run_id/approval \
  -H 'Content-Type: application/json' \
  -d '{"approved":true,"approver":"senior-oncall","expected_version":1}'
```

查询：

```bash
curl -s http://localhost:8082/changes/替换run_id
```

阶段 7 及之后的 API 分支支持 `local-requester` / `local-approver` 两个静态 API Key，分别映射到请求人与 `senior-oncall`，请求体里的 `tenant_id`、`requested_by`、`approver` 会被服务端覆盖，不能再作为身份或授权依据；真实部署应替换为外部认证与密钥管理。

## Worker 重启集成测试

```bash
TEMPORAL_ADDRESS=127.0.0.1:7233 go test -tags=integration ./test/integration/...
```

未设置 `TEMPORAL_ADDRESS` 时自动跳过。默认全量测试不依赖 Docker 或真实 Temporal 服务。
