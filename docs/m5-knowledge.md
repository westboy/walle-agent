# walle M5 · 知识与体验 —— 详细设计与任务拆解

> 所属里程碑：M5（对应《walle 架构设计文档》v4.0 第 8 章）
> 目标：**导入 PDF/MD 可问答并展示引用；三模型同屏比稿；Agent 长产物侧栏编辑预览；token/成本报表**
> 文档版本：v1.0（2026-11-26）

---

## 1. 范围

### 1.1 本阶段交付

- **RAG 知识库**：文档导入（TXT/MD/常见代码文件/PDF）→ 分块 → 嵌入（OpenAI 兼容 `/embeddings`）→ SQLite BLOB 存储 + Go 侧余弦检索 → `knowledge_search` 工具按需检索 → 引用溯源（回答内 `[n]` 标记 + 文档预览抽屉）
- **多模型同屏对比与接力**：输入区切换对比模式，一条消息 fan-out 到 N 个模型并排渲染（耗时/token 可见），选定某一回答"接力"为主会话后续上下文
- **Artifacts 产物面板**：`write_artifact` 工具把长文档/代码/HTML 写入右侧产物面板，支持编辑、版本切换、实时预览，不淹没消息流
- **用量报表**：`model_prices` 价格表（内置种子 + 用户可改）；`usage_records.cost_estimate` 写入时按价格估算；用量报表（总量/按模型/按日/按会话）+ 价格管理

### 1.2 与现状的差异说明（实现前必读）

- **documents/chunks 表实际不存在**：架构文档 §3.2 的 schema 列表包含 `documents`/`chunks`，但 `0001_init.sql` 并未创建（全仓无任何迁移定义这两张表，"0001 预留"不成立）。本阶段以迁移 **0007** 补齐，列在架构 schema 基础上补审计列（`created_at`/`embedding_model`/`error`），并同步修订架构文档 §3.2 的标注。
- **sqlite-vec 落地形态调整**：架构文档 §2.1/§3.2 写"向量库：sqlite-vec"。当前驱动为 `modernc.org/sqlite`（纯 Go 翻译，宪章免 CGO），无法加载 sqlite-vec 的 C 扩展。M5 落地形态为"BLOB 存储 + Go 暴力余弦检索"（见 D1），sqlite-vec 作为规模触发后的演进项登记在架构文档，不在本阶段实施。
- **usage_records 已有数据**：0004 建表且由 `internal/trajectory/recorder.go` 持续写入（`cost_estimate` 恒 0，源码注释"价格表在 M5 用量报表补齐"）。M5 只做"写入时估算 + 报表聚合"，**不修改 recorder 与事件契约**（见 D8）。
- **既有预设不动**：`standard`/`ptc` 预设白名单为 `"*"`，自动覆盖本阶段新工具；`plan`/`minimal`/`creator` 显式白名单保持不变，避免触碰 M2/M4 既有测试与行为。

### 1.3 关键设计决策

**D1 向量检索 = SQLite BLOB 存储 + Go 暴力余弦，不引 sqlite-vec。** sqlite-vec 是 C 扩展，`modernc.org/sqlite` 为纯 Go 翻译、无扩展加载能力；换用 `ncruces/go-sqlite3`（wasm）或 CGO 驱动触及整个存储层且违背"免 CGO"约束。个人知识库规模（阈值 5 万 chunk 以内）全量余弦检索为毫秒级，实现简单、零新依赖。`chunks.embedding` 以 float32 小端 BLOB 存储；检索时经内存索引缓存（导入/删除时失效）。超过阈值再评估驱动迁移（专项设计，触及 storage 全量）。

