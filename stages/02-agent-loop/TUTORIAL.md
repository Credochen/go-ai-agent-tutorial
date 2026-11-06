# 阶段 2：Tool Calling 与 Agent Loop

## 1. 学习目标

完成本阶段后，应能解释：

1. Tool Calling 是模型生成结构化调用请求，不是模型直接访问数据库或执行程序。
2. 为什么工具权限必须由服务端可信身份决定，不能交给 Prompt 或模型参数。
3. Agent Loop 如何把工具结果关联到正确的 `tool_call_id`。
4. 为什么需要步数、Token、耗时预算和循环检测。
5. 为什么只有明确只读且相互独立的工具才能并行。

前置知识：阶段 1 的 `ChatModel`、Message、ToolCall 和 OpenAI 兼容 Client。

## 2. 本阶段架构

```text
用户问题
   ↓
Agent Loop ── ChatRequest(Messages + ToolSpecs) → ChatModel
   ↓                                                  │
   │                                      Assistant.ToolCalls
   ↓                                                  │
可信 Identity → Registry：查找 → RBAC → Schema → Timeout → Execute
   ↓                                                  │
Tool Message(tool_call_id + JSON evidence) ────────────┘
   ↓
最终答案 / 预算停止 / 循环停止 / 模型错误
```

核心文件：

- `internal/agent/loop.go`：状态机和消息流。
- `internal/agent/budget.go`：三类预算默认值和 Usage 累加。
- `internal/agent/cycle.go`：规范化工具调用指纹。
- `internal/tools/registry.go`：工具发现、治理和执行边界。
- `internal/tools/schema.go`：对象参数校验和规范化 JSON。
- `internal/identity/context.go`：可信身份上下文。
- `internal/simulators/ops.go`：三个只读工具和五类故障数据。

## 3. Tool Calling 到底发生什么

模型收到工具的名称、描述和参数 Schema 后，可能返回：

```json
{
  "id": "metrics-1",
  "type": "function",
  "function": {
    "name": "query_prometheus",
    "arguments": "{"scenario":"cpu"}"
  }
}
```

此时没有任何工具运行。应用必须完成鉴权、参数校验和超时控制，再把结果作为新消息追加：

```json
{
  "role": "tool",
  "tool_call_id": "metrics-1",
  "content": "{"scenario":"cpu","evidence":[...]}"
}
```

下一次模型请求同时携带 Assistant 的 ToolCalls 和对应 Tool 消息。ID 让模型区分并行返回的多份证据。Loop 按原始调用顺序保存结果，即使工具并行完成，也不会把 ID 与结果错位。

## 4. 工具接口与 Registry

`tools.Tool` 包含：

- `Name`、`Description`：供模型理解用途。
- `Schema`：约束 JSON 参数。
- `ReadOnly`：声明是否可安全并行。
- `Execute`：真正的应用代码。

`Register(tool, permission)` 将工具与权限绑定。模型看到的是 `Specs(identity)` 过滤后的子集，但**隐藏工具描述不是安全边界**。即使模型伪造了一个未提供工具名，`Execute` 仍会重新检查注册和权限。

Registry 排序输出 Specs，保证测试和请求内容稳定。重复名称和空权限会被拒绝。

## 5. JSON Schema 校验范围

本阶段实现一个明确的小子集：

- 根类型必须是 object。
- properties 支持 string、boolean、number、integer、array、object。
- 支持 required 和 additionalProperties=false。
- 拒绝尾随第二个 JSON 值和错误类型。

它不是完整 JSON Schema 引擎，尚不支持嵌套 properties、enum、oneOf、format 等。生产项目可替换为标准校验库，但 Registry 边界不变。

未知字段会被拒绝，因此模型不能通过额外传入 `tenant_id` 改变查询范围。真实工具实现还应从可信 Identity 读取租户，而不是从模型参数读取。

## 6. RBAC、租户与审计

`identity.Identity` 包含 Subject、TenantID 和 Permissions，通过私有 context key 传递。调用方必须构造可信身份；工具不能从自然语言中“推断当前用户”。

每次执行都检查 Subject、TenantID 和工具权限。审计记录工具名、主体、租户、状态和耗时，不记录完整参数或输出，避免日志泄露敏感数据。

`MemoryAuditor` 用于测试。后续可替换成结构化日志或持久化审计，不影响 Loop。

## 7. 超时、输出限制与 panic 隔离

Registry 为每次工具执行创建超时 context，并在独立 goroutine 中调用工具：

- 工具尊重 context 时，应主动停止工作。
- 工具忽略 context 时，Registry 仍会向 Loop 返回超时；Go 无法强杀 goroutine，因此工具仍必须正确实现取消。
- panic 被转换为执行错误，不让整个服务崩溃。
- 结果 JSON 超过限制时拒绝返回，避免超大证据占满模型上下文。

这些保护不能替代工具自身的资源限制、鉴权和输入校验。

## 8. Agent Loop 状态机

每次模型调用称为一个 Step：

1. 发送当前 Messages 和当前身份可用 ToolSpecs。
2. 累加模型 Usage。
3. 没有 ToolCalls：状态为 completed，返回答案。
4. 有 ToolCalls：先检查 Token、步数和循环，再执行工具。
5. 将 Assistant ToolCalls 与有序 Tool 消息加入历史，进入下一 Step。

