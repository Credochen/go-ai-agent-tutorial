# Multi-Agent Collaboration Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** 在复用现有 Agent Loop 的前提下交付 Router、结构化 Handoff、Supervisor、30 任务 A/B 评测、离线 Demo 和中文教程。

**Architecture:** Router 先匹配确定性规则，未命中时再调用可选模型分类器。Supervisor 顺序执行专家，将每次专家结果解析为严格 JSON Handoff，累计全局 Token/步数/耗时与工具指标，检测证据冲突并进入人工裁决；不复制 Agent Loop。eval.Runner 以统一执行函数运行同一任务集并聚合指标。

**Tech Stack:** Go 1.26、现有 `internal/agent`、`internal/llm`、`internal/tools`、标准库 JSON/testing、离线脚本化 Mock。

---

### Task 1: Router 与 Handoff 契约

**Files:**
- Create: `internal/multiagent/router.go`
- Create: `internal/multiagent/router_test.go`
- Create: `internal/multiagent/handoff.go`
- Create: `internal/multiagent/handoff_test.go`

1. 先写规则优先、模型兜底、未知专家拒绝、非法模型 JSON 拒绝测试，运行 `go test ./internal/multiagent`，确认因符号不存在而失败。
2. 实现 `Rule`、`RouteDecision`、`Router.Route`；规则按声明顺序匹配，模型仅返回允许的专家名，禁止信任任意路由字符串。
3. 先写 Handoff 五字段、置信度范围、handoff 目标及 JSON 未知字段测试并确认失败。
4. 实现 `Status`、`Evidence`、`Handoff` 和严格解码校验；证据使用 `claim/value/source`，供确定性冲突聚合使用。
5. 运行 `go test ./internal/multiagent` 和 `go_diagnostics`。

### Task 2: 专家适配与 Supervisor

**Files:**
- Create: `internal/multiagent/expert.go`
- Create: `internal/multiagent/expert_test.go`
- Create: `internal/multiagent/supervisor.go`
- Create: `internal/multiagent/supervisor_test.go`

1. 先写专家复用 Loop、System Prompt/工具子集、结构化输出解析测试并确认失败。
2. 实现 `ExpertConfig` 与 `Expert.Run`，每个专家持有自己的 `agent.Loop` 和 Registry，不写第二套循环。
3. 先写正常完成、跨专家交接、最大交接、全局 Token/步数/耗时、模型失败、工具失败统计、非法输出、冲突和人工裁决测试，逐项确认失败再实现。
4. 实现 `Supervisor.Run`：父 Context 控制总耗时；子预算取专家预算和全局剩余量的最小值；返回累计 Usage、步数、工具调用/失败、Handoffs、Conflicts 和终止原因。
5. 同一 claim 出现不同 value 时生成 Conflict；无 Adjudicator 返回 `needs_human`，有 Adjudicator 时记录明确人工决定，不静默选择多数答案。
6. 运行分包测试、race 和 `go_diagnostics`。

### Task 3: A/B 评测 Runner

**Files:**
- Create: `internal/eval/runner.go`
- Create: `internal/eval/runner_test.go`
- Create: `stages/06-multi-agent/testdata/tasks.json`

1. 先写同一任务集运行两种模式、单任务错误隔离、完成判定、人工纠错率、Token/工具失败率与 nearest-rank P95 测试并确认失败。
2. 实现 `AgentTask`、`AgentOutcome`、`AgentRunFunc`、`AgentMetrics`、`AgentComparisonReport` 和 `Runner.Compare`。
3. 每个任务独立计时；执行错误记录为未完成并继续后续任务；完成要求执行成功且答案包含全部预期关键字。
4. 新增恰好 30 条脱敏研发任务，覆盖需求分析、代码分析、测试设计、Review 与冲突裁决。
5. 运行 `go test ./internal/eval ./stages/06-multi-agent` 和诊断。

### Task 4: 离线 Demo 与公开验收

**Files:**
- Create: `cmd/s06-multi-agent/main.go`
- Create: `cmd/s06-multi-agent/main_test.go`
- Create: `stages/06-multi-agent/acceptance_test.go`

1. 先写 CLI 单次协作和 `-eval` 30 任务对照测试，确认入口不存在而失败。
2. 实现需求分析、代码分析、测试设计、Reviewer 四专家；离线模型使用固定脚本，所有外部事实均来自模拟数据。
3. 支持 `go run ./cmd/s06-multi-agent` 展示结构化交接，支持 `go run ./cmd/s06-multi-agent -eval` 输出两种模式的五项指标。
4. 验收公开行为：五字段 Handoff、路由优先级、全局预算/交接上限、工具隔离、冲突人工裁决、30 任务及报告指标。
5. 运行 Demo、分包测试和诊断。

### Task 5: 教程、导航与全量验证

**Files:**
- Create: `stages/06-multi-agent/README.md`
- Create: `stages/06-multi-agent/TUTORIAL.md`
- Modify: `README.md`

1. 编写快速运行、验收结果和详细中文教程，覆盖原理、源码、调用流程、设计取舍、测试、排错、练习与参考答案。
2. 更新根导航和当前分支，不改动旧阶段教程。
3. 依次执行 `go mod verify`、`go test ./...`、`go test -race ./...`、`go vet ./...`、`go test -count=1 -shuffle=on ./...`、`go test -tags=integration ./test/integration/...`。
4. 检查格式、诊断、工作区 diff 和敏感信息；保留未跟踪的 `SESSION_HANDOFF.md`，不纳入提交。
