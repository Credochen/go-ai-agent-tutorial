# 阶段 3：RAG、Embedding 与记忆

本阶段基于 `stage/02-agent-loop`，新增文档导入、向量检索、BM25、RRF、Rerank、可追溯引用和分层记忆。

## 交付内容

- 标题/段落切块，保留文档版本、租户和 Subject ACL
- 64 维确定性离线 Embedding，以及 OpenAI 兼容 Embeddings Client
- 向量、BM25、RRF 混合检索和关键词 Rerank
- 检索前 ACL 过滤与返回前二次校验
- 无证据拒答、非法引用检测、版本冲突提示
- 可删除的长期偏好记忆
- 30 份 Runbook、50 道标准问题、向量/BM25/混合检索评测

详细教程：[TUTORIAL.md](TUTORIAL.md)。

## 离线问答

```bash
go run ./cmd/s03-rag 'cpu-throttle 如何处理？'
```

输出答案和 `document@version / section / chunk_id` 引用。默认使用 Mock 生成模型，因此回答文本固定，重点是验证检索证据和引用链。

## 运行 50 道评测

```bash
go run ./cmd/s03-rag -eval
```

本次交付实测：

| 模式 | Top-5 正确率 | 引用率 |
| --- | ---: | ---: |
| 向量 | 90.0% | 90.0% |
| BM25 | 100.0% | 100.0% |
| 混合 + Rerank | 96.0% | 96.0% |

这组语料含明确英文故障关键词，所以 BM25 很强；它不是通用质量承诺。纯 LLM 基线不注入证据，引用率记为 0，不为了凑评测调用真实模型生成无依据答案。

## 真实模型

配置 `LLM_PROVIDER=openai`、`LLM_BASE_URL`、`LLM_API_KEY`、`LLM_MODEL` 和 `LLM_EMBEDDING_MODEL` 后运行同一命令。生成模型与 Embedding 模型分别创建 Client，避免误用模型名称。

## 验证

```bash
go test ./internal/rag ./internal/llm/openai ./internal/eval
go test ./stages/03-rag
go test -race ./...
go vet ./...
```

默认全部离线。覆盖长文档切块、混合检索、跨租户、Subject ACL、无答案、错误引用、版本冲突、记忆隔离与删除。