**D2 嵌入客户端在 `internal/provider` 内实现，不新增依赖。** 复用 OpenAI 兼容 `/embeddings` 端点，实现 eino `components/embedding.Embedder` 接口（`EmbedStrings(ctx, texts)`）；API Key 经 `secret.GetProviderKey`（与 ChatModel 同款路径）。eino-ext 当前锁定版本（v0.0.1-alpha 线）未提供 embedding 组件，自实现约 100 行、可经 httptest 完整单测；后续 eino-ext 发布兼容组件时可无缝替换（经接口隔离）。**未配置嵌入模型时 RAG 明确不可用**（导入报错引导设置），不静默降级为无检索。

**D3 分块为纯函数自实现。** eino v0.9.23 的 `components/document` 仅提供 `TextParser`（整读，无切分），缓存中无 splitter 组件。按"段落聚合 + 尾部重叠"实现：空行分段 → 相邻段落合并至目标长度（默认 800 字）→ 重叠 120 字 → 单块上限 1200 字。纯函数、零依赖、边界可单测。

**D4 文档解析范围：TXT/MD/常见代码文件用标准库；PDF 用 `github.com/ledongthuc/pdf`（纯 Go，免 CGO）；DOCX 不做（M6+，文档注明）。** 扫描件 PDF 无文本层，提取为空时返回明确错误，不支持 OCR。

**D5 知识检索走工具按需调用，引擎零改动。** 与技能/记忆同哲学：不把文档内容注入系统提示，注册 `knowledge_search` 工具（low 风险，只读），模型判断相关时调用。**不改 `agent/engine.go` 的 `buildInstruction`**（保护 M2 冻结路径与测试）；文档索引用模型侧工具描述承载。

**D6 多模型对比使用独立的影子会话，只比较文字回答。** 同组影子共享本次选中的预设和相同的提示，工具白名单为空，模型故障转移关闭。系统用主会话提示词的消息 ID 标识对比组，前端先取得各影子会话的 ID，再开始执行。每组最多四路，可整体停止。接力仅允许选择属于当前主会话的已完成回答，并原子更新消息和模型。

**D7 Artifacts = 新包 `internal/artifact` + `write_artifact` 工具 + 版本 append-only。** Manager 持 `bus` 与 repo（同 `plugin.Creator` 先例），发布 `artifact_created/updated` 事件；工具 low 风险（不执行代码、不碰文件系统，仅写产物存储）；内容存 SQLite TEXT，`artifact_versions` 只 INSERT。前端右侧面板：编辑/预览切换、版本下拉回切、HTML 用 `iframe[sandbox]` 隔离预览。

**D8 成本估算下沉 `storage.UsageRepo.Create`，recorder 与事件契约零改动。** `model_prices` 表是价格唯一事实来源；`UsageRepo.Create` 内部按 `(provider_id, model)` 查表填 `cost_estimate`（未命中记 0，报表标注"未配置价格"）。`trajectory.Recorder` 与 `events.UsagePayload` 均不改；历史记录 cost 保持 0，不追溯重算。

**D9 用量报表不引图表库。** 数据量为个人单机规模，用原生 SVG 条形图（按模型/按日），零新增依赖；设置页新增"用量报表"Tab。

**D10 事件契约只增不改，常量预分配。** M5 仅新增 3 个事件类型（§3.6 给出最终文案），字段只增不改不删；`trajectory` 订阅者自动落盘新类型，无需改动。

**D11 新包登记。** `internal/rag`（知识库领域）与 `internal/artifact`（产物领域）为新增领域包（同 `internal/memory`/`internal/plugin` 层级），须在 `.rule/package-structure.md` 目录树登记（T10，独立提交 scope=rule）。

---

## 2. 子任务拆解

