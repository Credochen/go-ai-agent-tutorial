package simulators

import (
	"context"
	"encoding/json"
	"fmt"

	"go-ai-agent/internal/tools"
)

const PermissionOpsRead = "ops:read"

type opsTool struct {
	name        string
	description string
}

func OpsTools() []tools.Tool {
	return []tools.Tool{
		opsTool{name: "query_prometheus", description: "查询预置运维场景指标，不连接真实 Prometheus"},
		opsTool{name: "search_logs", description: "检索预置运维场景日志证据"},
		opsTool{name: "get_deployment_status", description: "获取预置 Deployment 与 Pod 状态"},
	}
}

func (opsTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"scenario":{"type":"string"}},"required":["scenario"],"additionalProperties":false}`)
}

func (t opsTool) Name() string        { return t.name }
func (t opsTool) Description() string { return t.description }
func (t opsTool) ReadOnly() bool      { return true }

func (t opsTool) Execute(_ context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		Scenario string `json:"scenario"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, err
	}
	evidence, err := opsEvidence(t.name, args.Scenario)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"scenario":  args.Scenario,
		"source":    t.name,
		"simulated": true,
		"evidence":  evidence,
	}, nil
}

func opsEvidence(source, scenario string) ([]string, error) {
	if scenario == "missing-metrics" && source == "query_prometheus" {
		return []string{}, nil
	}
	evidence := map[string]map[string][]string{
		"cpu": {
			"query_prometheus":      {"container_cpu_usage_seconds_total rate=0.96，持续 15 分钟"},
			"search_logs":           {"worker 出现 CPU throttling，未发现 panic"},
			"get_deployment_status": {"replicas=3/3，最近无发布"},
		},
		"pod-restart": {
			"query_prometheus":      {"kube_pod_container_status_restarts_total 10 分钟增加 5"},
			"search_logs":           {"上一次终止原因 OOMKilled，exitCode=137"},
			"get_deployment_status": {"memory limit=256Mi，当前 Pod 重启中"},
		},
		"conntrack": {
			"query_prometheus":      {"node_nf_conntrack_entries / limit=0.91"},
			"search_logs":           {"nf_conntrack: table full 出现频次上升"},
			"get_deployment_status": {"节点网络插件运行正常"},
		},
		"db-connections": {
			"query_prometheus":      {"db_open_connections / max_open_connections=0.98"},
			"search_logs":           {"connection pool timeout，慢查询 trace=checkout-delay"},
			"get_deployment_status": {"数据库代理 replicas=2/2"},
		},
		"missing-metrics": {
			"search_logs":           {"应用日志正常，未发现错误"},
			"get_deployment_status": {"ServiceMonitor 未匹配目标 Pod 标签"},
		},
	}
	byScenario, ok := evidence[scenario]
	if !ok {
		return nil, fmt.Errorf("unknown simulated scenario %q", scenario)
	}
	return byScenario[source], nil
}
