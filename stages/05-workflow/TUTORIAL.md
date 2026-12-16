# 阶段 5：Temporal Workflow 与人工审批

## 1. 学习目标

完成后应能解释：

1. Agent 的不确定诊断与 Workflow 的确定性执行为什么要分开。
2. Workflow、Activity、Worker、Signal、Update 和 Query 分别负责什么。
3. 为什么审批后还要二次鉴权和资源前置检查。
4. 为什么 Activity 重试必须由幂等键保护。
5. Temporal 事件历史如何帮助 Worker 重启后恢复。

## 2. 职责边界

Agent 可以分析日志、归纳证据和提出建议，但不应该直接执行生产变更。

本阶段流程由 Workflow 控制：

```text
前置校验 → 等待人工审批 → 二次鉴权/版本检查 → 模拟执行 → 验证
```

Workflow 不调用 LLM，也不直接访问网络、数据库或随机数。所有外部副作用都放在 Activity。

核心文件：

- `internal/workflow/change.go`：审批 Workflow 状态机。
- `internal/workflow/activities.go`：Temporal Activity 边界。
- `internal/workflow/simulator.go`：资源、权限和幂等模拟器。
- `cmd/s05-worker/main.go`：Worker 注册与运行。
- `cmd/s05-api/main.go`：创建、审批和状态查询 API。

## 3. Workflow 状态模型

```text
CREATED → RUNNING → WAITING_APPROVAL → EXECUTING → VERIFYING → SUCCEEDED
                         ├→ REJECTED
                         ├→ APPROVAL_EXPIRED
                         └→ CANCELLED
Activity 失败 → FAILED
```

每次状态变化都保存在 `ExecutionStatus` 中。进入 FAILED 时同时设置 Reason，便于 API 和审计定位失败阶段。

状态不是只存在普通内存变量里的“业务真相”：Temporal 会把输入、Activity 结果、Signal 和计时器事件写入历史。恢复时 Workflow 代码重放历史，重建相同状态。

## 4. Activity 边界

本阶段四个 Activity：

- `ValidateChange`：检查租户、资源、版本和动作。
- `AuthorizeApproval`：检查审批人权限、审批版本与当前资源。
- `ExecuteChange`：按幂等键执行模拟变更。
- `VerifyChange`：确认资源到达新版本。

每个 Activity 使用 `StartToCloseTimeout=5s`、`InitialInterval=1ms`、`MaximumAttempts=3` 的重试配置。临时错误可以重试，永久权限错误在当前教学配置下也会重试三次；生产应通过 `NonRetryableError` 区分，避免无意义重试，也应配置合理的心跳与超时。

## 5. 人工审批 Signal

`approval` Signal 携带：

- Approved
- Approver
- ExpectedVersion

Workflow 使用 SignalChannel 和 Timer 构建 Selector。谁先到达就处理谁：

- 收到批准或拒绝，取消审批计时器。
- 计时器先到期，进入 APPROVAL_EXPIRED。
- 收到取消或通道关闭，进入 CANCELLED。

拒绝和过期不会执行 Activity 变更。重复 Signal 不会推动 Workflow 重复进入执行阶段，完成后 API 再发送也会由 Temporal 返回错误。

## 6. Update 与 Query 的区别

`get_state` Update 用于演示运行中的状态读取，并测试在等待审批时返回 WAITING_APPROVAL。

但 Update 不适合读取已完成 Workflow。API 因此使用 `get_state_query` Query：

- 运行中可读取状态。
- 完成后也可通过历史重放读取最终状态。
- Query 不改变 Workflow 历史。

经验规则：需要改变或驱动流程用 Signal/Update；只读状态通常使用 Query。

## 7. 为什么审批后还要二次鉴权

创建任务时合法，不代表审批时仍合法：

- 审批人可能填写错误或无权限。
- 用户权限可能在等待期间被回收。
- 资源可能已被另一个任务修改。

`AuthorizeApproval` 要求审批人为 `senior-oncall`，并重新检查 ExpectedVersion。资源版本从 1 变为 2 时，即使已有批准也停止执行。

生产应把固定用户名替换为真实权限系统，并记录权限快照、审批时间和授权结果。

## 8. 幂等模拟变更

Activity 超时后，调用方无法确定旧请求是否已经产生副作用。Temporal 重试时必须使用同一个 IdempotencyKey。

`ChangeSimulator` 保存：

```text
IdempotencyKey → ChangeResult
```

同一个 Key 再次执行返回原结果，不再次增加资源版本，ExecutionCount 保持 1。返回结果包含 `Simulated=true`，不会连接 Kubernetes、云平台或真实生产资源。

当前 Map 是进程内教学实现，Worker 完全重启后不会保留。生产应使用数据库唯一约束、事务和持久化操作记录实现同等语义。

## 9. Worker 重启与事件历史

`cmd/s05-worker` 注册同一个 TaskQueue、Workflow 和 Activities。

