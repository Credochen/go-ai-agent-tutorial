# 阶段 6：Multi-Agent 协作与评估

本阶段基于 `stage/05-workflow`，实现确定性 Router、可选模型路由、结构化 Handoff、Supervisor 全局预算、证据冲突人工裁决，以及 30 条研发任务的单 Agent / Multi-Agent 对照评测。

详细教程：[TUTORIAL.md](TUTORIAL.md)。

## 核心组件

- `internal/multiagent/router.go`：规则优先，未命中时使用可选模型或 fallback。
- `internal/multiagent/handoff.go`：严格校验 `status/evidence/confidence/artifacts/next_action`。
- `internal/multiagent/expert.go`：复用阶段 2 的 `agent.Loop`，只注入不同 Prompt、工具子集、预算和输出限制。
- `internal/multiagent/supervisor.go`：全局 Token/步数/耗时、交接上限、冲突聚合和人工裁决。
- `internal/eval/runner.go`：完成率、人工纠错率、P95、Token 成本和工具失败率。
- `cmd/s06-multi-agent`：离线协作 Demo 与 A/B 报告。

## 运行离线 Demo

```bash
go run ./cmd/s06-multi-agent
```

默认任务依次经过：

```text
requirements → code → tester → reviewer
```

输出完整 JSON，包括四个专家的 Handoff、证据、Token、工具统计和最终答案。仓库检索是只读模拟器，冲突裁决也是本地模拟，不访问真实研发或生产系统。

## 运行 30 任务 A/B 评测

```bash
go run ./cmd/s06-multi-agent -eval
```

可指定其他任务集：

```bash
go run ./cmd/s06-multi-agent -eval -tasks stages/06-multi-agent/testdata/tasks.json
```

当前离线脚本的确定性结果：

| 指标 | 单 Agent | Multi-Agent |
| --- | ---: | ---: |
| 完成任务 | 20 / 30 | 30 / 30 |
| 完成率 | 66.67% | 100% |
| 人工纠错率 | 0% | 16.67% |
| Token | 600 | 340 |
| 工具调用 | 0 | 10 |
| 工具失败 | 0 | 1 |

P95 在每次运行时按实际墙钟耗时计算。上述 Mock 数字只用于演示评测方法，不能证明真实模型上多 Agent 一定更好。

## 测试与验收

```bash
go test -v ./internal/multiagent
go test -v ./internal/eval
go test -v ./cmd/s06-multi-agent
go test -v ./stages/06-multi-agent
```

公开验收覆盖结构化 Handoff、规则路由优先级、交接上限、工具隔离、冲突人工裁决和 30 任务指标。核心测试另覆盖全局 Token/步数/耗时、调用方取消与 deadline、非法 JSON、模型失败和工具失败。

真实 OpenAI 兼容模式仍使用根目录 `LLM_*` 环境变量。真实 `-eval` 会发起多次模型请求，应注意超时、费用和限流；默认测试始终使用离线 Mock。
