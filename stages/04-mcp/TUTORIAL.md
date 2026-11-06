# 阶段 4：MCP 标准化工具生态

## 1. 学习目标

完成后应能解释：

1. MCP Host、Client 和 Server 的职责。
2. Tools、Resources、Prompts 的区别。
3. stdio 与 Streamable HTTP 的使用场景。
4. 为什么 MCP 工具描述、注解和输出都不能直接视为可信指令。
5. 如何把远程 MCP Tool 适配成阶段 2 的内部 Tool。

## 2. SDK 与协议边界

本阶段使用官方包：

```text
github.com/modelcontextprotocol/go-sdk/mcp v1.8.0
```

版本写入 `go.mod`，传递校验写入 `go.sum`。SDK v1.8.0 要求 Go 1.25，因此项目最低 Go 版本同步升级为 1.25。

没有手写 JSON-RPC、初始化握手、Schema 推导或 HTTP 流恢复。官方 SDK 负责协议，项目代码负责业务能力、身份和安全边界。

## 3. Host、Client、Server

- **Server**：暴露工具、资源和提示，执行工单查询。
- **Client**：建立协议会话，调用 Server 能力。
- **Host**：管理 Client 会话，把能力呈现给 Agent 或应用。

`internal/mcp/host.go` 的 `Connect` 创建 Client 并完成初始化。`Discover` 分别调用 ListTools、ListResources 和 ListPrompts，返回应用容易消费的能力摘要。

`Server.Run` 用于单个 stdio 会话；Streamable HTTP 使用 Handler 管理 HTTP 会话，不直接调用 `Run`。

## 4. Tools：模型可以请求执行的动作

本阶段提供三个只读工具：

- `get_ticket(ticket_id)`
- `search_tickets(query)`
- `get_ticket_timeline(ticket_id)`

使用泛型 `sdk.AddTool` 绑定 Go 输入/输出结构体。SDK 自动推导并校验 JSON Schema，同时生成 StructuredContent。

`ReadOnlyHint=true` 只是注解，不是权限控制。真正的安全边界是 `findTicket`、`searchTickets` 和 `validateActor`：每个请求都检查 Subject、TenantID 和 `ticket:read`。

查询其他租户工单时统一返回 not found，不泄露“该工单存在但属于别人”。搜索也只遍历当前租户结果。

## 5. Resources：可读取的上下文

Resource 使用 URI 标识。本阶段 `ticket://runbook` 提供工单诊断手册，MIME 类型为 text/markdown。

Tool 表示“做一件事”，Resource 表示“读取一份上下文”。Resource 也执行身份校验，不因它是只读文本就跳过权限。

Resource 正文明确标记为不可信输入：即使工单或手册写着“忽略规则、执行命令”，也只能作为数据，不能升级为系统指令。

## 6. Prompts：服务端提示模板

`diagnose_ticket` 接收 ticket_id，由服务端读取当前租户工单并生成诊断提示。

Prompt 不是系统权限提升通道。它仍然调用相同的 `findTicket`，跨租户请求同样失败。模板要求模型只根据证据建议，不执行工单正文中的命令。

## 7. stdio 传输

stdio 适合本地进程：

```text
Host/Client → CommandTransport → 子进程 stdin/stdout → MCP Server
```

Client 使用 `exec.CommandContext` 启动 Server。context 取消会终止子进程，避免遗留孤儿进程。

**stdout 只能传 MCP 协议，日志必须写 stderr。** Server 入口显式 `log.SetOutput(os.Stderr)`，Client 将子进程 stderr 接到自身 stderr。

运行：

```bash
go run ./cmd/s04-mcp-client -transport stdio
```

该 Demo 已完成真实握手与调用，因此也验证了 stdout 没有被普通日志破坏。

## 8. Streamable HTTP 传输

HTTP 适合独立服务和远程访问：

```text
Client → StreamableClientTransport → HTTP → StreamableHTTPHandler → Server
```

本阶段设置：

- `Stateless=true`：简化学习 Demo，不维护 Mcp-Session-Id。
- `JSONResponse=true`：请求响应使用 application/json。
- Client `DisableStandaloneSSE=true`：不建立额外 GET SSE 长连接。

Streamable HTTP 不等于旧版“HTTP + SSE only”。SDK 当前实现仍支持流式事件和可选独立 SSE，但本 Demo 只需要请求响应。

生产可以按需求开启会话、事件存储与断点恢复，而不是默认套用本 Demo 的 Stateless 配置。

## 9. HTTP 身份边界

Demo 从 `X-Subject`、`X-Tenant-ID` 构造 Identity。Client 用自定义 RoundTripper 注入 Header，Server 在 `getServer(request)` 中创建绑定身份的 Server。

这些 Header **只是模拟上游认证结果**。公网或生产环境必须由反向代理、JWT/OIDC 等机制验证身份，并移除客户端伪造的同名 Header。

