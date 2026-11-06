# 阶段 3：RAG、Embedding 与记忆

## 1. 学习目标

完成后应能解释：

1. 为什么不能把全部文档无限塞进 Prompt。
2. Chunk 元数据为什么和向量本身同样重要。
3. 向量检索、关键词检索和 Rerank 分别解决什么问题。
4. 为什么引用必须能回到具体文档版本和 Chunk。
5. 会话历史、工作记忆、长期偏好和外部知识为什么不能混为一谈。

## 2. 整体链路

```text
文档 → 标题/段落切块 → 版本/租户/ACL 元数据 → Embedding → 内存索引
                                                            ↓
问题 → Embedding → 向量排名 ┐
问题 → 分词 → BM25 排名 ────┼→ RRF → Rerank → ACL 二次校验
                                                            ↓
                                      证据 Prompt → ChatModel → 引用校验 → 答案
```

核心文件：

- `internal/rag/chunk.go`：Document、Chunk 和切块。
- `internal/rag/ingest.go`：批量 Embedding 导入。
- `internal/rag/retrieve.go`：向量、BM25、RRF 和 ACL。
- `internal/rag/cite.go`：证据回答与引用检查。
- `internal/rag/memory.go`：工作记忆、长期偏好和层次结构。
- `internal/llm/mock/embed.go`：确定性离线向量。
- `internal/llm/openai/embed.go`：真实 Embeddings API。

## 3. Chunk 与元数据

当前切块规则：

1. Markdown 标题开启新 Section。
2. 空行分隔段落。
3. 单段超过 500 rune 时按边界切分，不丢内容。
4. Chunk 文本包含文档标题、Section 和正文，减少脱离上下文的片段。

每个 Chunk 保存：

- `DocumentID`、`Version`
- `Section`、`ChunkID`
- `TenantID`、`AllowedSubjects`
- `Text`、`Embedding`

`ChunkID` 含文档版本，例如 `cpu-runbook:v1:0001`。文档更新生成新版本 ID，旧回答中的引用仍可被识别和审计。

当前没有实现 PDF/OCR 或复杂表格解析；后续应在 Ingest 前增加 Parser 接口，而不是把格式逻辑塞入检索器。

## 4. Embedding 是什么

Embedding 把文本映射成向量，使语义相近内容更容易获得较高相似度。离线实现使用 FNV 哈希把分词映射到 64 维向量并做 L2 归一化。

它是**确定性教学模型**，适合测试检索流程，不具备真实语义理解能力。真实模式使用 OpenAI 兼容 `/embeddings`，按 index 还原输入顺序并校验返回数量。

生产切换 Embedding 模型时必须记录：

- 模型名称和版本
- 向量维度
- 距离算法，本阶段使用余弦相似度
- 索引重建策略

不同模型的向量不能直接混在同一索引中。维度或模型变化应全量重建，而不是覆盖部分 Chunk。

## 5. 向量检索与余弦相似度

余弦相似度关注向量方向：

```text
score = dot(a,b) / (|a| × |b|)
```

离线向量已归一化，但实现仍计算完整余弦，避免依赖调用方前提。零向量返回 0。

向量召回能处理部分同义表达，但也可能召回“看起来相似却不解决问题”的文档。因此不能只看相似度，还要看证据和引用。

## 6. BM25 关键词检索

BM25 使用词频、逆文档频率和文档长度归一化。本阶段分词：

- ASCII 字母和数字组成小写词。
- 中文按单字切分。
- 标点作为分隔符。

这种分词简单可测，但对中文复合词和语义泛化有限。生产可换中文分词器或搜索引擎，RRF 融合层无需改变。

本次语料包含 `cpu-throttle`、`oomkilled` 等明确关键词，因此 BM25 的 Top-5 正确率达到 100%。这不代表它在模糊自然语言语料上也一定优于向量。

## 7. RRF 混合检索

Reciprocal Rank Fusion 不要求向量分数和 BM25 分数在同一量纲，只使用排名：

```text
RRF(d) = Σ 1 / (60 + rank)
```

同一 Chunk 同时出现在两个榜单时会累积分数。当前实现分别计算向量和 BM25 排名，再合并 RRF。

这是一种稳健、无需训练权重的融合方式。后续可以通过评测调整候选数，但不要把不同来源原始分数直接相加。

## 8. Rerank

初检追求召回，Rerank 对少量候选重新评分。本阶段只对 TopK×4 候选执行确定性关键词覆盖度 Rerank，再与 RRF 分数合并。

真实项目可以替换为跨编码器或模型 Reranker，但要记录模型版本和延迟。Rerank 不保证一定提高指标，本次混合结果为 96%，低于纯 BM25 的 100%，说明必须以固定评测集决定，而不是凭架构复杂度判断。

## 9. ACL 必须发生在服务端

检索先执行：

```text
chunk.TenantID == 当前可信 TenantID
且 AllowedSubjects 为空或包含当前 Subject
```

返回前再次执行同样检查。第一道减少无权数据进入排名，第二道防止后续重构意外泄露。

