package simulators

import (
	"fmt"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/mock"
)

var OpsScenarios = []string{"cpu", "pod-restart", "conntrack", "db-connections", "missing-metrics"}

func OpsDemoModel(scenario string) *mock.ChatModel {
	calls := []llm.ToolCall{
		{ID: "metrics-1", Type: "function", Function: llm.FunctionCall{Name: "query_prometheus", Arguments: fmt.Sprintf(`{"scenario":%q}`, scenario)}},
		{ID: "logs-1", Type: "function", Function: llm.FunctionCall{Name: "search_logs", Arguments: fmt.Sprintf(`{"scenario":%q}`, scenario)}},
		{ID: "deployment-1", Type: "function", Function: llm.FunctionCall{Name: "get_deployment_status", Arguments: fmt.Sprintf(`{"scenario":%q}`, scenario)}},
	}
	answers := map[string]string{
		"cpu":             "证据：CPU 利用率持续 96%，出现 throttling。建议先检查热点请求和 CPU 限额；本 Demo 不执行变更。",
		"pod-restart":     "证据：重启次数快速增加，日志显示 OOMKilled。建议检查内存曲线与限额；本 Demo 不执行变更。",
		"conntrack":       "证据：conntrack 使用率 91% 且出现 table full。建议排查短连接与连接跟踪容量；本 Demo 不执行变更。",
		"db-connections":  "证据：连接池使用率 98%，出现 checkout timeout。建议检查连接泄漏和慢查询；本 Demo 不执行变更。",
		"missing-metrics": "指标为空，不能直接判断应用正常。日志无异常，ServiceMonitor 标签未匹配，应先修复指标采集。",
	}
	answer := answers[scenario]
	if answer == "" {
		answer = "未知场景，仅返回工具错误证据，不执行任何操作。"
	}
	return mock.NewChatModel(
		mock.ChatStep{Response: llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: calls}}},
		mock.ChatStep{Response: llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: answer}}},
	)
}