| # | 子任务 | 产出物 | 依赖 | 验收标准 |
|---|---|---|---|---|
| **T1** | M5 设计文档 | 本文档 | — | 评审通过；迁移编号与 0001–0006 无冲突 |
| **T2** | RAG 后端核心 | `internal/rag/`（store/chunker/search）、`internal/provider/embedder.go`、`internal/storage/document_repo.go`、`internal/storage/chunk_repo.go`、迁移 `0007_knowledge.sql` | M2 | 单测：分块纯函数（聚合/重叠/上限）、余弦边界（正交/同向/零向量）、PDF/TXT 解析、embedder（httptest）、导入→检索→引用链路、维度不匹配 stale |
| **T3** | RAG 工具/服务/前端 | `internal/tools/builtin/knowledge_search.go`、`internal/services/rag_service.go`、`views/KnowledgeView.vue`、`stores/knowledge.ts`、`rag_document_status` 事件 | T2 | E2E：导入 MD/PDF → 提问 → 模型调 `knowledge_search` → 回答带 `[n]` → 引用芯片点击 → 抽屉展示原文档与命中块 |
| **T4** | 对比后端 | `internal/services/compare_service.go`、迁移 `0010_compare_group.sql`、`Conversation.CompareGroupID` 字段 | M2 | 单测：fan-out 创建 N 个影子会话（archived=1 不出列表）、Relay 落主会话且 model_id 更新、上限 4 路 |
| **T5** | 对比前端 | `components/CompareResult.vue`、`stores/compare.ts`、Composer 对比模式 | T4 | E2E：三模型同屏并排、各自耗时/token 可见、接力后主会话可继续对话（人工确认渲染） |
| **T6** | Artifacts 后端 | `internal/artifact/`（manager + repo 交互）、`internal/tools/builtin/artifact_write.go`、`internal/storage/artifact_repo.go`、`internal/services/artifact_service.go`、迁移 `0008_artifacts.sql`、artifact 事件 | M2 | 单测：创建/更新版本递增、版本回切、删除会话级联清理、事件负载契约 |
| **T7** | Artifacts 前端 | `components/ArtifactPanel.vue`、`stores/artifact.ts` | T6 | 面板可编辑/预览/版本切换；HTML sandbox 预览；保存生成新版本（人工确认交互） |
| **T8** | 用量后端 | `internal/storage/price_repo.go`、`internal/services/usage_service.go`、迁移 `0009_usage_prices.sql`、`UsageRepo` 扩展 | M3 | 单测：价格命中/未命中 cost 计算、聚合口径（总量/按模型/按日/按会话）、种子价格加载 |
| **T9** | 用量前端 | `stores/usage.ts`、设置页用量报表 Tab（SVG 图 + 价格编辑） | T8 | 报表渲染正确、价格可编辑并即时生效（人工确认） |
| **T10** | 集成与 E2E | `main.go` 接线、`MainLayout.vue` 挂载、`.rule/package-structure.md` 登记、架构文档 §3.2 修订、E2E 清单 | T3–T9 | 第 4 章清单通过；`go build/vet/test` + `npm run build` 全绿 |

工作量粗估（1 人）：T1(1d) T2(3d) T3(2.5d) T4(1.5d) T5(2d) T6(2d) T7(2d) T8(1.5d) T9(1.5d) T10(1.5d) ≈ **18.5 人日**。

---

## 3. 详细设计

### 3.1 迁移规划（0007–0010，按子任务分号段）

`internal/storage/db.go` 按文件名前缀顺序自动执行迁移（`//go:embed migrations/*.sql`），无需改 runner。现有最高为 0006，本阶段从 0007 起，各子任务只新增自己的文件。

