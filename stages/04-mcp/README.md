# 阶段 4：MCP 标准化工具生态

本阶段基于 `stage/03-rag`，使用官方 `github.com/modelcontextprotocol/go-sdk/mcp` v1.8.0，实现 Server、Client、Tools、Resources、Prompts 以及 stdio 和 Streamable HTTP。

## 能力清单

| 类型 | 名称 |
| --- | --- |
| Tool | `get_ticket` |
| Tool | `search_tickets` |
| Tool | `get_ticket_timeline` |
| Resource | `ticket://runbook` |
| Prompt | `diagnose_ticket` |

三个工具均只读，工单数据来自内存模拟器。Server 按可信 TenantID 过滤，模型参数中没有 tenant_id。

详细教程：[TUTORIAL.md](TUTORIAL.md)。

## stdio Demo

Client 会通过 `go run` 启动子进程 Server：

```bash
go run ./cmd/s04-mcp-client -transport stdio
```

协议使用 stdout，日志使用 stderr。实际 Demo 已验证能力发现、工具、资源和提示调用。

## Streamable HTTP Demo

终端 1：

```bash
go run ./cmd/s04-mcp-server -transport http -addr 127.0.0.1:8081
```

终端 2：

```bash
go run ./cmd/s04-mcp-client -transport http -endpoint http://127.0.0.1:8081
```

当前 Demo 使用 `X-Subject`、`X-Tenant-ID` 模拟上游已经验证的身份，仅用于本地学习，不能直接作为生产认证方案。

## 验证

```bash
go test ./internal/mcp ./stages/04-mcp
go test -race ./...
go vet ./...
```

覆盖初始化、能力发现、三个工具、Resource、Prompt、内部 Registry 适配、未授权、跨租户、能力变更、断连和 HTTP 传输。stdio Demo 成功完成协议握手，也验证 stdout 未被日志污染。
