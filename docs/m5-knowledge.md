# walle M5 · 知识与体验

> 2026-12-17 补充模型用途分类与嵌入校验。2026-12-14 对照 `daee62d` 更新。2026-11-27 的阶段记录覆盖了主要实现，回答内引用跳转和部分端到端验收仍未完成。第 4 节列出可核对的回归，第 5 节记录已复现的问题。

## 1. 范围

| 能力 | 当前可用 | 使用边界 |
|---|---|---|
| 知识库 | 在设置中导入文件、查看分块、重新嵌入和删除。模型按需检索 | 同一数据目录内共享。没有项目级知识库隔离、批量导入或目录同步 |
| 对比与接力 | 同一提示最多比较四个不同模型，选定一条完整回答接入主会话 | 影子会话归档，禁用工具和故障转移 |
| 产物 | 在右侧工作区查看、编辑和保存版本 | 保存到应用数据库。切换版本前需先保存编辑内容 |
| 用量 | 总览、按模型、日期和会话统计，支持编辑费率 | 用量缺失、未计价和不同币种分别展示 |

**导入前核对数据去向。** 本地存储包括文件路径、分块文本和向量。导入与重新嵌入会把分块发到配置的嵌入端点，检索会把检索词发到该端点。调用 `knowledge_search` 的对话模型会收到命中的片段。供应商停用后，新的导入、重嵌入和检索会在构造嵌入客户端时被拒绝，界面提示重新选择可用模型。

## 2. 实现入口

| 原任务 | 后端 | 前端 |
|---|---|---|
| T2、T3 知识库 | [RAGService](../internal/services/rag_service.go)、[Store](../internal/rag/store.go)、[嵌入客户端](../internal/provider/embedder.go)、[检索工具](../internal/tools/builtin/knowledge_tool.go) | [KnowledgeView](../frontend/src/views/KnowledgeView.vue)、[rag store](../frontend/src/stores/rag.ts) |
| T4、T5 对比 | [CompareService](../internal/services/compare_service.go) | [Composer](../frontend/src/components/Composer.vue)、[conversation store](../frontend/src/stores/conversation.ts) |
| T6、T7 产物 | [产物管理器](../internal/artifact/manager.go)、[保存工具](../internal/tools/builtin/save_artifact.go)、[ArtifactService](../internal/services/artifact_service.go) | [ArtifactsPanel](../frontend/src/components/ArtifactsPanel.vue)、[useArtifactBrowser](../frontend/src/composables/useArtifactBrowser.ts)、[CodeEditor](../frontend/src/components/CodeEditor.vue) |
| T8、T9 用量 | [UsageService](../internal/services/usage_service.go)、[费率](../internal/storage/price_repo.go) | [UsageView](../frontend/src/views/UsageView.vue)、[usage store](../frontend/src/stores/usage.ts) |

工具与 Wails 服务在 [internal/app](../internal/app/app.go) 集中装配。前端经 [API 出口](../frontend/src/api/index.ts) 调用生成绑定。知识库和用量页面位于设置弹窗，产物面板由 [WorkspacePanel](../frontend/src/components/WorkspacePanel.vue) 挂载。

## 3. 详细设计

### 3.1 存储与迁移