停止状态包括：

- `completed`
- `max_steps_exceeded`
- `token_budget_exceeded`
- `time_budget_exceeded`
- `loop_detected`
- `model_error`

预算在工具执行前检查，避免已经知道超支仍继续调用外部系统。模型调用错误会返回 error；正常预算停止属于 Agent 结果，不等同于系统故障。

## 9. 循环检测

指纹为“工具名 + 规范化 JSON 参数”。规范化会先解析再 Marshal，因此对象键顺序不同但语义相同的参数也会命中。

第二次出现完全相同的调用时停止，避免模型不断重复同一证据查询。当前策略是保守的学习实现；真实系统可能允许带分页或时间范围的重复工具名，因为参数已经变化。

## 10. 并行只读工具

当一个 Assistant 消息包含多个 ToolCalls 时：

- 所有工具都注册且 `ReadOnly=true`：并发执行。
- 任意工具不是只读或未知：整个批次顺序执行。

结果写入固定下标，并使用 WaitGroup 等待，保证结果顺序与调用顺序一致。写工具默认顺序执行，减少相互覆盖和不可控副作用。

当前三个模拟工具都明确只读，不执行 Shell、任意 SQL、任意 URL 请求或生产变更。

## 11. 五类诊断场景

| 场景 | 关键证据 | 预期诊断方向 |
| --- | --- | --- |
| cpu | 利用率 96%、throttling | 热点请求与 CPU 限额 |
| pod-restart | 重启增加、OOMKilled | 内存曲线和限额 |
| conntrack | 使用率 91%、table full | 短连接与跟踪容量 |
| db-connections | 连接池 98%、checkout timeout | 连接泄漏和慢查询 |
| missing-metrics | 指标为空、ServiceMonitor 标签不匹配 | 先修复采集，不把无数据当正常 |

离线 Demo 的模型按脚本返回三个工具调用，再根据工具证据返回固定摘要。它测试的是完整控制流，不是假装 Mock 具有智能。

运行：

```bash
go run ./cmd/s02-ops-agent cpu
go run ./cmd/s02-ops-agent missing-metrics
```

真实模型模式复用相同 Registry 和 Loop，仅替换 `ChatModel`。

## 12. 测试地图

| 行为 | 测试位置 |
| --- | --- |
| Specs 权限过滤、执行成功 | `internal/tools/registry_test.go` |
| 越权、未知工具、错误参数、尾随 JSON | `internal/tools/registry_test.go` |
| 超时、输出超限、审计、panic | `internal/tools/registry_test.go` |
| 最终回答与模型错误 | `internal/agent/loop_test.go` |
| 只读并行与写工具顺序执行 | `internal/agent/loop_test.go` |
| Tool Call ID 顺序匹配 | `internal/agent/loop_test.go` |
| 步数、Token、耗时预算 | `internal/agent/loop_test.go` |
| 重复调用与工具错误回填 | `internal/agent/loop_test.go` |
| 五类端到端诊断 | `stages/02-agent-loop/acceptance_test.go` |

## 13. 常见问题

### 模型已经选择工具，为什么还会权限不足？

模型输出不可信。它可能生成未在 Specs 中出现的工具名，或生成错误参数。Registry 必须独立验证。

### 工具失败为什么不一定终止 Agent？

参数错误或临时工具错误可以编码成 Tool 消息，让模型调整或解释。预算耗尽、重复循环和模型协议故障才由 Loop 控制停止。安全越权仍会审计且不会执行工具。

### 为什么真实模型也使用模拟运维工具？

本阶段学习 Agent 控制流，不建立生产连接。这样测试可重复，也避免模型因 Prompt 注入触发真实操作。

## 14. 练习与参考答案

### 练习 1：把 scenario 参数中的 tenant_id 作为查询依据是否安全？

不安全。模型可伪造其他租户。应使用 `identity.FromContext` 中的 TenantID，并在数据查询层强制过滤。

### 练习 2：两个相同只读调用参数只有键顺序不同，会触发循环吗？

会。参数解析后重新 Marshal，语义相同的 JSON 得到相同指纹。

### 练习 3：为什么并行结果可以直接写入 results 不同下标？

每个 goroutine 只写自己的下标，WaitGroup 建立完成同步关系；读取发生在 Wait 之后。竞态测试用于验证这一约束。

### 练习 4：工具忽略 context 后，Registry 返回超时是否意味着后台工作已停止？

不意味着。Registry 停止等待，但 goroutine 可能仍运行。工具必须监听取消并自行释放资源。

## 15. 阶段验收对照

- [x] 三个只读工具完成注册、发现、鉴权和执行。
- [x] Agent Loop 正确关联 Tool Call ID 并回填结果。
- [x] 只读工具并行，非只读工具顺序执行。
- [x] 步数、Token、耗时预算和循环检测可验证。
- [x] 越权、未知工具、恶意参数、超时和输出超限被阻断。
- [x] 五类运维场景均有可运行验收。
- [x] 没有真实生产写操作，详细教程与代码同步提交。
