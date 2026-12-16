# SESSION_HANDOFF — go-ai-agent 项目交接

> 最后更新：2026-11-07（阶段 8 完成）
> 本文件为会话交接记录，保持未跟踪，不随代码提交。

## 项目状态

- 当前分支：`stage/08-workbench`（八个阶段全部完成）
- 完整计划：`swift-beacon-newton-NSJbY5wA.md`；阶段计划：`docs/plans/2026-11-07-workbench.md`
- 单 Go Module + Vue 3 前端；默认离线 Mock 可运行，显式环境变量启用真实适配器

## 阶段 8（智能工作台）交付摘要

1. **状态机与存储**：`internal/store`（Run/Step/Event/Approval、CAS、幂等）+ memory/mysql/qdrant 三实现；MySQL 迁移带校验和与多语句拆分驱动。
2. **应用服务**：知识问答（真实 Ingest+引用+ACL）、只读诊断（三模拟工具+Usage）、模拟变更（审批 Signal→有界轮询终态）；失败证据经 `WithoutCancel` 落库；分页恢复。
3. **HTTP/SSE**：Gin REST + 持久化 SSE（`id:` 序号、Last-Event-ID/after 重放、心跳、写 deadline）；401/403/404/409/413 稳定错误。
4. **测试**：E2E 三条路径+故障/注入/并发压力（`test/e2e`）、阶段验收（`stages/08-workbench`）、真实集成（`test/integration`，显式 env）。
5. **前端**：Vue 3 中文工作台（`web/`），密钥仅内存、SSE 断线重连、审批双重确认。
6. **部署**：`deploy/compose` 一键全栈（已真实验证）、`deploy/k8s` 最小权限清单、统一镜像四入口（`deploy/build/Dockerfile`）、`cmd/workbench-web` 静态托管+同源反代。
7. **文档**：`stages/08-workbench/README.md` + `TUTORIAL.md`、根 README 导航更新。

## 关键提交（stage/08-workbench）

```
cdc246c feat: define workbench state machine
f25f92b feat: add persistent workbench stores
82e6fc0 feat: add workbench application services
99074e1 fix: await durable workflow outcomes
10e137c fix: preserve failed run evidence
aeb66b8 feat: expose workbench runs api
d42a65c fix: add sse heartbeats and strict env wiring
4efd818 test: add workbench e2e and acceptance coverage
cafaaa0 feat: add vue workbench frontend
2f4cbb8 fix: run multi-statement mysql migrations and semantic idempotency
d3ed081 feat: add compose and k8s deployment orchestration
```

## 真实验证记录（2026-11-07）

- ✅ MySQL 迁移/回滚/仓库合约 + Qdrant ACL 集成测试（本地 Docker 真实服务）
- ✅ Compose 全栈冒烟：8 服务健康；知识问答真实引用；模拟变更走真实 Temporal Workflow（Authorize→Execute→Verify），审批后版本 1→2
- ✅ 全量 `go test ./...`（含 E2E、部署配置静态校验）+ `-race` + `-shuffle`
- ✅ 前端 25 测试 + 生产构建
- ⚠️ 未执行：K8s 清单真实 apply、`go test -tags=e2e`（需真实浏览器会话）；均已在文档中如实记录

## 本地环境事实

- MySQL 8.0 容器（`mysql`，root 密码 `Abc123654`，`workbench` 库）
- Qdrant 容器（`qdrant-workbench`，6333；64 维集合 `workbench`/`workbench_integration`）
- Temporal 镜像可用（auto-setup 1.29.2 / ui 2.53.3）
- 出站安全策略在 internal 私网模式拒绝 loopback：本地联调 Qdrant 用主机局域网 IP（`192.168.2.128:6333`）
- Docker BuildKit 解析镜像元数据会因 mirror 403 失败：用 `DOCKER_BUILDKIT=0` 或 `make docker-build`（宿主交叉编译）
- Temporal auto-setup 驱动名为 `mysql8`；服务绑定容器 eth0 IP（healthcheck 用服务名）

## 遗留风险（阶段 8 文档已记录）

1. Go 1.26.8 标准库安全公告，需升级工具链（阶段 7 起遗留）
2. K8s 清单静态校验过但未真实 apply；Temporal auto-setup 单副本非生产 HA
3. 演示身份固定于 API 代码；生产需接 SSO/OIDC→API Key
4. `agent_runs.input_json` 存 MySQL 规范化形式（语义比较已兜底，排查注意）

## 下一步候选

- 升级 Go 工具链修复标准库公告
- 真实集群 apply K8s 清单并回归
- 接入真实身份源与更多知识文档语料
- 合并 `stage/08-workbench` 到主分支（需用户确认）