模型不能通过参数指定另一个租户。即使两个租户包含相同故障关键词，检索也只使用当前租户候选。Subject 级 ACL 用于同一租户内的受限文档。

## 10. 无答案与引用校验

没有授权证据时直接返回“没有足够证据”，不调用生成模型。这节省成本，也降低无依据回答风险。

有证据时，Prompt 为每份证据分配 `[1]`、`[2]` 等编号。Answerer 检查模型答案中的数字标记，超出证据范围会报错；没有标记时追加首个证据标记。

引用结构保存 DocumentID、Version、Section、ChunkID 和 Quote。UI 展示引用来自服务端检索结果，而不是相信模型编造 URL 或文档名。

若结果包含同一 DocumentID 的多个 Version，答案追加版本冲突提示。生产环境还应定义默认版本和灰度策略。

## 11. 四种记忆不能混淆

- **会话历史**：阶段 1 的 Message 列表，服务当前多轮对话。
- **工作记忆**：当前任务的 Task、Facts、Evidence 和 NextAction。
- **长期偏好**：用户明确保留的偏好，带 Tenant、Subject、Source，可删除。
- **外部知识**：Runbook 等文档，通过 RAG 检索，不等于用户记忆。

`PreferenceMemory` 使用租户 + 用户 + key 隔离，Get 不会跨用户返回，Delete 可真正移除。长期偏好应可追溯来源，不能把模型一次猜测永久保存。

`MemoryLayers` 仅用于组合不同层次，不代表要把所有内容无限加入 Prompt。后续应按任务选择并应用预算。

## 12. 评测方法

语料位于 `stages/03-rag/testdata/corpus.json`：

- 30 份文档
- 50 道问题
- 每题有期望 DocumentID

`internal/eval/rag.go` 统计 Top-5 正确率、引用率和 P95 延迟。正确文档进入结果即计为命中，引用率按可追溯证据命中计算。

运行：

```bash
go run ./cmd/s03-rag -eval
```

本次结果：向量 90%、BM25 100%、混合 96%。结果用于验证实现和比较模式，不是通用生产指标。真实评测还应固定模型、Prompt、工具版本和知识库快照，并分别统计答案正确性与引用正确性。

纯 LLM 基线没有证据，因此引用率为 0。本阶段不调用真实模型生成 50 个无依据答案来凑“正确率”。

## 13. Demo 的边界

```bash
go run ./cmd/s03-rag 'cpu-throttle 如何处理？'
```

离线生成模型返回固定文本，真正变化的是检索证据和引用。这样可以稳定验证控制流，但不能据此评价语言模型智能。

真实模式分别创建 Chat Client 和 Embedding Client，通过 `LLM_MODEL` 与 `LLM_EMBEDDING_MODEL` 区分模型。

前期索引在内存中，进程退出即消失。第八阶段会通过 Repository 接入 Qdrant，不改变上层 RAG 语义。

## 14. 测试地图

| 行为 | 测试位置 |
| --- | --- |
| 标题切块、长文本不丢段、元数据 | `internal/rag/chunk_test.go` |
| 向量/BM25/混合检索 | `internal/rag/retrieve_test.go` 和阶段验收 |
| 跨租户与 Subject ACL | `internal/rag/retrieve_test.go` |
| 引用、非法标记、无答案、版本冲突 | `internal/rag/cite_test.go` |
| 偏好隔离和删除 | `internal/rag/memory_test.go` |
| Embeddings API 顺序与 Usage | `internal/llm/openai/embed_test.go` |
| 30 文档、50 问题和三种检索指标 | `stages/03-rag/acceptance_test.go` |

## 15. 练习与参考答案

### 练习 1：为什么向量维度变化后必须重建索引？

不同维度无法计算余弦，不同模型即使维度相同，其向量空间也不一致。应使用新模型重新 Embedding 全部 Chunk。

### 练习 2：把 ACL 放在 Prompt“请勿泄露其他租户”是否足够？

不够。Prompt 不是授权边界，必须在检索和数据访问层强制过滤，并在返回前复查。

### 练习 3：Rerank 后指标下降应该怎么办？

保留固定数据集，分析错误案例，调整候选数、融合策略或 Reranker。不能因为组件更复杂就默认更好。

### 练习 4：用户说“我喜欢中文”，能否永久保存为偏好？

需要明确来源和用户授权。保存 Tenant、Subject、Source，并提供查看和删除能力，而不是把任意对话内容自动长期化。

## 16. 阶段验收对照

- [x] 文档切块、版本、租户和 ACL 元数据完整。
- [x] 向量、BM25、RRF 和 Rerank 可独立运行和比较。
- [x] 检索前和返回前均执行 ACL。
- [x] 无证据拒答、非法引用报错、版本冲突提示。
- [x] 长期偏好隔离、带来源且可删除。
- [x] 30 份文档和 50 道问题形成可重复评测。
- [x] 默认测试离线，真实生成与 Embedding 模型可分别配置。