```sql
-- 0007_knowledge.sql（T2）
CREATE TABLE documents (
  id              TEXT PRIMARY KEY,
  name            TEXT NOT NULL,
  path            TEXT NOT NULL DEFAULT '',
  mime            TEXT NOT NULL DEFAULT '',
  status          TEXT NOT NULL DEFAULT 'pending',   -- pending / ready / stale / error
  chunk_count     INTEGER NOT NULL DEFAULT 0,
  embedding_model TEXT NOT NULL DEFAULT '',          -- 嵌入模型引用；与当前设置不符 → stale
  error           TEXT NOT NULL DEFAULT '',
  created_at      DATETIME NOT NULL
);

CREATE TABLE chunks (
  id          TEXT PRIMARY KEY,
  document_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
  seq         INTEGER NOT NULL,
  content     TEXT NOT NULL,
  embedding   BLOB,                                  -- float32 小端序列化
  created_at  DATETIME NOT NULL
);
CREATE INDEX idx_chunks_document ON chunks(document_id, seq);

-- 0008_artifacts.sql（T6）
CREATE TABLE artifacts (
  id              TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  message_id      TEXT NOT NULL DEFAULT '',
  run_id          TEXT NOT NULL DEFAULT '',
  type            TEXT NOT NULL DEFAULT 'markdown',  -- markdown / code / html / svg
  title           TEXT NOT NULL DEFAULT '',
  language        TEXT NOT NULL DEFAULT '',           -- type=code 时的语言
  version         INTEGER NOT NULL DEFAULT 1,
  created_at      DATETIME NOT NULL,
  updated_at      DATETIME NOT NULL
);
CREATE INDEX idx_artifacts_conv ON artifacts(conversation_id, updated_at);

CREATE TABLE artifact_versions (
  id          TEXT PRIMARY KEY,
  artifact_id TEXT NOT NULL REFERENCES artifacts(id) ON DELETE CASCADE,
  version     INTEGER NOT NULL,
  content     TEXT NOT NULL,
  created_at  DATETIME NOT NULL
);
CREATE INDEX idx_artifact_versions ON artifact_versions(artifact_id, version);

-- 0009_usage_prices.sql（T8）
CREATE TABLE model_prices (
  provider_id        TEXT NOT NULL,
  model              TEXT NOT NULL,
  input_per_million  REAL NOT NULL DEFAULT 0,         -- 每百万输入 token 价格
  output_per_million REAL NOT NULL DEFAULT 0,         -- 每百万输出 token 价格
  currency           TEXT NOT NULL DEFAULT 'CNY',
  note               TEXT NOT NULL DEFAULT '',
  updated_at         DATETIME NOT NULL,
  PRIMARY KEY (provider_id, model)
);
CREATE INDEX idx_usage_created ON usage_records(created_at);

-- 0010_compare_group.sql（T4）
ALTER TABLE conversations ADD COLUMN compare_group_id TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_conversations_compare_group ON conversations(compare_group_id);
```

价格种子不走迁移数据（与 presets 种子同惯例）：Go 侧 `SeedBuiltinPrices` 在 T10 接线时调用，内置常用模型参考价并在 `note` 标注"参考价，以官网实时价为准"。

### 3.2 RAG 知识库（T2/T3）

```
internal/rag/
├── store.go      # Store：ImportDocument / DeleteDocument / ListDocuments / Search / DocumentDetail
├── chunker.go    # SplitChunks(text) []string（纯函数）
├── vector.go     # encodeFloat32 / cosine（纯函数）
└── parse.go      # 按扩展名解析：text/md/code → stdlib；pdf → ledongthuc/pdf
```

