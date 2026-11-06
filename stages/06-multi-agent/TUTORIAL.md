# 阶段 6：Multi-Agent 协作与评估

## 1. 学习目标与前置知识

完成本阶段后，应能回答：

1. 为什么简单任务通常不需要 Multi-Agent。
2. Router、Supervisor、Handoff 分别解决什么问题。
3. 为什么专家应该复用同一个 Agent Loop，而不是复制多套循环。
4. 单次 Loop 预算为什么不能代替全局预算。
5. 如何保留冲突证据并交给人工裁决。
6. 如何用同一批任务比较质量、延迟和成本，而不是凭感觉判断架构优劣。

前置知识是阶段 2 的 Tool Calling、身份上下文、Registry 和 Agent Loop。建议先阅读 `../../internal/agent/loop.go` 与 `../../internal/tools/registry.go`。

## 2. 为什么不要为了多 Agent 而多 Agent

单 Agent 配合清晰工具，通常已经能完成许多任务。多 Agent 只有在专业分工、上下文隔离或子任务拆分带来实际收益时才值得引入。

代价包括：

- 更多模型请求、Token 和墙钟延迟。
- 路由错误、结构化输出错误和错误传播。
- 多个专家互相转发，无法终止。
- 结论冲突被最后一个答案覆盖。
- 每个专家分别消耗预算，总成本失控。

因此本阶段把 A/B 评测作为核心交付，而不是把专家数量当作成果。

## 3. 架构与调用流程

```text
任务输入
   │
   ▼
Router：确定性规则 → 可选模型 → fallback
   │
   ▼
Supervisor
   │  选择专家、裁剪剩余预算
   ▼
Expert：System Prompt + 工具子集 + agent.Loop
   │
   ▼
严格 JSON Handoff
   │
   ├─ completed → 冲突检查 → 完成或人工裁决
   ├─ handoff → 校验目标和上限 → 下一专家
   ├─ needs_human → 等待人工
   └─ failed → 记录终止原因
```

核心文件：

- [`router.go`](../../internal/multiagent/router.go)：路由顺序和模型分类器。
- [`handoff.go`](../../internal/multiagent/handoff.go)：专家输出契约。
- [`expert.go`](../../internal/multiagent/expert.go)：现有 Loop 的适配层。
- [`supervisor.go`](../../internal/multiagent/supervisor.go)：协作状态机。
- [`runner.go`](../../internal/eval/runner.go)：A/B 执行和指标聚合。
- [`demo.go`](../../cmd/s06-multi-agent/demo.go)：四专家与离线脚本组装。

## 4. Router：确定性规则先于模型

