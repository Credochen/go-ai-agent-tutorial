# 阶段 1：LLM Gateway

本分支同时承载阶段 0 的工程骨架和阶段 1 的 Gateway 实现。

## 状态

- [x] 阶段 0：Go Module、配置、统一模型契约、离线 Mock、测试
- [ ] 阶段 1：OpenAI 兼容 HTTP Client、SSE、重试、会话和 Gateway API

详细学习文档：[TUTORIAL.md](TUTORIAL.md)。

## 阶段 0 快速验证

```bash
go test ./internal/config ./internal/llm/mock
go test ./internal/llm/mock -run ExampleDefaultChatModel -v
```

阶段 1 的启动命令和 API 验收结果将在对应代码完成后补充。