- `Store` 依赖：`*storage.DocumentRepo`、`*storage.ChunkRepo`、`provider.Embedder`（D2）。导入流程：读文件 → 解析文本 → `SplitChunks` → 批量 `EmbedStrings` → 事务写 documents + chunks（embedding BLOB）→ 状态 `ready`；失败置 `error` 并记原因。
- `Search(ctx, query, topK)`：嵌入 query → 加载全部 chunk 向量（内存索引缓存，导入/删除失效）→ 余弦排序取 topK → 返回 `[]Citation{ChunkID, DocumentID, DocumentName, Seq, Score, Content}`。工具输出格式带 `[n]` 编号，模型回答引用 `[n]`，前端渲染可点击芯片。
- **stale 机制**：chunks 归属文档记录 `embedding_model`；当前设置（settings 键 `rag.embeddingModelRef`，格式 `providerID::modelID`）与文档不一致时文档标 `stale`，检索只取匹配模型的 chunk，前端提示"重新嵌入"。
- `storage.DocumentRepo`/`ChunkRepo`：结构体定义在各自 repo 文件（同 `UsageRecord` 在 `usage_repo.go` 的惯例），**禁止写入 `models.go`**；`ChunkRepo.ListByDocument` 不 select `embedding` 列（BLOB 不下前端）。
- 工具 `knowledge_search`（`internal/tools/builtin/knowledge_search.go`，risk=low）：入参 `{query, topK?}`（topK 默认 5、上限 10）；`standard`/`ptc` 预设经 `"*"` 自动获得。
- `RAGService`：`ImportDocument(path)`（绝对路径，前端文件对话框或路径输入获取；服务层用户主动操作，不走工具 workspace 校验）、`ListDocuments()`、`DeleteDocument(id)`、`GetDocumentDetail(id)`（文档 + chunks，无 embedding）、`SetEmbeddingModel(modelRef)`。
- 前端 `KnowledgeView.vue`：导入（loading + `rag_document_status` 事件刷新列表）、文档列表（名称/状态/块数/嵌入模型/删除）、引用抽屉（点击 `[n]` 芯片打开，命中块高亮）。`AssistantMessage.vue` 仅追加"引用芯片"渲染分支（唯一改动点，见 §6）。

### 3.3 多模型对比与接力（T4/T5）