[`NewRouter`](../../internal/multiagent/router.go#L57) 保存专家允许列表、规则、fallback 和可选 Classifier。构造时会深复制关键词，调用方之后修改原切片不会改变路由行为。

[`Router.Route`](../../internal/multiagent/router.go#L91) 的顺序是：

1. 按规则声明顺序匹配关键词。
2. 未命中且配置 Classifier 时，让模型从允许列表选择专家。
3. 未配置模型时使用确定性 fallback。
4. 三者都无法路由时返回明确错误。

模型只能返回 `{"expert":"..."}`。严格 JSON 解码拒绝未知字段、多段 JSON 和非 JSON，Supervisor 还会检查目标专家是否真实注册。

路由模型的 Usage 会进入全局 Token 统计，路由调用本身也计为一个全局模型步数。否则 `MaxSteps=1` 时，路由加专家可能实际执行两次模型调用。

## 5. Handoff：共享结构化事实，而非无限推理历史

[`DecodeHandoff`](../../internal/multiagent/handoff.go#L52) 要求：

| 字段 | 含义 |
| --- | --- |
| `status` | `completed/handoff/needs_human/failed` |
| `evidence` | `claim/value/source` 数组 |
| `confidence` | 0 到 1 的有限数值 |
| `artifacts` | 结构化产物名称数组 |
| `next_action` | 下一步明确动作 |
| `next_expert` | `handoff` 状态必填 |
| `answer` | `completed` 状态必填 |

数组必须存在，缺失或 `null` 都会被拒绝。未知字段和尾随 JSON 也会被拒绝，避免模型把额外文本混入协议。

`agent` 字段由可信 Supervisor 在解码后附加，模型不能自行声明。下一位专家收到的是任务与完整 Handoff JSON，不是任意拼接的推理文本。

## 6. 专家：只配置，不复制 Loop

[`NewExpert`](../../internal/multiagent/expert.go#L49) 注入：

- Name 与 SystemPrompt。
- ChatModel 与模型名。
- 独立 Registry 形成的名称级工具子集。
- 局部 steps/tokens/duration 预算。
- 最终回答的字节上限。

[`Expert.Run`](../../internal/multiagent/expert.go#L70) 每次创建 `agent.NewLoop`，消息只包含专家 System Prompt、固定输出约束和结构化任务历史。工具发现、RBAC、超时、参数 Schema、循环检测和工具结果回填仍由原 Loop 负责。

例如代码专家的 Registry 只注册 `repository_search`。即使模型伪造 `forbidden` 调用，Registry 仍返回未知工具错误；工具正文不会被当作授权依据。

## 7. Supervisor：全局预算与终止条件

[`Supervisor.Run`](../../internal/multiagent/supervisor.go#L112) 顺序执行专家并累计：

- 路由和专家的 Prompt/Completion/Total Tokens。
- 路由和专家的模型步数。
- 实际工具调用数与错误形载荷数量。
- Handoff 次数、冲突、人工纠错和终止原因。

[`localBudget`](../../internal/multiagent/supervisor.go#L302) 取专家局部预算与全局剩余量的较小值。每次专家返回后再次检查总量，因为现有 Loop 可能先接收最终答案，再发现累计 Token 已超过上限。

终止状态包括：

- `completed`：完成且没有未裁决冲突。
- `needs_human`：需要人工处理。
- `failed`：路由、模型、结构或专家失败。
- `budget_exceeded`：Supervisor 自身全局预算耗尽。
- `handoff_limit_exceeded`：继续交接会超过上限。

### Context 语义

Supervisor 保留父 Context，再创建自己的总超时 Context：

- 调用方取消或 deadline：返回 `failed` 和原始 Context 错误。
- Supervisor 自己的 MaxDuration 到期：返回 `budget_exceeded`。
- 模型或工具在取消后仍返回有效结果：仍不能伪装成完成。
- 路由、专家、裁决三个阶段都遵守同一规则。

## 8. 冲突聚合与人工裁决

证据使用同一 `claim` 表达同一事实。例如：

```json
{"claim":"rollback","value":"yes","source":"analysis"}
{"claim":"rollback","value":"no","source":"review"}
```

[`aggregateConflicts`](../../internal/multiagent/supervisor.go#L343) 按 claim 聚合不同 value，并排序保证输出确定。相同 value 不会制造冲突。

没有 Adjudicator 时，结果进入 `needs_human`，原始 Handoffs 和 Conflicts 均保留。配置 Adjudicator 后，人工返回答案及 `Corrected` 标记；纠错任务数进入评测指标。Demo 使用固定模拟裁决，不连接真实工单或审批系统。

## 9. A/B 评测与五项指标

任务集 [`tasks.json`](testdata/tasks.json) 恰好 30 条，分为需求、代码、测试、Review、冲突和混合研发任务。

[`Runner.Compare`](../../internal/eval/runner.go#L64) 对同一任务切片分别调用单 Agent 与 Multi-Agent 执行函数。普通单任务错误写入记录并继续后续任务；Context 结束时停止启动新任务。

完成条件不是“没有 error”这么简单：

```text
执行函数无错误 + Outcome.Completed + 答案包含全部预期关键字
```

指标定义：

| 指标 | 计算方式 |
| --- | --- |
| 完成率 | 完成任务数 / 任务总数 |
| 人工纠错率 | `HumanCorrections>0` 的任务数 / 任务总数 |
| P95 | 墙钟耗时排序后的 nearest-rank 95 分位 |
| Token 成本 | 所有任务 Prompt/Completion/Total Tokens 汇总 |
| 工具失败率 | 工具失败数 / 实际工具调用数，零调用时为 0 |

单任务失败仍保留其 Token 和工具成本，因为失败请求也消耗资源。P95 排序前会复制切片，不修改原始记录。

## 10. 可运行 Demo

默认协作：

```bash
go run ./cmd/s06-multi-agent
```

离线任务链为：

```text
requirements → code → tester → reviewer
```

其中 code 专家先调用只读 `repository_search`，再生成 Handoff。输出包含四个结构化 Handoff 和可信 Agent 名称。

运行评测：

```bash
go run ./cmd/s06-multi-agent -eval
```

当前确定性脚本结果：单 Agent 完成 20/30，Multi-Agent 完成 30/30；五个冲突任务由模拟人工纠错；代码相关任务产生 10 次工具调用，其中 1 次模拟超时。

这些数字用于验证统计和展示成本权衡，不是真实模型质量结论。真实实验应固定任务集、模型配置和故障注入，再比较多项指标。

## 11. 测试地图

| 场景 | 位置与验证点 |
| --- | --- |
| 规则优先与模型兜底 | `router_test.go`，分类器调用次数、Usage、非法路由 |
| Handoff 契约 | `handoff_test.go`，必填字段、NaN、空白证据、未知 JSON |
| 专家复用与隔离 | `expert_test.go`，Prompt、ToolSpec、历史、输出上限 |
| 全局预算 | `supervisor_test.go`，Token、步数、耗时、模型路由计步 |
| Context | `supervisor_test.go`，父取消/deadline、迟到模型、工具和裁决 |
| 冲突与裁决 | `supervisor_test.go`，冲突保留、needs_human、人工纠错 |
| A/B 指标 | `runner_test.go`，错误隔离、完成率、Token、失败率、P95 |
| 公开验收 | `acceptance_test.go`，路由、上限、工具隔离、30 任务 |

运行：

```bash
go test -v ./internal/multiagent
go test -v ./internal/eval
go test -v ./cmd/s06-multi-agent
go test -v ./stages/06-multi-agent
go test -race ./internal/multiagent ./internal/eval ./cmd/s06-multi-agent ./stages/06-multi-agent
```

## 12. 常见错误与排查

### 模型返回 Markdown 代码块，为什么解析失败？

专家协议只接受一个 JSON 对象。检查 System Prompt、模型结构化输出能力和原始回答，不要通过宽松截取 JSON 隐藏格式错误。

### 为什么每个专家都没超预算，总量却超限？

Loop 预算是单次运行局部预算。应查看 Supervisor 累计 Usage 和 ModelSteps，而不是只看某次 Loop 状态。

### 为什么冲突任务没有采用 Reviewer 的答案？

最后回答没有隐式更高优先级。同一 claim 的不同 value 会保留为 Conflict，需要明确裁决。

### 为什么外部超时返回 failed，而内部超时返回 budget_exceeded？

外部 Context 表示调用方主动结束请求；内部 MaxDuration 表示协作预算耗尽。二者需要在监控和排错中区分。

### 为什么 Mock 的 Multi-Agent 指标更好，却不能直接推广到生产？

Mock 脚本预先规定了两种模式的能力差异。它只验证评测方法。真实结论必须来自相同真实任务、模型和故障条件下的对照实验。

## 13. 课后练习与参考答案

### 练习 1：模型路由是否应计入全局步数？

应该。路由也是一次模型调用，不计入会绕过 MaxSteps，并低估 Token 和延迟。

### 练习 2：能否给每个专家设置 1000 Token，就把全局上限也设为 1000？

不能。四个专家可能分别消耗 1000。Supervisor 必须裁剪剩余预算，并在每次返回后累计检查。

### 练习 3：Reviewer 与分析师结论相反时，能否默认相信 Reviewer？

不应隐式覆盖。若确有这样的业务优先级，应实现明确、可测试的裁决策略；否则保留冲突并交给人工。

### 练习 4：完成率能否只依据 Loop 的 completed 状态？

不能。模型可能正常结束但答案不符合任务预期，因此还要执行任务校验器或预期检查。

### 练习 5：什么情况下应选择单 Agent？

任务简单、上下文强耦合、专业分工不明确，或多 Agent 在固定评测中没有显著改善目标指标时。

## 14. 原教程验收项对照

- [x] 实现 Router：规则优先，可选模型和 fallback。
- [x] 实现结构化交接：五个必需字段、严格校验和可信 Agent。
- [x] 设置预算与交接上限：全局 Token/步数/耗时和 MaxHandoffs。
- [x] 建立 A/B 测试集：30 条脱敏研发任务。
- [x] 完成指标对比报告：完成率、人工纠错率、P95、Token 和工具失败率。
- [x] 保留冲突并支持人工裁决。
- [x] 复用同一个 Agent Loop，不执行真实生产写操作。