以下链接指向实际迁移，后续演进按[工程契约 §5.1](../.rule/engineering-contract.md#51-迁移must)追加。

| 迁移 | 记录 |
|---|---|
| [0007_documents.sql](../internal/storage/migrations/0007_documents.sql) | `documents` 保存路径、状态和嵌入模型，`chunks` 保存有序文本与向量 |
| [0008_model_prices.sql](../internal/storage/migrations/0008_model_prices.sql) | `model_prices` 按供应商、模型保存费率与币种，启动时补充内置参考价 |
| [0011_artifacts.sql](../internal/storage/migrations/0011_artifacts.sql) | `artifacts.current_version` 指向最新版本，`artifact_versions` 追加保存正文 |
| [0012_compare_group.sql](../internal/storage/migrations/0012_compare_group.sql) | `conversations.compare_group_id` 关联对比组 |
| [0017_plan_runs.sql](../internal/storage/migrations/0017_plan_runs.sql) | `run_artifacts` 记录执行产生的具体产物版本 |
| [0021_model_usage_attempts.sql](../internal/storage/migrations/0021_model_usage_attempts.sql) | 请求尝试、Run 指标、会话计量修订与历史归属 |

### 3.2 RAG 知识库（T2/T3）

1. **配置模型**。在知识库中选择嵌入模型，设置键为 `rag.embeddingModelRef`。列表只展示已启用供应商中明确标记为 `embedding` 的模型；旧版未分类模型仅在仍等于当前引用时兼容显示。未配置或当前引用不是可用嵌入模型时不能导入或检索。写入设置和运行时构造客户端都会校验用途，防止把对话模型用于 `/embeddings`。
2. **导入单个文件**。使用原生文件选择器或粘贴路径。[解析器](../internal/rag/parse.go)支持 TXT、Markdown、常见代码与配置文件、带文本层的 PDF。Word、Excel 工作簿、PowerPoint 和扫描件 OCR 暂不支持。PDF 逐页读取后合并文本，不保存页码映射。某页解析报错或全篇无文本时导入失败。界面全页只保留一个主导入操作；未配置模型时该操作引导选择嵌入模型，按路径导入作为后备方式收纳在溢出菜单中，不再与空状态重复展示。
3. **分块与嵌入**。[分块器](../internal/rag/chunker.go)按空行分段，超长段硬切，目标 800 字、最多重叠 120 字、单块上限 1200 字。嵌入客户端每批最多 16 条。向量以 float32 小端 BLOB 存入 SQLite，进程内缓存索引。
4. **状态与更新**。解析成功后写入 `pending`，嵌入和分块写入成功后更新为 `ready`。切换模型会把使用其他模型且当时已就绪的文档标为 `stale`。界面仅对 `stale` 和 `error` 提供重新嵌入。重嵌入重新读取原路径，保留文档 ID，在事务内替换分块。删除文档会级联删除分块。
5. **检索**。低风险工具 `knowledge_search` 仅在当前工具策略允许时可用。按当前模型筛选已就绪文档，在 Go 中计算余弦相似度，跳过维度不一致的向量。工具默认返回 5 段，上限 10 段。
6. **核对来源**。检索内部保留文档和分块 ID。返回模型的工具文本包含本次检索的编号、文件名、分块序号与内容。回答是否带编号取决于模型。用户可以在知识库点击文档名查看所有分块。由回答中的 `[n]` 直接打开并高亮原始命中段落仍是待实现目标，历史编号也没有绑定不可变的原文版本。

### 3.3 多模型对比与接力（T4/T5）

`CompareService` 的准备、执行、取消和接力流程如下。

```
StartComparison(conversationID, prompt, modelRefs[1..4], presetID) → groupId, pending slots
  1. 单事务写入主会话提示词和所有影子会话
  2. 提示词的消息 ID 即 groupId；影子会话存为 archived，并携带该 groupId

RunComparison(groupId) → terminal slots
  1. 各模型按选定预设回答。工具禁用，固定实际调用模型，不发送工作区说明或跨会话个人记忆
  2. 前端按影子 conversationId 接收流式增量、用量及终态
  3. 返回最终状态和完整回答，修正可能漏收的增量

CancelComparison(groupId) → 取消该组模型调用

AdoptComparison(conversationID, shadowConversationID)
  1. 校验影子会话归属与完成状态
  2. 单事务将已选回答写入主会话并更新 model_id，重复请求复用该回答
```

- 前端按主会话保留对比状态。切换会话后，原会话的结果仍归属原会话。对比结束后，用户可选择接力，其他影子会话继续保留为归档记录。
- `CompareModels` 继续提供旧的同步调用方式，内部复用准备和执行流程。历史影子组未记录可校验的主会话归属，仍保留归档，但无法重新接力。
- 生成回答的影子会话保留 Run 的执行归属。接力后的主会话消息记录来源引用，便于打开原始执行详情。
- 当前若取消发生在准备完成后、`RunComparison` 到达前，后续执行请求会返回错误。待保留对比组的 `cancelled` 终态，使重入请求与晚到响应保持取消结果，同组模型只允许启动一次。
- 影子 Run 通过 `RunWithPresetAndOptions` 走公共 Run 准备流程。主会话提示词和影子会话的创建，与各影子 Run 的启动分阶段进行。见 [Agent 运行时](architecture-design.md#42-agent-运行时)。

### 3.4 Artifacts 产物面板（T6/T7）

- 注册工具名为 `save_artifact`，中风险。输入包括 `type`、`title`、`content` 和可选的 `artifactId`。未提供 ID 时创建 v1，提供 ID 时校验当前会话归属并追加版本。工具产生的版本可按来源 Run 审阅。
- 后端支持 `markdown`、`code`、`html`、`svg`。面板对 HTML 使用沙箱 iframe，Markdown 使用 markdown-it + highlight.js 渲染并消毒；当前没有单独的 SVG 图形预览分支。
- `code` 产物在预览与编辑模式均使用 CodeMirror 6：预览只读，编辑可修改并通过既有保存流程追加新版本。语言优先按产物标题的文件名或扩展名识别，无明确标题时只接受 shebang、完整 JSON 对象/数组和明确 HTML/XML 根特征；用户可在当前会话的产物面板中手动覆盖语言，覆盖值不持久化。
- 产物与工作区源码共用 256 KiB 总字符数、16 KiB 单行字符数阈值。产物超限后保留 CodeMirror 的编辑/只读预览能力，只关闭语法解析并显示提示；无法识别或语言加载失败时显示无高亮源码。工作区文件的超限回退、CRLF、受控同步、撤销历史和菜单桥接见 [CodeMirror 6 接入说明](codemirror-integration.md)。
- 面板可选历史版本，编辑后保存会生成新版本。切换版本会用所选版本内容替换编辑区，尚无未保存内容确认。取消操作只切回预览。删除产物会一并删除版本，删除会话会级联清理产物。

### 3.5 用量报表（T8/T9）

- 每次实际模型请求幂等记录用量，写入独立于诊断轨迹。会话用量按唯一计量归属累计，接力沿用影子 Run 的来源引用。
- `PriceRepo` 保留按供应商和模型管理的费率。请求登记时保存可用计价依据及币种，之后修改费率应用于新的请求。旧记录按可核实归属累计，缺失的用量、缓存或费用字段保持未知。
- 设置页「用量与费用」的总量、模型、按日和会话统计使用同一日期范围。费用按币种汇总，同时显示未计价请求和旧费用的可用范围。 [对话可观测性设计](conversation-observability-design.md)

### 3.6 事件与持久查询

[StreamEvent](../internal/events/stream_event.go) 经 `chat:event` 发布。文档状态通知为 `rag_document_status`，载荷由 `rag.DocStatusPayload` 提供。产物创建和更新分别发布 `artifact_created` 与 `artifact_updated`。列表、版本、正文和计量以对应服务的持久查询为准，诊断轨迹可以关闭或清理。

## 4. E2E 验收清单（T10）

以下列出已入库的自动化验证及仍需单独验收的场景。可在仓库根目录运行 `go test ./...` 和 `pnpm --dir frontend test`。

| 范围 | 已有回归示例 | 尚需验收 |
|---|---|---|
| 导入与检索 | [导入、PDF、引用与模型切换](../internal/rag/store_test.go)中的 `TestImportDocumentAndSearchCitations`、`TestImportPDFEndToEnd`、`TestStaleDocumentsAndReembed`。另有[分块](../internal/rag/chunker_test.go)、[解析](../internal/rag/parse_test.go)、[向量](../internal/rag/vector_test.go)测试。模型用途回归见 `TestValidateEmbeddingModelRef`、`TestRegistryRejectsEmbeddingModelForChat`、`TestRAGServiceRejectsInvalidEmbeddingModelBeforePersisting` | 真实嵌入服务、回答编号与命中块对应关系。点击引用跳转需要先补实现 |
| 对比与接力 | [服务集成测试](../internal/services/compare_e2e_test.go)覆盖四路并发、单路失败、接力归属、计划预设禁用工具、运行中取消和入参校验 | 三模型并排、耗时和用量展示、接力后继续对话。准备后立即取消的重入语义尚未收敛 |
| 产物 | [管理器](../internal/artifact/manager_test.go)、[版本与级联](../internal/storage/artifact_repo_test.go)、[前端异步加载](../frontend/src/composables/useArtifactBrowser.test.ts)、[CodeMirror 控制器](../frontend/src/composables/useCodeMirror.test.ts)、[语言策略](../frontend/src/composables/codeMirrorLanguage.test.ts) | 原生窗口中切换历史版本、保存、语言选择、CRLF/输入法、编辑菜单、HTML 隔离预览和未保存内容处理 |
| 用量 | `TestUsageAttemptIdempotenceNullablePriceAndDistinctAttempts`、`TestUsageSummarySharesDateScopeWithoutMixingEstimateCurrencies` 覆盖请求去重、缺失字段、时间范围和币种 | 报表交互及价格编辑后新请求计价。历史实测见[会话指标验收](conversation-observability-design.md#7-验收标准) |

## 5. 已知问题与验收边界

2026-12-14 使用临时 SQLite 数据目录、模拟嵌入客户端或本地 HTTP 服务复现以下行为。以下是诊断结果，尚未作为永久回归用例入库。

| 场景 | 当前观察 | 修正后的验收目标 |
|---|---|---|
| 写入待处理记录后取消导入，再经过应用初始化和关停 | 记录仍为 `pending`，分块为 0，界面没有重试入口 | 遗留导入可区分中断并显式重试 |
| 使用 A 模型开始导入，在嵌入返回前切换为 B | A 文档显示 `ready`，当前 B 检索命中 0 条 | 状态与实际可检索性一致，配置过期时可重新嵌入 |
| 同路径、同内容连续导入两次 | 生成 2 条文档记录，检索得到 2 条重复结果 | 重复导入前能识别同一文档，避免无提示地重复索引 |

另需区分重嵌入和首次导入的写入边界。[重嵌入替换](../internal/storage/rag_repo.go)在事务中保留失败前的旧分块。首次导入的分块插入和就绪状态更新仍是两次提交，尚待按[存储契约](../.rule/engineering-contract.md#52-数据访问must)收敛。