`CompareService`（仅编排，持 `agent.Engine` 与两个 repo）：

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
- 影子 Run 启动仍走公共消息写入路径，提示词和助手占位的原子写入待整改。 [Agent 运行时](architecture-design.md#42-agent-运行时)

### 3.4 Artifacts 产物面板（T6/T7）

```
internal/artifact/
└── manager.go    # Manager：Create / Update / List / Detail(含版本) / SaveContent
```

- `Manager{repo, bus}`；`Create(ctx, rc, type, title, content)` → 写 artifacts(v1) + artifact_versions(v1) → 发 `artifact_created{artifactId, type, title}`；`Update(artifactId, content)` → version+1、写新版本、更新 updated_at → 发 `artifact_updated{artifactId, version}`。
- 工具 `write_artifact`（risk=low）：入参 `{type, title, content, artifactId?}`；经 `tools.RunContextFrom(ctx)` 绑定会话/消息/Run（`GuardedTool.InvokableRun` 已透传 ctx）；artifactId 为空创建、非空更新。
- 前端 `ArtifactPanel.vue`（右侧可收起栏，由 T10 挂载到 `MainLayout.vue`）：产物列表（当前会话）、编辑/预览切换（Markdown 走既有 `useMarkdown` + dompurify；代码 shiki 高亮预览；HTML 用 `iframe[sandbox="allow-scripts"]` + srcDoc 隔离，500ms 防抖）、版本下拉回切、保存按钮（生成新版本）。
- 删除会话级联删除产物（FK ON DELETE CASCADE + `foreign_keys=ON` 已开启）。

### 3.5 用量报表（T8/T9）

- `UsageRepo` 扩展（仅 T8 改 `usage_repo.go`）：`Create` 内部按 `(provider_id, model)` 查 `model_prices` 填 `cost_estimate = input/1e6*inPrice + output/1e6*outPrice`；未命中记 0。新增 `SumCostByRunIDs`（Goal 成本预算备用，M5 不接入预算控制）。
- `PriceRepo`：`List/Set/SeedBuiltinPrices`；价格主键 `(provider_id, model)`，用户改价即时生效于后续写入。
- `UsageService`：`Summary(from, to)`（总量 token/成本、按模型分布、按日分布）、`ByConversation(topN)`、`RecentRecords(limit)`、`ListPrices()/SetPrice(...)`。
- 前端设置页"用量报表"Tab：总量卡片 + 按模型 SVG 条形图 + 按日 SVG 条形图 + 会话 TopN 表格 + 价格表编辑（原生 SVG，D9）。历史记录（0004 起的 cost=0 数据）在报表中如实展示并标注。
- 用量归属待整改。接力目前复用影子 Run ID，按会话汇总可能把同一份用量算入主会话和影子会话。应以 Run 的唯一执行归属汇总，接力只增加来源引用。

### 3.6 事件契约扩展（D10，最终文案预分配）

`internal/events/stream_event.go` 仅追加（常量段 + payload 段分开，T3/T6 各自落地自己那段，合并时保留双方新增行）：

```go
// 常量段
EventArtifactCreated EventType = "artifact_created" // {artifactId, type, title}
EventArtifactUpdated EventType = "artifact_updated" // {artifactId, version}
EventRagDocStatus    EventType = "rag_document_status" // {documentId, status, chunkCount, error?}

// payload 段
type (
    ArtifactCreatedPayload struct {
        ArtifactID string `json:"artifactId"`
        Type       string `json:"type"`
        Title      string `json:"title"`
    }
    ArtifactUpdatedPayload struct {
        ArtifactID string `json:"artifactId"`
        Version    int    `json:"version"`
    }
    RagDocStatusPayload struct {
        DocumentID string `json:"documentId"`
        Status     string `json:"status"`
        ChunkCount int    `json:"chunkCount"`
        Error      string `json:"error,omitempty"`
    }
)
```

`trajectory.Recorder` 对未知/新类型自动落盘，无需改动；前端忽略未知类型的既有兼容规则不变。

### 3.7 文档与规则同步（T10）

- `.rule/package-structure.md`：目录树登记 `internal/rag`、`internal/artifact`（职责/禁止项，独立提交 scope=rule）。
- `docs/architecture-design.md` §3.2：标注 documents/chunks 由 0007 建表；§2.1 向量库一行补注"M5 落地为 BLOB + Go 检索，sqlite-vec 为规模演进项"。

---

## 4. E2E 验收清单（T10）

> 状态：✅ 已完成（2026-11-27）。带测试引用的已自动化覆盖；真实端点/GUI 验证为人工项。架构 §8 M5 标准："导入 PDF/MD 可问答并展示引用；三模型同屏比稿"——后端+前端全部落地。

**RAG 知识库**

- [ ] TXT/MD 导入 → 分块 → 嵌入 → ready，chunk_count 正确（`TestImportTextDocument`）
- [ ] PDF 导入提取文本（`TestImportPDFDocument`）；扫描件/空文本明确报错
- [ ] 分块纯函数：段落聚合/重叠/上限（`TestChunkerSplit`）
- [ ] 余弦：同向=1、正交=0、零向量不 panic（`TestCosineSimilarity`）
- [ ] 检索返回 topK 降序且含引用信息（`TestSearchReturnsCitations`）
- [ ] 未配置嵌入模型时导入明确报错并引导设置（`TestImportRequiresEmbedder`）
- [ ] 切换嵌入模型后旧文档标 stale、不参与检索（`TestStaleDocuments`）
- [ ] `knowledge_search` 在 standard 预设可用（`"*"` 白名单覆盖，无需改预设）
- [ ] 端到端：导入 MD → 提问 → 回答含 `[n]` → 引用芯片 → 抽屉展示命中块（人工确认）
- [ ] 删除文档级联清理 chunks

**多模型对比**

- [ ] 四路影子会话并发完成且不出现在会话列表（`TestCompareFanout`）
- [ ] 接力更新模型，拒绝跨会话接力及重复落库（`TestCompareAdopt`）
- [ ] 上限 4 路和入参校验（`TestCompareValidation`）
- [ ] 选中计划预设时保留计划语义且没有工具（`TestCompareUsesSelectedPlanWithoutTools`）
- [ ] 运行中的模型响应组取消（`TestCompareCancelStopsRunningModel`）
- [ ] 准备完成后先取消、再执行。后端返回 `cancelled`，界面显示已停止，模型调用数为零。重复执行、重复停止和晚到响应均保持该终态。
- [ ] 三模型同屏并排、耗时/token 可见、接力可继续对话（人工确认）

**Artifacts**

- [ ] `write_artifact` 创建 → `artifact_created` → 面板出现（`TestArtifactCreateFlow`）
- [ ] 更新生成新版本、版本可回切（`TestArtifactVersioning`）
- [ ] 删除会话级联删除产物（`TestArtifactCascade`）
- [ ] 面板编辑/预览/版本切换、HTML sandbox 预览（人工确认）

**用量报表**

- [ ] 价格命中时 cost_estimate 计算正确（`TestUsageCostEstimate`）
- [ ] 未命中价格 cost=0 且报表标注（`TestUsageCostUnknownModel`）
- [ ] 聚合口径：总量/按模型/按日/按会话（`TestUsageSummaryAggregation`）
- [ ] 接力前后及重复提交接力时，同一影子 Run 的 token 和费用只计一次。验收覆盖已有接力历史。
- [ ] 报表页渲染与价格编辑即时生效（人工确认）

---

## 5. 风险与注意点

| 风险 | 对策 |
|---|---|
| 暴力检索规模上升（>5 万 chunk 内存/延迟） | 阈值监控 + 文档注明演进路径（sqlite-vec 需驱动迁移专项，触及 storage 全量） |
| 嵌入模型切换导致维度不匹配 | `documents.embedding_model` + stale 机制，不匹配不检索、提示重新嵌入 |
| 嵌入 API 成本/限流 | 批量请求 + 指数退避；导入前展示预估块数；个人文档规模可控 |
| PDF 解析质量（扫描件无文本层） | 提取为空明确报错；不支持 OCR（M6+ 评估） |
| 影子会话堆积 | 归档不干扰列表；提供清理入口（删除影子会话级联消息） |
| 对比多路并发占模型配额 | 上限 4 路；每路独立 usage 记录，报表可按模型归因 |
| 产物 HTML 预览 XSS | `iframe[sandbox]` + srcDoc 隔离，不注入主文档；Markdown 经 dompurify（既有 `useMarkdown`） |
| 价格表过期失真 | 种子价标注"参考价"；用户可编辑；未配置明确标注"未配置价格" |
| 多代理并行文件冲突 | §6 包级切分 + 共享文件追加约定 |
| 迁移只追加 | 0007–0010 按子任务分号段，各任务只新增自己的迁移文件 |

---

## 6. 集成点与文件冲突预防（多代理并行切分）

### 6.1 与现有模块的集成点

| 现有模块 | 集成方式 | 改动方 |
|---|---|---|
| `tools.Registry` | 注册 `knowledge_search`、`write_artifact`（`registerBuiltinTools` 追加 entries） | T10 统一接线 |
| `eventbus` | artifact/rag 事件经 `chat:event` 主题发布；trajectory 订阅者自动落盘 | T3/T6（发布方） |
| `provider.Registry`/`secret` | 嵌入 client 复用 Provider 配置与 Keychain Key（`GetProviderKey`） | T2 |
| `agent.Engine` | **零改动**：对比复用 `engine.Run`（影子会话维度无互斥冲突）；RAG/Artifacts 不经引擎 | — |
| `trajectory.Recorder` | **零改动**：usage 事件→`usage_records` 既有链路；新事件类型自动落盘 | — |
| `storage.UsageRepo` | `Create` 增加价格估算 + `SumCostByRunIDs` | T8 |
| `events.StreamEvent` | 追加 3 个类型 + payload（§3.6 预分配文案） | T3/T6 分段落地 |
| 前端 `stores/conversation.ts`、`Composer.vue`、`AssistantMessage.vue` | 分别由 T5/T3 按约定追加分支（见 6.3） | T3/T5 |

### 6.2 包级切分（互不冲突的独占范围）

| 子任务 | 新增（独占） | 修改（共享，按 6.3 约定） |
|---|---|---|
| T2 RAG 后端 | `internal/rag/`、`internal/provider/embedder.go`、`internal/storage/document_repo.go`、`internal/storage/chunk_repo.go`、`migrations/0007_knowledge.sql` | — |
| T3 RAG 工具/服务/前端 | `internal/tools/builtin/knowledge_search.go`、`internal/services/rag_service.go`、`frontend/src/views/KnowledgeView.vue`、`frontend/src/stores/knowledge.ts` | `api/index.ts`（追加导出）、`router/index.ts`（追加路由）、`components/AssistantMessage.vue`（仅追加引用芯片分支）、`events/stream_event.go`（仅追加 rag 段） |
| T4 对比后端 | `internal/services/compare_service.go`、`migrations/0010_compare_group.sql` | `storage/models.go`（仅加 `CompareGroupID` 字段）、`storage/conversation_repo.go`（仅 T4，INSERT/SELECT 三处同步） |
| T5 对比前端 | `frontend/src/components/CompareResult.vue`、`frontend/src/stores/compare.ts` | `components/Composer.vue`（仅 T5：对比模式）、`views/ChatView.vue`（仅 T5：挂载对比列） |
| T6 Artifacts 后端 | `internal/artifact/`、`internal/tools/builtin/artifact_write.go`、`internal/storage/artifact_repo.go`、`internal/services/artifact_service.go`、`migrations/0008_artifacts.sql` | `events/stream_event.go`（仅追加 artifact 段） |
| T7 Artifacts 前端 | `frontend/src/components/ArtifactPanel.vue`、`frontend/src/stores/artifact.ts` | —（挂载点由 T10 统一做） |
| T8 用量后端 | `internal/storage/price_repo.go`、`internal/services/usage_service.go`、`migrations/0009_usage_prices.sql` | `storage/usage_repo.go`（仅 T8） |
| T9 用量前端 | `frontend/src/stores/usage.ts` | `views/SettingsView.vue`（仅 T9：追加报表 Tab）、`api/index.ts`（追加导出） |
| T10 集成 | — | `main.go`（服务/工具注册统一）、`layouts/MainLayout.vue`（知识库入口 + 产物面板挂载）、`.rule/package-structure.md`（登记新包，独立提交）、`docs/architecture-design.md`（§3.2 修订） |

### 6.3 共享文件修改约定

- **`internal/events/stream_event.go`**：契约冻结、只增不改。T3 与 T6 各自只追加自己负责的常量/payload 段（§3.6 文案照抄，不重排既有行）；合并冲突时保留双方新增行。
- **`main.go`**：所有服务注册与工具注册由 T10 统一接线；各任务提供构造函数签名与依赖清单，不提前改 main.go。
- **`frontend/src/api/index.ts` / `router/index.ts`**：只追加导出/路由条目，禁止重排或删除既有行。
- **`MainLayout.vue`**：侧边栏知识库入口与产物面板挂载均由 T10 统一实施；T3/T7 交付独立组件并约定 props（`KnowledgeView` 路由级自渲染；`ArtifactPanel` 经 props 收 `conversationId`）。
- **`AssistantMessage.vue`**：仅 T3 修改（追加引用芯片渲染分支）；T5 只读复用该组件，不改其内部。
- **`Composer.vue` / `ChatView.vue` / `SettingsView.vue`**：分别仅由 T5/T5/T9 修改，其他任务不触碰。
- **storage 结构体**：新模型（Document/Chunk/Artifact/ArtifactVersion/ModelPrice）一律定义在各自 repo 文件，禁止写入 `models.go`（`Conversation.CompareGroupID` 例外，仅 T4）。
- **迁移文件**：按号段独占（0007→T2、0008→T6、0009→T8、0010→T4），禁止修改已应用迁移（工程契约 §5.1）。
- **Git 提交**：原子提交、Conventional Commits（scope 用模块名）；`.rule/` 变更独立提交（scope=rule）；每个子任务合入前过 §9.1 检查（`go build ./...` + `go vet ./...` + `go test ./internal/...` + `npm run build`）。