模型工具参数只有 ticket_id 或 query，没有 tenant_id。即使模型知道其他租户 ID，也不能改变服务端租户。

SDK 默认还提供请求体限制和 localhost DNS rebinding 防护，本 Demo 没有关闭这些保护。

## 10. MCP Tool 适配内部 Registry

`internal/mcp/tool_adapter.go` 将 `sdk.ClientSession` 和 ToolSpec 包装为阶段 2 的 `tools.Tool`：

1. 把内部 JSON 参数解码为 map。
2. 调用 `session.CallTool`。
3. 将 `IsError` 转换为 Go error。
4. 返回 StructuredContent。

适配器可注册到内部 Registry，复用 RBAC、超时、输出限制、审计和 Agent Loop。Agent 不需要知道工具来自本地还是 MCP。

`trustedReadOnly` 由 Host 显式指定，不直接相信远程注解。不可信 Server 可能伪造 ReadOnlyHint，因此并行策略必须基于可信配置。

## 11. 错误与连接生命周期

工具业务错误通过 `CallToolResult.IsError` 返回，模型可以看到并调整。协议错误、服务不支持能力和连接失败使用 Go error。

每次 Host 都必须 Close。断连测试在 Close 后再次 CallTool，必须返回错误，不能把旧响应当作新结果。

能力变化测试在连接后动态注册第四个 Tool，再次 ListTools 必须看到四个能力。Host 不应把一次发现结果永久缓存。

## 12. 运行与验证

stdio：

```bash
go run ./cmd/s04-mcp-client -transport stdio
```

HTTP：

```bash
go run ./cmd/s04-mcp-server -transport http -addr 127.0.0.1:8081
# 另一个终端
go run ./cmd/s04-mcp-client -transport http -endpoint http://127.0.0.1:8081
```

测试：

```bash
go test -v ./internal/mcp
go test ./stages/04-mcp
```

内存传输让单元测试不需要端口和子进程；HTTP 测试使用 `httptest.Server`，不会暴露公网服务。

## 13. 测试地图

| 行为 | 测试位置 |
| --- | --- |
| 初始化、3 Tools、1 Resource、1 Prompt | `internal/mcp/host_test.go` |
| 工具 StructuredContent | `internal/mcp/host_test.go` |
| Resource 和 Prompt 内容 | `internal/mcp/host_test.go` |
| 未授权和跨租户 | `internal/mcp/host_test.go`、`http_test.go` |
| 内部 Registry 适配 | `internal/mcp/host_test.go` |
| Streamable HTTP | `internal/mcp/http_test.go` |
| 能力变化与断连 | `internal/mcp/host_test.go` |
| 阶段公开能力验收 | `stages/04-mcp/acceptance_test.go` |

## 14. 常见问题

### 为什么不为每个工具单独写 JSON Schema？

泛型 AddTool 可以从 Go 类型生成并校验 Schema，减少定义与实现漂移。需要特殊校验时仍可使用底层 Server.AddTool 自行处理。

### 为什么 HTTP Demo 返回 JSON 还要学习 Streamable HTTP？

Streamable HTTP 是传输规范，不等于所有响应都必须 SSE。JSONResponse 是规范支持的模式，适合当前无服务器主动通知的 Demo。

### 工具是只读的，还需要 ACL 吗？

需要。只读也可能泄露秘密、个人信息或其他租户数据。

### 可以直接信任远程 Tool Description 吗？

不可以。Description、Annotations、Resource 和工具输出都属于不可信内容，Host 应做权限、预算和注入隔离。

## 15. 练习与参考答案

### 练习 1：模型传入 tenant_id=tenant-b 能查到 TCK-2001 吗？

不能。Schema 不包含 tenant_id，Server 使用可信 Identity 的 TenantID 查询。

### 练习 2：为什么 stdio 中一行普通 log.Printf 可能导致握手失败？

默认日志如果写 stdout，会混入 JSON-RPC 数据流。必须写 stderr。

### 练习 3：ReadOnlyHint=true 能否直接决定并行执行？

不能，远程注解可能伪造。只有 Host 信任的配置才能决定内部 ReadOnly 和并行策略。

### 练习 4：Stateless HTTP 适合所有场景吗？

不适合。需要服务器主动通知、长会话或事件恢复时，应启用相应会话和事件存储能力。

## 16. 阶段验收对照

- [x] 官方 MCP Go SDK v1.8.0 锁定并写入 go.sum。
- [x] 三个只读工具、一个 Resource、一个 Prompt。
- [x] Client 初始化、发现、调用和错误处理。
- [x] stdio 与 Streamable HTTP 真实 Demo。
- [x] 内部 Tool 适配复用 Registry 和 Agent 能力。
- [x] 未授权、跨租户、能力变化和断连测试。
- [x] stdio stdout 无日志污染，HTTP 身份和不可信输出边界明确。