等待审批时 Worker 可以停止；新 Worker 启动后继续轮询同一 TaskQueue。审批 Signal 到达后，Temporal 根据历史恢复 Workflow，再执行剩余 Activity。

集成测试 `test/integration/temporal_workflow_test.go` 演示：

1. Worker 1 启动任务并进入审批等待。
2. 停止 Worker 1。
3. 启动 Worker 2。
4. 发送批准 Signal。
5. 最终只执行一次模拟变更。

该测试需要真实 Temporal 开发服务，未配置地址时跳过。普通单元测试使用 Test Suite 和虚拟时间，不需要服务。

## 10. API 与 Worker

Worker：

```bash
go run ./cmd/s05-worker
```

API：

```bash
go run ./cmd/s05-api
```

创建（阶段 5 分支的 API 尚未加认证层，身份字段写在请求体中）：

```bash
curl -s http://localhost:8082/changes \
  -H 'Content-Type: application/json' \
  -d '{"tenant_id":"tenant-a","resource_id":"pod/api","action":"restart-pod","expected_version":1,"requested_by":"alice"}'
```

API 生成 RunID 和默认幂等键，WorkflowID 为 `change-<run_id>`，并拒绝重复 Workflow ID。

审批：

```bash
curl -s http://localhost:8082/changes/<run_id>/approval \
  -H 'Content-Type: application/json' \
  -d '{"approved":true,"approver":"senior-oncall","expected_version":1}'
```

状态：

```bash
curl -s http://localhost:8082/changes/<run_id>
```

阶段 5 分支的 HTTP 示例没有生产认证，仅用于本地联调；请求体内的 `requested_by` 和 `approver` 都是自报字段。阶段 7 为后续分支加入 `local-requester` / `local-approver` 两个静态演示 API Key，服务端据此映射租户、请求人与 `senior-oncall`，并覆盖请求体中的对应字段（`stage/07-production` 起的版本需要加 `-H 'X-API-Key: ...'`，请求体可以省略这些身份字段）。真实部署必须接入外部认证、密钥管理和按租户授权，不能信任自由文本身份。

## 11. 测试地图

| 场景 | 验证点 |
| --- | --- |
| 批准 | SUCCEEDED、模拟结果、执行一次 |
| Update | 等待审批时返回 WAITING_APPROVAL |
| 拒绝 | REJECTED，不执行 |
| 审批过期 | APPROVAL_EXPIRED，不执行 |
| 未授权审批 | FAILED，不执行 |
| 资源变化 | 前置检查失败，不执行 |
| 重复执行 | 返回原结果，ExecutionCount=1 |
| Activity 临时失败 | 第二次重试成功 |
| 取消 | 不执行变更 |
| Worker 重启 | 新 Worker 恢复并完成一次变更 |

运行：

```bash
go test -v ./internal/workflow
go test ./stages/05-workflow
TEMPORAL_ADDRESS=127.0.0.1:7233 go test -tags=integration ./test/integration/...
```

## 12. 常见问题

### 为什么不在 Workflow 中直接调用模拟器？

Workflow 必须可确定性重放。直接访问可变 Map、网络或数据库会在重放时产生不一致。外部操作通过 Activity 执行，结果写入历史。

### Timer 使用真实时间吗？

生产由 Temporal 记录计时器事件；测试环境使用虚拟时间，几秒钟即可测试一分钟超时。

### 幂等键能防止所有重复变更吗？

不能。它依赖执行器持久化去重记录和唯一约束。当前内存模拟器只证明算法，生产还需数据库事务和跨实例一致性。

### 为什么状态读取同时有 Update 和 Query？

Update 用于本阶段学习和运行中交互；Query 是读取运行中与完成后状态的更合适方式。

## 13. 练习与参考答案

### 练习 1：Activity 第一次执行成功但响应超时，重试会发生什么？

Temporal 可能再次调用 Activity。相同 IdempotencyKey 让执行器返回第一次结果，而不是重复变更。

### 练习 2：审批人正确但资源版本已变化，可以执行吗？

不可以。二次鉴权和前置条件检查必须同时通过。

### 练习 3：为什么测试中的审批超时不需要等待一分钟？

TestWorkflowEnvironment 使用虚拟时钟，会自动推进到下一个计时器。

### 练习 4：内存 Map 能实现 Worker 重启后的幂等吗？

不能跨进程保留。生产需要持久化唯一键、事务和执行记录。

## 14. 阶段验收对照

- [x] 明确 CREATED 到 SUCCEEDED/FAILED 等状态。
- [x] Activity 负责所有外部副作用并支持重试。
- [x] Signal 审批、Update 状态交互、Query 最终读取。
- [x] 审批后二次鉴权与资源版本检查。
- [x] 幂等模拟变更和验证。
- [x] 批准、拒绝、过期、取消、资源变化、重试和重复执行测试。
- [x] Worker 重启集成测试可显式运行，默认测试完全离线。
