# walle 本地文档生成平台详细设计（统一 IR + 多渲染器）

2026-12-23 · 设计已确认（M-1/M-2/M0/M1-1/M1-2/M2/M3 已实施，M4 文档与构建已收口、真机待验证；Python 可选 ReportLab/python-pptx 后端已实现并通过 fake runner 与集成测试，真实 Python 模块与真机打开待验证；跨平台脚本暂缓） · 配套[架构设计](architecture-design.md)、[对话图片与附件](chat-attachments-design.md)、[能力预设与任务入口](preset-mode-optimization-design.md)、[M7 会话任务与续作](m7-work-items.md)、[验收记录](document-generation-acceptance.md)

> 本设计为文档生成领域与工具链的详细实施方案；M-1/M-2/M0/M1-1/M1-2/M2/M3 已按确认方案实施，M4 已完成文档同步与可执行构建检查，Windows 原生 EXE 的原 15 项真机验收尚未执行，Python 后端另增 2 项真实渲染验收。Python 可选后端已完成代码与测试，但本机未安装 `reportlab`/`pptx` 模块，真实渲染与本机 Office/PowerPoint 打开仍标记为未验证。所有强制与禁止事项以 `.rule/` 为唯一权威；设计与 `.rule/` 冲突时以 `.rule/` 为准，并先走规则修订流程（宪章 §7、工程契约 §11.2）。
> 本文引用的现有文件、函数与行号已在设计基线 `5bcc81f` 工作区逐一核对；M-1/M-2/M0/M1-1 实施基于 `f4f6eb2`。

## 1. 背景、目标与非目标

### 1.1 目标

让模型负责“内容与结构”，walle 负责“合法、稳定、可预览、可打开、可另存、可追溯的文档文件”：

1. 模型不直接面对第三方 Office 库，也不靠临时拼装 Python/Shell 脚本生成 Office 文件，而是通过统一内置工具 `document_render` 提交结构化文档中间表示（IR）。
2. 后端按格式分发到独立 Renderer：内生生支持 `docx`、`xlsx`、`md`、`html`、`txt`；`pdf` 优先通过 LibreOffice，缺少时可选 Python ReportLab；`pptx` 通过可选 Python `python-pptx` 生成。
3. 生成的文件完整接入 walle 已有的工作区与交付体系：
   - 出现在助手消息下方“本次生成的文件”卡片（`run_files` → `RunResultService` → `MessageOutputs.vue`）；
   - 点卡片能打开（Office/PDF 调系统默认程序，Markdown 走现有右侧预览），并支持“另存为”和“在文件夹中定位”；
   - 被 `TaskComplete` 交付证据与 Run 终态复核（SHA-256 钉版）及手动继续时的工作区内容漂移核对覆盖；
   - Markdown/HTML 可同步进入右侧产物面板做版本化管理与即时预览。
4. LibreOffice 与 Python 均为可选后端：未安装或执行失败只影响对应 PDF/PPTX 目标，不影响 DOCX/XLSX/MD/HTML/TXT 生成，也不影响主 Agent 启动与运行。
5. 遵守零 CGO 约束：`scripts/build.sh` 在 `CGO_ENABLED=0` 下交叉编译 `windows/amd64`、`darwin/amd64`、`darwin/arm64`、`linux/amd64`（非 Windows `-tags purego`）全部成功。

### 1.2 非目标（一期明确不做）

- **不做任意已有 Office 文件的无损编辑**：不做已有 DOCX/XLSX 的任意段落改写，不引入 UNO 桥接，不经 LibreOffice 重存用户原文件（避免样式漂移）。一期只支持“从 IR 生成新文件”和“以模板为底生成新文件”。
- **不支持宏与带宏模板**：拒绝 `.docm`、`.xlsm`、`.dotm`、`.xltm` 模板与目标格式，不读取、不执行 VBA。
- **不支持 `file_write` 式的 `oldText` 局部重放与文本行 diff 撤销**：二进制 OOXML/PDF 没有文本局部合并语义；`document_render` 提供版本/CAS 防误覆盖保护，不进入文本快照撤销白名单（见 §7.4、§7.6）。
- **不纳入“会话级完全访问”（工程契约 §10.2）**：`document_render` 走普通工作区审批与守卫，不改 §10.2 的六工具白名单。
- **不新增强制外部运行时依赖**：不要求用户安装 Python、Pandoc 或 Office 软件才能生成 DOCX/XLSX/MD/HTML/TXT。
- **不做扫描件 OCR、不做应用内 PDF 阅读器（一期）**：PDF 预览一期交给系统默认查看器。
- **文档生成功能本身数据库零迁移**：不新增表、不改列，复用现有存储；§14.7 已确认的主工作区目录身份修复作为独立前置改造另有迁移，不与文档生成功能混提。

## 2. 现状基线与代码级缺口核对

### 2.1 双轨产物与工作区文件体系

walle 现有两条交付轨道，文档生成必须同时理解并各归其位，不能另建第三套“文档登记表”：

| 维度 | 轨道 A：产物面板（`internal/artifact`） | 轨道 B：工作区文件（`run_files`） |
| --- | --- | --- |
| 内容形态 | 字符串 `Content`，白名单 `markdown / code / html / svg`（`internal/artifact/manager.go:18-24,147-154`） | 磁盘文件，字节类型不限 |
| 持久化 | `ArtifactRepo.Create`（v1）/ `UpdateContentForRun`（版本+1），append-only 版本表 | `RunResultRepo.AddFile`（按 `run_id+workspace_path+relative_path+source` upsert，`internal/storage/run_result_repo.go:141-166`） |
| Run 关联 | `Create`（当 `RunID != ""`）与 `UpdateContentForRun` 在**同一事务**内写 `run_artifacts`（`internal/storage/artifact_repo.go:70-74,115-119,127-134`） | `file_write.go:470-479` 在写成功后调 `recordFile` 写入 |
| 事件与版本 | `artifact_created` / `artifact_updated` 经 `eventbus` 发布；前端可回切历史版本 | `RunResultService.getRunOutputs`（`internal/services/run_result_service.go:374-433`）查询返回 `RunFileDTO`（含 `Source`、`DiffState`、`UndoState` 等） |
| 前端展示与预览 | `MessageOutputs` 显示产物卡片 → `workspaceStore.openArtifact` → `ArtifactsPanel.vue`（支持 Markdown 消毒渲染、HTML sandbox 预览） | `MessageOutputs` 显示文件卡片 → `open()` → `workspaceStore.openPrimaryFile` → `FileTreePanel.vue`（Markdown 默认预览；二进制提示不可文本预览） |

已核对的关键事实：

1. **前端已为二进制格式预留分类**：
   - `frontend/src/composables/messageOutputs.ts:41-52` 定义了 `pdf`、`doc`、`docx`、`xlsx`、`csv`、`ppt`、`pptx` 等扩展名的标签与图标（Word / Sheet / Slides / PDF 等）。
   - `isReviewFile()`（`messageOutputs.ts:92-96`）仅把 `!file.outsideWorkspace && file.source === 'file_write' && 非二进制扩展名` 的文件归入上方“文件变更/diff 审阅”列表；其余一律归入下方 `outputs` 交付卡片列表。
   - 这意味着：只要 `document_render` 写入的 `RunFile.Source` 为 `"document_render"`，它生成的**所有**文件（包括 `.md`）都会自然落入下方交付卡片列表，不会混进代码 diff 审阅区，也无需新增表字段。
2. **当前二进制文件卡片点击后是断的**：
   - `MessageOutputs.vue:120-126` 的 `open()` 对 `item.kind === 'file'` 一律调 `workspaceStore.openPrimaryFile(item.path)`。
   - `FileTreePanel.vue:425-430` 遇到二进制错误显示“该文件是二进制文件，无法进行文本预览”。
   - `MessageOutputs.vue:28-29` 的 `'无快照'` 只属于 `changes` 中的文本变更项；`document_render` 文件因 `source != 'file_write'` 不会进入该列表，因此实际不会显示该标签（§7.5.1 已用 SSR 测试锁定）。
   - `MessageOutputs.vue:64-67` 已示范了“主 `<button>` 之外在 `<li>` 内并列放置操作小按钮（如撤销）”的合法结构，新增“另存为/在文件夹中”次按钮可直接复用该布局，避免按钮嵌套。
3. **文件服务缺少单文件系统打开与另存接口**：
   - `internal/services/file_service_open.go:14-39` 的 `OpenWorkspaceTarget` 只支持对**工作区根**执行 `editor / explorer / terminal / git_bash`。
   - `file_service_asset.go:50-142` 的 `ReadFileAsset` 只服务图片（PNG/JPEG/GIF/WebP/BMP/SVG，≤20 MiB、≤2000 万像素），不服务 PDF/Office。
   - 前端 `@wailsio/runtime` 已导出 `Dialogs`，且 `Dialogs.SaveFile(options)`（参数 `Filename?: string` 等，返回 `Promise<string>`，取消时为空串）在当前安装版本中可用（`frontend/node_modules/@wailsio/runtime/types/dialogs.d.ts:35,140`）。
4. **Office 解析（读取侧）现状**：`internal/rag/parse.go:45-47` 目前明确不支持 `.docx/.doc`，附件首版也不解析 Office（`docs/chat-attachments-design.md:15`）。本方案聚焦**生成侧**；读取侧可作为后续独立增强复用 `docgen` 的 OOXML 包解析器，不在一期范围内强行耦合。

### 2.2 任务交付证据、撤销与操作结算的现状耦合点

这是本方案最需要精确处理的底层事实。当前代码把“工作区文件写入”与工具名 `"file_write"` 在多处绑定，若 `document_render` 只是简单写文件而不对齐，会出现五类故障：

- **故障 1（卡片不出现）**：不调用 `recordFile` → `run_files` 无记录 → 消息下方看不到生成的文件。
- **故障 2（`TaskComplete` 交付证据漏项）**：`internal/agent/task_completion.go:78` 的 `captureDelivery` 只从 `storage.LatestTaskWrites(facts.Operations)` 收集交付文件；而 `LatestTaskWrites`（`internal/storage/task_operation_repo.go:68-95`）写死 `if op.ToolName != "file_write" || op.Status != TaskOperationSucceeded { continue }`。漏项会导致交付文件不受终态版本复核保护。
- **故障 3（一次失败永久卡死 `TaskComplete`）**：`internal/workitem/operation_review.go:46-62` 中，处于 `TaskOperationFailed` 且未 `Superseded`/`AcceptedFailure`/未被 `RetryOf` 引用的操作：
  - 若是 `shell_exec`：标记 `HasKnownFailures = true` 并 `continue`（作为审计事实，不阻塞完成）；
  - 若是 `file_write`：进入写前拒绝替代/接受结算流程；
  - **若是其他任何工具名**：直接 `decision.Settled = false`、`decision.Blocker = "仍有未解决的操作，请核对结果，勿重复提交完成或重放操作"`！而 `taskCompletionBlocker`（`internal/storage/task_terminal_repo.go:183-187,247-263`）要求 `blocker == ""` 才算 `CompletionEvidenceReady`。
  - 更关键的是：解除该阻塞的两个显式结算入口**都只接受 `file_write`**：
    - `acceptFailedOperation`（`internal/storage/task_completion_repo.go:300,335,356`）写死 `tool_name='file_write'`（模型可接受写前拒绝）；
    - 显式同路径/跨路径纠正（`task_completion_repo.go:407`）要求 `rejected.ToolName == "file_write" && replacement.ToolName == "file_write"`；
    - `settleAutomaticSupersessions`（`task_operation_repo.go:486`、`task_completion_repo.go:534-537`）也只对 `file_write`/`shell_exec` 生效。
- **故障 4（误触发只支持 `file_write` 的拒绝裁决提示）**：`internal/tools/task_effect.go:359-367` 规定，当工具返回 `ErrToolRejected` error 且回执为 `notStarted` 时，包装为 `*OperationRejection`；随后 `internal/tools/guard.go:371-378` 会把它转成带 `rejectedOperationId` 的提示，**要求模型用 `correctedOperations` 或 `acceptedFailureOperationIds` 结算**（`guard.go:374`）。而模型若照此把 `document_render` 的操作 ID 传进 `acceptedFailureOperationIds`，会被 `task_completion_repo.go:300` 拒绝（“只能接受可证明未执行且不在写冲突范围内的 file_write 写前拒绝”），形成**无法自我解除的死锁**。
- **故障 5（新工具绕过未决 `file_write` 写冲突）**：`BeginOperation` 的冲突查询只在 `input.ToolName == "file_write"` 时执行（`task_operation_repo.go:213-286`）。若模型改用 `document_render(format=md, overwrite=true)` 覆盖同一路径，会绕过原冲突保护；原冲突仍阻塞完成，形成“内容已被覆盖但任务仍无法完成”。因此 §7.6 为 `document_render` 增加候选目标路径的未决冲突准入，绝不把“不创建冲突”误做成“忽略冲突”。

同时核对到的有利条件（可直接复用，无需改代码）：

- `internal/agent/task_workspace_reconcile.go:66-105`（手动继续时的工作区内容漂移核对）**并不限定 `file_write`**：它遍历所有 `Status == succeeded` 且回执含本地 `receipt.Path` + `receipt.SHA256` 的操作，按路径取最新 `ResultRevision`，用 `inspectTaskFile` 校验。只要 `document_render` 持久化了正确的相对回执与 SHA-256，内容漂移核对就自动覆盖它；`target_path` 有助于规范化与审计，但该 reconcile 路径直接读 receipt，不以 `target_path` 非空为前提。
- `inspectTaskFile`（`internal/agent/task_workspace_reconcile.go:167-219`）逐级 `Lstat` 拒绝父目录符号链接、检查 `Mode().IsRegular()`、比对文件句柄身份并流式计算哈希，对二进制文件完全适用。
- `captureDelivery` 和 `validateCompletionFiles`（`internal/storage/task_completion_repo.go:203-226`）是 `LatestTaskWrites` 仅有的两个生产调用方（已全局检索确认），且 `validateCompletionFiles` 要求 `proofs` 与 `LatestTaskWrites` 一一对应（`matched != len(proofs)` 即拒绝，`task_completion_repo.go:223`）。因此把 `document_render` 纳入 `LatestTaskWrites` 后，交付采集与交付校验两端自动一致；**若漏改，两端会一致地省略文档，不会单靠数量匹配报错**，所以必须用“文件证据包含文档路径与哈希”的 E2E 断言防止静默漏项。
- `BeginOperation` 在 `internal/storage/task_operation_repo.go:319-328` 自动用 `soleInProgressItem` 为操作填充 `WorkItemID`（唯一进行中工作项），因此 `document_render` 不需要自己传 `WorkItemID` 也能满足 `declaredTarget`（`task_completion.go:54-75`）对工作项归属的要求。
- `AddFile`（`run_result_repo.go:151-154`）仅当 `Source == "file_write"` 且满足文本快照条件时置 `UndoState = "available"`，其他来源天然 `UndoState = ""`，前端不会显示撤销按钮；但 upsert 的 `ON CONFLICT ... DO UPDATE ... WHERE excluded.diff_state <> ''`（`run_result_repo.go:157-159`）要求重复写同一路径时 `DiffState` 不能是空串——传 `"excluded"` 即可正常更新（与 `file_write.go:450` 对不可 diff 文件的 `gitdiff.FilePatch{State: "excluded"}` 惯例一致）。

### 2.3 文本快照与 `WriteHistory` 的限制（为何二进制不硬套快照）

- `RunResultRepo.SaveOriginal` 与 `readOriginal` 对快照文件有 **512 KiB 上限**（`internal/storage/file_snapshot.go:48` `info.Size() > 512<<10` 即拒绝）。
- `gitdiff.WriteHistory.CaptureWrite`（`internal/gitdiff/history.go:211-226`）在内容含 NUL 或非 UTF-8 时直接把基线标为 `reason = "binary"`（不可用），并用 `sha256.Sum256([]byte(before))` 比较文本基线；若把二进制路径混入 `rc.Writes`（与 `file_write` 共享的文本基线表），还会污染后续文本写入的基线判定。
- 因此本方案明确：`document_render` **不调用** `rc.Writes.CaptureWrite`、**不写** `conflict_version`、**不占用**文本撤销快照；改用独立的**字节级 SHA-256 CAS（Compare-And-Swap）预检与提交时复核**防止误覆盖（见 §7.4），卡片如实显示“已生成”，不承诺“撤销本轮”。

## 3. 总体架构与分层归属

### 3.1 架构图

```text
用户请求
   ↓
模型（依据工具 jsonschema_description + 按需 load_skill("document-authoring")）
   ↓ 调用 document_render(path, format, title?, template?, document?, workbook?, overwrite?, fallbackFormat?, previewInPanel?)
GuardedTool（internal/tools/guard.go，所有模式统一守卫链）
   ├─ 完全访问模式在工具装配阶段按 access.scope.ToolNames 白名单过滤（document_render 不在列表，不会进入守卫；幻觉调用走 unknown handler且不撤销 grant）
   ├─ 工作区范围校验 g.validate + ValidateFileWriteTarget（扩展覆盖 document_render）
   ├─ Entry.ValidateInput 纯校验（IR 结构/引用/模板存在/素材路径/扩展名一致/PDF 后端可用性，无副作用）
   │     └─ 不通过 → reject() 返回 [工具调用已拒绝] 文本给模型，BeginOperation 根本不执行（零未结算行）
   ├─ PreToolHook（完全访问下阻断执行型 Hook）
   ├─ 二次工作区校验
   ├─ 审批（RiskMedium；balanced/strict 需审批，支持会话内记忆；PermAuto 放行）
   └─ invokeJournaledTool（EffectReported：写 conversation_task_operations；target_path 在 FinishOperation 阶段由 evidence.Path 写入，同键三次失败熔断）
         ↓
document_render 工具实现（internal/tools/builtin/document_render.go，薄壳，无跨工具状态）
   ├─ 调 docgen.Engine.Render(ctx, req, assets) 生成内存字节 + 自验 Report（纯计算，不写工作区目标）
   ├─ 调共享字节 CAS 提交器写工作区目标（CAS 预检 + 临时文件 fsync + 链接/替换 + 结果指纹核验，防外部并发改动）
   │     ├─ 成功 → 算落盘 SHA-256 → ReportToolEffect(Succeeded, EffectEvidence{Path, SHA256}) → recordFile(AddFile, Source="document_render")
   │     └─ 失败 → 按可证明性上报 NotStarted / Failed（返回可读文本 + nil error，模型自纠）
   └─ 可选：md/html 同步到 artifact.Manager（Create/UpdateForRun，同事务写 run_artifacts；失败仅记 warning，不翻转文件成功事实）

docgen 领域包（internal/docgen，纯领域与渲染，不 import tools/services/agent/storage）
   ├─ IR 解析与严格校验（DocumentIR / WorkbookIR，聚合中文路径错误）
   ├─ Renderer Registry：docx / xlsx / md / html / txt（纯 Go，CGO_ENABLED=0）
   ├─ 自验 Inspect：包部件/关系闭合/XML well-formed/工作簿回读/占位符残留扫描
   └─ PDF Converter Registry（可选后端：LibreOffice；二期/增强可加 Edge headless）
         └─ 经注入的 CommandRunner 执行（由 internal/app 用 tools.NewManagedCommand 实现，保证受管进程树与超时）
```

### 3.2 新增包与包结构登记（契约 §3.1、package-structure.md §5）

- **包名选择**：`internal/docgen`。
  - 不用 `internal/document` 的原因：仓库已有知识库文档概念 `storage.DocumentRepo`（`internal/storage/document_repo.go`）与 `rag` 文档导入解析（`internal/rag/document.go`），同名 `document` 极易混淆“RAG 知识库文档解析”与“文档排版生成”。
  - 命名合规：全小写、无下划线，符合工程契约 §3.2。
- **为什么落在独立领域包而非现有包**：
  - `artifact` 职责明确为“markdown/code/html/svg 字符串产物的版本化存储”，禁止执行产物内容；把 OOXML/PDF 渲染和外部子进程塞进去会污染它的边界。
  - `rag` 负责文档导入解析与向量检索（“读入侧”），与“生成排版文件（产出侧）”方向相反。
  - `tools/builtin` 只允许放单个工具的 `InvokableTool` 薄实现且禁止跨工具共享状态（`package-structure.md` §3）；渲染规则、模板、Registry、校验器属于领域逻辑，必须下沉到领域包。
  - 因此符合 `package-structure.md` §5“确认现有包无法承载”的新增包条件。

**实施第 0 步必须独立修改 `.rule/package-structure.md`**（规则文件独立提交，scope `rule`，见工程契约 §11.2）：

1. 在 §2 标准目录树 `└── artifact:` 行之后加入：
   ```text
       ├── docgen/                  # 文档生成领域：DocumentIR/WorkbookIR 校验、模板、多格式渲染器与可选 PDF 转换后端
   ```
   （注意保持原有树形缩进对齐风格；`artifact` 行本身按目录排列微调分支符号为 `├`，仅动相邻线符，不重排无关行。）
2. 在 §3 包职责与禁止表中 `artifact` 行之后加入：

   | 包 | 职责 | 禁止 |
   |---|---|---|
   | `docgen` | DocumentIR / WorkbookIR 解析校验、模板与样式主题、DOCX/XLSX/MD/HTML/TXT 渲染、PDF 转换后端调度、渲染结果自验 | 直接 SQL、直接发布事件、直接写工作区目标文件、import `services`/`agent`/`tools`/`storage`/`artifact`/`eventbus`、自行联网下载素材、执行宏或模型拼接的 Shell |

3. 同步在 `.rule/contract-index.md` B 段关键词索引追加一行（与 `package-structure.md` 同一 `rule` 提交）：
   `- 文档生成 / docgen / document_render / DocumentIR / WorkbookIR / Renderer Registry / PDF 转换 / LibreOffice（可选）`

**依赖方向合规性论证**：

- `docgen` 只依赖 Go 标准库、`github.com/xuri/excelize/v2`（XLSX）、已有的 `golang.org/x/image`（图表 ASCII 字形/绘图）与已有的 `github.com/ledongthuc/pdf`（PDF 页数自验）。**不 import `tools`、`services`、`agent`、`storage`、`eventbus`**。
- 所有需要触达外部世界的动作通过接口注入，由 `internal/app` 或 `tools/builtin` 层适配：
  - 工作区文件读取（图片、CSV、用户模板）：由 `tools/builtin` 的适配器用 `tools.OpenFileToolPath` 以 `os.Root` 句柄只读打开后提供给 `docgen`；
  - 外部命令执行（LibreOffice）：由 `internal/app` 注入 `CommandRunner` 实现，内部调用 `tools.NewManagedCommand`（与 `plugin/executor.go:123` 同一受管进程树机制），确保超时可整树回收、不绕过守卫与输出限制；
  - 产物面板同步：由 `tools/builtin` 调 `artifact.Manager.Create` / `UpdateForRun` 完成，`docgen` 本身不持有 `artifact.Manager` 或 `*sql.DB`（保持领域纯净与可单测性，产物同步属于工具交付编排而非排版逻辑）。

### 3.3 `docgen` 核心公开接口（Go 定义草案）

以下类型均放 `internal/docgen`，导出类型与函数按契约 §3.4 写中文职责注释（解释“为什么”）：

```go
// Package docgen 提供本地文档生成领域能力：结构化文档模型校验、多格式渲染与可选 PDF 转换。
// 渲染器只产出字节与自验报告，不直接写工作区目标文件，以保证目标落盘与交付证据由工具守卫层统一原子完成。
package docgen

// Format 是受支持的输出格式标识。
type Format string

const (
    FormatDOCX     Format = "docx"
    FormatXLSX     Format = "xlsx"
    FormatPDF      Format = "pdf"
    FormatMarkdown Format = "md"
    FormatHTML     Format = "html"
    FormatTXT      Format = "txt"
)

// RenderRequest 是一次渲染的纯领域输入；Path 的最终解析与授权由工具层完成。
type RenderRequest struct {
    Format         Format          // 目标格式（已经过工具层白名单校验）
    Title          string          // 文档元数据与产物面板标题覆盖项；为空时取 IR meta.title 或由工具层从文件名推导；不自动插入正文标题段
    Template       string          // 内置模板名；用户模板路径由工具层解析后经 TemplateBytes 传入
    TemplateBytes  []byte          // 可选用户模板原始字节（由工具层用 os.Root 只读句柄读取并校验大小）
    RawDocument    json.RawMessage // DocumentIR 原文（docx/md/html/txt/pdf 使用）
    RawWorkbook    json.RawMessage // WorkbookIR 原文（xlsx 使用）
    FallbackFormat Format          // 仅 FormatPDF 时允许的诚实降级目标（仅 FormatDOCX），空表示不降级
}

// Asset 是渲染所需的只读二进制素材；Path 为相对工作区路径，Bytes 已由工具层安全读取并校验类型与大小。
type Asset struct {
    Path        string // 规范化正斜杠相对路径
    Bytes       []byte
    ContentType string // 已按魔数核验的 MIME（如 image/png、image/jpeg、text/csv）
}

// Issue 是一条可定位的校验或渲染警告；Path 使用 JSON 风格路径（如 document.blocks[3].rows[0]）方便模型修正。
type Issue struct {
    Path    string `json:"path"`
    Code    string `json:"code"`    // 机器可读类别：invalid_type / missing_field / unknown_ref / too_large / unsupported / placeholder_leftover ...
    Message string `json:"message"` // 中文可执行修正建议（不含宿主绝对路径）
}

// Report 是渲染后自验报告，随工具结果返回模型，避免模型盲目宣称排版完美。
type Report struct {
    RequestedFormat string         `json:"requestedFormat"`
    ActualFormat    string         `json:"actualFormat"`
    Renderer        string         `json:"renderer"`           // 如 builtin-docx / builtin-xlsx / libreoffice-pdf
    Degraded        bool           `json:"degraded"`           // 是否发生了 fallbackFormat 降级
    Stats           map[string]int `json:"stats"`              // paragraphs / tables / images / sheets / rows / blocks 等确定性计数
    Warnings        []Issue        `json:"warnings,omitempty"` // 非致命问题（如模板中仍有未识别的 {{...}} 占位、降级说明）
    BackendUsed     string         `json:"backendUsed,omitempty"` // PDF 转换后端标识（libreoffice），非 PDF 为空
}

// Output 是单次渲染成功的产物；Files 至少包含目标文件本身，图表等可附带建议同时交付的辅助 PNG。
type Output struct {
    Bytes         []byte
    Format        Format // 实际产出的格式（降级时与 RequestedFormat 不同）
    ExtraFiles    map[string][]byte // 可选附加产物预留；一期 chart 只内嵌 PNG + 数据表，不额外交付文件，默认 nil
    Report        Report
    PreviewText   string // 仅 md/html 格式填充对应文本内容（md 为 Markdown 原文、html 为完整 HTML 字符串），供工具层按需同步产物面板；其余格式为空
    ArtifactType  string // 同步产物面板时的类型（markdown / html），其余格式为空
}

// CommandRunner 是受管子进程执行抽象；生产环境由 app 装配层用 tools.NewManagedCommand 实现。
type CommandRunner interface {
    Run(ctx context.Context, name string, args []string, workDir string, timeout time.Duration) (stdout string, stderr string, exitCode int, err error)
}

// PDFBackend 是可选 PDF 转换后端；新增后端只实现该接口并登记到 Engine，不改动 IR 与工具入参。
type PDFBackend interface {
    ID() string
    Available(ctx context.Context) bool
    // SupportsInput 报告该后端能否把指定中间格式转换为 PDF（如 LibreOffice 一期支持 FormatDOCX；未来 Edge 后端支持 FormatHTML）。
    SupportsInput(format Format) bool
    // Convert 将 srcPath（位于隔离临时目录中的输入文件）转换到 outDir（隔离输出目录）并返回生成的 PDF 完整临时路径。
    // 实现必须使用独立临时 UserInstallation profile、受管进程树并在调用结束后不污染用户工作区。
    Convert(ctx context.Context, srcPath, outDir string) (string, error)
}

// Config 是 Engine 的不可变配置，构造后不再修改，Engine 并发安全。
type Config struct {
    LibreOfficePath string      // 可选自定义 LibreOffice 可执行文件路径（来自设置 docgen.libreoffice_path）；空则自动探测
    Runner          CommandRunner // 生产环境由 app 注入基于 tools.NewManagedCommand 的实现；一期格式除 pdf 外不调用 Runner（Runner 为 nil 时 format=pdf 视同无可用后端）
    // PDFBackends 可选注入：nil（默认）时 NewEngine 自动装配 [NewLibreOfficeBackend(cfg.LibreOfficePath, cfg.Runner)]；
    // 非 nil（包括空切片 []PDFBackend{}）时严格使用给定列表——单测传空切片即可精确测试“无 PDF 后端”行为，传 fake 后端即可测试转换失败与降级而不依赖宿主机装没装 LibreOffice。
    PDFBackends []PDFBackend
}

// NewEngine 构造领域门面；不启动任何子进程、不访问网络、不检查工作区。
func NewEngine(cfg Config) *Engine

// Engine 是文档生成领域门面：持有格式校验器、内置模板注册表、渲染器与 PDF 后端列表；并发安全、无可变请求级状态。
type Engine struct { /* 内部持有不可变配置、模板表、PDFBackend 列表、runner */ }

// ValidateInput 只做无副作用的纯输入校验（供工具准入前 Entry.ValidateInput 与工具内部双重调用）。
// 模型可修正错误返回 *ValidationError（聚合 Issues）；后端环境不满足且未允许降级返回 ErrBackendUnavailable。
func (e *Engine) ValidateInput(ctx context.Context, req RenderRequest) error

// AssetRefs 是从已通过纯校验的 RenderRequest 中提取的外部素材相对路径清单（docgen 不自行访问文件系统，由工具层经 OpenFileToolPath 读取后回传）。
type AssetRefs struct {
    TemplatePath string   // 非内置主题的 .docx 模板工作区相对路径（正斜杠）；无则空
    ImagePaths   []string // IR 内 image 块的 path 去重列表（正斜杠相对路径）
    CSVPaths     []string // WorkbookIR 中 sheet.csvPath 去重列表（正斜杠相对路径）
}

// RequiredAssets 在通过 ValidateInput 后提取需要的素材路径；纯函数、不读磁盘。
func (e *Engine) RequiredAssets(req RenderRequest) (AssetRefs, error)

// Render 在内存（及系统临时目录）中完成渲染与自验，不触碰用户工作区目标路径。
// 在解析任何素材或启动 PDF 转换前，先完整校验全部 assets 的魔数/结构/上限；失败时不产生目标写入，也不启动外部进程。
// assets 必须覆盖 req 引用的全部 AssetRefs 路径（Path 字段用正斜杠相对路径匹配）；缺失返回 *ValidationError，绝不自行读工作区文件。
func (e *Engine) Render(ctx context.Context, req RenderRequest, assets []Asset) (*Output, error)
```

**错误约定（契约 §4.1、§4.2、§5.7）**：

- 哨兵错误（在 `internal/docgen` 导出，因跨包由 `tools/builtin` 判断分类；命名符合 Go 导出惯例，包内私有哨兵用 `errXxx`）：
  - `ErrValidation`：IR 结构/字段/引用/模板/素材引用校验失败（配 `ValidationError{Issues []Issue}`，支持 `errors.Is(err, ErrValidation)` 与 `errors.As`）。
  - `ErrBackendUnavailable`：目标格式所需可选后端不可用（如 `format=pdf` 无 LibreOffice 且未设 `fallbackFormat`）。**如果允许在 `ValidateInput` 阶段判定，则优先在准入前返回，连 `task_operations` 行都不产生**。
  - `ErrTemplateInvalid`：模板 ZIP 损坏、ZIP Slip 条目、宏类型、超出大小/解压上限或非支持的 OOXML 包。
  - `ErrRenderFailed`：排版/编码内部失败（通常包装底层原因，属未预期错误）。
  - `ErrPDFBackendTimeout` / `ErrPDFConvertFailed`：PDF 子进程转换超时与转换退出码非零/产物非 PDF 失败。超时使用 `*PDFBackendTimeoutError{Cause error}`：实现 `Unwrap() error` 保留 `context.DeadlineExceeded`/`cmd.Run` 底层链，并实现 `Is(target error) bool { return target == ErrPDFBackendTimeout }` 与 `NonFatalTimeout() bool { return true }`。`internal/tools.fatalToolError` 在通用 `context.DeadlineExceeded` 判断**之前**识别 `interface{ NonFatalTimeout() bool }`，仅对实现该标记的领域超时免除“整轮 Run 致命”；其他 DeadlineExceeded 行为不变。这样既满足契约 §4.1/§4.3 保留错误链，又不把单次 PDF 转换超时误升级为整轮 Run 失败。
- 所有错误包装用 `fmt.Errorf("...: %w", err)` 保留链；工具层对返回给模型的文本只呈现脱敏后的 `Issues` 或固定类别文案，绝不把 `err.Error()` 中可能含有的宿主机绝对路径、LibreOffice 路径或临时目录路径直接抛给模型或写入 `run_events`。

## 4. 统一文档中间表示（IR）与模型交互契约

### 4.1 工具入参 Schema 策略：顶层扁平 + 内部强类型校验 + 按需技能

**决策**：`document_render` 入参通过 `utils.InferTool`（契约 §2.1 强制）生成 JSON Schema，其中 `document` 与 `workbook` 字段声明为 `json.RawMessage`。已核实当前 `eino-contrib/jsonschema` 对 `RawMessage` **不设置 `type: object`**，可能生成未约束的 schema 片段；因此不能假设模型侧会自动进行 Object 校验。具体 IR 结构、枚举、字段互斥与跨块引用由 `docgen.ValidateInput` 严格强类型校验，字段 description 明确要求传 JSON 对象。

**为什么不把几十个 Block 子类型全展开成 JSON Schema `oneOf`**：

1. **Token 成本**：`standard`、`ptc` 等预设 `tools: ["*"]` 会在每次模型请求携带全部工具 schema。若把表格合并单元格、图表、列表、行内样式等几十种变体全展开为 `oneOf`，工具 schema 会膨胀到数千 token，每次请求重复付费。
2. **报错质量**：大 `oneOf` 匹配失败时，Eino/模型侧拿到的往往是“不匹配任何一个子 schema”的笼统错误，模型要反复盲试。而 Go 代码自定义校验可以一次返回**聚合、带精确 JSON 路径**的问题列表，例如：
   ```text
   文档内容有 3 处需要修正：
   1. document.blocks[2].type: 不支持的块类型 "barchart"（可选：heading/paragraph/list/table/image/chart/code/quote/page_break/toc）
   2. document.blocks[4].rows[1]: 表格列数（3）与表头列数（4）不一致；请补齐该行的 1 个单元格或调整 header
   3. document.blocks[6].path: 图片路径 "assets/logo.png" 不在工作区内或文件不存在，请先用工作区相对路径提供图片
   ```
   模型一次调用就能修完所有错误，而不是一次撞一条。
3. **模型怎么学会 IR 语法**：三条互补渠道——
   - 工具 `description` 与字段 `jsonschema_description`：写清最小可运行示例要点（`schemaVersion: 1`、块类型列表、`document` 与 `workbook` 的互斥规则、与 `format` 的对应关系）；
   - 新增**内置技能 `document-authoring`**（`internal/skills/builtin/document-authoring/SKILL.md`）：`internal/skills/skills.go:19` 使用 `//go:embed all:builtin` 自动打包，无需改技能加载器。系统提示只注入技能索引摘要（名称+一句话 description，见 `skills.Summary`），模型在要写文档时调 `load_skill("document-authoring")` 按需加载完整的 IR 字段表、模板说明、Excel 公式与 CSV 外置数据示例、常见排版配方；
   - 校验错误的自描述反馈：上面的 `Issue.Path` + `Issue.Message` 本身就是即时纠偏教材。

### 4.2 DocumentIR（用于 `docx` / `pdf` / `html` / `md` / `txt`）

顶层结构：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `schemaVersion` | int | 是 | 固定 `1`；其他版本返回明确不支持错误，便于未来演进（二期升 `2` 时可双栈解析） |
| `meta` | object | 否 | `title`（string）、`author`（string）、`subject`（string）、`keywords`（string[]）、`date`（string，`YYYY-MM-DD`） |
| `page` | object | 否 | 页面与全局排版偏好（见下表）；用户模板自带的 `sectPr` 优先级高于 `page` 的冲突项（见 §5.1） |
| `blocks` | Block[] | 是 | 文档正文块数组；允许为空数组 `[]`（生成空正文模板）但建议非空；长度上限见 §4.5 |

`page` 字段：

| 字段 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `size` | string | `A4` | `A4` 或 `Letter`（OOXML `w:pgSz` 分别映射 11906×16838 与 12240×15840 twips） |
| `orientation` | string | `portrait` | `portrait` / `landscape` |
| `marginsCm` | object | `{top:2.54,bottom:2.54,left:3.18,right:3.18}` | 四边页边距（cm），范围 0.5–10 |
| `header` | string | 空 | 页眉纯文本；支持 `{page}` 占位符替换为 `PAGE` 域 |
| `footer` | string | 空 | 页脚纯文本；支持 `{page}` 与 `{pages}` 占位符替换为 `PAGE` / `NUMPAGES` 域（例如 `"第 {page} 页 / 共 {pages} 页"`） |
| `pageNumbers` | bool | false | 为 true 且 `footer` 为空时，默认页脚居中输出 `第 {page} 页 / 共 {pages} 页` |
| `toc` | bool | false | 为 true 时在正文块之前插入目录域（`TOC \o "1-3" \h \z \u`）与提示文字“目录将在打开文档时更新”；与显式 `{type:"toc"}` 块同时出现属于重复配置，`ValidateInput` 拒绝并提示二选一 |

Block 采用**扁平判别结构**（一个 struct 承载各类型共有/特有可选字段，Go 内反序列化后按 `Type` 校验必填子集并拒绝无关字段的明显混用）：

| 字段 | 类型 | 适用块 `type` | 说明 |
| --- | --- | --- | --- |
| `type` | string | 全部 | `heading` / `paragraph` / `list` / `table` / `image` / `chart` / `code` / `quote` / `page_break` / `toc` |
| `style` | string | `paragraph`/`heading`/`quote`/`table` | 可选命名样式提示：`normal`（默认）、`subtitle`、`caption`（图注/表注，居中灰色小字）、`callout`（浅底纹提示段）；heading 不使用 `style` 而用 `level` |
| `level` | int | `heading` / `list` | heading：1–6（建议 1–3 以保证目录与导航整洁）；list：缩进层级 0–2（默认 0） |
| `text` | string | `heading`/`paragraph`/`quote`/`code` | 快捷纯文本写法；与 `runs` **二选一**（同时提供时报错，避免二义） |
| `runs` | InlineRun[] | `heading`/`paragraph`/`quote` | 富文本片段数组（见 InlineRun 表）；与 `text` 二选一 |
| `ordered` | bool | `list` | true 为有序列表（1. 2. 3.），false/缺省为无序列表（•） |
| `items` | ListItem[] | `list` | 列表项：`{"text": "...", "runs": [...]?, "level": 0?, "ordered": false?}`；为简化模型书写，允许简写为字符串数组 `["第一项", "第二项"]`（自定义 `UnmarshalJSON` 兼容纯字符串与对象两种形态）；连续同 `ordered` 且连续 `level` 的块由渲染器合并为一个列表序列（共用 `numId` 实现连续编号） |
| `header` | string[] | `table` | 表头单元格文本数组（必填且非空，长度 1–30） |
| `rows` | TableCell[][] | `table` | 数据行；每行长度必须等于 `len(header)`；`TableCell` 支持字符串简写 `"文本"` 或对象 `{"text":"...","align":"left\|center\|right","bold":true}`（`UnmarshalJSON` 兼容） |
| `widths` | number[] | `table` | 可选列宽权重数组（长度等于列数，如 `[2,1,1]`），渲染器归一化到可用页宽；缺省等宽 |
| `align` | string | `paragraph`/`heading`/`image` | `left`（默认）/`center`/`right`/`justify`（仅 paragraph 支持 justify） |
| `path` | string | `image` | 工作区相对图片路径（`.png`/`.jpg`/`.jpeg`；SVG 先由调用方转 PNG，一期 DOCX 内嵌只接受 PNG/JPEG） |
| `widthCm` | number | `image` | 可选图片显示宽度（cm），范围 1–20；缺省按图片像素 96 DPI 换算并不超过正文可用宽度，高度按原比例等比缩放 |
| `caption` | string | `image`/`table`/`chart` | 可选题注（作为 `caption` 样式段落输出在图下方/表上方） |
| `chart` | object | `chart` | 内嵌数据图表定义（见 §6.3 图表策略） |
| `language` | string | `code` | 可选语言标签（仅作为题注/样式元信息，一期 DOCX 不做语法高亮或只做关键字加粗，避免过度承诺） |

InlineRun 字段：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `text` | string | 文本内容（必填） |
| `bold` / `italic` / `underline` / `strike` | bool | 可选样式开关 |
| `code` | bool | true 时使用等宽字体（Consolas / Menlo / monospace）与浅灰底纹 |
| `color` | string | 可选六位十六进制颜色（如 `"C00000"`，带不带 `#` 均可，校验正则 `^#?[0-9A-Fa-f]{6}$`） |
| `link` | string | 可选超链接 URL，**仅允许 `http://`、`https://` 或 `mailto:`**（scheme 小写化后判断；拒绝 `file:`、`javascript:`、`data:` 等其他 scheme） |

DocumentIR JSON 示例（周报片段）：

```json
{
  "schemaVersion": 1,
  "meta": { "title": "walle 项目周报", "author": "研发组", "date": "2026-12-23" },
  "page": { "size": "A4", "pageNumbers": true, "toc": false },
  "blocks": [
    { "type": "heading", "level": 1, "text": "一、本周进展" },
    { "type": "paragraph", "runs": [
      { "text": "本周完成", "bold": true },
      { "text": "文档生成链路联调，整体进度符合预期。" }
    ] },
    { "type": "list", "ordered": true, "items": [
      "完成 DocumentIR 校验器",
      { "text": "完成 XLSX 流式导出", "level": 0 }
    ] },
    { "type": "table", "header": ["模块", "状态", "负责人"], "widths": [2, 1, 1], "rows": [
      ["docgen 内核", "已完成", "Jin"],
      ["PDF 转换", { "text": "进行中", "bold": true, "align": "center" }, "Jin"]
    ], "caption": "表 1：模块进度" }
  ]
}
```

### 4.3 WorkbookIR（仅用于 `xlsx`）

**与 DocumentIR 完全分开顶层字段**：`format="xlsx"` 时必须传 `workbook` 且不得传 `document`；`format` 为文档类格式时反之。`Engine.ValidateInput` 会严格检查这组互斥关系。

顶层结构：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `schemaVersion` | int | 是 | 固定 `1` |
| `sheets` | Sheet[] | 是 | 至少 1 个 sheet，最多 50 个；sheet 名非空、长度 ≤ 31、不得包含 `\ / ? * [ ] :`、不得重名（大小写不敏感） |

Sheet 字段：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 是 | 工作表名（如 `"汇总"`、`"明细"`） |
| `columns` | Column[] | 是 | 列定义数组，至少 1 列、最多 100 列；`Column`：`{"title":"列名","width":18,"format":"text\|int\|float\|currency\|percent\|date","formula":"..."?}`。`width` 范围 6–80（缺省 16） |
| `rows` | Value[][] | 条件必填 | 内联数据行；每行长度必须等于 `len(columns)`。`Value` 支持 string / number / bool / null（null 写空单元格） |
| `csvPath` | string | 条件必填 | 外置数据引用：工作区内 CSV 文件相对路径（与 `rows` **二选一**）。数据量大时模型只需先用 `file_write` 写 CSV 或引用已有 CSV，不必把几千行数据塞进工具参数 |
| `hasHeader` | bool | 否 | 仅 `csvPath` 模式有效，默认 true：为 true 时跳过 CSV 第一行（视为 CSV 自带表头），为 false 时从第一行起全部作为数据行；**无论哪种模式，写入 Excel 的表头文字一律取 `columns[i].title`**（这样 CSV 的英文表头 `name,amount` 也能映射到中文表头 `姓名,金额`） |
| `startRow` | int | 否 | 数据起始行（Excel 1-based），默认 `2`（第 1 行为表头）；表头固定写在 `startRow - 1`，取值范围 2–100 |
| `freezeHeader` | bool | 否 | 默认 true：冻结表头行（`YSplit = startRow - 1`，一期只冻结行、不冻结列） |
| `autoFilter` | bool | 否 | 默认 true：对表头到最后一行数据区域开启自动筛选 |
| `formula` 安全 | — | — | 见下方“公式与防注入规则” |

`format` 缺省为 `text`。数值格式只控制解释与显示：`int` 对应 int64，`float`/`currency` 对应有限 float64，`percent` 使用比例值（`0.125` 显示为 `12.50%`），`date` 接受 `YYYY-MM-DD` 并转换为 Excel 日期序列/`time.Time` 后套日期样式（不是仅把字符串标成日期样式）。CSV 数值字段只接受裸数字（无千分位、币种符号或 `%`），日期只接受 `YYYY-MM-DD`；解析失败报行号与列名。**Excel 数值只有 15 位有效数字**：超过 15 位有效数字的 JSON number 在准入时拒绝并提示“编号请写为字符串”；字符串始终走 `SetCellStr`，可精确保留长 ID。所有单元格文本 ≤ 32,767 个 UTF-16 单元，公式 ≤ 8,192 个 UTF-16 单元，超限明确拒绝而非截断。

公式与防注入规则（关键安全与数据正确性设计）：

1. **公式只允许来自两个显式入口（一期均仅限非 CSV 的内联 `rows`）**：
   - `columns[i].formula`（列级公式模板）：对每行数据生效，模板中的 `{row}` 会被替换为实际 Excel 行号（例如 `"=B{row}*C{row}"`）。当某列定义了 `formula` 时，其 `rows` 中对应位置的值**必须为 `null`**（显式占位），`ValidateInput` 检查非 null 时报错提示“公式列请将数据位置写为 null”。
   - 单元格显式公式对象：`{"formula": "=SUM(B2:B10)"}`（`Value` 解析兼容该对象形态，仅限非 CSV 的内联 `rows`）。
   - **`csvPath` 模式一期只接受纯数据**：若 `columns` 中任一列定义 `formula`，`ValidateInput` 直接拒绝并提示“CSV 模式暂不支持公式列；请先在 CSV 中准备好计算结果，或把数据放入内联 rows 后使用公式”。这样最大 200,000 行 CSV 始终走有界流式写入，不会因公式列被迫降级为非流式而绕过 §4.5 的内联单元格上限。
2. **普通字符串绝不当公式执行**：任何普通 string（包括 CSV 读出的单元格文本）即使以 `=`、`+`、`-`、`@` 开头，也**必须作为纯字符串写入**。渲染器按类型显式调用 `SetCellStr` / `SetCellInt64` / `SetCellFloat` / `SetCellBool` / `SetCellFormula`，不依赖自动判型。注：已核实 excelize v2.11.1 的 `SetCellValue` 对 string 实际调用 `SetCellStr`，并不会自动建公式；保留显式 API 是为了跨版本行为稳定、语义清晰与 CSV 注入防御，不再把“该库当前会自动建公式”作为理由。
3. **显式公式安全边界**：公式长度 ≤ 8,192 UTF-16 单元；IR 允许单个前导 `=`，渲染器规范化时剥离后再写 OpenXML `<f>`（Excel 公式文本通常不带 `=`）。公式 tokenizer 跳过字符串字面量后，只允许算术/比较/连接运算符、单元格/区域/本地 sheet 引用、数字/字符串/布尔常量，以及白名单函数：`SUM, AVERAGE, MIN, MAX, COUNT, COUNTA, COUNTBLANK, PRODUCT, MEDIAN, LARGE, SMALL, ROUND, ROUNDUP, ROUNDDOWN, ABS, INT, MOD, POWER, SQRT, IF, IFS, AND, OR, NOT, IFERROR, ISBLANK, ISNUMBER, ISTEXT, ISERROR, TRUE, FALSE, CONCATENATE, TEXTJOIN, LEFT, RIGHT, MID, LEN, TRIM, UPPER, LOWER, SUBSTITUTE, REPLACE, FIND, SEARCH, VALUE, TEXT, DATE, YEAR, MONTH, DAY, HOUR, MINUTE, SECOND, TODAY, NOW, DATEVALUE, TIMEVALUE, EOMONTH, EDATE, SUMIF, SUMIFS, COUNTIF, COUNTIFS, AVERAGEIF, AVERAGEIFS, MAXIFS, MINIFS`。拒绝 `WEBSERVICE`、`HYPERLINK`、`IMAGE`、`RTD`、`CALL`、`REGISTER.ID`、`INDIRECT`、`OFFSET`、`CELL`、`INFO`、`GET.CELL`、DDE/宏函数，以及任何 `[`/`]` 外部工作簿/结构化引用；本地 `Sheet1!A1` 引用允许。未识别函数一律 fail closed，避免“显式公式”成为网络/数据外发通道。
4. **数字精度**：`workbook` JSON 用 `json.Decoder.UseNumber()` 解码。数值超过 15 位有效数字（如 `9007199254740993`）拒绝并提示改为字符串；15 位以内整数用 `SetCellInt64`，有限 float 用 `SetCellFloat`。长编号字符串用 `SetCellStr`，测试回读必须完全相等；不得用 `RawCellValue` 证明 Excel 数值精度。
5. **公式不预计算缓存值**：`excelize` 只写公式表达式不计算结果，渲染完成后设置 `SetCalcProps`（`CalcMode="auto"`、`FullCalcOnLoad=true`），使 Excel/WPS 打开时立即全量重算。
   - 对模型的提示：若需要**带计算结果**的 PDF，必须走 LibreOffice PDF 转换（LibreOffice 加载时会计算公式）；
   - 若未安装 LibreOffice 走降级输出 `docx`，没有公式概念，模型若把含 `formula` 的 workbook 用于文档类降级——**降级只允许在 `docx` 与文档 IR 之间发生**（`format=pdf` 只接受 `document` 不接受 `workbook`，`fallbackFormat=docx` 也基于同一 `document`），因此不会出现 workbook 降级成 docx 的跨模型问题。Excel 导出 PDF 若后续需要，可在二期以 `sourceXlsxPath`（把工作区已有 `.xlsx` 用 LibreOffice 转 PDF）支持，一期不做。

WorkbookIR JSON 示例：

```json
{
  "schemaVersion": 1,
  "sheets": [
    {
      "name": "销售明细",
      "columns": [
        { "title": "月份", "width": 12 },
        { "title": "收入", "format": "currency", "width": 14 },
        { "title": "成本", "format": "currency", "width": 14 },
        { "title": "毛利", "format": "currency", "width": 14, "formula": "=B{row}-C{row}" }
      ],
      "rows": [
        ["2026-10", 120000, 78000, null],
        ["2026-11", 135000, 82000, null],
        ["2026-12", 158000, 91000, null]
      ]
    },
    {
      "name": "大区流水",
      "columns": [
        { "title": "大区" }, { "title": "客户" }, { "title": "金额", "format": "currency" }
      ],
      "csvPath": "data/sales.csv",
      "hasHeader": true
    }
  ]
}
```

### 4.4 校验规则与失败分类

准入校验由工具层 `DocumentRenderValidator` 串联完成：先校验工具独有的 `path`/`format` 参数，再调用 `docgen.Engine.ValidateInput` 校验 `RenderRequest`（该结构**不含 Path，也不持有工作区**），最后做工具层的素材轻量存在性检查。`Engine.ValidateInput` 本身只做无副作用的纯领域校验；任何阶段发现错误都不产生外部副作用：

0. **工具层参数形态**：`format` 在支持集合内；`path` 扩展名（小写）与 `format` 匹配（`md` 允许 `.md`/`.markdown`；`html` 允许 `.html`/`.htm`）；`path` 满足 `filepath.IsLocal`、非绝对路径、长度与路径段限制；非 PDF 格式不得传 `fallbackFormat`。这些规则属于 `documentRenderInput`，不能放进 `Engine.ValidateInput`，因为 `RenderRequest` 没有目标路径字段。
1. **领域请求形态（`Engine.ValidateInput`）**：`document` 与 `workbook` 按格式二选一且非空；`fallbackFormat` 仅 PDF 允许且只接受 `docx`；内置/用户模板参数与格式的组合合法（用户模板路径的语法在领域层校验，文件可达性由工具层检查）。
2. **JSON 解码与大小**：`json.Decoder` 开启 `DisallowUnknownFields`（拼错字段名立即给出可修正错误，不静默忽略），限制单值类型并拒绝尾随多余 JSON（保证一个参数只有一个完整对象）；`workbook` 用 `UseNumber()`；内联 `document`/`workbook` 各自 ≤ 256 KiB。
3. **结构与业务规则**：IR 各字段类型、枚举、数值范围、字符串长度、`meta.date` 严格为合法的 `YYYY-MM-DD` 日历日期、`rows` 行列一致性、sheet 名合法唯一、`runs`/`text` 二选一、超链接协议白名单、图片 `widthCm` 范围、`page.toc` 与显式 `toc` 块互斥。
4. **工具层模板与素材可达性（准入前轻量只读预检，与 §7.3 执行前完整字节校验配合）**：
   - `template` 非空时：要么在内置模板白名单中，要么满足工作区相对路径格式（不含 `..` 逃逸、非 Windows 盘符绝对路径），由工具层通过 `OpenFileToolPath` 拿到 `target.Root`/`target.Relative` 后逐级 `root.Lstat` 拒符号链接、检查普通文件存在且大小 ≤ 20 MiB；同时校验扩展名为 `.docx`（仅 docx 格式可用 `.docx` 模板；xlsx 一期不支持用户模板文件，`template` 在 xlsx 下只接受内置主题名 `""` / `"default"` / `"compact"`，传工作区路径明确报不支持）；
   - IR 引用的所有图片 `path` 与 `csvPath`：**一期仅允许主工作区相对路径**（`filepath.IsAbs` 一律拒绝，因此 `OpenFileToolPath` 只解析主根、不涉及附加根；工具内仍断言 `!target.IsAdditionalRoot()` 做防御），经 `OpenFileToolPath` + `target.Root.Lstat`（逐级拒 symlink）检查存在、为普通文件、大小符合 §4.5。**准入前 `ValidateInput` 只做上述存在性/类型/大小轻检，不整读文件字节、不解码图片像素、不解压模板 ZIP**；模板 ZIP 结构/宏检查、图片魔数与 `image.DecodeConfig` 像素预检 + 完整 `image.Decode` 损坏校验、CSV 列数/行数检查统一在工具内第 2–3 步对**读入内存的字节快照**执行（写目标文件之前），若失败目标完全未动，按 §7.3 走 `ReportToolNotStarted` + `(可读原因, nil)`（不阻塞后续 `TaskComplete`，§7.6 已保证）。
   - **PDF 后端可用性**：`format=pdf` 在 `ValidateInput` 阶段检查 `engine` 是否有 `Available(ctx) && SupportsInput(FormatDOCX)` 的后端（除非指定了 `fallbackFormat="docx"`），无后端且未允许降级时在准入前直接返回 `ErrBackendUnavailable`（中文可读说明），不登记 `task_operations`。注意 `Available` 必须轻量且无副作用：仅检查解析到的可执行文件路径存在且为普通文件（解析顺序见 §6.5.1，`PATH` 查找结果可缓存，设置项或安装目录变更时失效），**绝不在 `Available` 里同步运行 `soffice --version` 子进程**（避免在审批前守卫里阻塞数秒并留下子进程句柄问题）。

**关于 TOCTOU（校验与执行之间文件变化）**：`ValidateInput` 是准入前轻量预检（只查存在性、类型与大小）；审批通过后工具真正执行时会把图片、CSV、模板字节**一次性读入内存快照**（读入时复核 `os.SameFile` 句柄身份、普通文件、大小上限），对这份快照做完整内容校验并交给 `docgen.Render` 渲染，`Render` 过程中不再二次打开素材路径。这样保证“内容校验的字节”与“实际渲染进文档的字节”是同一份快照；落盘前只对**目标路径**做最终 CAS 检查（目标路径是否被外部修改）。

### 4.5 资源与尺寸上限

所有上限同时写在 `ValidateInput` 与工具执行读取处（双重防线）：

| 项目 | 上限 | 超限处理 |
| --- | --- | --- |
| 内联 `document` / `workbook` JSON 长度 | 256 KiB（UTF-8 字节） | 准入前拒绝，提示精简内容或把表格数据放入工作区 CSV 后用 `csvPath` |
| `blocks` 数量 | 2,000 个 | 准入前拒绝 |
| 单个表格 `rows` 行数 | 2,000 行（内联）；总单元格 ≤ 50,000 | 准入前拒绝，提示大数据量表格改用 `xlsx` |
| `WorkbookIR` 内联单元格总数 | 100,000 个 | 准入前拒绝，引导 `csvPath` |
| `csvPath` 单文件大小 / 单文件行数 | 20 MiB / 200,000 数据行（内存快照 + `encoding/csv` 逐行解析，不累积二维数组） | **不截断**——超限明确报错 |
| 工作簿 CSV 总预算 | 所有 CSV 字节合计 ≤ 64 MiB、数据行合计 ≤ 1,000,000、单元格合计 ≤ 5,000,000 | 渲染前遍历全部快照计数，超限拒绝；防止 50 个 sheet 各自未超限但合计 OOM |
| 单个用户模板文件大小 | 20 MiB | 准入前拒绝 |
| 用户模板解压后总字节 / 单条目上限 | 解压总字节 ≤ 80 MiB、单 entry ≤ 20 MiB、entry 数 ≤ 2,000；拒绝重复 entry 名 | 拒绝模板并报 `ErrTemplateInvalid` |
| 单张图片大小 / 像素数 | 10 MiB / 2,000 万像素（`DecodeConfig` 预检 + 完整 `image.Decode`） | **拒绝**缺图/损坏，错误文案给明确原因 |
| 全部图片预算 | 数量 ≤ 40、压缩字节合计 ≤ 40 MiB、解码像素合计 ≤ 200,000,000 | 超限拒绝；逐张完整解码后立即释放，不累积像素 |
| 单元格文本 / 公式长度 | 32,767 / 8,192 个 UTF-16 单元 | 写入前拒绝，禁止 `SetCellStr` 静默截断 |
| 输出文件大小（单次交付） | 150 MiB | 渲染后超过则视为失败，不落盘目标路径 |
| 文档表格列数 | 30 列（超过在 A4 页面上完全不可读） | 准入前拒绝，建议横向页面或改用 XLSX |

## 5. 模板与素材体系

### 5.1 DOCX 模板与内置主题策略

**核心决策：内置模板用 Go 代码构造最小 OOXML 基包 + 主题样式表，不把二进制 `.docx` 作为 blob 提交进 git。**

- **理由**：Go 构造器生成的基包是代码，可读、可 review、可单测断言 XML 节点，不产生不可 diff 的二进制文件；主题差异（字体、字号、行距、表头色、标题色、页眉线）本质是 `word/styles.xml` 与 `word/document.xml` 样式引用参数，用 Go struct 定义 `Theme` 即可派生出多套主题，不需要为每个主题存一份 `.docx`。
- **内置主题白名单**（对应工具 `template` 参数值）：
  - `"default"`（默认，空串等价）：A4、正文 10.5pt（五号，符合中文公文/商务习惯）、行距 1.35、标题深蓝灰、表格浅灰表头与细边框；
  - `"report-cn"`：中文正式报告风（标题黑体感/思源黑体回退、正文宋体系 eastAsia 字体名 `"宋体"` 或 `"SimSun"` 由 Word 本机解析，行距 1.5、首行缩进 2 字符可选样式 `bodyIndent`、页脚居中页码）；
  - `"compact"`：紧凑文档（9.5pt、单倍偏紧行距、小页边距，适合宽表格报告）。
  - 注意：字体只写**字体名称**（如 `微软雅黑`、`等线`、`宋体`、`Calibri`）写入 OOXML `w:rFonts`，由用户本机 Word/WPS 查找本机已安装字体渲染；**绝不**在 DOCX 里内嵌商业字体文件。同时设置 `w:eastAsia` 属性保证中文走中文字体、西文走西文字体。
- **用户 `.docx` 模板处理流程**（当 `template` 为工作区相对 `.docx` 路径时）：
  1. 工具层用 `tools.OpenFileToolPath` 打开只读句柄，校验为普通文件、大小 ≤ 20 MiB，读入字节切片后关闭句柄（避免渲染期间持锁妨碍后续替换）。
  2. `docgen` 在内存中打开 ZIP 做安全预检（见 §9「ZIP Slip」与「ZIP Bomb」行），拒绝含 `vbaProject.bin` 的包。
  3. **保留部件采用“种子集合 + 内部关系传递闭包”，不是固定文件名单**：
     - 种子集合：`[Content_Types].xml`、`_rels/.rels`、`word/document.xml`（改写正文）、`word/styles.xml`、`word/theme/*`、`word/fontTable.xml`、`word/numbering.xml`、`word/settings.xml`、`word/webSettings.xml`、`word/header*.xml`、`word/footer*.xml`、`docProps/*` 及它们各自的 `_rels`。
     - 从每个保留 part 的 relationships 出发，递归解析 `TargetMode="Internal"` 目标，复制全部可达 part，**包括 `word/media/*`、`word/footnotes.xml`、`word/endnotes.xml`、`word/comments.xml`、`customXml/*`、glossary 等模板固定内容依赖**。关系目标按源 part 目录解析为包内路径，必须存在且通过 §9 的包路径校验；缺失即 `ErrTemplateInvalid`，不允许悬空关系。`[Content_Types].xml` 必须为闭包内所有 part 保留/补齐 Default 或 Override，新增生成 part 同样补 ContentType，重复声明合并而非重复添加。
     - `document.xml.rels` 中 header/footer/styles/numbering/settings 等既有关系 ID 原样保留，`sectPr` 的 `r:id` 继续有效；新增图片/超链接关系时，在**各自 part 的 rels** 内从现有最大 `rId` 数字 +1 分配，绝不覆盖模板 ID。
     - 闭包扫描所有 part：出现 `vbaProject.bin`、`activeX/`、`oleObject`、`customUI/`、可执行 `.bin` 或 `macroEnabled` 内容类型即拒绝；不支持且可能自动执行/取外部内容的 `altChunk`、外部 OLE 等也拒绝。
     - **所有保留 `.rels` 的外部关系统一 fail-closed**：除 `relationships/hyperlink` 外，任何 `TargetMode="External"` 都拒绝（覆盖 header/footer/settings/footnotes 等，不再只查 `document.xml.rels`）。唯一特例是 `settings.xml` 的 `attachedTemplate`：按下方规则剥离节点与对应关系并记 warning。
     - 扫描所有保留 XML 的 `w:instrText`/`w:fldSimple` 域代码，拒绝 `INCLUDEPICTURE`、`INCLUDETEXT`、`INCLUDEFILE`、`INSERTFILE`、`LINK`、`DDEAUTO`、`DDE` 等可读取本地文件/联网的域；`settings.xml` 含 `w:mailMerge` 或 `w:saveThroughXslt` 也拒绝。允许 `PAGE`、`NUMPAGES`、`TOC`、`DATE` 等普通域。
     - **`word/settings.xml` 最小安全剥离**：含 `<w:attachedTemplate ...>` 时，用 `xml.Decoder` token 流过滤该节点及子树、保持其余 token 顺序写回，并剔除 `settings.xml.rels` 对应关系，追加 `Report.Warnings{Path:"template", Code:"template_attached_template_stripped", Message:"已移除模板的外部附加模板引用"}`；不含该节点时原样复制字节。
     - **样式 ID 继承与防悬空**：IR 引用 `Normal`、`Heading1`–`Heading6`、`Quote`、`Caption`、`CodeBlock`、`ListParagraph`、`Hyperlink`、`TableGrid`。模板同名定义优先沿用；缺失定义追加最小内置样式，位置在 `styles.xml` 的既有 `w:style` 之后、`w:extLst` 之前。`numbering.xml` 合并时，新 `w:abstractNum` 必须插在首个既有 `w:num` 之前，新 `w:num` 追加在既有 `w:num` 之后、`w:numIdMacAtCleanup`/`w:extLst` 之前，不能简单追加到根节点尾部。
  4. **正文生成规则**：
     - 解析 `word/document.xml` 的 `<w:body>`；
     - 若 `<w:body>` 直接子段落中**拼接该段落全部 `<w:t>` 后精确等于** `{{walle:body}}` 的占位段落恰好一个：删除该段落，把生成正文块插入到该位置；其余正文固定内容保留。若标记跨 run，仍按拼接文本识别；若出现多个标记或标记出现在表格/文本盒等非直接子段落位置，返回 `ErrTemplateInvalid`，不猜测插入点。
     - 若不存在 `{{walle:body}}` 占位段落：**把模板原有 `w:body` 内所有非 `w:sectPr` 子元素视为“模板说明文字”不复制**（避免把用户模板里的示例占位文章混进新文档——这一点非常重要！如果保留模板全部正文，用户拿一份《劳动合同模板.docx》当样式模板，生成的新周报里会混进一整篇劳动合同正文。因此规则定为：**无 `{{walle:body}}` 占位符时，只取模板的样式/页眉页脚/sectPr 等外壳，正文全部由 IR 生成；有 `{{walle:body}}` 占位符 → 保留占位符之外的模板固定内容 + 在占位符处插入 IR 正文**。一期不支持 `{{walle:keep}}` 或其他自定义保留标记；模板作者需要保留封面/免责声明等固定内容时，必须放置 `{{walle:body}}` 并把它放在这些固定段落之后。
     - 保留原 `<w:sectPr>`（页尺寸/页边距/页眉页脚引用）；若 IR 显式指定了 `page` 字段且模板无自定义页眉页脚引用，则合并页面尺寸/边距设置，否则以模板 `sectPr` 为准并在 `Report.Warnings` 中提示“页面尺寸/边距沿用模板设置”。
     - 标量占位符替换（`{{title}}`、`{{author}}`、`{{date}}`、`{{subject}}`）：仅对保留区域的段落执行——先拼接段落内所有 `<w:t>` 文本查找占位符，命中后在段落级合并替换文本（首个 `<w:t>` 放替换后完整文本，其余清空，保留首个 run 的 `<w:rPr>` 格式），避免 Word 把占位符拆在多个 run 里导致替换漏网。
     - 渲染完成后做**全文占位符残留扫描**：若保留区域或新插入内容中仍残留 `{{[a-zA-Z0-9_:-]+}}` 形态文本（`{{walle:...}}` 以外的未识别自定义占位符），写入 `Report.Warnings`（`code: "placeholder_leftover"`，附占位符名，不含正文上下文敏感信息或仅截断占位符名本身），并在工具返回文本中提醒模型“模板包含未提供的占位符 XXX，请确认是否需要补充内容重新生成”。**不阻断交付**，但绝不静默装作模板已完美填充。
  5. 输出打包时使用可重现 ZIP 写法（条目按名称排序、固定时间戳为 `1980-01-01`、Deflate 压缩），使相同输入产出字节级一致，方便缓存与测试断言哈希稳定性（注意 `docProps/core.xml` 的 `dcterms:created/modified` 若写入则固定用 IR `meta.date` 或固定基准时间而非 `time.Now()`，保证同 IR 字节可重现！）。

### 5.2 素材读取安全规则（反审批绕过）

工程契约 §10.1 要求“文件和命令必须经过工作区范围校验”“禁止绕过审批链”。因此：

1. **禁止 `docgen` 自行发起网络请求**：IR 中 `image.path` 和 `csvPath` 只接受工作区相对路径（`filepath.IsLocal` 且非绝对路径）。若模型传了 `https://...` 图片 URL，`ValidateInput` 直接拒绝并提示：“不支持直接嵌入网络图片 URL；请先将图片下载保存到工作区（如通过用户确认的方式获取文件），再使用相对路径引用”。这样任何外部资源获取都显式经过已有的 `web_fetch` 工具审批与审计链，文档渲染器绝不成为隐蔽的下载器。
2. **宿主绝对路径与附加只读根**：
   - 普通模式：`image.path` / `csvPath` / 用户模板 `template` 只接受工作区相对路径；若是绝对路径，`ValidateInput` 拒绝并提示改用相对工作区路径（不给 `document_render` 引入宿主路径读取面，哪怕聊天模式下 `file_read` 支持附加根路径——文档素材统一从主工作区相对路径取，最干净、也保证可重现）。后续如确有附加根素材需求，再单独评审 `rootId` 参数。
   - 读取时一律通过 `tools.OpenFileToolPath` 拿到 `*os.Root` 与 `Relative` 后用 `root.Open` 打开，并做 `lstat` 逐级符号链接拒绝（复用 `file_service_asset.go:145` `lstatRegularFileAsset` 的逐级拒绝模式）与 `os.SameFile` 句柄身份复核，防 Junction/符号链接穿透。
3. **图片内容核验**：读取字节后检查文件头魔数（PNG `\x89PNG\r\n\x1a\n`、JPEG `\xff\xd8\xff`），用 `image.DecodeConfig` 解析宽高并限制像素 ≤ 2000 万；随后逐张执行一次完整 `image.Decode` 验证 CRC/数据完整性（每次只保留一张解码图，验完立即释放，不累积全部像素），防止仅头部可解析的截断/损坏图片进入 OOXML。确认格式为 PNG/JPEG 且与声明一致，防止把含恶意 XML/HTML 的文件伪装成图片塞进 OOXML 包（DOCX 里的恶意媒体或外部关系是常见攻击面）。

## 6. 渲染器与转换后端详细设计

**统一取消纪律**：`Engine.Render(ctx, ...)` 的所有长循环（block 渲染、表格行/单元格、CSV record、ZIP entry、图片逐张解码、XLSX 回读、打包）每 ≤64 个块/行或每个 entry 检查一次 `ctx.Err()`，取消时立即返回该错误；提交器在最终落位前再次检查。不能只让 PDF 子进程可取消，而让大 DOCX/XLSX 的 CPU 渲染无法停止。

### 6.1 Markdown 与 TXT Renderer

- **Markdown**（`docgen` 内置，纯 `strings.Builder`）：
  - `heading` → `#` 重复 `level` 次 + 空格 + 文本（文本中的换行替换为空格，避免标题断行破坏结构）；
  - **原始 HTML 免疫**：所有非代码文本（标题、段落、列表、表格、题注、链接文字）在写入 Markdown 前转义 `&`、`<`、`>`，防止模型文本中的 `<script>`/`<img onerror=...>` 在 Markdown 预览器中被当作活跃 HTML；围栏代码块保持字面文本，不进行 HTML 转义。
  - `paragraph`/`quote` → 行内样式转 Markdown 标记（`**粗体**`、`*斜体*`、`~~删除~~`、反引号代码含反引号转义、`[text](url)` 链接 URL 做括号转义）；`quote` 每行加 `> `；
  - `list` → 按 `level` 缩进（每级 2 空格）+ `1.` 或 `-`；**编号固定写 `1.` 还是递增数字**：写递增序号（1. 2. 3.）对纯文本阅读更友好，同层级连续有序列表由渲染器内部计数器维护；
  - `table` → GFM 管道表格（表头分隔行 `| --- |`；单元格内的 `|` 转义为 `\|`、换行替换为 `<br>`）；
  - `image` → `![caption](<path>)`（路径含空格用尖括号包裹）+ 图注行；`code` → 围栏代码块（围栏长度取内容中最长连续反引号串 + 1，最少 3，防代码内含 ``` 提前闭合）；
  - `toc` → 遍历 blocks 中 1–3 级标题生成锚点列表；`page_break` → 输出 `\n\n---\n\n` 分隔线；`chart` → 一期在 Markdown 中输出题注与对应数据表格（因为数据本来就在 IR `chart` 里，转 Markdown 表比引用临时 PNG 更可读、更自包含）。
  - 结果同时放入 `Output.Bytes` 与 `Output.PreviewText`，`ArtifactType = "markdown"`。
- **TXT**（`docgen` 内置）：纯文本降级渲染——表格按列宽对齐（中文按 rune 宽度近似 2 处理，用 `utf8.RuneCountInString` 加宽估算即可，不引第三方 runewidth 依赖）或用 ` | ` 分隔（简单优先：用 ` | ` 分隔 + 表头下划线分隔行）；去掉所有 Markdown 标记符，只保留干净可读文本；`image`/`chart` 输出 `[图片：caption]` 占位说明。`ArtifactType = ""`（产物面板无 txt 类型，不同步产物）。

### 6.2 HTML Renderer

- 输出**完整自包含 HTML5 文档**（`<!DOCTYPE html>` + `<meta charset="utf-8">` + `<title>` 转义标题 + 内嵌 `<style>`）：
  - 内嵌 CSS 走简洁商务报告排版：正文最大宽度 860px 居中、中文字体栈（`"Segoe UI","Microsoft YaHei","PingFang SC","Noto Sans CJK SC",sans-serif`）、表格全宽细边框 + 表头浅底纹、`blockquote` 左侧色条、`pre` 横向滚动与浅灰底、`@media print` 下隐藏屏幕边距并避免表格行跨页断裂（`tr { break-inside: avoid }`）。
  - 图片嵌入为 `data:image/png;base64,...` / `data:image/jpeg;base64,...`（已核验魔数），保证单个 `.html` 文件拷走也能正常显示。
  - 图表渲染为内联 `<svg>`（见 §6.3 图表策略）或表格 + SVG 柱线图，纯矢量清晰。
- **XSS 免疫**：IR 没有“原始 HTML”块类型，所有文本节点一律经标准库 `html.EscapeString` 转义；`<a href>` 仅放行 `https://`/`http://`/`mailto:` 且 URL 属性转义；`<svg>` 由后端代码生成（不拼入模型原始字符串），不输出 `<script>`、不输出 `on*` 事件属性。因此 `ArtifactsPanel` 的 HTML sandbox 预览与文件预览都天然安全。
- 结果放入 `Output.Bytes` 与 `Output.PreviewText`（完整 HTML 字符串供同步产物面板），`ArtifactType = "html"`。

### 6.3 DOCX Renderer（纯 Go 原生 OOXML，不引商业/AGPL 库）

> **序列化实现规范（防止 Word “文件损坏需修复”的根因防线）**：所有**由 walle 生成**的 OOXML XML part（`document.xml`、`styles.xml`、`numbering.xml`、rels、content types 等）**一律使用声明了精确 `xml:` struct tag 的 Go struct 经 `encoding/xml.Marshal` 输出**，靠 struct 字段声明顺序天然保证 `rPr`/`pPr`/`tcPr`/`tblPr`/`sectPr` 子元素的 ECMA-376 顺序，**禁止用 `fmt.Sprintf`、字符串加法或 `bytes.Buffer` 手拼任何生成的 OOXML 子树**。文本内容交给 `encoding/xml` 自动转义（并先经统一的控制字符清洗函数过滤 `\x00-\x08\x0B\x0C\x0E-\x1F`）。用户模板的未修改 part 原样复制；必须修改的 `document.xml`/`settings.xml` 只用 `xml.Decoder` token 流过滤/插入并经 `xml.Encoder.EncodeToken` 原序写回，**不重新排列模板节点，也不走字符串拼接**。

**选型理由（约束契约 §1.1 复用确认）**：

- `go.mod` 当前无任何 OOXML 写入库。
- Go 生态中 `unidoc/unioffice`（原 `gooxml`）功能较全，但许可证为 **AGPLv3 / 商业双授权**，直接引入闭源桌面分发存在合规风险，排除。
- 从零开源小库多聚焦简单文本模板替换，难以稳定支持表格、图片、多级列表、页眉页脚域。
- OOXML 本质是 ZIP + XML，用 Go 标准库 `archive/zip` + `encoding/xml` 自主生成可精确控制每一颗 XML 节点，完全纯 Go、零 CGO，跨四目标编译无障碍，且样式稳定性由基包与主题 `styles.xml` 保证。

**包部件清单**：

无用户模板（从内置基包构造）时至少写入：

| ZIP 路径 | 作用与关键内容 |
| --- | --- |
| `[Content_Types].xml` | Default 扩展映射（`rels`→`application/vnd.openxmlformats-package.relationships+xml`、`xml`→`application/xml`、`png`→`image/png`、`jpeg`/`jpg`→`image/jpeg`）+ Override 各 `word/*.xml` 与 `docProps/*.xml` 的 ContentType；**若用户模板已含某 Default/Override 不重复添加** |
| `_rels/.rels` | 指向 `word/document.xml`（officeDocument）、`docProps/core.xml`、`docProps/app.xml` 的包级关系 |
| `docProps/core.xml` | 标题、作者、主题、关键词；`dcterms:created`/`modified` 用固定时间（IR `meta.date` 解析为 UTC 零点，缺省用固定基准时间，保证字节可重现） |
| `docProps/app.xml` | Application 固定 `"walle docgen"`，其余最小字段 |
| `word/document.xml` | 正文 `<w:body>`：生成的 `<w:p>` / `<w:tbl>` 序列 + 末尾 `<w:sectPr>`（含 `<w:headerReference>`/`<w:footerReference>`（如有页眉页脚）、`<w:pgSz>`、`<w:pgMar>`） |
| `word/styles.xml` | `docDefaults`（西文 `Calibri` + `w:eastAsia` 中文字体、默认字号半磅值 `w:sz`）、`Normal`、`Heading1`–`Heading6`（含 `w:outlineLvl` 0–5、`w:keepNext` 标题与下段同页防止孤行标题）、`Quote`、`Caption`、`CodeBlock`、`ListParagraph`、`Hyperlink` 字符样式、`TableGrid` 表格样式；全部 `w:styleId` 固定英文 ID 避免中文 ID 兼容差异 |
| `word/settings.xml` | 按 CT_Settings schema 顺序输出 `<w:zoom w:percent="100"/>` → `<w:defaultTabStop w:val="420"/>` → `<w:updateFields w:val="true"/>`（`DefaultTabStop` 必须早于 `UpdateFieldsOnOpen`）。`updateFields` 只在模板域代码安全扫描通过后启用，避免自动更新危险域 |
| `word/fontTable.xml` | 声明主题引用的字体名称（可选但建议写，Word/WPS 兼容性更好） |
| `word/numbering.xml` | 列表编号定义（见下） |
| `word/_rels/document.xml.rels` | `styles.xml`、`numbering.xml`、`settings.xml`、`header1.xml`、`footer1.xml`、超链接外部关系（`Type=".../hyperlink"`、`TargetMode="External"`）、图片关系（`Type=".../image"`、`Target="media/imageN.png"`，无 `TargetMode`） |
| `word/header1.xml` / `word/footer1.xml` | 页眉页脚段落与 `PAGE` / `NUMPAGES` 域（`<w:fldSimple w:instr=" PAGE ">` 或 `begin/instrText/end` 复杂域——统一用 `fldSimple` 简洁且 Word/WPS 均支持，`updateFields` 会刷新）；页脚加顶部细边框线可选 |
| `word/media/image1.png` … | 图片原始字节（文件名按序号唯一分配 `imageN` + 实际核验扩展名 `png`/`jpeg`） |

**核心排版映射规则**：

1. **XML 序列化纪律**：沿用本节开头的 struct tag / token 流规范，不存在“为性能改回字符串拼接”的例外。所有 XML 使用 `encoding/xml` 的 `Marshal` / `EncodeToken`；用户文本与属性值由 XML 编码器统一转义，并在进入编码器前剔除 XML 1.0 非法控制字符 `\x00-\x08\x0B\x0C\x0E-\x1F`。文本含首尾空格时 `<w:t>` 必须带 `xml:space="preserve"`，否则 Word 会吃掉首尾空格。块级元素生成单元测试覆盖特殊字符（`&<>"'`、emoji、中文、控制字符）。
2. **单位换算**：
   - 字号：Word 用半磅（`w:sz w:val="21"` 代表 10.5pt），`sz = round(pt * 2)`；
   - 页宽与缩进：`1 cm = 567 twips`（精确 `360000/635 ≈ 566.93`），`1 pt = 20 twips`；可用正文宽 = 页宽 twips − 左右边距 twips；
   - 图片尺寸：OOXML 绘图用 EMU，`1 cm = 360000 EMU`，`1 px (96 DPI) = 9525 EMU`；`widthCm` 指定时 `cx = round(widthCm * 360000)`、`cy = round(cx * imgH / imgW)`，若 `cx` 超过正文可用宽（cm）则按可用宽封顶并等比缩小 `cy`。
3. **段落与行内 run**：
   - `heading`：`<w:pStyle w:val="HeadingN"/>`，`outlineLvl` 已在样式里定义（不逐段重复写 `outlineLvl`）；`runs` 非空时优先用 `runs` 否则把 `text` 包成单个 run（块内 `align` 非空时写 `<w:jc>`）。
   - 行内 `rPr` 按固定顺序输出（`rStyle`（如有）→ `rFonts` → `b` → `i` → `strike` → `color` → `sz`/`szCs` → `highlight` → `u` → `bdr` → `shd`），符合 ECMA-376 `CT_RPr` 顺序要求（**OOXML 的 XML Schema 对子元素顺序敏感，顺序乱了 Word 会报“文件已损坏”**——这是手写 OOXML 最容易踩的坑，所有 `rPr`/`pPr`/`tcPr`/`tblPr`/`sectPr` 的子元素拼装函数必须按固定 schema 顺序排列，写专门的顺序常量与单元测试逐一核对）。
   - `hyperlink`：每个外部 URL 在 `document.xml.rels` 分配新 `rId`（单调递增不复用），正文写 `<w:hyperlink r:id="rIdX"><w:r><w:rPr><w:rStyle w:val="Hyperlink"/></w:rPr><w:t>...</w:t></w:r></w:hyperlink>`。
4. **列表与多级编号**：
   - 在 `numbering.xml` 预定义抽象编号：无序 `abstractNumId=0`（level 0/1/2 分别为 `•`、`◦`、`▪`，`numFmt="bullet"`）与有序 `abstractNumId=1`（level 0 `decimal` 格式 `%1.`、level 1 `%2)` 或 decimal 缩进、level 2 `lowerLetter`，文本缩进 `left = 420 + level*360` twips、`hanging = 360`）。
   - 渲染时把连续同类型列表合并为一个 `numId` 实例（在 `<w:numbering>` 末尾登记 `<w:num w:numId="N"><w:abstractNumId w:val="0或1"/></w:num>`），每个 `<w:p>` 写 `<w:numPr><w:ilvl w:val="level"/><w:numId w:val="N"/></w:numPr>`，这样 Word 原生连续编号、自动悬挂缩进，无需后端手工拼“1.”字符串。遇到非列表块时结束当前 `numId` 段，下一个列表块分配新 `numId`（保证跨段落列表重新从 1 编号——对无序列表无影响，对有序列表行为可预期）。
   - 与用户模板 `numbering.xml` 共存时：读取模板已有最大 `w:abstractNumId` 和 `w:numId`，新追加的定义在其上偏移 `+100` 起步，**绝不覆盖模板原有 `numId`**；模板自带的 `numbering.xml` 必须保留并在其后追加我们的节点。
5. **表格**：
   - `<w:tblPr>` 顺序：`<w:tblW w:w="5000" w:type="pct"/>`（100% 页宽）→ `<w:tblBorders>`（四边+内框线 `single sz=4 color=D0D7DE`）→ `<w:tblCellMar>`（左右 108 twips、上下 60 twips 边距）。
   - `<w:tblGrid>` 按 `widths` 权重归一化到正文可用 twips 写 `<w:gridCol w:w="..."/>`；每个 `<w:tc>` 内 `<w:tcPr>` 顺序：`tcW`（对应 dxa 宽度）→ `shd`（表头底色如 `EEF2F7` 或 callout 色）→ `vAlign w:val="center"`。
   - 表头行 `<w:trPr>` 写 `<w:tblHeader/>`（**跨页重复表头**）+ `<w:cantSplit/>`；数据行写 `<w:cantSplit/>` 防止一行被拦腰截断到两页；斑马纹可选（`default`/`report-cn` 主题偶数数据行极浅底色 `F8FAFC`）。
   - 单元格内文本若为单个字符串直接生成一个 `<w:p>`；含换行 `\n` 时拆为多个 `<w:p>`（而不是 `<w:br>`，多段落间距更清晰）。
6. **图片绘制**：
   - 使用 `<w:drawing><wp:inline>...<wp:extent cx cy/><wp:docPr id="N" name="Picture N" descr="alt/caption 转义文本"/>...<a:graphic>...<pic:pic>...<a:blip r:embed="rIdImg"/></pic:pic>` 标准内联图片结构（不用浮动锚点 `wp:anchor`，浮动图片在 Word/WPS/LibreOffice 间极易错位遮挡文字，**内联 `wp:inline` 最稳定**）。
   - `wp:docPr/@id` 在全文内保持唯一递增整数（非负、不重复）。
7. **代码块与引用块**：
   - `code`：按 `\n` 拆行，每行一个 `<w:p>`（样式 `CodeBlock`：等宽 `Consolas`、9.5pt、底纹 `F6F8FA`、左右缩进 240 twips、段前段后 0、行距单倍），行间紧贴；为整个代码块首尾段加少量 `spaceBefore/spaceAfter`。
   - `quote` / `callout`：左侧粗边框（`<w:pBdr><w:left w:val="single" w:sz="18" w:space="8" w:color="3B82F6"/></w:pBdr>`）+ 浅底纹 + 左缩进。
8. **目录与分页**：
   - `page.toc=true` 或独立 `{type:"toc"}` 块：输出目录标题段 + TOC 域（复杂域三段 `fldChar begin` / `instrText " TOC \\o \"1-3\" \\h \\z \\u "` / `fldChar separate` + 占位提示 run“右键更新域以生成目录” / `fldChar end`）。配合 `settings.xml` 的 `updateFields=true`，Word 首次打开时会提示/自动更新域填充目录页码。**注意**：不依赖域的 PDF 转换若 LibreOffice 不自动更新 TOC 域，导出的 PDF 目录页码可能显示占位提示——见 §6.6 对 TOC 的说明：一期 `toc` 默认 false，技能文档说明“PDF 导出若需目录请在 Word/WPS 更新域后另存，或在 Markdown/HTML 中查看自动生成目录”。诚实标注，不伪造页码。
   - `page_break` → 独立段落内 `<w:r><w:br w:type="page"/></w:r>`。
9. **内嵌数据图表 `chart` 策略（一期务实方案）**：
   - `chart` 结构：`{"kind":"bar|line|pie","title":"...","categories":["1月","2月"],"series":[{"name":"收入","values":[10,20]}]}`；校验 `categories` 长度 1–50，每个 `series.values` 长度等于 `len(categories)`，series 数量 1–8。
   - 用纯 Go（`image` / `image/draw` / `golang.org/x/image` 基础几何或自绘 `image.RGBA` 矩形与折线）绘制 **1200×720 PNG 位图**并内嵌为 `wp:inline` 图片，同时返回一份可选 `ExtraFiles`（一期默认不额外交付 PNG 文件到工作区，只嵌入文档，避免文件卡片刷屏；如模型显式需要 PNG 图表文件，它可以在工作区放 SVG/PNG 后用 `image` 块引用——保持简单，一期 `ExtraFiles` 预留但默认 nil）。
   - **中文标签字体问题**：Go `image` 自绘文字需要 TTF 字体解析器（标准库没有 TTF 解析，`golang.org/x/image/font` 需要字体 face）。为避免为图表引入字体文件与解析依赖，**一期简化**：图表嵌入时**图上方/下方附中文数据表**（或紧接图表块渲染一个精简数据表格），PNG 图内**只画坐标轴刻度数字、图例色块、柱形/折线/饼形几何与网格线**（刻度数字用 `golang.org/x/image/font/basicfont`（已有依赖 `golang.org/x/image` 自带 `font/basicfont`，纯 ASCII 7x13 像素字体，零额外依赖！）绘制），图例文字通过紧邻图表的样式小字表格或 `series` 数据表呈现。
   - 在 `Report.Warnings` 中附一条提示（`Code: "chart_simplified"`）：“图表采用简洁几何渲染并附数据表；如需复杂图表样式建议同时查看数据表”。若 `categories`/`series.name` 含中文而无法画入 PNG，则再附 `Code: "chart_label_fallback"`，说明“中文标签见紧邻数据表，PNG 仅含几何与数字刻度”。宁可版式简洁明确，也不生成中文乱码方框 `□□□` 的图。图表几何渲染放独立文件 `internal/docgen/chart.go`，不影响 DOCX 主链路；一期 `chart` 块统一渲染为“简洁几何 PNG + 数据表”固定行为，不增加配置开关。

### 6.4 XLSX Renderer（`excelize`）

- **依赖**：新增 `github.com/xuri/excelize/v2`（纯 Go、无 CGO、BSD-3-Clause 宽松许可，无 copyleft；`go.mod` 当前无同类能力库，符合契约 §1.1 与宪章 §4.2）。具体小版本在实施时选兼容 Go 1.26 的最新稳定 tag，`go mod tidy` 锁定进 `go.mod`，禁止 `replace`。
- **模板参数**：`template` 仅接受 `""` / `"default"` / `"compact"`（`ValidateInput` 校验，其他值报 `template` 不支持）；内置样式主题直接映射为 `excelize` 样式参数。
- **样式复用纪律**：所有 Style ID 在 sheet 渲染开始时一次性 `f.NewStyle(...)` 创建并缓存为索引表（表头样式、正文文本样式、整数 `#,##0`、小数 `#,##0.00`、金额 `currency` 统一用 `#,##0.00`（不带固定币种符号，避免给美元/港币报表强加 `¥`；模型若需要币种符号可在列名写“金额(元)”或在 `format` 扩展中二期支持）、百分比 `0.00%`、日期 `yyyy-mm-dd`、斑马纹背景变体），**严禁在单元格循环里调 `NewStyle`**（逐格 `NewStyle` 在几万格时会创建数万重复样式导致 Excel 报样式过多或文件膨胀）。
- **写入策略**：
  - 内联 `rows` 且不含任何公式、单元格总数 ≤ 5,000：逐格按类型调用 `SetCellStr` / `SetCellInt64` / `SetCellFloat` / `SetCellBool`（封装 `writeCellTyped` 保证公式注入防线，§4.3）。表头行统一用 `SetCellStr`。
  - 内联纯数据且单元格总数 > 5,000：使用 `f.NewStreamWriter(sheetName)`（`SetRow(rowAxis, []any{excelize.Cell{StyleID: styleID, Value: typedValue}, ...})`，`SetColWidth` 必须在写行之前），最后 `sw.Flush()`。
  - **只要内联 `rows` 中存在列级公式或显式公式对象，就统一走非流式 `SetCellFormula`/`writeCellTyped` 路径**（内联数据已受 100,000 单元格上限约束，内存可控）。不依赖 `excelize.Cell` 的流式公式字段，也不混用 `StreamWriter` 与后写公式，消除版本差异导致的公式丢失风险。
  - **`csvPath` 模式一期只允许纯数据，始终走 `StreamWriter`**；`columns[].formula` 在 CSV 模式下由 `ValidateInput` 拒绝（§4.3），从设计上保证大 CSV 不被迫载入完整二维数组。
- **CSV 读取与类型转换（基于工具层已读入的内存快照）**：对工具层一次性读入并传入 `assets` 的 CSV 字节快照（≤20 MiB）用 `bytes.NewReader(data)` 包 `bufio.Reader` + `encoding/csv.NewReader`（`FieldsPerRecord = len(columns)` 强制每行列数一致，不一致立即报带行号的错误：`csvPath "data/sales.csv" 第 1203 行字段数(4)与列定义(3)不一致`；`ReuseRecord = true` 降低分配）。CSV 模式始终走 `StreamWriter` 逐行写出，每个值用 `excelize.Cell{StyleID: 对应列样式ID, Value: typedValue}` 传递，行号递增，统计实际数据行数写入 `Report.Stats["rows"]`。类型转换按列 `format` 显式进行：`text` 一律 `SetCellStr`（即使以 `=` 开头也绝不执行）；`int` 用 `strconv.ParseInt` 解析十进制 int64；`float`/`currency`/`percent` 用 `strconv.ParseFloat` 且拒绝 NaN/Inf（CSV 中只写裸数字，百分比用 `0.125` 表示 12.5%，不带 `%`/千分位/币种符号）；`date` 只接受 `YYYY-MM-DD`，用 `time.Parse` 转成 `time.Time`/Excel 序列值后套日期样式，不保留为纯文本。解析失败按 CSV 行号与列名报错，不静默改成文本或截断数据。所有 CSV 渲染前先统计 §4.5 的工作簿总字节/行数/单元格预算；未来若支持 CSV 公式列，必须使用有界流式公式 API 并保留总预算，不能直接切回非流式。
- **视图与筛选**：表头写在 `startRow-1`；`freezeHeader` 时 `SetPanes(sheet, &excelize.Panes{Freeze:true, Split:false, YSplit: startRow-1, TopLeftCell: fmt.Sprintf("A%d", startRow), ActivePane:"bottomLeft"})`；`autoFilter` 且至少有一行数据时调 `AutoFilter(...)`，空数据表跳过筛选但保留表头/冻结；列宽通过 `SetColWidth(sheet, colLetter, colLetter, width)` 设置一次。
- **页面设置（方便用户把 Excel 打印/另存 PDF）**：已核实 excelize v2.11.1 **没有** `excelize.PaperSizeA4` / `OrientationLandscape` / `OrientationPortrait` 常量。使用局部变量 `paperSize := 9`、`orientation := "portrait"`（列数 ≥8 时为 `"landscape"`），传入 `SetPageLayout(sheet, &excelize.PageLayoutOptions{Size:&paperSize, Orientation:&orientation})`；锁定版本并用编译测试防止 API 漂移。跨页重复表头 `_xlnm.Print_Titles` 为可选增强。
- **工作簿属性与 sheet 复用**：`excelize.NewFile()` 默认带一个空 `Sheet1`。统一采用以下零特例流程保证工作表顺序严格等于 `sheets` 数组且不留多余空表：
  1. 若 `sheets` 中存在名字为 `"Sheet1"` 的项，先 `SetSheetName("Sheet1", tmpPlaceholderName)` 把默认表改成一个 IR 中不存在的临时名（如 `"__walle_default__"`）；
  2. 按 IR `sheets` 顺序对每个 `s.Name` 调 `NewSheet(s.Name)`（含 `"Sheet1"` 也会全新创建，不冲突）；
  3. 若执行了第 1 步则 `DeleteSheet(tmpPlaceholderName)`（此时其余 IR sheet 已全部创建，删除空临时表安全）；
  4. `idx, err := f.GetSheetIndex(ir.Sheets[0].Name)`，检查 error 后 `SetActiveSheet(idx)`，再 `SetCalcProps`（`CalcMode: "auto"`, `FullCalcOnLoad: true`）。
- **自验回读**：`f.Write(&buf)` 到内存（不写临时磁盘文件）后调 `f.Close()`，再 `excelize.OpenReader(bytes.NewReader(buf.Bytes()))` 重新打开校验：`GetSheetList()` 数量与名称与 IR 一致、无 nil、关键表头单元格 `GetCellValue` 与预期一致。**大表禁止调用会一次性加载全部行的 `GetRows`**：行数用 `excelize.Rows()` 迭代器逐行 `Next()` 统计，同时只对首行、末行和少量抽样行调 `GetCellValue` 校验；这样回读自验不会把 `StreamWriter` 的内存优势抵消掉。通过后返回 `buf.Bytes()` 并 `reopened.Close()`。回读验证能抓出包结构损坏，成本与数据量线性但不额外累积二维数组。

### 6.5 PDF 转换后端（可选、隔离、可降级）

一期 PDF 的定位：**“后端可用则产出 PDF；LibreOffice 不可用时可选 ReportLab 从 IR 生成；都不可用则诚实告知或按显式 `fallbackFormat` 降级交付 DOCX”**。ReportLab 是成熟 Python 排版库，但排版效果不与 Word/WPS 像素级一致；纯 Go `gopdf` 仍不作为复杂排版兜底。详见 [Python 可选文档后端设计](python-document-backends-design.md)。

#### 6.5.1 LibreOffice 后端（跨 Windows/macOS/Linux 统一实现）

**文件**：`internal/docgen/pdf_libreoffice.go`。

1. **可执行文件探测（惰性 + 缓存 + 使用前复核）**：
   - 优先级：
     a. 自定义配置覆盖：`settings` KV 表键 `docgen.libreoffice_path`（可选开放设置项；一期后端构造时允许 `NewLibreOfficeBackend(pathOverride string, runner CommandRunner)` 传入，默认从 settings 读取或留空自动探测）；
     b. `exec.LookPath("soffice")`（Windows 自动补 `.exe`）与 `exec.LookPath("soffice.exe")`；
     c. Windows 常见安装目录：`%ProgramFiles%\LibreOffice\program\soffice.exe`、`%ProgramFiles(x86)%\LibreOffice\program\soffice.exe`；
     d. macOS：`/Applications/LibreOffice.app/Contents/MacOS/soffice`；
     e. Linux 常见路径（若不在 PATH）：优先 `/usr/bin/soffice`（原生包管理器安装），最后才考虑 `/snap/bin/libreoffice`；Linux 同时在 PATH 探测 `soffice` 与 `libreoffice`。探测到路径在 `/snap/` 下时记录一条启动级 debug 信息（只记 `flavor: "snap"`，不记完整路径中的用户目录名），便于排查第 2 点的临时目录隔离问题。
   - `Available(ctx)` 检查解析到的路径存在、为非目录常规文件，Unix 上具有可执行权限，并转换为绝对路径后缓存；不运行 `--version`。探测结果缓存 30 秒，执行期“找不到文件/不可执行”时清缓存重新探测。
2. **隔离临时目录（职责归属明确：由 `Engine` 创建与清理，`PDFBackend` 只负责调用与产出）**：
   - `Engine` 在 `format=pdf` 走通 DOCX 渲染后创建独立根临时目录 `workDir`（**父目录选择有平台讲究，见下**），下设固定子目录：
     - 默认（Windows / macOS / 非 snap Linux）：`os.MkdirTemp("", "walle-pdf-*")`（系统临时目录下非点开头的普通目录名——不以 `.` 开头可避免部分沙箱拒绝隐藏文件的限制）；
     - **Linux snap 兼容规则**：snap 版 LibreOffice 通常使用私有 `/tmp`，可能看不到宿主 `/tmp/walle-pdf-*`。检测到 `/snap/` 时，先取 `os.UserHomeDir()`（**检查 error，禁止忽略后退回相对路径**），在非隐藏目录 `$HOME/walle-pdf-tmp` 下创建 `0o700` 临时目录；`MkdirAll`/`MkdirTemp` 失败直接返回 `ErrBackendUnavailable`，绝不写进程 CWD。该目录是否对具体 snap 的 `home` plug 可达必须真机验证；不可达时明确提示“检测到 snap 版 LibreOffice 临时目录隔离限制，建议改用 docx 或安装标准 deb/rpm 版”，并按 `fallbackFormat` 处理。探测顺序仍优先 `/usr/bin/soffice` 等原生安装。
     - `in/`：由 `Engine` 把刚渲染好的 DOCX `Output.Bytes` 以 `0o600` 写入固定文件名 `in/input.docx`（固定英文文件名与模型文件名解耦，避免中文/空格/特殊符号在某些 LibreOffice 版本 CLI 下的怪癖）；
     - `out/`：转换输出目录（传给 `PDFBackend.Convert(ctx, srcPath, outDir)`）；
     - `profile/`：LibreOffice 独立用户配置目录（由 LibreOffice 后端拼 `-env:UserInstallation` 时使用）。
   - **不新建 `home/`、不覆盖 `HOME`/`USERPROFILE`**：独立 profile 已足够隔离实例与配置，过度改 `HOME` 可能影响字体缓存。`-env:UserInstallation` 用 `url.URL` 生成：先把 `profileAbsPath` 转正斜杠；若首字符不是 `/`（Windows `C:/...`），补前导 `/`；再 `url.URL{Scheme:"file", Path: slashPath}.String()`，确保 Windows 得到 `file:///C:/...`。增加 `C:/Users/Example/My Profile` → `file:///C:/Users/Example/My%20Profile` 的精确单测。
   - `Engine` 调 `outPDFPath, err := backend.Convert(ctx, srcPath, outDir)`（`srcPath = workDir/in/input.docx`）；成功后由 `Engine` 读取 `outPDFPath` 字节（校验普通文件、≤ 150 MiB、大小与 `%PDF-` 头）到内存作为最终 `Output.Bytes` 返回给工具层，并 `defer os.RemoveAll(workDir)` 清理整个临时目录（连同 `.~lock.*`、profile 缓存一并删除）。**工作区从头到尾只出现工具最终原子写入的 `.pdf` 一个干净文件，绝不暴露锁文件或 `.tmp` 转换中间产物。**
3. **固定命令参数（绝不拼接模型字符串）**：
   ```text
   <sofficePath>
     --headless --norestore --nolockcheck --nodefault --nofirststartwizard --nologo
     -env:UserInstallation=file:///<absProfileDirSlash>
     --convert-to pdf
     --outdir <absOutDir>
     <absInputFile>
   ```
   只生成一个参数数组传给 `CommandRunner`，不走 shell 解释器（不 `sh -c` / `cmd /c`），无 shell 注入面。
4. **进程执行（受管进程树 + 超时 + 输出限量）**：
   - 超时：默认 `90s`（上限 `120s`），由 `CommandRunner.Run` 内部以 `cctx, cancel := context.WithTimeout(ctx, timeout)` 派生超时 context 并调用 `tools.NewManagedCommand(cctx, name, args...)` 执行。用户取消或超时都会取消 `cctx`；Unix 由进程组回收，Windows 现有实现是 Toolhelp 快照 + 递归 `TerminateProcess` 的 **best-effort**（`process_windows.go:14-71`），**不是 Job Object，也不能承诺零孤儿进程**。`Run` 结束后先判断父 `ctx.Err()`：非 nil 原样返回；父 `ctx` 未取消而 `cctx` 超时则返回保留 cause 的 `*PDFBackendTimeoutError`。
   - `stdout`/`stderr` 在 `CommandRunner` 内使用 `tools.NewBoundedBuffer(32 * 1024)` 限量缓冲（已核实 `internal/tools/output_buffer.go:13` 存在 `NewBoundedBuffer`；`stdout`/`stderr` 分别建实例，分别设置给 `cmd.Stdout`/`cmd.Stderr`）。
   - 校验产物：检查 `out/input.pdf` 存在、常规文件、大小 > 0 且 ≥ 8 字节、前 5 字节为 `%PDF-` 魔数；不满足视为转换失败（即使退出码为 0 也要查产物——LibreOffice 有时启动失败退出码也是 0！）。再用 `github.com/ledongthuc/pdf`（已在 `go.mod`，纯 Go）读取并断言 `NumPage() > 0`，作为**强制**自验而不是可选加强：页数无法解析、PDF 加密或页数为 0 均返回 `ErrPDFConvertFailed`；无文本层但容器可读且有页数不报错（纯图片 PDF 合法）。只有自验成功才把实际页数写入 `Report.Stats["pages"]`，绝不编造页数。
5. **失败分类与脱敏**：
   - 超时/取消：`CommandRunner` 内部区分用户取消与转换超时。转换超时返回 `&PDFBackendTimeoutError{Cause: cctx.Err()}`（可用 `errors.Join` 合并 `cmd.Run` 的安全原因），**保留 `context.DeadlineExceeded` 错误链**；守卫通过 `NonFatalTimeout()` 标记避免把它误判为整轮致命错误。真正的用户取消原样返回 `ctx.Err()`。
   - 进程未启动/二进制消失 → `ErrBackendUnavailable`；
   - 非零退出或产物缺失/非 PDF → `ErrPDFConvertFailed`（错误链只附受控 `exitCode` 数值与 `cause_kind`，**不附 `stdout`/`stderr` 原文**，避免临时路径、文档名或系统信息进入模型上下文与日志）。
   - `CommandRunner` 仍返回有界 `stdout`/`stderr` 供调用方判断“是否有输出”，但 `docgen` 不把它们写入错误链、`Report.Warnings` 或模型可见文本；应用日志记录 `document.pdf_convert` 固定事件名 + `cause_kind` + 退出码 + 耗时毫秒，并遍历错误链记录**脱敏后的错误类型/安全错误码/可安全清理的根因文本**（如 `context deadline exceeded`、`exit status 7`），不记录原始命令、路径、stderr 或文档内容（§4.3）。

#### 6.5.2 PDF 后端注册与选择顺序

- `Engine` 先按序选择可用且支持 DOCX 的文件型 `PDFBackend`（默认 LibreOffice）；没有文件型后端时，再选择可用的 `IRPDFBackend`（默认 ReportLab）。ReportLab 直接消费 `DocumentIR`，不经过 DOCX 中间格式。
- `Renderer` 与 PDF 后端解耦：LibreOffice 路径先渲染 DOCX 再转换；ReportLab 路径直接渲染 PDF。两者都经过 `%PDF-` 头与可解析页数 > 0 自验，`Report` 如实记录 `Renderer` 与 `BackendUsed`。
- 后续要加 Edge headless（HTML→PDF）或纯 Go PDF 后端，只需新增 `pdf_*.go` 实现 `PDFBackend` 并加入 `pdfBackends` 切片，不改工具 schema、不改模型调用方式。接口中的 `SupportsInput(format Format) bool` 即为扩展点：LibreOffice 实现返回 `format == FormatDOCX`（一期 PDF 走 DOCX 源，二期可扩 `FormatXLSX`），未来 Edge 返回 `format == FormatHTML`。`Engine` 选择后端时同时要求 `backend.Available(ctx) && backend.SupportsInput(inputFormat)`（一期 `format="pdf"` 固定以 DOCX 为源输入，选择时按 `FormatDOCX` 匹配；若未来支持多源输入，`ValidateInput` 可按 `SupportsInput` 提前识别不支持并报清晰错误）。

#### 6.5.3 无 PDF 后端时的行为与扩展名一致规则

- `format="pdf"`：
  - `fallbackFormat` 为空：
    - 在准入前 `ValidateInput` 阶段检查文件型 PDF 后端或 ReportLab 是否可用；都没有则返回 `ErrBackendUnavailable` → 守卫 `reject` 返回“当前环境未检测到 LibreOffice 或 Python ReportLab，无法生成 PDF。可改用 format=docx，或传 fallbackFormat=docx”，**不登记 `task_operations`，不生成任何文件**。
    - 若在 `ValidateInput` 通过后、真正转换时 LibreOffice 临时失败（如超时或并发实例异常退出）：工具内部上报 `Failed`（写前未生效，`ReportToolNotStarted`）并返回模型可读文本与建议（重试一次或改交 DOCX）。因 §7.6 的已知失败策略，该失败作为审计事实不卡 `TaskComplete`。
  - `fallbackFormat="docx"`：
    - 无 PDF 后端（或 PDF 转换尝试失败）时，自动用同一 `DocumentIR` 渲染 DOCX 交付；
    - **扩展名必须匹配真实内容**：若请求的 `path` 以 `.pdf` 结尾（如 `output/周报.pdf`），实际写入路径自动替换扩展名为 `.docx`（`output/周报.docx`）；若同名 `.docx` 已存在且 `overwrite=false`，同样触发已存在保护逻辑（返回冲突说明或提示模型另选路径——因为还没写任何文件，在最终落盘前完成路径替换与 `Lstat` 检查，完全可保证 `NotStarted`）；
    - 返回结果的 `Report` 中：`RequestedFormat="pdf"`, `ActualFormat="docx"`, `Degraded=true`，`Warnings` 首条写明“未生成 PDF（原因：无可用 PDF 转换后端 / PDF 转换失败），已改交付 DOCX 文件”；
    - 工具返回给模型的文本**首行就明确写**：`未生成 PDF（当前环境无可用 PDF 转换后端），已按降级策略交付 Word 文档：output/周报.docx`。同时在 `EffectEvidence.Summary` 中如实写 `"已生成文档（PDF 降级为 DOCX）"`（`Summary` 不含敏感正文，仅固定短语，符合回执脱敏规范）。

### 6.6 渲染后自验（`document_inspect` 内嵌化）

一期不提供独立 `document_inspect` 工具，所有自验内嵌在 `Render` 末尾，结果放入 `Report`：

- **DOCX 自验**：
  1. 内存 `zip.NewReader` 重新打开，确认必需部件存在且无重复 entry；
  2. 用 `encoding/xml` 遍历全部保留/生成的 XML part，确认 token 流合法闭合与关键 schema 顺序；
  3. 对**所有 part 的 rels** 做关系闭包：每个内部 `Relationship` 目标解析后必须在包内存在；每个 XML 中出现的 `r:id`/`r:embed`/`r:link` 都能在所属 part 的 rels 中找到；外部关系仅允许 hyperlink（以及已在输出中剥离的 attachedTemplate 不得再出现）；
  4. 用户模板来源时检查未残留未处理的 `{{walle:body}}` 占位段落；扫描未识别的 `{{xxx}}` 文本占位写入 `Warnings`（`placeholder_leftover`）。
- **XLSX 自验**：见 §6.4 回读校验（sheet 名/数、表头首格、`Rows` 迭代行数、首尾抽样）。公式安全采用“写入时 tokenizer/白名单校验 + 输出 XML 中 `<f>` 数量与预期公式数一致 + 抽样 `GetCellFormula`”，**不遍历全部非公式单元格调用 `GetCellFormula`**；CSV 纯数据表断言 `<f>` 数量为 0。
- **HTML / MD / TXT 自验**：UTF-8 有效（`utf8.Valid`）、HTML 包含 `<html` 与闭合 `</html>`、大小 > 0。
- **PDF 自验**：`%PDF-` 头 + 页数可解析且 > 0。
- 不在 `Report` 中返回“DOCX 页数”（流式排版页数取决于打开端字体与渲染器，后端未排版就不知道真实页数，虚报页数违背契约 §9.3 验证诚信精神）。

### 6.7 PPTX 与远期边界

- **PPTX（可选 Python 后端）**：
  - 独立顶层 `DeckIR`（`schemaVersion: 1`、`size: "16:9"|"4:3"`、可选 `theme: "default"|"party-history"`、`slides[]{layout: "title"|"title_content"|"two_column"|"section"|"blank", title, subtitle, placeholders: map[string]DeckPlaceholder}`），绝不塞进 `DocumentIR.blocks`。`party-history` 为红金党建展陈风，自动区分封面、章节、内容页和双栏页视觉。
  - 通过内置 Python 脚本调用 `python-pptx` 生成新演示文稿；`document_render` 的 `format` 枚举包含 `pptx`，输入参数新增 `deck json.RawMessage`，校验、素材快照、CAS、交付证据与卡片链路完全复用。
  - 输出经过部件数量/解压总量、路径与重复部件、XML、内容类型、officeDocument/slide/slideLayout/slideMaster/theme 关系闭包、slide 数量与主动内容拒绝检查；不做任意已有 PPTX 无损编辑，不保留复杂动画、切换效果或第三方插件。
- **XLSX → PDF（二期）**：后续可以 `sourceXlsxPath` 接入 LibreOffice 或专用后端；当前 `format=pdf` 只接受 `document`。
- **已有 Office 修改（远期）**：如需基于用户现有 Word/PPTX 替换特定内容，需要单独立项评估写冲突、备份与保真语义。

### 6.8 Python 可选文档后端

Python 运行时探测、ReportLab PDF、python-pptx、脚本隔离、错误脱敏与验收要求见 [Python 可选文档后端设计](python-document-backends-design.md)。当前已落地技能主要指导模型调用 `document_render`，不直接指挥模型编写或执行 Python 脚本；技能工作流与格式能力的后续演进见 [内置技能扩展方案（技能主导版）](skills-builtin-adaptation-plan.md)，该演进不改变现有工具链路。

## 7. 工具层与运行时链路集成（`document_render`）

### 7.1 工具签名、参数约束与注册项

工具名固定为 **`document_render`**（与现有蛇形小写工具名 `file_write`、`save_artifact`、`shell_exec` 一致）。

Go 入参结构（放 `internal/tools/builtin/document_render.go`，用 `utils.InferTool` 构建）：

```go
type documentRenderInput struct {
    Path           string          `json:"path" jsonschema_description:"目标文件相对工作区路径（含文件名），如 output/项目周报.docx；扩展名须与 format 一致（md 可用 .md）"`
    Format         string          `json:"format" jsonschema_description:"输出格式：docx（Word）、xlsx（Excel）、md（Markdown）、html（网页）、txt（纯文本）、pdf（优先 LibreOffice，可选 Python ReportLab）、pptx（PowerPoint，需要 Python python-pptx）"`
    Title          string          `json:"title,omitempty" jsonschema_description:"文档元数据与产物面板标题；留空取 document.meta.title 或从文件名推导；不会自动插入正文标题，正文标题请用 heading 块"`
    Template       string          `json:"template,omitempty" jsonschema_description:"docx 可用内置主题 default / report-cn / compact，或工作区内 .docx 样式模板相对路径；xlsx 可用 default / compact；pptx 仅支持 default；其他格式留空"`
    Document       json.RawMessage `json:"document,omitempty" jsonschema_description:"DocumentIR JSON 对象，用于 docx/md/html/txt/pdf；与 workbook/deck 三选一"`
    Workbook       json.RawMessage `json:"workbook,omitempty" jsonschema_description:"WorkbookIR JSON 对象，仅用于 xlsx；与 document/deck 三选一"`
    Deck           json.RawMessage `json:"deck,omitempty" jsonschema_description:"DeckIR JSON 对象，仅用于 pptx；含 schemaVersion:1、size、可选 theme(default/party-history) 和 slides；与 document/workbook 三选一"`
    Overwrite      bool            `json:"overwrite,omitempty" jsonschema_description:"目标文件已存在时是否允许覆盖（默认 false：拒绝覆盖并提示换路径或确认后传 true）；覆盖始终经过 CAS 指纹复核与暂存替换保护"`
    FallbackFormat string          `json:"fallbackFormat,omitempty" jsonschema_description:"可选，仅 format=pdf 时可用：填 docx 表示当环境无 PDF 转换能力时改交付同内容的 docx（返回结果会明确标注已降级）"`
    PreviewInPanel *bool           `json:"previewInPanel,omitempty" jsonschema_description:"可选：是否同时把内容同步到右侧产物面板预览（仅 md/html 支持）。缺省规则：html 默认 true，md 默认 false（工作区 md 已支持右侧预览）"`
}
```

关键参数规则：

1. **`Path` 与 `Format` 一致性**：普通情况下 `filepath.Ext(strings.ToLower(path))` 必须等于目标扩展名（`.docx`/`.xlsx`/`.pptx`/`.md`（或 `.markdown`）/`.html`（或 `.htm`）/`.txt`）。`format="pdf"` 且请求路径以 `.pdf` 结尾正常；当发生 `fallbackFormat="docx"` 降级时，若 `path` 扩展名为 `.pdf`，后端自动把实际落盘路径替换为 `.docx` 扩展名（同名 `.docx` 已存在且 `Overwrite=false` 时按未生效拒绝处理），并同时在工具文本、`Report`、回执 `Path` 和 `RunFile.RelativePath` 中使用**实际落盘的 `.docx` 路径**，绝不产生扩展名是 `.pdf` 而内容是 ZIP 的文件。
2. **目标路径范围**：只接受**工作区相对路径**（`filepath.IsLocal(path)` 且非 `filepath.IsAbs(path)`）。一期 `document_render` 即使传入绝对路径也拒绝并提示“请使用工作区内相对路径”——比 `file_write` 更收敛，彻底杜绝宿主目录写入，保证 `TargetPath` 可持久化、交付证据可闭环。
3. **`Title` 缺省与文件名安全**：`Title` 只作为文档元数据与产物面板标题，**不自动插入正文标题段、也绝不直接拼进文件系统路径**；需要正文标题时模型在 `document.blocks` 中显式放置 `heading` 块，避免重复标题。工作区文件名完全来自 `path`（经 `OpenFileToolPath` 校验）。`path` 末尾不允许是目录分隔符，扩展名非空。
4. **超长文件名保护**：`path` 长度 ≤ 240 字符，单个路径段 ≤ 100 字符（防 Windows 260 `MAX_PATH` 与第三方 Office 程序路径长度问题）；目标父目录由提交器在确认要写入时通过 `target.Root.MkdirAll` 创建（属于写副作用，只在执行阶段发生，准入校验阶段不建目录！）。

**注册位置（`internal/app/app.go`）**：

放在 `app.go` 第 463 行 `artifactMgr` 创建完成、第 468–470 行 `save_artifact` 注册之后的初始化代码块中（**不要**直接塞进 `registerBuiltinTools`：`registerBuiltinTools` 在 `app.go:262` 被调用，此时 `artifactMgr`（line 463 创建）尚不存在，且其函数签名只有 `(reg, workspace, skillsReg, memoryMgr, runResultRepo)`）。在该位置 `toolReg`、`workspace`、`artifactMgr`、`runResultRepo` 与设置读取均已在作用域内，直接组装 `docgen.Engine`（注入生产 `CommandRunner` 与可选 LibreOffice 路径配置）并注册：

```go
// 在 app.go 初始化 artifactMgr / save_artifact 之后；settings 已在 app.go:183 创建：
libreOfficePath, err := settings.Get(context.Background(), "docgen.libreoffice_path")
if err != nil {
    return nil, fmt.Errorf("读取 LibreOffice 路径配置: %w", err)
}
pythonPath, err := settings.Get(context.Background(), "docgen.python_path")
if err != nil {
    return nil, fmt.Errorf("读取 Python 路径配置: %w", err)
}
docgenEngine := docgen.NewEngine(docgen.Config{
    LibreOfficePath: libreOfficePath, // 可空；详见 §10.2，修改后需重启生效
    PythonPath:      pythonPath,      // 可空；为空时自动探测 Python 3
    Runner:          managedCommandRunner{}, // 内部用 tools.NewManagedCommand + 有界输出实现 docgen.CommandRunner
})
createArtifact := func(ctx context.Context, cid, rid, typ, title, content string) (string, error) {
    a, err := artifactMgr.Create(ctx, cid, rid, typ, title, content)
    if err != nil {
        return "", err
    }
    if a == nil {
        return "", fmt.Errorf("创建产物失败：空产物")
    }
    return a.ID, nil
}
docRenderTool, err := builtin.NewDocumentRender(workspace, docgenEngine, runResultRepo.AddFile, createArtifact)
if err != nil {
    return nil, err // 构造期错误按现有内置工具一致方式向上返回
}
if err := toolReg.Register(tools.Entry{
    Name:                "document_render",
    Identity:            "document_render",
    Version:             "1",
    Risk:                tools.RiskMedium,
    Effect:              tools.EffectReported,
    PostExecutionReview: tools.PostExecutionReviewNever,
    Tool:                docRenderTool,
    ValidateInput:       builtin.NewDocumentRenderValidator(workspace, docgenEngine),
}); err != nil {
    return nil, err
}
enabled, err := settings.Get(context.Background(), "tool.document_render.enabled")
if err != nil {
    return nil, fmt.Errorf("读取文档生成工具开关: %w", err)
}
if enabled == "false" {
    toolReg.SetEnabled("document_render", false) // 缺省或非 false 均为启用；重启后生效
}
```

（上面的 `createArtifact` 闭包是必要的类型适配：`artifactMgr.Create` 返回产物对象，而 `builtin.NewDocumentRender` 只接收返回 `artifactID string` 的回调，从而避免 `tools/builtin` 直接 import `internal/artifact`。构造期错误按现有内置工具一致方式向上返回；`a == nil && err == nil` 视为内部错误返回，避免空指针。）

（注：`EffectReported` 使 `conversation_task_operations` 保留每次生成的操作审计、尝试与同键熔断能力；`RiskMedium` 在 `balanced` 与 `strict` 模式下需审批，用户可选择“记住”实现同会话同工作区后续免重复弹窗（`approval.go:190-205,279-281` `sessionAllow` 按 `ToolIdentity + ToolVersion + ToolRevision + Risk + Workspace` 记忆）；`PermAuto` 模式下 `NeedsApproval` 对 `RiskMedium` 返回 false 自动执行。）

### 7.2 `Entry.ValidateInput` 准入前纯校验扩展（关键设计）

**问题**：若把 IR/模板/素材/目标已存在等模型可修正的参数错误放在工具闭包内部报错，`BeginOperation` 已经插入了 `task_operations` 行并把它结成了 `TaskOperationFailed`。这会带来不必要的历史脏操作行（即使按 §7.6 不阻塞完成，也会污染操作审计视图；若同一参数已进入执行阶段，还会计入同键三次失败熔断）。把纯参数错误拦在 journal 之前最干净。**但必须明确边界：前置拒绝零操作行，因此不属于 M7 的持久化失败事实，也不计入三次熔断；重复的相同非法参数由每 Run 的 `toolLoopGuard` 在前三次相同结果后、第四次仍无变化时终止（`internal/agent/tool_loop.go:15-45`）。文档、技能与测试不得把这两类失败混称为“同键三次熔断”。**

**方案**：在 `internal/tools/registry.go` 的 `Entry` 增加一个可选字段：

```go
// ValidateInput 在审批前与工具副作用前对工具参数做无副作用纯校验；返回 error 时守卫直接拒绝本次调用且不登记操作日志。
// 必须是纯函数：不得写文件、不得起进程、不得改数据库（允许只读检查工作区文件存在性，执行时工具仍需复核 TOCTOU）。
ValidateInput func(ctx context.Context, argsJSON string) error
```

**接入位置（`internal/tools/guard.go` `executeGuardedBusiness`）**：

- 必须接在 **`executeGuardedBusiness` 函数体内**（紧挨现有 `file_write` 预检 `guard.go:267-274` 的位置，与 `ValidateFileWriteTarget` 同一区域），**不能只写在 `GuardedTool.validate` 里**。
  - 原因：生产 PTC 桥经 `rc.InvokeTool` 调用 `guard.InvokableRun`（`internal/ptc/runtime.go:64-76`、`internal/agent/run_tools.go:107-112`），因此它与 ADK 一样会经过 `GuardedTool.validate`；但包级 `ExecuteGuarded` 仍是公开入口，且它调用 `executeGuarded` 时 `validate` 参数为 `nil`（`guard.go:199-202`）。把 `ValidateInput` 放在 `executeGuardedBusiness` 本体，才能同时覆盖 ADK、生产 PTC 桥和直接 `ExecuteGuarded` 调用，避免把机制错误地绑定在某一种调用包装上。**不能把“PTC 生产路径会绕过 g.validate”当作现状**；PTC E2E 的价值是验证生产 `run_program` 桥确实进入同一预检，而不是证明一个并不存在的绕过。
- 执行位置（定稿）：放在 **`executeGuardedBusiness` 的非完全访问分支**、紧跟 `guard.go:267-274` 的 `file_write` 路径预检区块之后、`preHook`（`guard.go:276`）之前（即“路径准入 → 纯参数校验 → PreToolHook → 二次工作区校验 → 审批”的顺序）。放在 `preHook` 前意味着明显非法的参数不会触发用户自定义 PreToolHook，也不会进入审批弹窗和 `BeginOperation`。同时，路径预检条件本身扩展为：

  ```go
  if e.Name == "file_write" || e.Name == "document_render" {
      var in struct{ Path string }
      if json.Unmarshal([]byte(argsJSON), &in) == nil {
          if err := ValidateFileWriteTarget(ctx, rc.Workspace, in.Path); err != nil {
              return reject(err)
          }
      }
      if e.Name == "document_render" && filepath.IsAbs(in.Path) {
          return reject(errors.New("document_render 的 path 必须是工作区内相对路径，不支持绝对路径"))
      }
  }
  if e.ValidateInput != nil {
      if err := e.ValidateInput(ctx, argsJSON); err != nil {
          return reject(err)
      }
  }
  ```
- **拒绝语义**：`reject(err)`（`guard.go:225-231`）返回 `"[工具调用已拒绝] <中文原因>"`、`executed=false`、`err=nil`，并调 `progress.block("blocked")`。ADK Run 不中断，模型直接收到聚合的可读原因修正参数；`task_operations` 零新增行、调用进度显示为未执行/已拦截。`ValidateInput` 实现必须**返回普通错误、绝不包装 `ErrOperationScope`**（否则 `reject` 在 line 227-229 会向上抛 `ErrOperationScope` 终止 Run）；工作区根目录绑定/身份问题交给既有 `ValidateFileWriteTarget` 与执行前 `g.validate` 处理。
- **审批后复核**：`ValidateInput` 只在审批前跑一次（`argsJSON` 全程不变，`preHook` 不能修改它——`PreToolHook` 签名为 `func(ctx, name string, input json.RawMessage) error`，只读入参）。审批通过后若用户等待较久导致工作区身份失效，`g.validate`（`rc.ValidateWorkspace`）与 `invokeJournaledTool` 内部的 `validate` 仍会照常复核工作区范围（`guard.go:289,318` 既有逻辑不动）；执行器内部对素材字节、模板内容和目标 CAS 在执行时做最终复核即可覆盖 TOCTOU。

### 7.3 工具内部执行流水线与回执上报矩阵

`document_render` 工具闭包在通过守卫审批与 journal 登记后按以下固定步骤执行（**渲染全部在内存/系统临时目录完成，未通过全部校验与渲染前绝不触碰目标路径**）：

```text
1. 解析 in.Path → tools.OpenFileToolPath(ctx, "document_render", workspace, in.Path)（校验相对路径、主根存在、非附加根）。**不要在工具开始时就调用 `ReportToolNotStarted`**：`BeginOperation` 已把操作登记为 `pending`，硬崩溃后会由恢复流程转为 `unknown`；提前写 `failed/not_started` 既无必要，也会掩盖“提交可能已发生”的语义。
2. 构建只读素材读取适配器（使用 §3.3 的 `engine.RequiredAssets(req)` 拿到 `AssetRefs` 清单）：
   - 对每个模板 / 图片 / CSV 路径调 `tools.OpenFileToolPath(ctx, "document_render", workspace, relPath)`（`IsAdditionalRoot()` 必须为 false，只允许主根），在 `target.Root` 下逐级 `Lstat` 拒绝符号链接后打开普通文件，一次性把字节读入内存构造 `[]docgen.Asset{{Path: slashRel, Bytes: data}}`（受 §4.5 大小上限约束）
   - 全部素材字节一次性读取为内存快照后再进入渲染，避免“校验时是旧图、渲染时读到新图”的 TOCTOU 不一致；`docgen.Render` 只消费内存快照，绝不自行打开工作区文件
   - （对应地，准入前 `ValidateInput` 中的素材检查**只查存在性与大小上限**——经 `OpenFileToolPath` + `root.Lstat` 检查普通文件存在、非目录、大小 ≤ 上限，不预先整读 20 MiB CSV，也不写任何文件、不建目录；完整内容校验如 CSV 列数、模板 ZIP 结构可放在工具内第 2 步读入字节后、写目标前执行并报 `NotStarted` 失败，或对小文件在 `ValidateInput` 中读取校验——为保持 `ValidateInput` 快且无大块内存分配，CSV 逐行列数、模板 ZIP 解压结构、图片 `DecodeConfig` 像素预检与完整 `image.Decode` 损坏校验都在**工具内渲染前（写目标前）**做完整字节校验：若发现 CSV 列数不符/模板含宏/图片损坏，目标尚未触碰，走 `ReportToolNotStarted` + `(可读中文原因, nil)`，不阻塞后续 `TaskComplete`（§7.6 已保证）。）
3. `engine.Render(ctx, req, assets)`：**先对全部内存素材快照做完整内容校验（模板 ZIP/宏/关系、图片魔数与像素、CSV 列数/行数/数值格式），全部通过后才开始渲染或启动 PDF 子进程**；领域校验/素材校验错误由工具映射为 `ReportToolNotStarted(Reason:"invalid_asset")` + `(可读原因, nil)`。随后：
   - docx/xlsx/md/html/txt：直接产出字节与 Report
   - pdf：先产 DOCX 字节 → 若有可用 PDFBackend 且非降级：写系统临时目录 → CommandRunner 调 LibreOffice → 读 PDF 字节并自验 → 删除临时目录
     → 若无后端（含 PDFBackend.Available 在执行瞬间变 false）或转换失败且 FallbackFormat == docx：自动改产 DOCX 并标记 Degraded=true
     → 若无后端且未允许降级：上报 `ReportToolNotStarted(Reason:"pdf_unavailable")` 并返回 `(可读建议, nil)`（这是 ValidateInput 通过后的竞态兜底，不返回会污染错误链的普通 error）
4. 确定实际目标路径 actualRel（若降级为 docx 则替换扩展名）与目标冲突预检：
   - `BeginOperation` 已按 §7.6 的新冲突守卫检查“请求路径 + PDF 可能的 fallback 路径”是否存在未决 `file_write` 写冲突；若有，操作在 journal 前按现有 `ErrTaskWriteConflict` 路径拒绝，工具闭包不会执行。
   - 检查 actualRel 对应的普通文件是否已存在：若已存在且 !in.Overwrite → 写前拒绝（未产生任何写副作用）
   - 若已存在且 in.Overwrite：读取当前磁盘文件的流式 SHA-256 作为 baseHash（文件不存在则记录 missing=true）
5. **进入提交边界前**，先上报内存回执 `ReportToolEffect(ctx, storage.TaskOperationUnknown, EffectEvidence{Summary:"文档提交已发起，结果待核验", Path: actualRelSlash, Reason:"commit_started"})`。此后任何“目标可能已改变”的失败都不得再降级为 `NotStarted`，除非提交器以 `fileCommitNotCommitted` 证明目标未变。
6. 调用共享字节提交器 `commitBytesFile(ctx, target, actualRel, data, baseHash, existed)`：
   - 内部在替换前最后一刻重算目标指纹，若与 baseHash 不一致 → 取消替换（磁盘未变）→ 返回 `fileCommitNotCommitted` + CAS 冲突
   - 暂存 `.walle-write-<uuid>.tmp` → 写入 → Chmod → Sync → 新建走 `Link` 原子防重名落位 / 覆盖走 `Rename` 替换（POSIX 同目录替换原子；Windows 使用 MoveFileEx 替换语义，但 Go 不承诺原子性，必须依靠 CAS、暂存与结果指纹核验）
   - 结果必须三分为 `fileCommitCommitted` / `fileCommitNotCommitted`（有证据证明目标未变）/ `fileCommitUnknown`（无法证明）
7. 提交结果分支：
   - `fileCommitCommitted`：直接对内存字节求哈希（与 `file_write.go:464-465` 同源做法一致：已确认落位后无需再打开磁盘二次读取，少一次 IO 且消除“写成功后读哈希失败”的假未知分支）：`sum := sha256.Sum256(data); afterSHA256 := hex.EncodeToString(sum[:])`；随后上报 Succeeded。
   - `fileCommitNotCommitted`：只有确认目标未变时才调 `ReportToolNotStarted(Reason:"write_staging_failed"/"target_changed")` 并返回 `(可读建议, nil)`。
   - `fileCommitUnknown` 或提交后发生无法证明目标未变的错误/panic 恢复：保持 Unknown，返回 `(结果未确认文本, nil)`，绝不重置为 NotStarted。
8. 构造成功回执：ReportToolEffect(ctx, TaskOperationSucceeded, EffectEvidence{Summary: "文档已生成", Path: actualRelSlash, SHA256: afterSHA256})
9. 登记 run_files：recordFile(recordCtx 5s, &storage.RunFile{RunID: rc.RunID, WorkspacePath: rc.Workspace,
     RelativePath: actualRelSlash, Source: "document_render", DiffState: "excluded",
     Added: 0, Removed: 0, BeforeHash: baseHashOrEmpty, AfterHash: afterSHA256})
   - recordFile 返回 error 时与 file_write.go 完全一致降级：文件已写入且回执已报 Succeeded，只记录脱敏日志并在成功输出中附带「变更记录同步暂不可用」提示（err=nil），不包装 operation_evidence、不阻断交付（§5.7：run_files 不在 file_receipt 白名单内）
10. 可选产物面板同步（仅当 Output.ArtifactType != "" 且 PreviewInPanel 生效时）：
   - 入参一期不放 ArtifactID；PreviewInPanel 同步统一调 mgr.Create(ctx, rc.ConversationID, rc.RunID, ArtifactType, title, text) 新建一个产物版本，返回 artifactId 告诉模型。模型可改用已有 save_artifact 更新面板文本版本。
   - 若 mgr.Create 出错：文件已经写成功且证据已提交，绝不可报 failed/unknown！只在返回文本和 Report.Warnings 追加“文件已生成成功，但同步到产物面板失败，可直接预览工作区文件”。
11. 组装返回模型的文本（简洁、可操作、不含敏感内部路径）：
   示例（正常）：
     已生成 Word 文档：output/项目周报.docx（38.2 KB，12 个段落、2 张表格）。
     提示：已在右侧「本次生成的文件」列出，可打开、另存为或在文件夹中定位。如需继续修改内容，可调整后重新生成（覆盖已存在文件需 overwrite=true）。
   示例（带 warning）：
     已生成 HTML 文档：output/报告.html（并已在右侧产物面板创建预览产物 artifactId=...）。
     注意 2 项提示：1) 模板含未填充占位符 {{dept_note}}；2) 页面边距沿用了模板设置。
```

**回执上报决策矩阵（严格遵守契约 §4.1、§5.7、§4.2）**：

| 失败场景 | 是否已改目标文件 | 回执上报 | 返回的 `(string, error)` | 说明 |
| --- | --- | --- | --- | --- |
| 同一任务的目标路径（含 PDF fallback 候选路径）存在未决 `file_write` 写冲突 | 否 | `BeginOperation` 在 journal 前按扩展后的冲突守卫返回现有 `ErrTaskWriteConflict`，不插入新 operation | 由框架返回现有写冲突提示；模型须先通过 `file_read` + `file_write` 恢复或显式接受原失败 | 防止新工具绕过 `file_write` 的冲突保护；`document_render` 不创建自己的 `conflict_version`，但必须尊重已有未决冲突 |
| 纯参数 / IR 结构 / 路径非相对 / 扩展名不匹配 / 轻量素材不存在或超限 / 无 PDF 后端（未允许降级） | 否 | **不进入工具闭包**（在 `ValidateInput` 阶段被 `reject`） | 由守卫返回 `"[工具调用已拒绝] ..."`，`err=nil` | 零 `task_operations` 行；不属于 M7 失败事实，不计入三次熔断 |
| 模板 ZIP 损坏/宏/路径穿越/外部关系、图片魔数或像素损坏、CSV 列数或行数超限等**完整内容校验失败** | 否 | 已登记 journal；工具在读入内存快照后、写目标前调 `ReportToolNotStarted(..., Reason:"invalid_asset")` → `Failed` + `not_started=1` | `("生成失败：<脱敏原因>。请修正素材或模板后重试。", nil)` | 这类检查需要读取/解析完整字节，不属于准入前轻量校验；目标尚未触碰，按 §7.6 作为已知失败不阻塞 `TaskComplete` |
| 工具内 TOCTOU 素材消失/读取失败（执行开始、写目标前） | 否 | `ReportToolNotStarted(..., Reason:"asset_unavailable")` → `Failed` + `not_started=1` | `("生成失败：<脱敏原因>。请确认素材仍在工作区后重试或调整路径。", nil)` | 返回 `nil` error，触发 `task_effect.go:356` 自动附修正提示；按 §7.6 作为已知失败不阻塞 `TaskComplete` |
| 渲染内部失败、输出超过 150 MiB、PDF 后端在准入后消失且未允许降级 | 否（目标尚未提交） | `ReportToolNotStarted(..., Reason:"render_failed"/"output_too_large"/"pdf_unavailable")` → `Failed` + `not_started=1` | `("生成失败：<固定类别文案>。请调整内容或改用其他格式后重试。", nil)` | 均发生在目标提交边界之前；底层错误只记脱敏 `cause_kind`，不把原始路径/正文返回模型 |
| 目标已存在但 `overwrite=false` / 父路径是文件或链接 | 否 | `ReportToolNotStarted(..., Reason:"target_exists" / "unsafe_target")` → `Failed` + `not_started=1` | `(可读建议（换路径或确认后 overwrite=true）， nil)` | 同上，**绝不返回 `tools.ErrToolRejected` error**（避免触发 `OperationRejection` 死锁，见 §2.2 故障 4） |
| 落盘暂存（临时文件创建/写入/Sync）失败、或替换前 CAS 发现目标被外部程序改动 | 目标文件未替换（可能已创建空父目录，提交器尽量清理） | 已先报 `commit_started` Unknown；取得目标未变证明后调 `ReportToolNotStarted(..., Reason:"write_staging_failed" / "target_changed")` → `Failed` + `not_started=1` | `(“目标文件在生成期间被其他程序修改，本次未覆盖。请确认后重新生成或换一个文件名。” , nil)` | 若无法证明目标未变，必须走 Unknown 分支而不是本行 |
| `commitBytesFile` 返回 `fileCommitUnknown`（`Rename` 返回错误且随后指纹核验也无法确认目标是否保持原样） | 无法确定（可能已换，也可能未换） | `ReportToolEffect(ctx, storage.TaskOperationUnknown, EffectEvidence{Summary:"文档写入结果未能确认", Path: actualRelSlash, Reason: "commit_outcome_unknown"})` | 返回 `(可读文本, nil)`，说明“写入结果未能确认，目标可能已更新也可能未变。请先查看目标文件确认现状；如需重新生成请换一个新文件名（或确认目标未被打开占用后再试），不要直接假定已成功交付。” | 严格遵守契约 §5.7“普通工具的 `unknown` 仅作为审计和恢复事实，不自动使 Run、任务或工作项进入待核验”：`PostExecutionReviewNever`（`review_required=0`）使 `taskOperationReviewBlock` 跳过该行（`operation_review.go:89-96`），`decision.Settled` 保持 true；返回 `callErr==nil` 避免触发 `fatalToolError`/`ErrOperationOutcome` 误把整轮 Run 打成 `UnknownEffect` 待核验。同时 `LatestTaskWrites` 只取 `succeeded` 行，该 `unknown` 不会被当作已交付文件钉入完成证据（若同路径此前有 `succeeded` 写入，取的也是那条已成功且指纹可核验的记录） |
| 用户取消（`ctx.Err() != nil`） | 视取消时点 | 提交边界前可报 NotStarted；已进入提交边界则按实际观测报 Succeeded 或保持 Unknown | 返回 `ctx.Err()`（保留取消边界） | `FinishOperation` 使用 `OperationFinishContext`/`WithoutCancel` 落回执；但 `task_effect.go:344` 不会在 `callErr=context.Canceled/DeadlineExceeded` 时保留 `notStarted`，因此取消场景的 DB 事实通常是 `failed + not_started=0`（或 unknown），不能在文档/测试中承诺 `not_started=1` |
| 工作区身份在执行中失效（`ValidateWorkspace` / `ErrOperationScope`） | 否（若尚未进入提交边界） | `ReportToolNotStarted(..., Reason:"scope_changed")`；若已进入提交边界则保持 Unknown，除非能证明目标未变 | 返回保留错误链的 `fmt.Errorf("%w: %w", tools.ErrOperationScope, err)`（或 `errors.Join`） | 用 `ReportToolEffect(Failed)` 会丢失“未执行”结构事实；`wrapTaskScopeChanged` 现按 §4.1 使用单 `%w` 挂接 `errTaskScopeChanged` 并以脱敏文本附根因（隔离内层超时/不存在哨兵穿透分类链，同时保留诊断根因文本） |
| `recordFile`（`run_files` 落库）失败 | 是（文件已写） | 已通过 `ReportToolEffect` 报 Succeeded；返回成功输出并附「变更记录同步暂不可用」降级说明 | `err=nil`（非致命，仅记录脱敏警告日志） | 与 `file_write.go` 一致：`run_files` 只是变更面板展示记录，文件已落盘且回执已报 Succeeded，不得反杀 Run 伪装 `file_receipt` 失败（§5.7） |

**一条铁律写进代码评审 checklist**：`document_render.go` 中**任何业务/参数/环境分支都不得 `return ..., tools.ErrToolRejected` 或调用 `tools.ReportWriteConflict`**（前者触发只能被 `file_write` 结算的 `OperationRejection` 提示链；后者会写入 `conflict_version`，而 `FinishOperation` 在 `task_operation_repo.go:467` 对非 `file_write` 带 `ConflictVersion` 直接返回 `ErrTaskConflict` 导致无法落库！）。

**第二条铁律（超时错误隔离，但不能屏蔽用户取消或丢弃错误链）**：PDF 超时 context 必须派生自工具父 `ctx`：`cctx, cancel := context.WithTimeout(ctx, 90*time.Second)`（**不能用 `context.WithoutCancel(ctx)`**，否则用户停止时 LibreOffice 收不到取消）。`managedCommandRunner.Run` 用 `cctx` 创建受管命令；结束后先查父 `ctx.Err()`，用户取消则原样返回 `ctx.Err()`；仅转换超时则返回 `&docgen.PDFBackendTimeoutError{Cause: errors.Join(cctx.Err(), runErr)}`，保留底层链。`internal/tools/fatalToolError` 在通用 DeadlineExceeded 判断前识别 `NonFatalTimeout()` 标记，使该领域超时返回 `(可读中文提示, nil)` 并上报 `ReportToolNotStarted(Reason:"pdf_timeout")`，既不杀死整轮 Agent Run，也不违反契约 §4.1/§4.3 的错误链要求。测试必须同时断言 `errors.Is(err, docgen.ErrPDFBackendTimeout)`、`errors.Is(err, context.DeadlineExceeded)` 为 true，且守卫不把它判为 fatal。

### 7.4 字节 CAS 提交器（复用 `file_write` 底层构件，不改 `file_write` 对外契约）

**位置**：`internal/tools/builtin/file_write_commit.go` 同包新增函数（或拆分为 `bytes_commit.go`，同属 `builtin`）。只新增纯函数，**不新增任何包级可变状态**，满足 `package-structure.md` 对 `tools/builtin` “禁止跨工具共享可变状态”的要求。

**为什么不能直接调 `file_write` 或改 `file_write` 支持 base64**：

1. 改 `file_write` 入参 Schema（新增 `contentBase64` 之类字段）会改变 `file_write` 的工具入参契约、`argsJSON` 与操作键输入形态，波及全仓所有 `file_write` 测试、预设工具快照、审批记忆与完全访问已授权工具指纹（`Version`/`Identity` 约束）。
2. `file_write` 内部走 `gitdiff` 文本补丁、`SaveOriginal`（512 KiB 文本快照）与 `WriteHistory` 文本行基线（`file_write_commit.go:64` 使用 `WriteString`），二进制内容即使强塞进去也会生成垃圾 diff、污染撤销链和冲突 rebase。
3. 因此保持 `file_write` 现有签名、`commitExistingFile` 行为与 SQL 完全不动；在其旁边复用已有的 `fileCommitOutcome`、`fileCommitFingerprint`、`fingerprintFile`、`probeWritableFile` 辅助函数实现字节版本：

```go
// commitBytesFile 写入新文件或受 CAS 保护覆盖已有普通文件；绝不写临时目录外的路径，所有操作经 root（os.Root）进行。
// expectedExists=false 表示调用方确认目标此前不存在（或 overwrite=false 要求不存在）；
// expectedExists=true 且 expectedHash!="" 表示覆盖已有文件并锁定其读取时 SHA-256。
func commitBytesFile(
    ctx context.Context,
    root *os.Root,
    path string,             // 相对 root 的干净路径（filepath.IsLocal == true）
    data []byte,
    expectedExists bool,
    expectedHash string,
    beforeCommit func() error, // 在替换/链接落位前最后调用一次（用于 rc.ValidateWorkspace(ctx)）
) (fileCommitOutcome, error)
```

执行步骤（每一步都在 `root` 内相对路径上操作，符号链接逃逸由 `os.Root` 与显式 `Lstat` 双重阻断）：

1. `ctx.Err()` 检查；`dir := filepath.Dir(path)`；若 `dir != "."`，先逐级 `root.Lstat` 核验既有组件不是符号链接/文件，再 `root.MkdirAll(dir, 0o755)`。记录本次新建的目录层级；若后续提交失败，按逆序 `root.Remove` 清理仍为空的目录（非空则保留并记 warning）。`not_started` 的承诺是**目标文件未改变**，不是“绝无任何目录副作用”。
2. 目标现状指纹锁定：
   - `expectedExists == true`：调 `fingerprintFile(root, path)`（内部 `root.Open` → `Stat` 普通文件校验 → 流式 SHA-256 → `Lstat` `os.SameFile` 复核），若 `sum != expectedHash` 返回 `fmt.Errorf("%w: 目标在生成期间已变化", gitdiff.ErrWriteConflict)`。
   - `expectedExists == false`：调 `root.Lstat(path)`，若返回 nil（已存在）返回 `gitdiff.ErrWriteConflict` 包装错误；若非 `errors.Is(err, fs.ErrNotExist)` 返回其他错误（不忽略权限错误）。
3. 暂存写入（沿用 `commitExistingFile:51-77` 命名与权限约定）：
   - `temp := filepath.Join(dir, ".walle-write-"+uuid.NewString()+".tmp")`；
   - `root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)`；
   - `file.Write(data)` + 短写检查（`n != len(data)` → `io.ErrShortWrite`）；覆盖已有文件时 `file.Chmod(oldMode.Perm())`，新建文件用 `0o644`（不继承 setuid/setgid/sticky 特殊位）；
   - `file.Sync()` → `file.Close()`（`errors.Join` 汇总）；`defer` 中若未成功落位则 `root.Remove(temp)` 清理暂存文件。
4. `beforeCommit` 复核（如 `rc.ValidateWorkspace(ctx)`，并再次检查 `ctx.Err()`）。
5. 落位（区分新建与覆盖）：
   - **覆盖已有文件**：落位前再次 `fingerprintFile` 复核 `os.SameFile` 与 SHA-256（与 `commitExistingFile:79-85` 一致）；`root.Rename(temp, path)` 在 POSIX 同目录下原子替换，Windows 使用 MoveFileEx 替换语义但 Go 不承诺原子性；`Rename` 失败时检查目标是否仍等于原指纹：未变则 `fileCommitNotCommitted`，已变/无法判断则 `cleanup=false` 返回 `fileCommitUnknown`（与 `commitExistingFile:92-99` 相同）。
   - **新建文件**：用 `root.Link(temp, path)`（硬链接落位，已核实当前工具链 `os.Root.Link` 可用）实现**原子“不存在才创建”**——POSIX `link(2)` 与 Windows `CreateHardLink` 在目标已存在时都原子失败（`EEXIST` / `ERROR_ALREADY_EXISTS`），从而消除“最后一次 Lstat 到 Rename 之间”的竞态窗口！`Link` 返回 `EEXIST`（用 `errors.Is(err, fs.ErrExist)` 判定）时视为 CAS 冲突（`fileCommitNotCommitted` + `gitdiff.ErrWriteConflict`，目标未动、暂存文件由 defer 清理）；`Link` 成功后立即 `root.Remove(temp)`（若 `Remove(temp)` 失败不影响已落位目标，仅记录内部 warning 或忽略，因为 `.tmp` 残留不影响目标内容，但应尽量清理）。
6. 提交后哈希：调用方收到 `fileCommitCommitted` 后计算：
   ```go
   sum := sha256.Sum256(data)
   afterSHA256 := hex.EncodeToString(sum[:])
   ```
   （与 `file_write.go:464-465` 的非重读分支一致——`commitBytesFile` 在覆盖前已核验目标原指纹、暂存已 `Sync` 且替换调用成功返回，无需再读盘；如希望额外防御性确认落盘字节，可在集成测试中做回读断言，而不是在每次工具调用热路径上重读最大 150 MiB 文件）。若返回 `fileCommitUnknown` 或 `fileCommitNotCommitted` 则按 §7.3 矩阵处理，绝不计算成功回执。

**工具侧目标存在性初检（第 4 步预检）与 CAS 的配合**：工具在执行开头先 `Lstat` 一次，若目标存在且 `in.Overwrite == false` 直接 `ReportToolNotStarted` 返回友好提示（大多数无需覆盖的正常冲突在这一步就友好返回，连暂存都不用做）；若 `in.Overwrite == true` 记录 `expectedHash` 传给 `commitBytesFile` 做最终保护。

### 7.5 `run_files` 字段与产物面板（`run_artifacts`）同步语义

#### 7.5.1 `run_files` 登记

`RunResultRepo.AddFile`（`internal/storage/run_result_repo.go:141-166`）已核对原文：

- 第 151–154 行先强制 `file.UndoState = ""`，仅当 `file.Source == "file_write"` 且满足 `AfterHash` 与 `DiffState` 条件时才设为 `"available"`；
- 第 157–160 行 `ON CONFLICT(run_id,workspace_path,relative_path,source) DO UPDATE SET ... WHERE excluded.diff_state <> ''`。

据此，`document_render` 调用 `recordFile`（注入签名与 `NewFileWriteWithRecorder` 的 `recordFile func(context.Context, *storage.RunFile) error` 完全一致）时传：

| 字段 | 值 | 依据 |
| --- | --- | --- |
| `RunID` / `WorkspacePath` | `rc.RunID` / `rc.Workspace` | 仅当 `rc != nil && rc.RunID != ""` 时登记（无 Run 直接调用场景安全跳过，与 `file_write.go:470` 一致） |
| `RelativePath` | `filepath.ToSlash(target.Relative)`（实际落盘路径，如 `output/周报.docx`） | 必须是 `filepath.IsLocal` 的相对路径；发生 PDF→DOCX 降级时用 `.docx` 实际路径 |
| `Source` | `"document_render"` | 非 `"file_write"`，故 `UndoState` 必为 `""`（不可撤销），且前端 `messageOutputs.ts` 的 `isReviewFile`（要求 `source === 'file_write'`）判定为 false |
| `DiffState` | `"excluded"` | 非空字符串，满足 `WHERE excluded.diff_state <> ''` 的 upsert 更新条件（同一路径重复生成会正确覆盖 `after_hash` 而不是插新行——唯一键是 `(run_id,workspace_path,relative_path,source)`）；不在 diff 审阅列表中出现 |
| `Diff` | `""` | 不写二进制垃圾 diff |
| `Added` / `Removed` | `0` / `0` | 不虚报行数统计 |
| `BeforeHash` | 覆盖场景传被覆盖文件的 `baseHash`，新建传 `""` | 审计用（仅存于 DB，不展示为可撤销 diff） |
| `AfterHash` | `afterSHA256` | 用于 `run_files` 记录最新内容指纹 |
| `UndoState` | 留空由 repo 置 `""` | 前端 `MessageOutputs.vue` 只在 `undoState === 'available'` 时显示撤销按钮（第 65 行）；`document_render` 因 `undoState` 为空，第 66 行 `undoLabel('')` 也返回 `""`，**不会**出现撤销或异常状态标签 |

**产生的前端与后端效果（逐项核对）**：

- 聊天消息下方“本次生成的文件”卡片（`outputs`）会出现该 `.docx` / `.xlsx` / `.pdf` 文件（`messageOutputs.ts:93-96` 的 `isReviewFile` 要求 `source === 'file_write'`，故 `document_render` 一律为 false → 进入普通交付文件列表）；
- 不会进入上方 `change-files` 变更列表（`MessageOutputs.vue:92-93` 只过滤 `isReviewFile` 为真的条目），因此**不会**出现 `MessageOutputs.vue:29` 那个只对文本变更显示的 `'无快照'` 标签（其 `metaLabel` 显示的是 `item.label` 如 `Word`/`Sheet`/`PDF` + 时间，见 `MessageOutputs.vue:110-113`），不显示撤销按钮，也不提供 `FileDiff`（`run_result_repo.go:197` SQL 本身限定 `source='file_write'`）；
- 无数据库迁移：不新增表、不改列、不动索引。

#### 7.5.2 右侧产物面板（`run_artifacts`）同步

一期刻意保持参数精简，**不给 `document_render` 加 `artifactId` 更新参数**：

- 入参只有 `PreviewInPanel *bool`（见 §7.1）。
- 生效条件：`PreviewInPanel` 显式为 `true` 且 `Output.ArtifactType != ""`（`docgen` 只为 `md` 返回 `"markdown"`、为 `html` 返回 `"html"`，其余格式 `ArtifactType == ""`），或 `PreviewInPanel` 为 nil 且 `Format == html`。
  - `md` 默认**不**同步面板（工作区 `.md` 文件本身就能通过右侧文件树点开预览，避免同一内容出现两份重复产物）。
- 同步动作：调用注入的 `artifactCreator` 回调（类型 `func(ctx context.Context, conversationID, runID, artifactType, title, content string) (artifactID string, err error)`，在 `app.go` 用闭包适配 `artifactMgr.Create`，使 `builtin` 无需 import `internal/artifact`）。`ArtifactRepo.Create` 内部已在同一事务写 `run_artifacts`（`artifact_repo.go:70-74` 已核对），因此产物也会出现在该 Run 的产物引用列表里。
- 同步内容来源：对于 `html`/`md`，`docgen.Render` 渲染时就已经在内存里有完整字符串——**不要重新读落盘文件再转码**；直接把 `Output.PreviewText`（`md` 为 Markdown 原文，`html` 为完整 HTML 字符串）作为 `content` 传入。
- 大小保护：同步面板前检查 `len(PreviewText) <= 2<<20`（2 MiB）；超出则跳过面板同步并追加一条非阻断 `Report.Warnings`（文件本身已经写好且证据完整）。产物面板是文本预览，不应被几 MB 的 base64 图片撑爆（含 base64 大图的 HTML 很常见！这点尤其重要：HTML 含内嵌大图超 2 MiB 时跳过面板同步并提示“HTML 文件较大（含内嵌图片），已跳过面板文本预览，可直接点击交付卡片打开文件”）。
- 会话归属与失败降级：新建产物天然属于 `rc.ConversationID` 与 `rc.RunID`，无跨会话问题；`Create` 失败只追加 warning 并记入 debug 日志（不含正文内容），**不影响已成功的文件结果**。

> 若用户后续要求修改这份文档，模型有两种方式：改 `DocumentIR` 后用 `document_render`（`overwrite=true`）重新生成工作区文件（推荐）；或若用户想继续迭代右侧预览产物文本，模型可调已有的 `save_artifact` 传 `artifactId` 更新预览版本（`save_artifact.go:47-62` 已支持归属校验与版本回切），但需理解 `save_artifact` 更新的是面板文本版本，不会改写工作区里的 `.docx`——`document-authoring` 技能文档中会把这一点写清楚，避免模型误以为改预览产物就改了 Word 文件。

### 7.6 M7 / 操作日志 / 工作项结算精确改动矩阵

以下每一行都对照已读取的源码核实。总原则：**扩展工具名分派与候选目标冲突准入，不放宽 `file_write` 的任何保护，不新增表或列，所有 SQL 保持参数化绑定**（遵守工程契约 §5.2、§5.7、§5.8）。

| 文件与位置 | 现状（已核实） | 改动内容 | 不改 / 影响说明 |
| --- | --- | --- | --- |
| `internal/tools/registry.go` `Entry` struct（约 line 40–80） | 无 `ValidateInput` | 新增 `ValidateInput func(ctx context.Context, argsJSON string) error` 字段与注释（见 §7.2） | 普通可选字段，未设置的工具行为完全不变 |
| `internal/tools/guard.go` `executeGuardedBusiness`（line 267–274） | 仅 `if e.Name == "file_write"` 预检 `ValidateFileWriteTarget` | 扩展为 `if e.Name == "file_write" \|\| e.Name == "document_render"` 做 `ValidateFileWriteTarget`；`e.Name == "document_render"` 额外拒绝 `filepath.IsAbs(in.Path)`；随后并列执行 `if e.ValidateInput != nil { ... reject(err) }` | 位于 `preHook`（line 276）与 `invokeJournaledTool` 之前；ADK、生产 PTC 桥与直接 `ExecuteGuarded` 都汇入 `executeGuardedBusiness`。`reject` 返回 `executed=false, err=nil`（除非包装了 `ErrOperationScope`，本工具 `ValidateInput` 禁止包装该错误） |
| `internal/app/app.go` `artifactMgr` 与 `save_artifact` 注册之后（`app.go:463` 与 `app.go:468` 之后；`registerBuiltinTools` 在 `app.go:262` 调用时尚无 `artifactMgr`） | 已有 `toolReg`、`runResultRepo` 与新建好的 `artifactMgr` | 构造 `docgen.NewEngine`（注入生产 `CommandRunner`）与 `builtin.NewDocumentRender(workspace, engine, runResultRepo.AddFile, createArtifactFunc)` + `builtin.NewDocumentRenderValidator(workspace, engine)`，`toolReg.Register(tools.Entry{... Effect: EffectReported, Risk: RiskMedium, PostExecutionReview: PostExecutionReviewNever, ValidateInput: ...})`；`app.go` 同步 `import "walle-agent/internal/docgen"`（依赖方向 `app → docgen` 合法） | 不调 `RegisterFullAccessBuiltin`，`fullAccessBuiltin=false`；`builtin` 工具通过注入回调 `createArtifactFunc func(ctx, cid, rid, typ, title, content string) (string, error)` 新建产物并只拿回 `artifactID` 字符串，不 import `internal/artifact`（`app` 闭包内适配 `artifactMgr.Create` 的返回值），符合包依赖方向 |
| `internal/tools/task_effect.go` `task_effect.go:340-343` `targetPath` | `if entry.Name == "file_write" && rc.FullAccess == nil { targetPath = effectTargetPath(receipt.evidence.Path) }` | 改为 `if (entry.Name == "file_write" \|\| entry.Name == "document_render") && rc.FullAccess == nil { targetPath = effectTargetPath(receipt.evidence.Path) }` | `BeginOperation` 的 INSERT（`task_operation_repo.go:378-381`）不写 `target_path`，该列只由 `FinishOperation` → `updateTaskOperation`（line 506）写入。此改用于规范化目标与审计；**不能把它描述成交付 pinning 的唯一必要条件**，因为 `LatestTaskWrites` 在 `TargetPath` 为空时会回退解析 `Evidence.Path`（`task_operation_repo.go:74-81`）。成功/失败回执仍必须填规范化的 `evidence.Path` |
| `internal/tools/task_effect.go` line 217–242（`BeginOperation` 入参构造） | 仅 `file_write` 计算 `target`；`invokeRecordedEffect` 只接收单个 `target` | 为 `document_render` 解析规范化请求路径；`format=pdf` 且允许 `fallbackFormat=docx` 时再计算 `.docx` 候选路径，去重后作为 `ConflictTargetPaths` 传入 `invokeRecordedEffect` → `TaskOperationInput.ConflictTargetPaths`。`TargetPath` 对 `document_render` 可保持空（INSERT 不落该列） | 新字段只参与写冲突准入，不写数据库、无迁移；同时覆盖“请求 `.pdf` 但执行时降级为 `.docx`”的候选目标，避免 fallback 绕过原冲突 |
| `internal/tools/task_effect.go` `ErrTaskWriteConflict` 返回分支（line 303–305） | 所有工具共用“读取当前版本/oldText 重放”的 `file_write` 文案 | 为 `document_render` 增加固定文案：“目标文件存在未解决的写冲突，请先读取当前版本并完成原 file_write 冲突恢复或接受失败，再重新生成。”仍返回 `(text, false, nil)`，不把冲突转换成 `OperationRejection` | 只改模型可见指导，不改既有冲突状态机；`document_render` 不能自行 supersede/accept 原 `file_write` 失败 |
| `internal/tools/task_effect.go` `fileOperationKey`（line 393–446） | `file_write`、`shell_exec` 特判，其余走规范化 JSON 哈希 `effectKey(workspace, entry.Identity, canonicalArgs)`（line 437–445） | **不改**（走默认分支） | 默认分支用 `json.Decoder.UseNumber` + `json.Marshal` 规范化 JSON（字段排序稳定）。**只有已进入 journal 的执行失败**才会让相同 `operation_key` 累积并触发三次熔断；准入前拒绝零操作行，不参与该计数。修改 IR/标题/overwrite 等任一参数会产生新 key |
| `internal/tools/task_effect.go` 失败修正提示 | `receipt.status == TaskOperationFailed && callErr == nil && !notStarted` 时自动向非空返回文本追加 `appendOperationFailureCorrectionNotice(out)`（已标 `notStarted` 的前置失败说明不重复追加） | **不改**（自动受益） | 因此工具业务失败（非未启动前置拒绝）返回 `(中文原因, nil)` 时框架会自动附上“工具执行失败/请修正参数后重试”的提示；切勿返回非 nil 的 `ErrToolRejected` |
| `internal/tools/task_effect.go` line 366、371–381 | `ErrToolRejected` → `*OperationRejection`；`Unknown && PostExecutionReviewRequired` → `ErrOperationOutcome`；`file_write` 的 `replacementOperationId` 提示与 `Unknown` 包装 | **不改** | `document_render` 设 `PostExecutionReviewNever`（`ReviewRequired=false`）、工具内 `Unknown` 分支返回 `callErr == nil`：因此不触发 line 372 的 `ErrOperationOutcome`，不触发 line 359 的 `ErrToolRejected` 分支，也不触发 `taskOperationReviewBlock` 的 unknown 阻塞（`operation_review.go:89-96` 只拦 `ReviewRequired` 的 unknown）。完全符合契约 §5.7 line 153“普通工具的 `unknown` 仅作为审计和恢复事实，不自动使 Run、任务或工作项进入待核验” |
| `internal/storage/task_operation_repo.go` `LatestTaskWrites`（line 68–95） | line 71 `if op.ToolName != "file_write" \|\| op.Status != TaskOperationSucceeded` | 改为 `if (op.ToolName != "file_write" && op.ToolName != "document_render") \|\| op.Status != TaskOperationSucceeded` | **必须改**：生产调用方只有 `captureDelivery` 与 `validateCompletionFiles`，同步扩展后两侧都会纳入文档，不会因单侧扩展造成 `matched != len(proofs)`；若漏改，两侧会**一致地省略**文档，导致交付证据缺失而不是数量匹配错误。`TargetPath` 为空时仍回退 `Evidence.Path`。`latest` 按 `ResultRevision` 取最大，同一目标多次生成取最后一次成功结果 |
| `internal/storage/task_operation_repo.go` `TaskOperationInput` 与 `BeginOperation` 冲突准入（line 98–105、213–286） | `TaskOperationInput` 只有单个 `TargetPath`；冲突查询只在 `input.ToolName == "file_write"` 时执行 | 新增仅内存字段 `ConflictTargetPaths []string`；在既有 `file_write` 冲突块之后为 `document_render` 增加参数化查询：同一 task 下 `conflict_version<>''`、`accepted_failure=0`、`superseded=0`、`status IN ('failed','retry_authorized')`、无 `retry_of` 且 `target_path=''` 或命中任一候选路径时，返回 `ErrTaskWriteConflict`。`file_write` 原有逻辑一行不改 | **必须改**：否则模型可用 `document_render(format=md, overwrite=true)` 绕过未决 `file_write` 冲突，覆盖受保护文件后仍被原冲突阻塞。新工具不创建冲突，但必须尊重已有冲突；候选路径覆盖 PDF→DOCX fallback。无新表/列/迁移 |
| `internal/storage/task_operation_repo.go` `BeginOperation` 其余分支（line 195–197、301–318、334–395） | `RunSourcePlanGeneration` 拒绝；`status='unknown' AND review_required=1` 阻塞；`retryRejected` 对 `failed && not_started` 允许原位重试；`priorStatus==succeeded` 时插入新行 | **不改** | `document_render` 恒 `review_required=0`；`failed && not_started` 的同 key 重试走 `retryRejected`；先前 `succeeded` 的同参数重新生成会插入新 operation 行，天然支持重新生成覆盖修复。保持 `KeyVersion=0`（不填 `LegacyOperationKey`） |
| `internal/storage/task_operation_repo.go` `FinishOperation`（line 466–475 `ConflictVersion` 校验；line 486 `settleAutomaticSupersessions`；line 518–521 `remains`） | `ConflictVersion` 仅 `file_write`；自动替代 supersede 仅 `file_write`/`shell_exec`；`remains` 只看 `pending`/`unknown(review_required=1)`/`retry_authorized` | **全部不改** | 因此工具内**禁止调用 `ReportWriteConflict`**（否则 `input.ConflictVersion != ""` 在 line 467–469 直接 `ErrTaskConflict` 写库失败）。不加入 `settleAutomaticSupersessions`（`document_render` 失败不自动 supersede 其他失败，也不需要——`HasKnownFailures` 已使其不阻塞完成）。`remains` 本来就不受 `failed` 行影响 |
| `internal/storage/task_terminal_repo.go`（line 169–175） | `SELECT EXISTS(... WHERE task_id = ? AND tool_name = 'file_write' AND status IN ('succeeded','verified_applied') AND superseded = 0)` → `facts.HasSuccessfulFileWrite` | 改为参数化：`WHERE task_id = ? AND tool_name IN (?, ?) AND status IN ('succeeded','verified_applied') AND superseded = 0`，绑定参数 `task.ID, "file_write", "document_render"` | 作用：`workitem/terminal.go:38` 空清单分支中，真实生成了文档的任务不会被误判为“纯副作用记账任务”而置 `ConversationTaskEnded`（应置 `Completed` 走 `TaskComplete` 交付闭环或保持 `Ready`）。遵守 §5.2 参数绑定，无字符串拼接 SQL |
| `internal/workitem/operation_review.go` `DecideTaskOperationReview`（line 46–62） | line 54 `if operation.ToolName == "shell_exec"` → `HasKnownFailures=true; continue`，其他非冲突 failed 走 line 60–61 `decision.Settled = false` | line 54 改为 `if operation.ToolName == "shell_exec" \|\| operation.ToolName == "document_render"`；line 51 的 `hasWriteRejection` 判断保持 `operation.ToolName == "file_write"` 不变 | **必须改且只需改这一处**：改后 `document_render` 的 `failed`（含 `not_started=1` 与运行时失败）只设置 `HasKnownFailures=true` 作为审计事实，`decision.Settled` 保持 `true` → `TaskComplete` 不再因一次失败生成而被永久卡死（契约 §5.7“普通已知失败仅作为审计事实，不单独阻塞完成”）。同时不会误入 line 51/70–72 的 `verify_write` 分支（那分支只针对 `file_write` 写拒绝）。同键 3 次连续失败熔断（line 121–274，`document_render` 因 `ToolName != "file_write"` 走 `generalHit` → `RunFailureOperationFailedRepeated`、`AllowSupplement: true`）依然完全生效，不会被本条改动绕过！ |
| `internal/workitem/terminal.go`（line 38–40） | `HasKnownFailures` 只在空清单 `ConversationTaskEnded` 判定中作为排除项使用 | **不改** | `document_render` failed 设 `HasKnownFailures=true` 的效果与 `shell_exec` 完全一致：避免“清单为空但确实尝试过交付且失败”的任务被当作无意义记账任务静默 `Ended`（保持 `Ready` 待继续或处理），语义准确 |
| `internal/agent/task_workspace_reconcile.go`（line 67–107） | 遍历所有 `status == succeeded` 的 op，解析 `receipt.Path`+`receipt.SHA256` 并 `filepath.IsLocal` 过滤后调 `inspectTaskFile` 核验指纹 | **不改**（自动受益） | 已核实此处不限 `tool_name`！只要 `document_render` 成功回执带相对 `Path` 和 `SHA256`（§7.3 成功回执步骤已保证），跨 Run 工作区漂移检查会自动把 `.docx/.xlsx/.pdf` 纳入核验。若外部修改了已交付 `.docx`，`inspectTaskFile`（`task_workspace_reconcile.go:167–187` 逐级 `Lstat` 拒 symlink + 流式哈希）会将其标记为 `EvidenceStale` |
| `internal/agent/task_completion.go` `captureDelivery`（line 101–112 stale 分支） | `op.EvidenceStale` 时要求本轮 `reads` 中有该路径的读取哈希（`file_read` 文本读取记录） | **不改逻辑**；在模型提示/返回文案中给出明确出路（见下） | 二进制 `.docx` 被外部改动标为 `EvidenceStale` 时，`file_read` 无法提供文本读取哈希，此时模型若直接 `TaskComplete` 会收到 `errDeliveryChanged`。**恢复路径已验证可行**：模型重新调用 `document_render`（`overwrite=true` 重新生成该文件）→ 因先前 `succeeded` 不阻塞新行（`BeginOperation` line 306–315），会产生一条新的、`EvidenceStale=false`、`ResultRevision` 更高、`SHA256` 为最新内容的 `succeeded` 记录 → `LatestTaskWrites` 选中新记录 → `captureDelivery` 直接走 line 113 `inspectTaskFile` 成功闭环！这条恢复路径写进 `document_render` 返回文本与 `document-authoring` 技能（“若提示文件已被外部修改/交付证据失效，请用 overwrite=true 重新生成该文档后再次提交完成”），无需改 `captureDelivery` 或伪造 `reads` |
| `internal/storage/task_completion_repo.go`（line 300、407 等 `correctedOperations`/`acceptedFailureOperationIds` 仅接受 `file_write` 处） | `correctedOperations` 与显式 supersede 只服务 `file_write` 冲突/写拒绝结算 | **不改** | 因为 `document_render` 业务失败已按 `HasKnownFailures` 归为不阻塞完成（上面的 `operation_review.go` 改动），模型**不需要**也不应该对 `document_render` 传 `correctedOperations`/`acceptedFailureOperationIds`/`supersededOperationIds`。`document-authoring` 与工具失败提示文案中都写明：“文档生成失败无需在 TaskComplete 中填写 superseded/corrected 参数，修正参数后直接重试生成或跳过并在总结中说明即可”。这一点至关重要，避免模型按 `file_write` 习惯传参触发 `ErrTaskConflict` |
| `internal/storage/run_result_repo.go`（`AddFile` line 151–154、`FileDiff` line 196–198）及 `file_snapshot.go` 快照/撤销 SQL | 撤销可用性、diff 查询均限定 `source='file_write'` | **不改** | 二进制文档一期明确不支持快照撤销与文本 diff，语义一致 |

**是否需要同步修改 `.rule/engineering-contract.md` 条款？**
`document_render` 的 M7/存储/错误链改动本身不需要修订工程契约：SQL 参数化、已知失败/Unknown 区分、日志脱敏、完全访问白名单与 PDF 超时错误链均按现有条款设计。`.rule` 常规变更仅限独立 `rule` commit 的 `package-structure.md` 新包登记与 `contract-index.md` 索引。**已确认的实施前提**：M0-2 增加 §10.1 GUI 导出澄清；M-1 先解决格式基线；M-2 先修复主根目录身份。完成前不得宣称“全契约无冲突”。

### 7.7 预设可见性、系统提示词与内置技能 `document-authoring`

#### 7.7.1 各预设（Preset）行为矩阵

基于已核对的 `internal/agent/presets/*.json`：

| 预设 | `tools` 配置 | 是否默认获得 `document_render` | 说明 |
| --- | --- | --- | --- |
| `standard`、`ptc`（以及 legacy `auto`） | `["*"]` | **是** | 主力使用场景。`ptc` 通过 `run_program` 调用时同样走 `executeGuardedBusiness` → 受 `ValidateInput`、审批、journal 全链路约束 |
| `minimal` | 精简列表（不含 `document_render`） | 否 | 保持极简预设定位，不改 `minimal` |
| `creator` | 显式列表（刻意不含 `file_write`） | 否（一期默认不加） | 创作者预设原本刻意收窄写文件能力；是否给 `creator` 开放文档生成作为 §14.3 待确认决策项（开放也只需在 `creator.json` `tools` 加 `"document_render"`） |
| `plan` | `file_read, dir_list, grep` | 否 | 规划模式只读；即使模型幻觉调用，`Plan` 工具白名单拦截 + `BeginOperation` 对 `RunSourcePlanGeneration` 拒绝双保险 |
| `chat` | `[]` | 否 | 纯对话无工具 |
| 目标模式（Goal） | 使用主会话预设允许工具集 | 随主预设 | 与普通 Run 一样受任务/交付证据链管理；`standard` Goal 可生成并纳入父任务交付 |
| 子 Agent（`task`/`task_batch`） | 默认 `minimal`；只有显式 `presetId` 才可选其他预设 | **一期始终否** | 子 Run 不配置父任务 OperationJournal/交付证据，且可能没有任务目录身份保护。即使显式 standard，也在 `buildRunTools` 过滤掉 `document_render`；未来证据交接须单独立项 |

**来源限制**：`document_render` 只在 `managesConversationTask(options)` 为真的来源装配（普通 chat、Goal、非 Plan 的计划实施）；`subagent`、后台 `task`、`compare`、`goal_criteria`、计划生成等即使预设为 `*` 也在 `buildRunTools` 过滤，避免出现“文件已写但无父任务 OperationJournal/交付证据”的旁路。

**非交互/远程/自动化来源**：若被允许的来源处于非交互模式且没有可用审批服务，按 `guard.go:295-299` 既有逻辑，`NeedsApproval(RiskMedium)` 为 true 时返回 `[工具调用已拒绝] 审批服务不可用` 并 `progress.block("unavailable")`（安全默认拒绝）；用户若期望无人值守生成，可设 `PermAuto` 或提前审批记忆。文档不新增绕过审批的特殊通道。

#### 7.7.2 系统提示词微调（`internal/agent/engine.go:1681-1683`）

现状是固定提示：“工作区文件的创建与编辑统一使用 file_write。… Shell 用于构建、测试和只读检查，不要通过脚本、重定向或原地替换命令改写交付文件。”——如果不加条件地保留“**统一**使用 `file_write`”，模型会被这句话强引导去把 DOCX 写成文本或拿 Python 脚本生成，架空新工具。

**改法**：在 `engine.go` 组装系统提示的位置，根据 `runTools.allowedTools["document_render"] != nil`（正常路径已等价于非完全访问）条件化追加。完全访问模式下 `preset.Tools` 在装配前就被替换为 `access.scope.ToolNames`（`engine.go:692-700`），`document_render` 不在其中，因此不会进入 `runTools.allowedTools`，也不需要依赖 `admitFullAccess` 来拒绝：

- 当 `document_render` 可用时，把原句调整为：“文本工作区文件的创建与编辑统一使用 file_write；**生成 Word（.docx）、Excel（.xlsx）、PDF、PowerPoint（.pptx）或结构化 HTML 文档时使用 `document_render`**，传入符合内置 `document-authoring` 技能约定的结构化 JSON，不要通过 shell 脚本、Python 临时脚本或 base64 重定向拼造 Office 文件。Shell 用于构建、测试和只读检查，不要通过脚本、重定向或原地替换命令改写交付文件。生成的二进制文档不支持快照撤销与文本 diff，覆盖前请确认路径或使用 overwrite=true。”
- 当 `document_render` 不在允许工具集时，保持原文**逐字不变**（保证未启用该工具的预设零提示词回归）。
- 同步检查是否有针对完全访问会话的提示分支，确保完全访问下不加入 `document_render` 引导。模型若幻觉调用该名称，生产路径走 `run_tools.go:31-57` 的 unknown/capability handler，返回“工具不在本轮可用列表/未启用”；**不会**走到 `admitFullAccess`。`admitFullAccess` 对非白名单 Entry 的拒绝只作为守卫层单测覆盖，不能冒充 Engine E2E 的生产路径。

#### 7.7.3 内置技能 `document-authoring`

**位置**：`internal/skills/builtin/document-authoring/SKILL.md`（复用 `internal/skills/skills.go:19` 的 `//go:embed all:builtin` 自动发现机制，无需改 embed 代码；frontmatter 对齐现有 `name`、`description`，并新增本技能专用的 `required_tools: ["document_render"]`）。**必须同时实现技能索引的工具可用性过滤**：`skills.Skill`/`skills.Summary` 增加可选 `RequiredTools []string`（YAML `required_tools`，JSON 标签用 `json:"-"`，避免把内部工具依赖元数据泄露到 Wails DTO/绑定）；`Registry.Index()` 保留该元数据；`agent` 在注入技能索引时按本轮**实际允许工具名**过滤（空列表表示无限制，非空表示全部满足），完全访问的 instruction digest 也使用 `access.scope.ToolNames` 的同一过滤结果。否则新增技能会泄漏到 `minimal`/`plan`/`creator` 与完全访问提示中。

**SKILL.md 内容大纲（控制在精炼实用的长度，正文约 250–400 行以内，避免过度占用上下文）**：

1. **适用场景与工具选择**：何时用 `document_render`（`.docx` 报告/合同/方案、`.xlsx` 表格/清单/台账、`.pdf` 正式交付、`.pptx` 演示文稿、带排版样式的 HTML 报告），何时用 `file_write` 直接写普通 `.md` / `.txt`（普通纯文本不必走 `document_render`，除非明确要排版成 HTML 预览）。明确禁止用 `shell_exec` + Python/openpyxl/python-docx/python-pptx/ReportLab/LibreOffice 脚本替代（除非用户明确要求用 Python 处理复杂既有表格逻辑——那种情况走正常 shell 审批与只读检查流程）。
2. **最小可运行示例**：`document`（一份带标题、两个小节、一张 3 列表格、一段引用的中文报告 `DocumentIR`）、`workbook`（含一个文本列、两个数值列、一个 `formula` 列的 `WorkbookIR`）与 `deck`（含标题页、正文页、图片页的 `DeckIR`）完整 JSON 各一份，模型可直接照抄改字。
3. **`DocumentIR` 字段速查与易错点**：`schemaVersion` 必须写 `1`；每个 block 必填 `type`；`text` 与 `runs` 互斥（`text` 里不要写 Markdown 语法如 `**粗体**`，需要粗体用 `runs`；`code` block 除外保留原文）；`list.items` 支持字符串或 `{ "text": ..., "level": ... }`（与 §4.2 最终 schema 定义一致，SKILL 例子必须与代码校验规则严格同步）；`table` 用 `header` + `rows`，行列数要一致；图片 `path` 只能是工作区相对路径的 PNG/JPEG（不能填 URL、不能填宿主绝对路径）；超链接 `link` 只支持 `http(s)://` 与 `mailto:`。
4. **`WorkbookIR` 与公式规则**：`sheets[].name` 不可重复、不能含 `[]:*?/\`；每列 `columns[i].title` 就是表头，数据放 `rows`（每行长度等于 `columns` 数）；**列级公式写在 `columns[i].formula`**，使用占位符 **`{row}`** 表示该行实际 Excel 行号（例如 `"formula": "=B{row}-C{row}"`，数据从第 2 行开始时第 2 行实际写入 `=B2-C2`、第 3 行写 `=B3-C3`）；**定义了 `formula` 的列，其 `rows` 里对应位置必须写 `null`**（不能省略该行元素、也不能填数字）；另外非 `csvPath` 的内联 `rows` 中支持单元格显式公式对象 `{"formula": "=SUM(B2:B10)"}` 用于合计行；普通文本即使以 `=`、`+`、`-`、`@` 开头也会作为纯文本安全写入；显式公式只允许 §4.3 白名单函数，禁止 `WEBSERVICE`/`HYPERLINK`/DDE/外部工作簿引用，前导 `=` 可省略；超过 15 位有效数字的编号必须写字符串。`csvPath` 指向工作区已存在的 UTF-8 CSV（`hasHeader: true` 默认跳过首行，列名一律以 `columns[i].title` 为准），适合几千行以上数据，不要把几万行硬塞进 JSON 参数；**CSV 模式一期只支持纯数据，不支持 `columns[].formula`**，数值列写裸数字、日期列写 `YYYY-MM-DD`、百分比写比例值（如 `0.125`），需要计算结果时先在 CSV 中准备好。
5. **模板与主题**：`template` 在 `docx` 可填 `"default"` / `"report-cn"` / `"compact"`，或工作区里用户提供的 `.docx` 样式模板相对路径；`xlsx` 可填 `""` / `"default"` / `"compact"`；用户 `.docx` 模板里的普通正文会被当作样例替换掉，如需保留模板固定段落应在模板里放 `{{walle:body}}` 标记，或提前告知用户模板的正文不会保留。不要拿 `.docm`、`.xlsm`、`.dotm` 宏模板来生成（工具会拒绝）。
6. **PDF 与降级说明**：`format="pdf"` 依赖本机安装 LibreOffice（未安装且未传 `fallbackFormat="docx"` 时，工具会在执行前直接拒绝并提示，不会留下失败操作记录）；传入 `fallbackFormat="docx"` 可在无 LibreOffice 时改交付 `.docx`——此时**必须**在最终回答里如实告诉用户“当前环境没有 PDF 转换组件，已改为交付 Word 版本（.docx）”，绝不能把 `.docx` 说成 PDF。`docx`/`xlsx` 的页码/目录字段在 Word/WPS 打开时会提示更新域；通过 LibreOffice 转的 PDF 若目录页码未刷新，属已知限制，可用 LibreOffice 打开后更新域再导出。
7. **覆盖、冲突与重试纪律**：
   - 默认 `overwrite=false`：目标已存在会被写前拒绝；确认用户要覆盖同名文件时传 `overwrite=true`；不确定时换文件名（如 `报告-v2.docx`）。
   - 若返回“目标文件在生成期间被其他程序修改（例如正在 Word 中打开编辑）”，不要硬覆盖，换一个新文件名生成并告知用户，或请用户关闭后重试。
   - 参数校验被拒（`[工具调用已拒绝] ...`）时**仔细阅读聚合错误列表**（会一次列出所有 JSON 路径与原因），一次性改对后重试，不要一次只改一个字段反复试错。
   - 普通生成失败**不要**在 `TaskComplete` 里传 `supersededOperationIds` / `correctedOperations` / `acceptedFailureOperationIds`（这些只用于 `file_write` 冲突结算）；文档生成失败不阻塞任务完成，修正后重试或如实说明跳过原因即可。**已进入执行阶段**的完全相同参数不要连续原样重试超过 2 次（第 3 次同键失败会触发 M7 熔断）；准入前校验拒绝不产生操作记录，相同错误原样重复由每 Run 的 no-progress guard 兜底，应立即读错误并修正而不是重复撞同一条。
   - 若已交付的文档后来被外部修改导致交付证据失效（`TaskComplete` 提示文件已变化），用 `overwrite=true` 重新生成该文档一次即可刷新交付指纹后再提交完成。
8. **二进制文档限制说明**：`.docx`/`.xlsx`/`.pdf` 没有文本 diff 预览、聊天卡片不提供“撤销”按钮（卡片只显示生成结果，不显示 `'无快照'` 或假 diff 统计）；修改已有用户上传的复杂 Word 文件（保留原文仅改某段）不是 `document_render` 的用途——它做的是按 `DocumentIR` 生成新文档（或用模板壳生成）。不要把用户的重要原稿直接 `overwrite=true` 覆盖掉，默认另存新文件名。
9. **面板预览与 `save_artifact` 的分工**：`PreviewInPanel` 用于让 HTML 立刻在右侧产物面板展示（HTML 内嵌大图片超过 2 MiB 时不会自动同步面板，可在右侧文件树中用浏览器打开工作区 `.html` 文件）；若之后用 `save_artifact` 更新了面板文本版本，记得它只改面板预览，工作区 `.html`/`.md` 文件仍需用 `document_render`（或 `file_write`）同步改写，反之亦然。

**预设技能语义已核实，不再保留为实施期疑问**：当前 `preset.Skills` 只被解析/克隆，`engine.go:1163-1170` 只要 `len(preset.Tools)>0` 就注入全部启用技能，**不读取 `preset.Skills`**；因此现有 `"skills": []` 既不是“禁用全部”也不是“白名单为空”，对提示词没有实际约束。不要通过给 `standard.json`/`ptc.json` 添加技能名来解决问题。M2 必须按上述 `required_tools` 元数据 + 本轮实际工具集过滤索引，并为 `standard`/`ptc`、`minimal`/`plan`/`creator`、完全访问三种提示词快照补回归测试。工具 `description` 与 `ValidateInput` 错误消息仍须做到“不加载技能也能用对”：浓缩写清 `schemaVersion:1`、blocks 类型枚举、`document`/`workbook` 二选一、公式入口与 CSV 限制、图片相对路径、失败无需 supersede 等关键规则。

## 8. 服务层、Wails 绑定与前端交互（打开 / 另存为 / 定位 / 卡片展示）

### 8.1 现状缺口（已核实源码）

- `FileService`（`internal/services/file_service.go:111-117`）现有外部打开入口只有 `OpenWorkspaceTarget(conversationID, target string) error`（`internal/services/file_service_open.go:14-20`），其中 `target` 是**封闭枚举** `editor | explorer | terminal | git_bash`，只打开整个工作区根目录，**不能打开具体文件**。因此**不要**扩展 `OpenWorkspaceTarget` 让它接收文件路径——那会破坏它的枚举 switch 白名单语义，必须新增独立方法。
- `ReadFileAsset`（`file_service_asset.go:49-62`）只读图片资源，二进制 Office/PDF 走文本预览必然失败。
- 前端 `MessageOutputs.vue:120-126` 的 `open(item)` 对所有非 artifact 卡片一律调 `workspaceStore.openPrimaryFile(item.path)` → 进入 `FileTreePanel.vue` 文本预览 → 报“该文件是二进制文件，无法进行文本预览”。此外卡片也没有“另存为”按钮，用户生成的 `.docx` 想拷到桌面或 U 盘很不方便。

### 8.2 `FileService` 新增方法签名与行为契约

新增文件 `internal/services/file_service_export.go`（通用校验与导出流），平台默认程序打开实现放在既有命名规则对应的 `file_service_open_<goos>.go`，并同步更新 `file_service_open_other.go` 的 other-GOOS stub，保证四平台矩阵之外的 GOOS 也能编译。

**前置阻塞项（§14.7，已确认 M-2）**：现有 `openPathAtRoot` 只重新解析路径并 `os.OpenRoot`，**没有持久化主工作区目录身份**，不满足契约 §5.4。M-2 先完成独立身份持久化/复核改造，再让 `openPathAtRoot` 返回已绑定身份并验证 `os.SameFile`/平台 identity；完成前本节方法不能上线。

方法签名保持**只针对主工作区**（因为 `document_render` 只写主工作区相对路径，与 `ReadFileAsset(conversationID, path)` 双参数风格一致，前端调用简单）：

```go
// OpenWorkspaceFile 用系统默认关联程序打开主工作区内的指定普通文件（仅限用户点击交付卡片触发）。
func (s *FileService) OpenWorkspaceFile(conversationID, path string) error

// RevealWorkspaceFile 在系统文件管理器中定位并显示主工作区内的指定文件（不写出文件到工作区外）。
// 参数与源文件范围校验与 OpenWorkspaceFile 完全一致，同样只处理主工作区普通文件。
func (s *FileService) RevealWorkspaceFile(conversationID, path string) error

// ExportWorkspaceFile 将主工作区内指定文件流式复制导出到用户在系统另存为对话框中选择的绝对目标路径。
// 该方法固定在 M3 实现；§10.1 的 GUI 导出澄清由 M0-2 独立规则提交落地。
// targetPath 由受控前端在 Dialogs.SaveFile 返回后传入；后端验证其为绝对路径，但无法证明调用者确实经过对话框。
// 安全模型信任当前应用前端代码，不防御已有本机 DevTools/宿主权限的用户；模型与 Agent 工具不能调用本 Service。不写 run_files。
func (s *FileService) ExportWorkspaceFile(conversationID, path, targetPath string) error
```

**错误可见性**：三个 public 方法对预期失败返回固定中文类别错误（路径无效/工作区已变化/文件不存在/类型不支持/目标不可写/已取消），底层 cause 只进入 §4.3 允许的脱敏日志；前端不拼接 Wails 原始 error，避免宿主路径泄露。

#### `OpenWorkspaceFile` 执行步骤

1. `op, err := beginServiceOperation(s.lifecycle, context.Background())` → `defer op.Done()`；空 `conversationID`、`filepath.IsAbs(path)`、NUL 或非 `filepath.IsLocal(path)` 在调用 `openPathAtRoot` 前拒绝，返回固定中文类别错误。
2. 使用 §14.7 修复后的主根身份解析入口打开 `root` 与 `relPath`，`defer root.Close()`；身份不符时返回固定“工作区目录已变化，请重新打开项目”错误，不回退默认根。
3. 逐级 `lstatRegularFileAsset(root, relPath)` 拒 symlink/Junction/非普通文件，再 `root.Open(relPath)`，`file.Stat()` 校验 `Mode().IsRegular() && os.SameFile(info, openedInfo)`。**保持该文件句柄打开到平台启动调用返回**：Windows 的 `os.Open` 不共享删除，可阻止路径在核验后被改名/替换；POSIX 仍存在本地并发进程换路径的残留窗口，按威胁模型明确记录，不宣称完全消除 TOCTOU。
4. **一键执行安全限制采用白名单而非黑名单**：仅允许 `.docx`、`.xlsx`、`.pdf`、`.pptx`、`.odt`、`.ods`、`.odp` 调用系统默认程序；`.docm`/`.xlsm`/`.pptm`/`.xltm` 等宏格式、旧版二进制 Office、`.exe`/`.bat`/`.ps1`/`.lnk`/`.url`/`.appref-ms`/`.reg`/未知扩展名一律拒绝。返回固定文案“该文件类型不支持在聊天卡片中直接打开，请在右侧文件树中定位后自行核对”。
5. 计算 `absPath := filepath.Join(root.Name(), filepath.FromSlash(relPath))`，启动前再比对 `os.Stat(absPath)` 与已打开句柄身份；不一致则拒绝。该复核只能缩小窗口，不能替代第 3 步的持句柄与逐级 Lstat。
6. 调用可注入的 `s.openFileDefaultApp`（`func(workspace, absPath string) error`，nil 时回落平台函数）；fake 只捕获参数，不真启动 Office。**UI 语义是“已发起打开请求”**，不代表默认应用已成功加载文档；后续启动失败由平台启动器退出码/诊断记录说明。

平台默认打开实现 `openLocalFileDefaultApp(workspace, absPath string) error`：

- **Windows**：使用已在 `file_service_open_windows.go` 直接依赖的 `golang.org/x/sys/windows`（已核实 `go doc` 存在 `windows.ShellExecute(hwnd Handle, verb *uint16, file *uint16, args *uint16, cwd *uint16, showCmd int32) (err error)`）：
  - `filePtr, err := windows.UTF16PtrFromString(absPath)`；转换失败返回固定“路径无效”错误，不忽略 error。
  - `err := windows.ShellExecute(0, nil, filePtr, nil, nil, 1 /* SW_SHOWNORMAL */)`（`verb=nil` 走系统默认 verb，比硬编码 `"open"` 更兼容特殊默认动作）；
  - x/sys 封装在返回值 ≤ 32 时已返回非 nil `err`；若 `err != nil` 包装为 `fmt.Errorf("无法调用系统默认程序打开文件（可能未安装对应的 Office/WPS/PDF 阅读器）: %w", err)`。
  - 不用 `cmd /c start`（避免 `start` 对带 `&` 路径的引号陷阱以及 `cmd` 窗口闪烁）。
- **macOS**：构造 `exec.Command("open", absPath)` 后调用统一 `startDetachedProcess(cmd)`。
- **Linux**：构造 `exec.Command("xdg-open", absPath)` 后调用统一 `startDetachedProcess(cmd)`；无 `xdg-open` 时返回固定“系统未配置文件打开器”错误。
- 统一私有辅助签名为 `startDetachedProcess(cmd *exec.Cmd) error`：设置 `cmd.Dir`，`Stdin/Stdout/Stderr` 保持 `nil`（Go 会直接使用 `os.DevNull`，不要用 `io.Discard` 创建额外管道与复制 goroutine），`cmd.Start()` 成功后 `go func() { _ = cmd.Wait() }()` 回收；UI 只表示“已发起”。`Wait` 的退出码可记脱敏 debug，不把原始 stderr 返回前端。`OpenWorkspaceTarget` 原有行为不改。

#### `RevealWorkspaceFile` 执行步骤（零契约争议的替代/补充入口）

1. 与 `OpenWorkspaceFile` 相同的主根身份、相对路径、逐级 Lstat、`os.SameFile` 与持句柄复核；不启动默认应用，因此不受直接打开格式白名单限制（在文件管理器中选中 `.ps1` 不等于执行它）。
2. 调平台 `revealLocalFile(workspace, absPath string) error`（同样支持 `s.revealFile` 函数字段测试注入）：
   - Windows：`cmd := exec.Command("explorer.exe", "/select,"+absPath); cmd.Dir = workspace; startDetachedProcess(cmd)`（`/select,` 与路径作为单一 argv 元素，不经 shell；含空格/中文/`&` 的定位行为列入真机验收）。
   - macOS：`cmd := exec.Command("open", "-R", absPath); cmd.Dir = workspace; startDetachedProcess(cmd)`。
   - Linux：`cmd := exec.Command("xdg-open", filepath.Dir(absPath)); cmd.Dir = workspace; startDetachedProcess(cmd)`（Linux 桌面无跨 DE 统一的“选中文件”协议，打开所在目录是通用稳妥做法）。
3. 不写工作区外任何文件、只向系统文件管理器传递一个位于工作区内部的只读路径，**严格符合现有 §10.1 字面，无需任何 `.rule` 修改**。

#### `ExportWorkspaceFile` 执行步骤（M3 固定实现）

1. 参数快速校验：`strings.TrimSpace(targetPath) == ""` 或 `!filepath.IsAbs(targetPath)` → 固定错误“导出目标必须是用户选择的绝对路径”；NUL → 固定“导出目标无效”；`path` 必须是非绝对、`filepath.IsLocal` 的主工作区相对路径。
2. `beginServiceOperation` → `defer op.Done()`；使用 §14.7 修复后的主根身份入口打开并核验源文件，保持 `srcFile` 句柄至复制完成。大小上限 `maxExportBytes = 200 << 20`；Windows 持句柄期间改名会被拒绝，Unix 可用于验证改名后句柄内容稳定，两种语义分开断言。
3. 源与目标同一文件短路：目标已存在且 `os.SameFile`，或 Windows 规范化路径大小写等价 → 直接返回 nil。
4. 在目标所在目录创建临时文件（避免跨盘 `Rename` 的 `EXDEV`），使用**分块 context-aware 复制**而不是无取消 `io.Copy`：每块读取/写入前后检查 `op.Context()`，取消则关闭并删除临时文件、返回固定“导出已取消”；`io.LimitReader(srcFile, maxExportBytes+1)` 保证不超限。创建临时文件、最终 `Rename` 前也各检查一次取消。
5. 权限与落位：`tmp.Sync()` → `tmp.Chmod(finalMode.Perm())` → `tmp.Close()`（错误用 `errors.Join` 汇总）。`finalMode` 优先取已存在普通目标的权限位，否则取源文件权限位；**不再固定 `0644`**，避免把 `0600` 敏感文档放宽。Windows 只设置只读位，ACL 由目标目录继承，不能把 `Chmod` 当 ACL 控制。`os.Rename(tmp.Name(), targetPath)` 在 POSIX 同目录下原子替换；Windows 使用 MoveFileEx 替换但 Go 不承诺原子性，失败时按目标指纹判断并返回固定“导出失败：目标可能被占用，请关闭后重试或换文件名”。
6. **不触碰任何 Agent/M7 状态**：不写 `run_files`、不写 `SaveOriginal`、不改 `conversation_task_operations`、不发 `artifact` 事件。覆盖确认由前端原生保存对话框的受控流程负责；后端无法证明调用来源，详见下方威胁模型。

**契约 §10.1 边界核对与已确认决策**：

- 已核对 `.rule/engineering-contract.md` §10.1 第 300 行原文：“文件和命令必须经过工作区范围校验。项目外目标只允许按 §10.2 已获授权的宿主范围校验处理，仍须核验实际会话目录身份和系统访问权限。”
- 现有 `internal/services` 没有向用户指定工作区外路径导出的生产先例。用户已确认：桌面 GUI 原生保存对话框由用户选定目标路径的导出，属于用户本机文件管理行为，不是 Agent 工具越界写入。
- M0-2 以独立 `docs(rule): 明确桌面原生另存导出的边界` 提交，在 §10.1 原句后追加：
  > “桌面 GUI 中由用户通过系统原生保存对话框显式选定目标路径的导出操作（仅限对应 GUI Service 只读读取工作区内已核验文件并向所选目标流式写出，不注册为 Agent 工具、不接受模型传入目标路径），属于用户本机文件管理行为，不受前项工具写入范围限制；前端不得绕过原生保存对话框自行拼接目标路径调用。”
- `ExportWorkspaceFile` 固定在 M3 实现，并同时保留 `RevealWorkspaceFile`：卡片提供“打开 + 另存为 + 在文件夹中”三个入口。导出方法只挂 GUI `FileService`，不注册 Agent 工具；源 `path` 严格限制在主工作区。

**信任模型**：Wails 绑定可被前端直接调用，`ExportWorkspaceFile` 没有“对话框票据”，后端无法证明 `targetPath` 真的来自 `Dialogs.SaveFile`。安全边界是“信任当前受控应用前端代码 + 模型/Agent 工具不能调用 Service + 评审/测试锁定唯一调用点”，不防御已有 DevTools/宿主权限的本机用户。若未来接入不可信 WebView，必须另设一次性 capability 票据。

### 8.3 Wails v3 绑定与前端 `api` 出口

1. 后端 `FileService` 方法写完后，在仓库根目录执行绑定生成（工程契约硬要求，禁止手改 `frontend/bindings/`）：
   ```bash
   wails3 generate bindings -ts -d frontend/bindings ./...
   ```
   生成后 `FileService` 绑定类上会多出 `OpenWorkspaceFile(conversationID: string, path: string): Promise<void>`、`RevealWorkspaceFile(conversationID: string, path: string): Promise<void>` 与 `ExportWorkspaceFile(conversationID: string, path: string, targetPath: string): Promise<void>`。
2. `frontend/src/api/index.ts` 已导出 `FileService`（已核实第 31–33 行附近 `FileService` 命名空间导出，来源于生成的 bindings），**无需改动 `api/index.ts`** 即可使用两个新方法。同时第 107 行已有 `export { Browser, Dialogs, Events, System, Window } from '@wailsio/runtime'`，前端可直接 `import { Dialogs, FileService } from '@/api'`。
3. `@wailsio/runtime@3.1.0` 的 `SaveFileDialogOptions` 字段已核对 `dialogs.d.ts:35-68`：`Filename?: string`、`Title?: string`、`Filters?: FileFilter[]`（`FileFilter` 为 `{ DisplayName?: string; Pattern?: string }`，见 `dialogs.d.ts:87-92`），返回 `Promise<string>`（用户点取消返回空字符串 `""`）。

### 8.4 前端卡片改动与可测试逻辑拆分

#### 8.4.1 哪些卡片走系统打开、哪些保持右侧预览

在 `frontend/src/composables/messageOutputs.ts` 新增导出纯函数：

```ts
const SYSTEM_OPEN_EXT_RE = /\.(docx|xlsx|pdf|pptx|odt|ods|odp)$/i

/** 二进制 Office/PDF 不在右侧文本预览里打开，改由系统默认程序打开。 */
export function usesExternalOpen(file: Pick<RunFileDTO, 'relativePath' | 'outsideWorkspace'>): boolean {
  return !file.outsideWorkspace && SYSTEM_OPEN_EXT_RE.test(file.relativePath)
}

/** 是否显示右侧次按钮：二进制交付物以及所有 document_render 生成的文件都提供便捷的取出途径。 */
export function canShowOutputSideAction(item: MessageOutputItem): boolean {
  return item.kind === 'file' && !item.outsideWorkspace &&
    (usesExternalOpen(item.file) || item.file.source === 'document_render')
}

export interface DeliverableActionDeps {
  conversationId: string
  openFile?: (conversationId: string, path: string) => Promise<void>
  revealFile?: (conversationId: string, path: string) => Promise<void>
  // 另存为与定位两个动作都注入；取消对话框由 saveFileDialog 返回空串表示。
  saveFileDialog?: (options: { Title?: string; Filename?: string; Filters?: Array<{ DisplayName?: string; Pattern?: string }> }) => Promise<string>
  exportFile?: (conversationId: string, path: string, targetPath: string) => Promise<void>
}

export type FileOutputItem = Extract<MessageOutputItem, { kind: 'file' }>

/** 返回 null 表示成功；非 null 表示需要展示给用户的简短中文错误。 */
export async function openMessageOutputFile(item: FileOutputItem, deps: DeliverableActionDeps, fallbackOpen: (path: string) => void): Promise<string | null>
/** 在系统文件管理器中显示文件（与“另存为”并列的次动作）。 */
export async function revealMessageOutputFile(item: FileOutputItem, deps: DeliverableActionDeps): Promise<string | null>
/** 经 Dialogs.SaveFile 原生对话框导出。用户取消对话框返回 { exported: false, error: null }。 */
export async function exportMessageOutputFile(item: FileOutputItem, deps: DeliverableActionDeps): Promise<{ exported: boolean; error: string | null }>
```

把异步流程放在 `messageOutputs.ts`（或新建 `deliverableActions.ts` 纯函数文件）并通过 `deps` 注入 `FileService.OpenWorkspaceFile`、`FileService.RevealWorkspaceFile`、`Dialogs.SaveFile` 与 `FileService.ExportWorkspaceFile`（默认参数值在函数默认形参或模块顶部常量绑定，保持与 `directoryMenu.ts` 的注入风格一致），单测用纯 Vitest 覆盖所有分支。

函数行为细节：
- `openMessageOutputFile`：`usesExternalOpen(item.file)` 为 true 时调 `openFile(conversationId, item.path)`；任何异常都返回固定文案 `"无法打开文件：请确认已安装对应文档程序，或在右侧文件树中定位后手动打开。"`，**不拼接后端原始 error**（可能含宿主路径）。`usesExternalOpen` 为 false（如 `.md`、`.html`、`.txt`）时调用 `fallbackOpen(item.path)` 走原右侧预览；`conversationId` 为空时不调后端并返回“会话尚未就绪”。
- `revealMessageOutputFile`：调 `revealFile(conversationId, item.path)`，失败返回简短中文原因（如 `"打开所在文件夹失败：请确认文件未被移动或删除。"`），成功返回 `null`。
- `exportMessageOutputFile`：
  1. 在 `await` 前快照 `const conversationId = deps.conversationId`、`const sourcePath = item.path`、`const fileName = sourcePath.split('/').pop() || item.title`；会话 ID 为空时直接返回固定“会话尚未就绪”，不弹对话框。
  2. 根据扩展名构造 `Filters`（`.docx` → `{ DisplayName: 'Word 文档', Pattern: '*.docx' }`，`.xlsx` → `'Excel 工作簿'/'*.xlsx'`，`.pdf` → `'PDF 文件'/'*.pdf'`，其他 → 不限制 Pattern）；
  3. `const target = await saveFileDialog({ Title: '导出文件', Filename: fileName, Filters })`；若 `!target` 返回 `{ exported: false, error: null }`（用户取消对话框，静默结束）；
  4. **仍使用步骤 1 的快照**调用 `exportFile(conversationId, sourcePath, target)`，避免对话框期间切换会话后导出到新会话根；成功返回 `{ exported: true, error: null }`，失败返回固定 `"导出失败：请检查目标目录权限、磁盘空间或文件是否被占用。"`，不拼接后端原始 error。
  - **代码整洁要求**：M3 同时实现 `exportMessageOutputFile` 与 `revealMessageOutputFile`。卡片主按钮仍为“打开”；右侧并列“另存为”和“在文件夹中”两个 `.side-action` 次按钮，空间不足时可将“在文件夹中”收进更多菜单，但两个能力与测试都必须保留。原有撤销按钮仍只对 `file_write` 出现。

#### 8.4.2 `MessageOutputs.vue` 模板与样式改动（遵循现有 CSS 变量与布局约定）

- **会话 ID 获取**：`MessageOutputs.vue` 实际是 Vue 3 **多根 fragment**（错误 `div`、变更 `section`、文件 `ul` 三个根节点），不是单根 `<div>`。组件增加可选 `conversationId?: string | null` prop，计算 `props.conversationId || workspaceStore.activeConversationId || ''`；父组件 `AssistantMessage.vue` 已持有 `string | null` 的 `conversationId`，直接传入即可，避免 `vue-tsc` 把 `null` 赋给 `string`。现有 SSR mock 只有 `{ open: false }`，`|| ''` 兜底安全；ID 为空时禁用外部动作或提示“会话尚未就绪”。导出函数在弹对话框前快照 ID（§8.4.1）。
- **`open(item)`（第 120–126 行）改为 async 调 `openMessageOutputFile`**，捕获返回的非 null 错误放入 `actionError = ref('')`，并在卡片列表旁显示（见下方结构说明）。
- **右侧次按钮（与撤销按钮同级兄弟元素，不嵌套 `<button>`）**：放在 `<li class="delivery">` 内已有的 `<template v-if="item.kind === 'file' && !item.outsideWorkspace">` 块（第 64–67 行）里，与撤销按钮**互为兄弟元素**（绝不能嵌在 `.message-output` 主按钮里面——HTML 禁止 `<button>` 嵌套且点击会冒泡触发打开文件！）：
  - “另存为”和“在文件夹中”两个次按钮同时保留：
    ```html
    <button v-if="canShowOutputSideAction(item)" type="button" class="side-action"
      :disabled="busyOutputId === item.id" :aria-label="'另存为 ' + item.path" @click="onExport(item)">
      {{ busyOutputId === item.id ? '导出中…' : (exportedId === item.id ? '已导出' : '另存为') }}
    </button>
    <button v-if="canShowOutputSideAction(item)" type="button" class="side-action"
      :disabled="busyOutputId === item.id" :aria-label="'在文件夹中显示 ' + item.path" @click="onReveal(item)">
      在文件夹中
    </button>
    ```
  - 两个次按钮后面紧跟原有的 `<button v-if="item.file.undoState === 'available'" type="button" class="undo" ...>撤销</button>`（保持不变）。窄栏下可将“在文件夹中”收进更多菜单，但能力与测试不删除。
- **提示条放置位置**：`MessageOutputs.vue` 是三个根节点（错误 `div`、变更 `section`、文件 `ul`）。**不要把新提示 `<p>` 插在错误 `div` 与变更 `section` 之间**，否则会打断 `v-if`/`v-else-if` 相邻链；把 `<p v-if="actionError" class="message-outputs-error" role="alert">` 作为**第四个根节点**放在 `</ul>` 之后，不新增不存在的包裹 `</div>`。复用已有 `.message-outputs-error` 样式并保持原错误块不变。
- **CSS 对齐现有 token 与布局（§8.7 一致性）**：
  - 现有 `.delivery` 已是 `display: flex; align-items: center; gap: var(--w-space-2)`（第 142 行），`.message-outputs .undo` 已有 `margin-left: auto; font-size: var(--w-font-size-sm); background: transparent; border: 0; cursor: pointer`（第 137 行）。
  - 新增规则（不污染 `.undo` 的红色悬停语义——第 138 行 `undo:hover` 是 `var(--w-color-danger-text)` 撤销危险色，而“另存为/在文件夹中”是普通动作，**必须**用链接色；`.undo` 无文字下划线，两者风格保持协调）：
    ```css
    .message-outputs .side-action { margin-left: auto; color: var(--w-color-text-2); background: transparent; border: 0; white-space: nowrap; font-size: var(--w-font-size-sm); cursor: pointer; }
    .message-outputs .side-action:hover:not(:disabled) { color: var(--w-color-link); }
    .message-outputs .side-action:disabled { opacity: 0.6; cursor: default; }
    .message-outputs .side-action + .side-action { margin-left: 0; } /* 只有首个右侧动作承担 auto，按钮间距由 .delivery gap 控制 */
    .message-outputs .side-action + .undo { margin-left: 0; }
    .message-outputs .side-action:focus-visible { outline: 1px solid var(--w-color-primary); outline-offset: 2px; }
    ```
  - 若希望次按钮更醒目也可把 `.side-action` 的默认色设为 `var(--w-color-link)`，但建议默认 `--w-color-text-2`、悬停变 link 色（与第 137 行 `.undo` 的 `--w-color-text-2` 基调一致，只是悬停不用危险红）。
  - 纯文字次按钮即可，无需新图标；`item.label` 对 `.docx` 已是 `'Word'`、`.xlsx` 是 `'Sheet'`、`.pdf` 是 `'PDF'`（`messageOutputs.ts:41-47`），卡片副标题如 `Word · 2026-12-23 15:04`，清晰自然；非必须不改既有 label 文案（避免影响已有 `documentPresentation` 测试断言）。
- 补充测试：更新/新增 `frontend/src/composables/messageOutputs.test.ts`（若不存在则新建）与 `frontend/src/components/MessageOutputs.test.ts` 用例（§11 详列）。

## 9. 安全、隐私与可观测性核对清单

| 风险面 | 威胁场景 | 本方案防线 | 验证用例（§11 对应） |
| --- | --- | --- | --- |
| 工作区越界写 | `path` 传 `../../outside.docx`、`C:\x.docx`、绝对路径或盘符 | `ValidateFileWriteTarget` + `document_render` 额外强制 `!filepath.IsAbs(path)` + `filepath.IsLocal`；落盘全经 `OpenFileToolPath` 的 `target.Root`（`os.Root`）与 `Relative`，且落库 `Path` 为相对路径 | 路径逃逸单测（`../`、盘符、`\\server\share`、NUL） |
| 符号链接 / Junction 跟随 | 工作区里预置指向宿主机敏感目录的 symlink 或 Windows Junction（目录链接） | 写目标：父路径逐级 `target.Root.Lstat` 拒绝 `ModeSymlink != 0` 与非目录组件（在 `commitBytesFile` 第 1 步落实，与 `inspectTaskFile` 的逐级 `Lstat` 一致——注意 `os.Root` 本身能防 symlink 逃逸到 root 外，但**不能默许 root 内的 symlink 指向 root 内其他目录绕过冲突目标语义**，显式逐级拒绝与 `inspectTaskFile`/`lstatRegularFileAsset` 一致）；读素材：同一逐级 `Lstat` 拒绝 + `os.SameFile` 句柄核验；用户模板同理 | 在临时工作区建 symlink/junction（Windows 无权限时用 `os.Symlink` 若可创建，跳过需提权的环境并标注）测试拒绝 |
| ZIP Slip / 包路径伪造 | 模板含 `../../../evil`、`C:\evil`、反斜杠或重复 entry | **不整体解压到磁盘**；用 `archive/zip.NewReader` 在内存读取。entry 名用 POSIX `path.Clean` + `fs.ValidPath` 校验，额外拒绝反斜杠、NUL、`^[A-Za-z]:`、绝对路径与重复名；关系目标同样解析为包内路径并验证存在。不合格整体拒绝 | 构造穿越/盘符/反斜杠/重复 entry 测试，磁盘无落盘 |
| ZIP Bomb（模板/图片） | 几十 KB 的模板解压出几个 GB XML，撑爆内存 | §4.5 上限：模板压缩文件 ≤ 20 MiB、**累计解压读取字节 ≤ 80 MiB**（每个 entry 用 `io.LimitReader(zr, entryLimit+1)` 读取，累计加总超 80 MiB 立即报错）、单 entry ≤ 20 MiB、ZIP 条目总数 ≤ 2,000；图片单张 ≤ 10 MiB 且像素 ≤ 2,000 万、图片总字节 ≤ 40 MiB | 构造超 80 MiB 累计解压的 zip（例如重复写入高压缩率文本）验证报错 |
| XXE / XML 外部实体 | 模板 XML 里写 `<!DOCTYPE foo [ <!ENTITY xxe SYSTEM "file:///c:/..."> ]>` | Go 标准库 `encoding/xml.Decoder` **默认不解析外部实体**（`Decoder.Entity` 只含内置 XML 实体，遇到未定义自定义实体 token 会报错或按 Strict 策略拒绝——实现时显式保持 `decoder.Strict = true`（默认值，不要设 false）且**不要**给 `Decoder.Entity` 添加自定义映射！）；另加一层前置检查：在模板 XML 原始字节中若包含 `<!DOCTYPE` 或 `<!ENTITY`（不区分大小写）直接返回 `ErrTemplateInvalid` 拒绝，彻底断绝 DTD 攻击面 | 构造含 `<!DOCTYPE ... SYSTEM "file:///...">` 的 `word/document.xml` 模板测试拒绝且未读取本地文件 |
| 宏 / 可执行内容嵌入 | 用户传 `.docm` / `.dotm` / 内含 `vbaProject.bin` 的 `.docx` 模板，或带 `oleObject` / `activeX` 部件 | 模板扩展名必须 `.docx`；解压条目名检查：出现 `vbaProject.bin`、`activeX/`、`oleObject`、`customUI/`（宏命令）或以 `.bin` 结尾的可执行 part 直接拒绝（fail closed）；`[Content_Types].xml` 若声明 `macroEnabled` 也拒绝；内置主题从零用 Go 代码生成纯干净 OOXML，绝无宏与外部 OLE 对象 | 宏模板各形态测试拒绝 |
| 外部关系 SSRF / 数据外发 | 模板页眉/页脚外链图片、`attachedTemplate`、`INCLUDEPICTURE`/`INCLUDETEXT`/LINK/DDE 域，或模型图片 URL | 1) `docgen` 无 HTTP client；2) 扫描**所有保留 part 的 rels**，非 hyperlink `TargetMode="External"` 一律拒绝；3) `settings.xml` 的 `attachedTemplate` 节点与对应关系剥离并 warning；4) 拒绝可读本地文件/联网的域代码及 `mailMerge`/`saveThroughXslt`；5) 普通 hyperlink 允许但只有用户点击才跳转；6) 域安全扫描通过后才启用 `updateFields` | header/footer 外链、危险域、attachedTemplate、图片 URL 测试 |
| Excel 公式注入 / 外发 | 普通 CSV 文本以 `=` 开头，或显式公式使用 `WEBSERVICE`/`HYPERLINK`/DDE/外部工作簿 | 普通 string 一律 `SetCellStr`；显式公式经 tokenizer + 函数白名单，拒绝网络/DDE/宏/`[`/`]` 外部引用；可选前导 `=` 规范化剥离；公式/单元格长度超限拒绝 | 前缀文本、危险函数、外链、超长公式与 15 位数字边界测试 |
| 链接协议钓鱼 | `InlineRun.link` 写 `javascript:alert(1)` 或 `file:///...` | `ValidateInput` 白名单只允许 `http://`、`https://`（小写化 scheme 后判断）与 `mailto:`；HTML 渲染 `href` 也做同样过滤并 `html.EscapeString`；MD 渲染链接 URL 做 `()` 与 `<>` 转义防 Markdown 语法逃逸（推荐 `[text](<url>)` 尖括号包裹并转义 `<`/`>`） | `javascript:`、`data:`、`file:` 链接测试拒绝或剔除 |
| LibreOffice 子进程滥用 / 残留 | 恶意宏、锁文件、超时后 `soffice.bin` 残留 | 固定转换参数、自产 DOCX、独立 profile 与临时目录；Unix 进程组回收，Windows Toolhelp 快照递归终止为 **best-effort，不是 Job Object**；父 ctx 取消同步；真实取消测试检查进程与工作区残留，失败则阻断发布 | fake runner 取消/超时 + 有 soffice 环境的真实取消与 `RemoveAll` 检查 |
| Python 后端脚本注入 / 依赖缺失 / 残留 | 工作区放置 `json.py`/`pptx.py`，模块消失，超时后子进程残留 | 仅执行 `go:embed` 内置脚本，`python -I`、不走 shell、独立临时布局；素材路径仅作参数；受管 runner 限时与进程树回收；模块缺失返回 `ErrBackendUnavailable`，PDF 按显式策略降级、PPTX 拒绝；错误只保留固定类别 | fake runner 断言 `-I`、脚本/输入/输出布局、模块缺失、取消/超时、stderr 与宿主路径脱敏；真实 Python 环境另行验收 |
| 卡片一键执行风险 | 点击卡片启动脚本/可执行程序或宏文档 | 前端与后端共用**安全格式白名单** `.docx/.xlsx/.pdf/.pptx/.odt/.ods/.odp`；宏格式、旧版二进制 Office、快捷方式/Internet Shortcut/未知扩展名默认拒绝；Windows 持已核验句柄降低路径替换窗口 | 参数化测试 `.docm/.xlsm/.pptm/.url/.lnk/.exe` 均拒绝，白名单格式放行 |
| Markdown 原始 HTML 注入 | IR 文本含 `<script>`/`<img onerror=...>`，Markdown 预览器渲染活跃 HTML | 所有非代码 Markdown 文本转义 `&`、`<`、`>`；代码仅存在于围栏代码块；HTML renderer 同样全量转义 | MD/HTML 恶意文本测试 |
| 日志与遥测泄露（§4.3、§5.8） | 把文档正文、IR 内容、完整宿主路径、含查询串 URL、模板路径写进 `run_events`、Zap 日志或 `EffectEvidence.Summary` | `EffectEvidence.Summary` 只用固定短语（`"文档已生成"`、`"文档已写入但回执哈希确认失败"`、`"文档写入未启动"` 等），`Path` 仅放工作区相对路径（`EffectEvidence` 本身已有 `Path` 字段用于 `file_write`，与现有 schema 一致）；`Reason` 用受控枚举（`target_exists`、`target_changed`、`pdf_timeout`、`asset_unavailable` 等）；日志固定事件名 + `cause_kind` + 字节数/页数/耗时/数量指标，并记录经脱敏的错误类型、安全码与可安全根因文本；**绝不记录 `document`/`workbook` 原文、`Title` 全文、图片内容、stderr 原文、原始命令或宿主路径**；模型侧只返回固定失败类别与退出码，不返回 stderr 片段 | 代码审查 + 单测断言 `EffectEvidence` JSON 不含文档标题与正文关键词 |

## 10. 依赖、配置与构建集成

### 10.1 Go 依赖

| 依赖 | 版本策略 | 用途与许可 | 纯 Go / 跨平台核对 |
| --- | --- | --- | --- |
| `github.com/xuri/excelize/v2` | 固定 `v2.11.1`（本次审计已核对该版本 API；实施时仍跑 `go mod tidy` 与全量构建） | XLSX 读写与样式/流式写入（§6.4），BSD-3-Clause（宽松商业友好） | 纯 Go，无 CGO；M1 立即跑 `bash scripts/build.sh` 验证四平台 |
| `archive/zip`、`encoding/xml`、`encoding/json`、`encoding/csv`、`image` 等 | Go 标准库 | DOCX OOXML 生成、用户模板解析、IR/CSV 解码与图片完整校验 | 标准库，零新增风险 |
| `golang.org/x/image`（`font/basicfont`、`draw` 或固定折线/矩形自绘） | 已在 `go.mod` 直接依赖中 | 图表 PNG 绘制（坐标刻度 ASCII 文本用 `basicfont.Face7x13`） | 已在构建矩阵中验证过 |
| `github.com/ledongthuc/pdf` | 已在 `go.mod` 直接依赖中 | PDF 产物回读页数核验（§6.5.1、§6.6） | 已在构建矩阵中验证过 |
| `golang.org/x/sys/windows` | 已是间接/直接依赖（`file_service_open_windows.go` 已 import） | Windows `ShellExecute` 默认程序打开 | 仅 `windows` build tag 文件引用 |

**明确排除的库**：
- `baliance.com/gooxml` / `unioffice`：AGPLv3 / 商业双许可，闭源桌面分发必须购买商业许可，不能引入。
- `fumiama/go-docx` / 其他小众库：维护活跃度与功能覆盖不足，OOXML 写入核心部分（段落、run、表格、图片关系、样式）用 `encoding/xml` + `archive/zip` 自写约 800–1200 行可控代码，完全掌握元素顺序与兼容性，反而比适配小众库更稳。
- 任何需要 CGO / C 库（如 libharu、libxlsxwriter）的库：违反 `scripts/build.sh` `CGO_ENABLED=0` 四平台交叉编译硬约束。

### 10.2 配置项与开关

1. **工具总开关（持久化 + 启动生效）**：
   - 复用 `tools.Registry.SetEnabled`（`registry.go:242`）与 `Entry.Disabled`。它只改**进程内**注册表并 bump revision：当前 Run 的后续调用会被 `ValidateEntry` 拒绝，但已组装工具 schema/系统提示不会动态消失；新 Run 才会按 Disabled 状态省略工具。
   - 新增 `settings` KV 键 `tool.document_render.enabled`，缺省或非 `"false"` 为启用。`app.go` 在晚注册后读取并 apply（§7.1 片段）；修改后**需重启**才能让新 Run 的工具列表与提示词稳定更新。一期不虚构既有设置页工具开关；应急时可在进程内调用 `SetEnabled`，运营关闭走“写 settings + 重启”。
   - 测试覆盖：缺省启用、`false` 启动后新 Run 不含工具、运行中 SetEnabled 阻止当前 Run 后续执行但 schema 当轮仍存在、重启后仍关闭、历史 M7 兼容层不受影响。
2. **LibreOffice / Python 路径覆盖（启动读取，修改需重启）**：
   - 读取 `settings` 键 `docgen.libreoffice_path` 与 `docgen.python_path`，为空则分别按 §6.5.1 与 §6.8 自动探测。`docgenEngine` 在应用装配时构造一次；运行中改设置**不会**自动更新 Engine，文档明确要求重启，不承诺缓存键自动失效。
   - `docgen.python_path` 只覆盖解释器路径，不会触发依赖安装；`reportlab` 与 `pptx` 模块仍分别探测。
   - 一期不新增设置页 UI，沿用现有 settings/ConfigService 的 KV 能力；后续若做 UI，再增加显式“保存并重启生效”提示与运行时测试。
   - 未来若支持运行时改路径，必须同时提供 Engine 配置更新与 `Available` 缓存失效；当前一期不做该链路。
3. **前端依赖**：**零新增 npm 依赖**（复用现有 `vue`、`naive-ui` 不依赖也可、`@wailsio/runtime`、`pinia` 与现有 CSS 变量体系），不需要改 `package.json` 或 `pnpm-lock.yaml`。

## 11. 测试计划（对齐契约 §8）

严格遵守契约 §8.1–§8.4：纯逻辑（IR 校验、白名单、路径校验、错误分类、OOXML 生成）用不启数据库的纯单元测试；涉及持久化、审批/Hooks 链路与 M7 状态机的用 E2E 测试（`t.Setenv("WALLE_DATA_DIR", t.TempDir())` + `httptest.NewServer` mock OpenAI 兼容端点 + fake 模型，参照 `internal/agent/engine_test.go:52`、`conversation_title_test.go:22-25` 既有测试设施）。测试断言针对契约本身（事件、拦截结果、落库字段、磁盘字节指纹），禁止只断言 mock 透传，禁止用反射调私有方法；为可测性抽出的组件通过公开入口或包内导出测试钩子验证。

### 11.1 `internal/docgen` 纯单元测试（不起 DB、不起真 LibreOffice）

测试中的用户模板 fixture **一律用 Go `archive/zip` 在测试运行时现场构造**（纯代码可审计，不向 git 提交来源不明的二进制 `.docx` blob，也不会产生供应链污染）。

| 测试文件 / 建议测试函数 | 覆盖点与核心断言 |
| --- | --- |
| `validate_test.go`：`TestValidateDocumentIRIssues` | 构造一次含多处错误的 IR（`schemaVersion:2`、`heading` 缺 `level` 或 `level:0`、`paragraph` 同时有 `text` 与 `runs`、`table` 第 2 行列数与表头不一致、`link:"javascript:alert(1)"`、`image.path:"https://evil/x.png"`、`image.path:"C:/a.png"`）。断言：`errors.Is(err, docgen.ErrValidation)` 为 true、`errors.As` 取到 `*ValidationError`，`Issues` 一次性包含上述**全部**错误且每条 `Path` 精确到 JSON 路径（如 `blocks[3].rows[1]`）并含中文原因；超长 IR（>256 KiB）、尾随第二个 JSON 对象 `{} {}` 拒绝；blocks >2,000、表格 >2,000 行或单元格 >50,000 拒绝。 |
| `validate_test.go`：`TestValidateFormatRules` | 领域层：`format=docx/xlsx/pdf/md/html/txt/pptx` 与 `document`/`workbook`/`deck` 组合合法性（xlsx 只收 `workbook`，pdf 只收 `document`，pptx 只收 `deck`，非 pdf 传 `fallbackFormat` 拒绝，`fallbackFormat` 只接受 `"docx"`）；`PDFBackends: []PDFBackend{}`、`IRPDFBackends: []IRPDFBackend{}` 且未设 `fallbackFormat` 时 `ValidateInput` 返回 `errors.Is(err, ErrBackendUnavailable)`；无 `PPTXBackends` 时 PPTX 准入同样拒绝。工具层路径规则（扩展名不匹配、绝对路径/`..`/超长文件名段、`.md`/`.markdown` 与 `.html`/`.htm` 放行、`.pptx` 仅匹配 pptx）放在 `internal/tools/builtin/document_render_validate_test.go`，直接调用 `DocumentRenderValidator.ValidateInput`，不错误地要求 `docgen.Engine` 校验它不接收的 `path`。 |
| `render_docx_test.go`：`TestDocxPackageStructureAndOrder` | 渲染含标题/粗斜体 run、`code=true + underline=true`、嵌套 list/table/quote/toc=false/page_break/image/超链接/控制字符与首尾空格的 `DocumentIR`：① zip 可打开、必需 part 齐全且无重复 entry；② 全部 XML token 遍历无语法错误；③ 对所有 part 的 rels 与 XML 引用做关系闭包，图片 rel 非 External、超链接 rel 为 External；④ 顺序校验覆盖 `w:pPr`/`w:rPr`/`w:tcPr`/`w:tblPr`/`w:sectPr`/`w:settings`，特别断言 `settings` 中 `defaultTabStop` 早于 `updateFields`、run 中 `highlight` 早于 `u` 早于 `shd`；⑤ 控制字符被剔除、首尾空格带 `xml:space="preserve"`；⑥ 表头 `<w:tblHeader>`；⑦ 连续 list 共享 `numId`、新 list 新 `numId`；⑧ `docPr id` 唯一；⑨ A4 尺寸换算偏差 ≤20 twips。 |
| `render_docx_test.go`：`TestDocxReproducibleAndNoRawXml` | 相同输入连续渲染两次，断言 `bytes.Equal(out1.Bytes, out2.Bytes)` 为 true（验证 ZIP entry 固定时间戳 `1980-01-01`、entry 排序、固定 `core.xml` 时间无 `time.Now()` 漂移——若每次渲染字节不同则说明混入了当前时间戳，测试立刻抓到！）；IR 文本中含 `<w:p>evil</w:p>` 字面值时 `document.xml` 中它以 `&lt;w:p&gt;` 转义形式存在，不能形成真实 XML 元素。 |
| `render_docx_template_test.go`：`TestDocxUserTemplateHandling` | 合成模板（自定义 `styles.xml`、带 Logo 的 `header1.xml`/`footer1.xml` 及 media/rels、横向 `sectPr`）：① 无 `{{walle:body}}` 时只取外壳 + IR 正文，页眉 Logo 媒体与关系闭包完整；② 标记跨 run 且恰好一个时正确插入，标记前后固定段落保留；③ 多个标记拒绝；④ `{{title}}` 跨 run 替换；⑤ 未知占位符 warning；⑥ `page` 与模板 `sectPr` 冲突按 §5.1 处理并 warning；⑦ 模板缺少某个内置样式时补定义且无悬空 `pStyle`。 |
| `render_docx_template_test.go`：`TestDocxTemplateSecurityRejections` | **A. fail-closed 拒绝类**：entry 名 `../evil.xml`、`/abs.xml`、`..\evil.xml`、`C:/evil.xml`、重复 entry；扩展名 `.docm`/`.dotm`；含 `vbaProject.bin`、`activeX`、`oleObject`、`macroEnabled`；任一 XML 含 `<!DOCTYPE`/`<!ENTITY`；**任意保留 part 的 rels** 含非 hyperlink `TargetMode="External"`（尤其 header/footer）；域代码含 `INCLUDEPICTURE`/`INCLUDETEXT`/`LINK`/`DDEAUTO`；settings 含 `mailMerge`/`saveThroughXslt`；内部关系目标缺失；ZIP 条目数/单 entry/累计解压超上限。**B. `TestDocxTemplateAttachedTemplateStripped`**：`settings.xml` 含 `attachedTemplate` 及对应外部关系 → 渲染成功、节点/关系被剥离、无悬空 `rId`、warning .code 正确；普通 settings 字节不变。 |
| `render_xlsx_test.go`：`TestXlsxFormulaInjectionAndNumbers` | ① `formula: "=B{row}*C{row}"` 规范化后第 2、3 行 `<f>` 分别为 `B2*C2`、`B3*C3`，公式列非 null 拒绝；② 普通字符串 `=1+1`、`+SUM(...)`、`-1+2`、`@cmd` 与 CSV 首字符 `=` 的单元格均 `GetCellFormula==""` 且文本保持；③ 内联 `{"formula":"=SUM(B2:B10)"}` 正常写入；④ 数值 `9007199254740993` 拒绝并提示改字符串，字符串 `"9007199254740993"` 回读完全相等；⑤ `WEBSERVICE`/`HYPERLINK`/`[external.xlsx]`/DDE/超长公式拒绝，白名单 `SUMIF` 通过；⑥ `fullCalcOnLoad` 为 OOXML 布尔真值（excelize v2.11.1 实际写 `"true"`，自验同时接受 `"1"`）；⑦ CSV + formula 拒绝；⑧ 32,767/32,768 UTF-16 单元边界与非法数字/日期错误含行列。 |
| `render_xlsx_test.go`：`TestXlsxSheetsCsvAndStyles` | ① `Sheet1` 三种命名场景顺序严格等于 `sheets` 且无空表；非法/重名 sheet 拒绝；② CSV `hasHeader` 两种模式、字段数/行号错误、超限不截断；③ 10,000 格纯数据流式后 `<xf>` 数量有界；④ 大表用 `Rows` 迭代计数与首尾抽查，禁止 `GetRows` 全量加载；⑤ 工作簿 CSV 总字节/行数/单元格预算超限拒绝；⑥ 日期写为 Excel 序列并套 `yyyy-mm-dd` 样式；⑦ `PageLayoutOptions` 用 `Size:&paperSize(9)`、`Orientation:&orientation("landscape")` 编译通过；⑧ 空数据表不创建无效 AutoFilter。 |
| `render_md_html_txt_test.go` | MD：表格单元格 `\|` 转义为 `\\|`、代码含 ```` ``` ```` 时围栏变 4 个反引号、`toc` 生成标题锚点列表、`chart` 降级为数据表且 `PreviewText==string(Bytes)` 与 `ArtifactType=="markdown"`；MD 普通文本含 `<script>`/`<img onerror=...>` 时只出现转义实体，不出现原始活跃标签；HTML：IR 文本含 `<script>alert(1)</script>` 渲染结果中只存在 `&lt;script&gt;` 不存在可执行 `<script>`、`href` 只放行 http(s)/mailto、PNG 图片变 `data:image/png;base64,` 且解码字节等于原图、`ArtifactType=="html"`；TXT：无 `#`、`**` 等 Markdown 标记残留、`ArtifactType==""`；`chart` 在 DOCX 中生成合法 PNG 并经 `image.Decode` 可解码。 |
| `pdf_libreoffice_test.go`（fake `CommandRunner`，不依赖真 soffice） | ① 参数安全与隔离：`name` 为假定 soffice、无 shell；`-env:UserInstallation=` 为合法 `file:///` URL，Windows 路径 `C:/Users/Example/My Profile` 精确生成 `file:///C:/Users/Example/My%20Profile`；`--outdir` 在临时目录；fake 写最小合法 1 页 PDF，断言 `pages==1`、`BackendUsed=="libreoffice"`、临时目录删除；② 退出 0 但无输出/非 PDF → `ErrPDFConvertFailed`；③ 退出 7 → `ErrPDFConvertFailed` 且模型文本无 `workDir`；④ 子超时：`errors.Is(err, ErrPDFBackendTimeout)` 与 `errors.Is(err, context.DeadlineExceeded)` **均为 true**（错误链保留），且守卫 `fatalToolError` 因 `NonFatalTimeout()` 返回 false；⑤ 父 ctx cancel → `context.Canceled`；⑥ `UserHomeDir`/snap 临时目录创建失败时不写相对 CWD；⑦ fallback 空后端/转换失败 → DOCX + Degraded/ActualFormat 正确。 |

### 11.2 守卫、CAS 提交器、`storage` 与 `workitem` 层测试

| 位置与测试函数 | 覆盖点与核心断言 |
| --- | --- |
| `internal/tools/builtin/commit_bytes_test.go`（纯临时目录 `t.TempDir()`） | 1) `expectedExists=false` 正常创建新文件，内容与 `data` 完全一致，目标目录无 `.walle-write-*.tmp` 残留；2) `expectedExists=false` 但目标已存在：返回 `fileCommitNotCommitted` 且错误匹配 `gitdiff.ErrWriteConflict`，**原文件字节不变**（硬链接 `Link` 原子防覆盖验证）；3) `expectedExists=true` 且 `expectedHash` 正确：覆盖成功；4) 外部并发修改：在 `beforeCommit` 回调里用 `os.WriteFile` 修改目标内容，断言 CAS 拒绝、`fileCommitNotCommitted`、**外部写入的内容被保留未被覆盖**；5) 父路径某级是 symlink（本机允许创建 symlink 时测；Windows 开发者模式/权限不足无法建 symlink 时显式 `t.Skip` 并打印原因，同时在 §11.4 真机验收中验证）拒绝写入且 symlink 指向的外部目录无新文件。 |
| `internal/tools`（守卫链测试） | 1) `Entry.ValidateInput`：公开 `ExecuteGuarded` 只断言返回 `"[工具调用已拒绝] ..."`、`err=nil`；`executed=false` 用包内 `executeGuarded` 或 tool/journal 计数器断言（公开函数没有 executed 返回值）。分别覆盖 `GuardedTool.InvokableRun` 与直接 `ExecuteGuarded`，`BeginOperation`/工具体调用次数均为 0；生产 PTC `run_program` 路径由 Engine E2E 验证。2) 直接构造非 fullAccessBuiltin Entry 调 `admitFullAccess` 拒绝，仅作为守卫单测；3) 普通 ValidateInput 错误不包装 `ErrOperationScope`；4) fake 领域超时同时 Unwrap DeadlineExceeded 且实现 `NonFatalTimeout()` → `fatalToolError=false`，普通 DeadlineExceeded 仍 true；M2-2 再用真实 `*docgen.PDFBackendTimeoutError` 端到端验证。 |
| `internal/tools/builtin/document_render_test.go` | 1) 目标已存在且 `overwrite=false`：返回 `(提示文本, nil)`，通过 fake `ReportToolNotStarted` 捕获或检查 journal receipt 断言 `notStarted==true` 且 status 为 `failed`，目标未变；2) 素材在准入后被删除（TOCTOU）：执行期读不到图片 → `NotStarted` 失败 + `nil` error、目标文件未产生；另造头部可解析但数据截断的 PNG，断言完整 `image.Decode` 拒绝、`Reason=="invalid_asset"` 且目标未产生；3) 成功写入 `output/a.docx`：回执 `status==succeeded`、`SHA256` 等于 `sha256(磁盘文件)`、`Path=="output/a.docx"`；`recordFile` 收到的 `RunFile` 字段严格为 `Source=="document_render"`、`DiffState=="excluded"`、`Diff==""`、`Added==0`、`Removed==0`、`AfterHash==回执SHA256`；4) `recordFile` 注入返回错误：返回 `err==nil` 且输出含「变更记录同步暂不可用」降级提示，回执仍为 `succeeded`、文件已生成（展示清单写失败不反杀已写文件，§5.7）；5) `PreviewInPanel` 默认规则与 2 MiB 上限：html 默认调 `artifactCreator`、`md` 默认不调、`PreviewInPanel=&false` 对 html 不调、`PreviewInPanel=&true` 对 md 调、超大 PreviewText 跳过并写 warning 而文件结果仍为成功；6) PDF 降级路径：`Path="out/r.pdf"` + `fallbackFormat="docx"` 且 fake backend 不可用/转换失败 → 实际落盘 `out/r.docx`、evidence/recordFile 路径一致，已存在且 overwrite=false 时未生效拒绝；7) **提交未知边界**：fake 提交器先改目标再返回 sentinel，断言落库 `unknown` 而不是 `failed/not_started`；`fileCommitNotCommitted` 才允许重置 NotStarted；8) 未决 `file_write` 冲突在 BeginOperation 前拒绝，工具闭包零调用、原文件不变；9) 相同参数 prior succeeded 后重新生成插入新 operation 行并刷新 ResultRevision。 |
| `internal/workitem/operation_review_test.go`、`terminal_test.go`（纯函数测试，不启 DB） | 参考现有 `shell_exec` 用例构造 `storage.TaskOperationReviewFacts`：1) `ToolName:"document_render"` `Status:failed`（`NotStarted=true` 与 `false` 各测一遍，`ConflictVersion==""`）→ `Settled==true`、`HasKnownFailures==true`、`RecoveryKind==""`；2) 同上但 `ConflictVersion!=""`（理论上本工具不产生，防御测试）仍走 `hasWriteConflict` 分支——保持通用规则未被误改；3) `Status:unknown` 且 `ReviewRequired=false` → 不被 `taskOperationReviewBlock` 拦截，`Settled==true`；`ReviewRequired=true` → 仍拦截（证明没误伤高风险 unknown 契约 §5.7！）；4) **同键 3 次失败熔断**：按 `operation_key` 构造 3 条带有效 attempt 关联与 `failed` resolution 的事实（字段参照仓内 `taskOperationCircuitBreakerForOperation` 测试 fixture 的真实构造方式）→ `Settled==false`、`CircuitBreaker==RunFailureOperationFailedRepeated`、`DispatchBlocked==true`、`AllowSupplement==true`；中间穿插一次 `succeeded` 后连续计数清零不熔断；5) `HasSuccessfulFileWrite=true`（由 storage 查询提供）时 `DecideTaskTerminal` 对空清单不误判 `ConversationTaskEnded`；`HasKnownFailures=true` 时即使空清单也不误判 `ConversationTaskEnded`（保持 `Ready`）。 |
| `internal/storage`（临时 SQLite 仓库测试） | 1) 终态查询 SQL：`HasSuccessfulFileWrite`（直接经 `ResumeFacts`/终态事实加载入口调用，覆盖改后的 `IN (?, ?)` SQL）对 `document_render` `succeeded` 行返回 true、对 `failed` 或 `superseded=1` 行返回 false；2) `FinishOperation` 对 `document_render` 写入 `target_path` 落库正确；3) `LatestTaskWrites` 对同一 `target_path` 先 `file_write` 后 `document_render`（及反向）各取 `ResultRevision` 最大者；4) `RunResultRepo.AddFile` 写入 `Source:"document_render", DiffState:"excluded"` 两次同路径不同 `AfterHash`：记录行数仍为 1（验证 `WHERE excluded.diff_state <> ''` upsert 生效）、`AfterHash` 为最新、`UndoState` 为 `""`、`FileDiff` 返回 `ErrNotFound`；5) 零迁移验证：既有最新 schema 可完成全部操作；6) `document_render` 同路径/PDF fallback 候选路径存在未决冲突时返回 `ErrTaskWriteConflict`，不同路径放行，已接受/已 supersede 冲突放行，空 target_path 冲突保守阻塞；7) 相同 operation key 的 prior succeeded 后再 BeginOperation 插入新行（不返回 duplicate），ResultRevision 递增。 |

### 11.3 Engine E2E 集成测试（临时 `WALLE_DATA_DIR` + mock OpenAI 服务器）

放在 `internal/agent`（或 `internal/services` E2E 包，跟随仓内现有 E2E 文件所在包组织，复用 `engine_test.go` 中已有的 mock OpenAI 响应构造 helper 与 fake 模型配置）：

1. **`TestDocumentRenderDeliveryAndCompletionFlow`（主链路钉版闭环）**：
   - 设定 `PermAuto`（免交互审批，专注验证 M7 链路）+ `standard` 预设；mock 模型第 1 轮返回 `document_render` tool_call（生成 `out/季度报告.docx`，内含真实标题与表格），第 2 轮返回 `TaskComplete`，第 3 轮（如协议需要）返回收尾文本。
   - 断言：① 工作区磁盘上 `out/季度报告.docx` 存在且为合法 OOXML zip；② `run_files` 有一条 `source='document_render'`、`undo_state=''` 记录；③ `conversation_task_operations` 有 `tool_name='document_render'`、`status='succeeded'`、`target_path='out/季度报告.docx'` 行，`evidence` 的 `sha256` 与磁盘文件 SHA-256 完全一致；④ `TaskComplete` 返回成功且任务完成记录里的 `file_evidence_json` 包含该路径与 SHA-256（证明 `LatestTaskWrites` 扩展同时让 `captureDelivery` 和 `validateCompletionFiles` 正确工作）；⑤ Run 终态提交后任务状态为 `ConversationTaskCompleted`（若该测试走普通 chat 来源且有 checklist 场景，则断言对应预期的 `Completed` 而非卡 `Ready`——测试名称与注释写清所用 Task 来源）；⑥ `RunResultService` 查询该 Run 输出能返回此文件且 `UndoState` 为空。
2. **`TestDocumentRenderDeliveryInvalidatedAndRegenerated`（外部篡改 → 重生成恢复闭环，§7.6 关键恢复路径验证）**：
   - 在第 1 步已完成交付钉版的基础上（或拆成同一任务前一轮生成 + 用户手动继续的新 Run），测试用 `os.WriteFile` 改写 `out/季度报告.docx` 字节；
   - 触发交付证据核验（调用 `finalCompletionCheck` 等价链路或 `TaskComplete` 内部复核），断言因磁盘指纹不匹配而未通过（若 `EvidenceStale` 标记在 reconcile 阶段写入，则先触发 reconcile/手动继续准备路径）；
   - 然后 mock 模型用**与第一次完全相同的参数**（同 `path`、同 IR、`overwrite=true`）重新生成 → 再调 `TaskComplete`：断言成功完成，证明 prior succeeded 的同 operation key 不阻塞、`LatestTaskWrites` 选更高 ResultRevision。另加一个“修改内容后重生成”用例验证新 key 路径。
3. **`TestDocumentRenderFailureDoesNotBlockCompletion`（先失败后换路径成功，不死锁）**：
   - 预先在工作区写入 `out/exists.docx`（内容 `"user original"`）；mock 模型第 1 轮调 `document_render` 指向 `out/exists.docx` 且不传 `overwrite`（默认 false）→ 工具内写前拒绝（`failed` + `not_started=1`）并返回 `(文本, nil)`；断言守卫/框架在返回给模型的 tool 消息里自动追加了修正提示（`task_effect.go:356`）；
   - 模型第 2 轮改调 `path="out/exists-v2.docx"` 生成成功 → 第 3 轮直接调 `TaskComplete`（**不传** `acceptedFailureOperationIds` / `supersededOperationIds` / `correctedOperations`）→ 断言 `TaskComplete` **成功**（证明 `operation_review.go` 的 `HasKnownFailures` 分支端到端生效，失败记录保留可审计且不阻塞）；同时断言 `out/exists.docx` 字节仍为 `"user original"` 未被改动；工具批次记录中两次调用状态分别为失败/未执行与成功可区分（§5.8）。
4. **`TestDocumentRenderValidateInputPreJournal`（准入前拒绝零操作行 + 普通 GuardedTool 路径）**：
   - mock 模型第 1 轮传非法 `document` 或 `path="../evil.docx"` → 返回 `"[工具调用已拒绝] ..."`，本 Run `conversation_task_operations` 行数为 **0**；进度为拦截/未执行；第 2 轮合法生成并 TaskComplete 成功。另用同一非法参数连续 4 批调用，断言仍零 operation 行，最终由每 Run `toolLoopGuard` 的 `errNoProgress` 终止，**不是 M7 三次熔断**。
5. **`TestDocumentRenderPTCBridgeValidation`（PTC 桥不绕过 `ValidateInput`）**：
   - `ptc` 预设下 mock 模型通过 `run_program` 调 `document_render` 传扩展名不匹配参数：断言被 `ValidateInput` 拒绝且 `task_operations` 零新增。生产 PTC 经 `rc.InvokeTool → GuardedTool.InvokableRun`，此用例证明生产桥接到共享预检；不再声称“PTC 会绕过 g.validate”。
6. **`TestDocumentRenderFullAccessRejectedGrantPreserved`（完全访问工具过滤且 grant 保留）**：
   - 用仓内受控装配 helper 建立合法完全访问授权。断言 `document_render` 不在 `access.scope.ToolNames`、`runTools.selectedTools` 与模型 `WithTools` 列表；模型幻觉调用时走 unknown/capability handler 返回“工具不在本轮可用列表/未启用”，**不声称走到 `admitFullAccess`**。
   - 紧接着模型调白名单 `file_write` 写普通文本，断言成功且 grant 未撤销；普通模式下 `file_write` 审批链回归。`admitFullAccess` 对非白名单 Entry 的拒绝另在守卫单测覆盖。
7. **`TestDocumentRenderDiagnosticsDisabled`（关闭诊断轨迹仍保留业务与交付证据，§5.5）**：
   - 关闭诊断轨迹设置后重复用例 1 的主流程，断言生成文件、`run_files`、成功操作回执与 `TaskComplete` 交付钉版照常可用；重启/重新加载 Run 结果后卡片数据仍能回查（§8.4、§8.5 回归）。
8. **`TestDocumentRenderProgressBatchStates`（工具批次状态契约 §5.8）**：
   - 针对准入拒绝、审批中（`strict`/`balanced` 档位配合可编程审批器：先挂起审批 → 断言批次状态为等待审批且折叠可见 → 批准 → 成功；拒绝 → 未执行/拒绝状态）、运行中、`failed(not_started)` 与 `succeeded` 分别断言持久化批次调用状态字段与重载查询结果一致；不生成任何要求用户裁决的“执行后人工决策卡片”（`review_required=0`）。

### 11.4 服务层与前端测试

1. **`FileService` 测试（`internal/services/file_service_export_test.go` 或并入 `file_service_open_test.go`）**：
   - 通过 `FileService` 注入 fake `openFileDefaultApp` / fake `revealFile` 捕获参数（不真启动 Word/Explorer）：
     - 正常 `.docx` 调 fake 一次；`.docm`/`.xlsm`/`.pptm`/`.doc`/`.xls`/`.ppt`/`.exe`/`.bat`/`.ps1`/`.lnk`/`.url`/`.appref-ms`/`.reg`/未知扩展名均拒绝且 fake 未调用，`RevealWorkspaceFile` 仍可定位；
     - 越界与 symlink：`../outside.docx`、**工作区内绝对路径**、外部 symlink/Junction 均拒绝且 fake 未调用；§14.7 前置改造后增加“原目录移走、同路径换新目录”身份测试；
     - 跨会话归属与根失效：按 `conversationID` 解析，绝不借 ID 越权；身份失效返回固定错误、不回退默认根；
     - `ExportWorkspaceFile`：字节一致、无临时残留、非绝对目标拒绝、同文件短路、取消时清理且不 Rename、源 `0600` 不被放宽为 `0644`、后端错误不进入前端文案；Windows 持源句柄时断言改名被拒绝或内容稳定，Unix 单独验证改名后句柄可读；不把 Windows `os.Rename` 当原子保证。
2. **前端 Vitest 与 SSR 测试**：
   - 纯函数测试（新建或补充 `frontend/src/composables/messageOutputs.test.ts`）：
     - `usesExternalOpen`：`.docx`/`.xlsx`/`.pdf`/`.pptx`/`.odt`/`.ods`/`.odp`（大小写混合）为 true；`.md`/`.html`/`.txt`/`.docm`/`.xlsm`/`.pptm`/`.doc`/`.xls` 为 false；`outsideWorkspace:true` 为 false；
     - `messageOutputItems` 列表行为锁定：`source: 'document_render'` 的 `.md` 与 `.docx` 都进入 `outputs`（不被算作 diff 审阅文件），`file_write` 的 `.ts` 仍进 `changes`（确认未改坏既有逻辑）；
     - `openMessageOutputFile`：`.docx` 调 `openFile(cid,path)`、不调 fallback；reject 时返回固定文案，**后端 error 中含 `C:\secret` 也不得出现在返回值**；`.md` 只调 fallback；空 conversationId 不调后端；
     - `revealMessageOutputFile`：调注入的 `revealFile` 且参数精确为 `(conversationId, item.path)`；
     - `exportMessageOutputFile`：取消不调用 export；返回目标时三参顺序精确；**对话框 pending 时切换 activeConversationId，返回后仍用点击时快照 cid/path**；reject 返回固定文案且不泄露宿主路径；
   - 组件 SSR 测试（更新 `frontend/src/components/MessageOutputs.test.ts`，沿用现有 `createSSRApp` + `renderToString` + `vi.mock('@/stores/workspace')`）：
     - `source: 'document_render'` 的 `.docx` 与 `.xlsx` 渲染结果：包含文件名与 `Word`/`Sheet` 标签、同时包含“另存为”和“在文件夹中”次按钮、**不含** `>撤销<`、**不含** `无快照`、**不含** `查看变更`（只有 `document_render` 时 `changes` 为空）；
     - 混排测试：`file_write` 的 `.ts` 与 `document_render` 的 `.docx` 同屏时，`查看变更` 只出现一次，`.docx` 有次按钮、无撤销；
     - 多根 fragment：错误提示作为第四个根节点渲染，不新增包裹 div；`conversationId:null` 与 store 兜底均可渲染，父组件传 `string|null` 通过 `vue-tsc`；
     - 现有 `MessageOutputs.test.ts` 原有用例（撤销/过期/冲突文案）保持全部通过。

### 11.5 静态检查、四平台交叉编译与 Windows 原生 EXE 真机验收

#### 11.5.1 提交前 §9.1 检查矩阵（每次准备提交前在对应工作目录真实执行）

| 工作目录（cwd） | 实际命令 | 通过标准 |
| --- | --- | --- |
| 仓库根 `F:\developer\git\walle-agent`（开发机路径仅为示例，按实际 clone 路径记录） | `gofmt -l .` | 标准输出为空，退出码 0（若有输出则格式化后重跑；覆盖根目录 `main.go`、`internal`、`cmd` 等全部 Go 文件） |
| 仓库根 | `go build ./...` | 退出码 0 |
| 仓库根 | `go vet ./...` | 退出码 0，无告警输出 |
| 仓库根 | `go test ./...` | 全部包 PASS，退出码 0 |
| 仓库根 | `wails3 generate bindings -ts -d frontend/bindings ./...`（M3 改了 Service 后） | 退出码 0，生成目录只出现工具生成变更，无手改 `frontend/bindings/` |
| 仓库根 | `pnpm --dir frontend build`（内部执行 `vue-tsc --noEmit && vite build`） | 类型检查与构建通过，退出码 0 |
| 仓库根 | `pnpm --dir frontend test`（内部执行 `vitest run && node --test ...`） | 全部前端测试通过，退出码 0 |
| 仓库根 | `CGO_ENABLED=0 GOOS=freebsd GOARCH=amd64 go build -tags purego ./internal/services`（M3 新增平台函数后） | 退出码 0，证明 `file_service_open_other.go` stub 完整 |
| 仓库根 | `bash scripts/build.sh`（改了平台专用代码后 **MUST** 执行） | `windows/amd64`、`darwin/amd64`、`darwin/arm64`、`linux/amd64` 四目标全部成功，退出码 0（脚本不构建前端，先跑 `pnpm --dir frontend build`） |

**纪律提醒（§9.3）**：不要把未在 macOS/Linux 上实际跑过的 GUI 行为写成“跨平台验证通过”——交叉编译只证明编译链接通过；macOS/Linux 的 `open`/`xdg-open` 外部打开真机行为若未实机测试，在汇报中明确标注“未验证（已在 Windows 真机验证，macOS/Linux 仅交叉编译通过）”。

#### 11.5.2 Windows 原生 EXE 真机验收（契约 §8.4 强制，因涉及 §5.7 M7 结算改动）

依据契约 §8.4/§8.5/§8.7，用原生 Windows EXE（不用 `wails dev` 替代）逐项执行。**每条记录必须可追溯**：构建 commit SHA 与 EXE SHA-256、构建命令、隔离 `WALLE_DATA_DIR`、本地可控模型/端点标识、会话/任务/Run ID、OS 与 Office/WPS/LibreOffice 版本、磁盘文件哈希/大小、对应调用日志与截图路径；敏感内容按 §10 脱敏。参照 `docs/m7-work-items.md:140` 的记录格式。

| # | 场景 | 操作步骤 | 通过标准 |
| --- | --- | --- | --- |
| 1 | 中文 Word 报告打开 | 标准预设对话：“帮我生成一份季度总结 Word 文档（含二级标题、粗体重点、3 行 4 列数据表、一条参考资料超链接、一句代码示例），保存为 `output/季度总结.docx`” | 模型调用 `document_render` 成功；消息下方出现 `Word` 卡片；分别用本机 Microsoft Word 与 WPS（若均安装；缺一个则在记录中注明未装）打开，**均不弹“发现无法读取的内容/需要修复”对话框**，中文无乱码/方块、表格边框与表头正常、超链接可点击、代码块等宽字体正常 |
| 2 | Markdown / HTML 渲染与面板预览 | 生成一份 `.html`（默认进右侧面板预览）和一份 `.md`（默认不进面板、直接落盘） | HTML 同时出现在右侧产物面板（sandbox 内样式正常、无脚本弹窗）和交付文件卡片；`.md` 只出现在工作区与交付卡片，点击 `.md` 卡片在右侧以 Markdown 预览打开 |
| 3 | Excel 公式、精度与数据类型 | 生成含文本列、金额列、百分比列、`{row}` 公式列、合计公式、15 位以上编号字符串与日期列的 `.xlsx`，外加 CSV 大表 | Excel/WPS 打开后公式重算正确、长编号字符串不丢位、日期可排序/计算、无外部链接/宏警告；CSV 表头/行数正确，首行冻结与筛选可用 |
| 4 | PDF 正常路径（本机装 LibreOffice） | 要求生成同名 PDF 报告 | 成功产出 `.pdf`（扩展名 `.pdf`、文件头 `%PDF-`），PDF 阅读器可打开、中文正常、页数与内容完整；工作区**没有** `.~lock.*` 残留文件或 `.tmp` 目录残留；模型汇报的页数与 PDF 实际页数一致（若有 pages 统计） |
| 5 | PDF 无后端与显式降级 | 在**未安装 LibreOffice 的 Windows 测试机/VM**（或由测试装配明确注入空 `PDFBackends` 的专用验收构建）上分别测 a) 直接说“生成 PDF”（模型或用户未指定降级）与 b) 明确要求/引导 `fallbackFormat="docx"` 的降级生成；不要仅靠移除 `PATH` 模拟，因为自动探测还会检查 Program Files 与固定安装路径 | a) 首次 `format=pdf` 被拒（未执行拒绝）后模型能理解并改用 `docx` 或询问用户，**任务最终正常 `TaskComplete` 完成、不进入人工核对死锁**；b) 传 `fallbackFormat="docx"` 时磁盘生成的文件后缀确实是 `.docx`，模型最终回复**明确写出已降级为 Word/DOCX**，没有把 `.docx` 冒充 PDF；无 PDF 失败后任务完成不阻塞 |
| 6 | 交付卡片打开、另存与定位 | 点击卡片主区域，再分别点“另存为”和“在文件夹中” | 主卡片调起系统默认程序；另存为弹出系统对话框、默认文件名正确、保存后可打开、取消无报错；在文件夹中弹出 Explorer 并选中目标文件 |
| 7 | 卡片与撤销/diff 边界一致性（§8.7） | 同一轮里模型同时用 `file_write` 写 1 个 `.md` 代码/笔记文件、用 `document_render` 写 1 个 `.docx`；另起一轮只用 `document_render` 写 1 个 `.docx` | 混排轮：`.md` 正常显示 diff 统计与“撤销”，`.docx` 独立显示为交付文件带“Word”标签与次按钮、**无撤销按钮、无 `+0 -0` 假 diff、无“无快照”字样**，上方变更汇总只统计 `file_write` 文件、视觉协调；纯 `document_render` 轮：不出现上方 diff 变更汇总条（无“撤销本轮”“查看变更”），只有干净的交付文件卡片 |
| 8 | 覆盖保护与同名冲突 | 先生成 `报告.docx`；再要求“再生成一份叫 `报告.docx` 的文档”（引导或观察默认行为）；然后在用户明确同意后覆盖（`overwrite=true`）；另测用 Excel/Word 打开某 xlsx 保持占用时再让模型覆盖它 | 未传 `overwrite` 时写前拒绝且不改动原文件，模型主动说明文件已存在并询问或改存新文件名；同意后 `overwrite=true` 成功覆盖且卡片与钉版哈希更新为新文件；目标被外部程序占用/打开时模型收到可读原因（未破坏目标文件），换文件名生成成功并完成任务 |
| 9 | 外部篡改与交付证据恢复（M7 核心） | 生成 `报告.docx` 并让模型准备收尾交付前/提交完成后，在 Explorer 中用外部编辑器改动该文件或替换文件字节，随后手动继续让模型“确认并完成任务” | 终态/完成核验识别到交付证据与实际文件不一致而未伪装完成；模型按提示用 `overwrite=true` 重新生成该文档后再提交 `TaskComplete`，**最终成功完成并进入 `Completed`**（无死锁、无 `[操作未重复执行]` 拦截） |
| 10 | 先失败后重试与熔断边界 | a) 诱导模型连续用不同错误 IR 调 `document_render`（每次改一点参数）再纠正成功；b) 构造完全相同参数反复写失败（如目标路径被固定拒绝或让 mock/特定操作键连续失败 3 次） | a) 修改参数后 key 变化，正常重试成功，不因早期失败无法 `TaskComplete`；b) **同一规范化 `operation_key` 连续 3 次失败触发同键熔断**（模型收到停止自动重放的提示，Run 停在 `inspect_failure` / `no_progress` 诊断情境而非无限循环重试），手动补充指令可恢复——证明防死锁没有把 §5.7 熔断防线一起拆掉 |
| 11 | 审批档位与“记住”一致性 | 分别在 `strict`、`balanced`、`auto`（自动）档位下生成 `.docx`；`balanced` 下审批弹窗勾选“本会话总是允许”后再生成第二份 | `strict`/`balanced` 首次均弹出审批且显示风险为中风险、工具名清晰；勾选“总是允许”后同会话同工作区第二次不再弹；`auto` 档不弹审批直接执行；拒绝审批时工具未执行、不产文件、进度显示未执行，任务不被卡死 |
| 12 | 完全访问模式回归（§10.2） | 在桌面 GUI 手动开启某会话“完全访问”授权后，要求模型生成 `.docx`；随后在同一会话让模型用 `file_write` 写一个普通文本文件 | `document_render` 不在完全访问工具列表，模型收到“工具不在本轮可用列表/未启用”的 unknown/capability 提示；授权**没有被撤销**，紧接着 `file_write` 仍按完全访问规则成功；撤销完全访问后普通档正常 |
| 13 | 关闭诊断轨迹与重启恢复（§5.5、§8.5） | 在设置中关闭诊断轨迹后生成 `.docx` 并完成任务；完全退出并重启原生 EXE，回到该会话查看历史消息卡片、任务详情与执行批次 | 关闭诊断后新生成的文件卡片、完成证据与任务状态照常写入和查询；重启后历史卡片仍能正确显示文件名与次按钮、点击仍能打开/导出，工具批次显示的状态与重启前一致 |
| 14 | 计划模式与只读预设隔离 | 切到计划（Plan）模式要求模型“顺便直接帮我生成 Word 文件”，再切 `minimal` / `chat` 预设尝试生成 | Plan 模式只输出计划不调用 `document_render` 落盘（即便模型尝试也被工具白名单阻断）；`chat`/`minimal` 工具列表不含 `document_render`，模型只能给文本方案或建议切换预设 |
| 15 | 窄栏、长文件名、暗色与键盘焦点 | 缩窄右侧/对话区域，生成含中文、空格、逗号、`&` 的超长文件名 `.docx`，切换暗色，用 Tab 聚焦各次按钮并操作 | 卡片不横向溢出、长文件名可截断/可读、按钮不重叠，Explorer `/select,` 对特殊字符路径定位正确（若失败记录为未通过并修复），焦点可见且顺序合理，ESC/取消正常；保存截图与视口宽度 |

**真机验收记录要求（§9.3、§8.4、§8.7）**：为每一项记录：构建 commit SHA、EXE SHA-256、构建命令、隔离 `WALLE_DATA_DIR`、模型/端点、会话/任务/Run ID、OS 与 Office/WPS/LibreOffice 版本、磁盘文件哈希/大小、调用日志与截图路径、执行日期、通过/未通过/未测结果；未测项必须明确写“未验证（原因：…）”，严禁标为通过。

## 12. 实施里程碑、原子提交拆分与回滚预案

### 12.1 提交治理基线与硬约束

以下规则在拆解提交前先固化，实施过程中不得以“赶进度”为由突破：

1. **不擅自提交**：本设计文档本身以及后续任何里程碑的 `git commit`，都必须在用户**明确指示提交**后才执行（“帮我实现”不等于“帮我 commit”）。禁止 `--no-verify` 跳过钩子，禁止 force push 到 `main`（契约 §11.1）。
2. **`.rule/` 单独成提交、绝不与代码混提**：`docs(rule): ...` 是本仓库已核实的提交惯例（`git log` 可见 `docs(rule): ...` 提交记录）。同一里程碑内若既有 `.rule` 改动又有代码改动，先提 `.rule`（或按依赖顺序独立成笔），每笔只含单一关注点（契约 §11.2）。
3. **Conventional Commits 格式（契约 §11.1）**：`<type>(<scope>): <subject>`，`<subject>` 中文动词开头、≤ 50 字、结尾不加句号。scope 优先从 `agent/tools/storage/events/eventbus/provider/hooks/skills/memory/services/frontend/main/rule/doc` 中选；**新包 `docgen` 按 `package-structure.md` §5 第 3 条“提交信息 scope 用新包名，并在 body 说明新增理由”使用 `feat(docgen): ...`**；跨 `agent/tools/storage/workitem/app` 的横切改动按契约 §11.1 **省略 scope**（如 `feat: 新增文档生成工具并接入交付证据链`），并在 body 逐行列出涉及包与原因。`workitem` 不在 §11.1 枚举列表内——含 `workitem` 的提交同样省略 scope 或在 body 说明（本方案统一采用省略 scope，最稳妥）。
4. **每个提交都必须可独立构建与通过测试**：后端 Service、生成绑定、前端消费可以拆笔，但**生成绑定必须随后端方法一笔提交**，这样后端提交后旧前端仍能通过 `vue-tsc`，前端提交后再通过完整检查；漏提生成绑定才会造成中间提交失败。本方案推荐 M3 单笔跨模块提交以减少状态切换。`Entry.ValidateInput` 机制（含单测）先于消费它的 `document_render` 落地。
5. **每次准备提交前真实执行 §9.1 检查矩阵（§11.5.1）并按 §9.3 如实汇报**：M-1 已执行 `gofmt -l .`（输出 0）、`go build ./...`、`go vet ./...`、`go test ./...`、`pnpm --dir frontend build`、`pnpm --dir frontend test`，均通过。按用户明确要求，`scripts/build.sh` 本轮暂缓执行（其下载步骤可能依赖 GitHub 网络），**未标记为通过**；最终提交前仍需补齐该门禁。
6. **格式基线已确认先独立处理（§14.6）**：最新 `f4f6eb2` 格式化前 308 个文件不符合 gofmt；执行后为 0。仓库 `core.autocrlf=true` 会归一化行尾，因此已新增根 `.gitattributes`（`*.go text eol=lf`）作为持久化基线；Git 索引原本已是 LF，不创建空的 mass-style 提交。测试 harness 修复单独提交。
7. **主根目录身份已确认前置修复（§14.7）**：先执行 M-2 身份持久化/复核改造（含独立迁移），再实施 M3 的打开/定位/导出。

#### 12.1.1 M-1：可复现 gofmt / 行尾基线（已确认，最先执行）

- **Commit M-1a：`chore: 统一 Go 文件行尾为 LF`**
  - 新增根 `.gitattributes`：`*.go text eol=lf`；不改 Go 逻辑、不引入文档生成代码。
  - 已执行 `gofmt -w .`，最新 `f4f6eb2` 格式化前 308 个文件、执行后 `gofmt -l .` 为 0。Git 索引原本已是 LF，因此不创建空的 mass-style 提交。
- **Commit M-1b：`test(frontend): 修复预设反馈测试同步`**
  - 修复 `ComposerPresetFeedback.test.ts` 的响应式 `activePresetId` mock，并区分计划模式禁用原因与纯对话隐藏入口。
- M-1a/M-1b 与 M0–M4 分离；Go/前端检查均已通过。按用户要求，`scripts/build.sh` 暂缓执行，未标记为通过；提交仍需用户明确授权。

#### 12.1.2 M-2：主工作区目录身份修复（已确认，M0 前完成）

- **Commit M-2：`feat: 持久化并复核主工作区目录身份`**（跨 `workspace`/`storage`/`services`，省略 scope，body 说明契约 §5.4 前置修复）。
- 追加迁移保存主根平台身份与 path key；`workspace.Resolver`/`FileService.openPathAtRoot` 在打开时复核身份；目录被替换、不可访问或身份变化时返回固定错误，不回退默认根。
- 测试覆盖原目录移走 + 同路径换新目录、Windows 文件 ID、Unix device/inode、路径别名与附加根回归。
- 文档生成功能本身仍零迁移；M-2 的 additive schema 需在回滚说明中单独评估。
- **已实现并检查通过**：新增 `0050_workspace_identity.sql`；项目/会话身份字段、懒回填、身份变化拒绝、CLI/子 Agent 身份写入、FileService 替换目录拒绝及迁移回归测试均已落地；全量 §9.1 矩阵通过。尚未提交。

### 12.2 M0：规则包登记与方案定稿（§14 已确认，M-1/M-2 后执行）

前置条件：§14.1–§14.7 已确认；先执行 M-1 格式基线与 M-2 主根身份修复，再开始 M0。文档入库用 `docs(doc): 新增文档生成平台详细设计`，仅在用户明确要求时执行。

- **Commit M0-1：`docs(rule): 登记文档生成领域包归属`**
  - 改动文件（仅 `.rule`，精确三处）：
    1. `.rule/package-structure.md` §2 标准目录树：在 `│   ├── artifact/` 行之后、`│   ├── app/` 行之前插入一行（保持现有缩进与注释列风格）：
       `    ├── docgen/                  # 统一文档 IR 校验与 DOCX/XLSX/MD/HTML/TXT 渲染、可选 PDF 转换后端编排`
    2. `.rule/package-structure.md` §3 包职责与禁止表：在 `| `artifact` | ... |` 行之后插入：
       `| `docgen` | 文档中间表示（IR）与限制校验、内置主题与用户模板处理、DOCX/XLSX/MD/HTML/TXT 纯 Go 渲染、可选 LibreOffice PDF 转换后端编排与渲染自验 | 直接 SQL、写 Wails DTO、自行打开工作区路径或发起网络请求、import `tools`/`services`/`agent`/`storage`/`artifact`/`eventbus`、引入 CGO/AGPL 依赖 |`
    3. `.rule/contract-index.md` B 段关键词索引：在 `右侧工作区` 行后新增一行 `- 文档生成 / docgen / document_render / DocumentIR / WorkbookIR / LibreOffice / 另存导出`（A 段第 18 行已有“标准包结构：package-structure.md”导航，无需重复改 A 段，保持最小 diff）。
  - 验证：`git diff --cached --name-only` 确认只有上述两个 `.rule` 文件，`git diff --check` 无空白错误；**即使纯 Markdown 提交也按 §9.1 执行完整检查矩阵并如实汇报**，不以“无代码变更”跳过门禁。
- **Commit M0-2：`docs(rule): 明确桌面原生另存导出的边界`**
  - 独立一笔，不与 M0-1 合并（避免“包结构登记”与“安全边界条款解释”两个不同关注点混在一笔 `.rule` 改动里，遵守契约 §11.2 原子提交精神）。
  - 改动文件：仅 `.rule/engineering-contract.md` §10.1（第 300 行那条），在“文件和命令必须经过工作区范围校验。项目外目标只允许按 §10.2 已获授权的宿主范围校验处理，仍须核验实际会话目录身份和系统访问权限。”之后原样追加 §8.2/§14.1 已确认的澄清句，**不改动任何其他字、不改 §10.2 白名单、不放宽工具写入限制**。
  - 同步检查：A 段/B 段索引已有 `安全 / ... / 工作区 / 审批链` 与 §10.1 条目，无需改条款编号。
- **M0 状态**：三份 `.rule/` 已按 M0-1/M0-2 修改；gofmt、Go build/vet/test、前端 build/test、`git diff --check` 均通过。按用户要求，`scripts/build.sh` 本轮暂缓执行（其下载步骤可能依赖 GitHub 网络），未提交。

### 12.3 M1：`internal/docgen` 纯渲染领域包（2 个原子提交）

特点：M1 两笔提交**只触碰 `internal/docgen/**`、`go.mod`、`go.sum`**（及各自包内 `_test.go`），不注册工具、不改 `internal/agent`/`internal/storage`/`internal/tools`，因此对现有运行时行为零影响；即使 M1 合入后暂停，生产行为也与之前完全一致（天然的安全中间态）。

- **Commit M1-1：`feat(docgen): 新增文档中间表示与多格式渲染引擎`**
  - 提交 body 必写（满足 `package-structure.md` §5 第 3 条“在 body 说明新增理由”）：现有 `rag`（解析/嵌入）与 `artifact`（文本/HTML 版本存储）均不承担“结构化 IR → Office Open XML/表格二进制渲染”职责；新建独立领域包以保持渲染逻辑纯净、可脱离 DB 与 Wails 单测，并约束其不依赖上层包。
  - 新增文件（实际拆分，单文件保持聚焦）：
    - `types.go`（`Format`、`DocumentIR`、`Block`、`InlineRun`、`ListItem`、`TableCell`、`ChartSpec`、`WorkbookIR`、`SheetSpec`、`ColumnSpec`、`Value`、`Asset`、`AssetRefs`、`Issue`、`Report`、`Output` 等公开类型）
    - `errors.go`（`ErrValidation` / `ValidationError`、`ErrTemplateInvalid`、`ErrRenderFailed`、`ErrBackendUnavailable`、`ErrPDFBackendTimeout`、`PDFBackendTimeoutError`（保留 cause + `NonFatalTimeout` 标记）、`ErrPDFConvertFailed`）
    - `limits.go`（§4.5 上限常量集中定义与校验计数器）
    - `validate.go`（`Engine.ValidateInput`、`Engine.RequiredAssets`、IR 结构/块数/链接 scheme/公式注入/`{row}` 占位符校验、目标扩展名与格式一致性纯校验辅助函数——供工具层 `ValidateInput` 与 `Render` 共用同一套纯校验入口，**杜绝两套规则漂移**）
    - `theme.go`（`default`、`report-cn`、`compact` 三套主题参数 struct）
    - `ooxml_types.go`（**全部带 `xml:` struct tag 的 OOXML 序列化结构体**，字段声明顺序严格按 ECMA-376 子元素顺序，杜绝 `fmt.Sprintf` 拼 `<w:rPr>`）
    - `template_docx.go`（基包内存生成、ZIP 安全预检、种子 part + 内部关系传递闭包、全部 rels/域代码安全扫描、`attachedTemplate` 最小剥离、样式/numbering schema 顺序合并、`{{walle:body}}` 插入、跨 run 标量替换、`placeholder_leftover` 扫描、可重现 ZIP 打包）
    - `render_docx.go`（块渲染、`wp:inline` 图片与 `docPr id` 递增、`tblHeader`/`cantSplit`、连续 `numId`、可选 TOC 复杂域）
    - `chart.go`（`chart` 块纯 Go `image.RGBA` 1200×720 柱状/折线/饼图 PNG 编码：坐标轴、网格、图例色块与数字刻度用 `golang.org/x/image/font/basicfont.Face7x13` 和基础几何绘制，中文标签放到紧邻数据表并按 §6.3 记 `chart_label_fallback` warning；不读取系统字体路径、不引入字体文件，保证 `CGO_ENABLED=0` 与四平台行为一致）
    - `render_xlsx.go`（`excelize` 实现：4 步默认 `Sheet1` 处理、`writeCellTyped`、非流式/`StreamWriter` 分界、`bytes.Reader` 快照 CSV 流式读取、`#` 编号样式池复用防 `<xf>` 爆炸、A4/横向页面设置、`SetCalcProps`）
    - `render_md.go`、`render_html.go`、`render_txt.go`（Markdown/HTML/TXT 纯文本渲染与转义、`PreviewText` 填充、`ArtifactType` 标记；`render_text.go` 共享文本清洗、目录锚点、表格宽度归一化与转义辅助）
    - `inspect_docx.go`、`inspect_xlsx.go`（§6.6 渲染后自验：DOCX zip 条目与 XML well-formed/关系闭合检查、XLSX `OpenReader` 回读；PDF `%PDF-` 头与页数自验随 M1-2 落地）
    - `engine.go`（`Config`、`NewEngine`、`Engine.Render` 顶层路由：M1-1 中 `format == pdf` 分支返回 `fmt.Errorf("%w: PDF 后端尚未装配", ErrBackendUnavailable)`——该行为在 M1-1 有明确单测锁定，M1-2 替换为真实 PDF 后端选择逻辑）
  - 依赖变更：`go get github.com/xuri/excelize/v2@v2.11.1` 后 `go mod tidy`；确认 `go.mod` **无 `replace`**、无 CGO 依赖（`go list -deps -f '{{if .CgoFiles}}{{.ImportPath}}{{end}}' ./internal/docgen` 输出为空！把这条命令加进 M1 验收）；`excelize` 传递依赖若引入新间接模块，在 commit body 简述其用途与许可证（BSD-3-Clause 兼容）。
  - 测试与验收（cwd=仓库根）：`gofmt -l internal/docgen`（输出空）、`go build ./...`、`go vet ./...`、`go test ./internal/docgen/...`（含 §11.1 中除 `pdf_libreoffice_test.go` 外的全部用例；PDF 用例随 M1-2 落地）、`CGO_ENABLED=0 go build ./internal/docgen/...`。补充建议（非替代 §9.1）：`go test -race ./internal/docgen/...`。**准备提交前仍须执行 §11.5.1 完整矩阵**（前端未改也要按契约如实运行并汇报），不能仅以包级测试替代全量检查。
  - **M1-1 状态（已实现，未提交）**：
    - `internal/docgen` 已落地统一 IR、严格校验、限额、主题、DOCX/XLSX/MD/HTML/TXT 渲染与渲染后自验；DOCX 支持用户模板关系闭包、跨 run 占位符、样式/numbering 合并、主动内容与危险域拒绝、`attachedTemplate` 剥离和可重现 ZIP；XLSX 支持公式白名单、15 位精度、CSV 流式与回读自验；文本格式支持完整转义、目录、图表与干净降级。
    - M1-1 的 `format=pdf` 分支仍按设计返回 `ErrBackendUnavailable`，未装配 LibreOffice，也未实现 PDF fallback；该部分留在 M1-2。
    - 依赖已锁定 `github.com/xuri/excelize/v2 v2.11.1`，`go mod tidy` 完成，`go.mod` 无 `replace`；`go list -deps -f '{{if .CgoFiles}}{{.ImportPath}}{{end}}' ./internal/docgen` 输出为空。
    - 验证通过：`gofmt -l internal/docgen` 无输出；`go build ./...`、`go vet ./...`、`go test ./...`、`git diff --check` 均通过；`go test ./internal/docgen -count=1`、`-shuffle=on -count=3` 与覆盖率检查通过（80.1%）；前端 `pnpm --dir frontend build`、`pnpm --dir frontend test` 通过（85 个文件/485 个测试 + 23 个导航测试）。
    - 手动执行 `CGO_ENABLED=0` 的 `windows/amd64`、`darwin/amd64`、`darwin/arm64`、`linux/amd64` 四个目标 `go build ./internal/docgen` 均通过（非 Windows 使用 `-tags purego`）。`go test -race ./internal/docgen` 因本机没有 `gcc`/`clang` 无法编译 `runtime/cgo`，未运行到测试，**不计为通过**。
    - 按用户要求未执行 `scripts/build.sh`；当前仅为 Go 单元测试、OOXML/XLSX 结构自验与四平台包编译，**尚未在 Microsoft Word/WPS/LibreOffice 真机验证**，不标记为真机验收通过；相关验收留在 M4。

- **Commit M1-2：`feat(docgen): 接入可选 LibreOffice PDF 转换后端`**
  - 新增 `pdf.go`（Engine 的 PDF 编排：DOCX 中间渲染、临时目录创建/清理、后端选择、PDF 自验与 fallback）与 `pdf_libreoffice.go`（`LibreOfficeBackend`：探测/缓存、固定参数、Windows file URL、snap 非隐藏目录、受管 runner 调用与安全错误分类）。
  - 修改 `engine.go`：`Render` 的 PDF 分支改为 §6.5.2 的 `backend.Available(ctx) && backend.SupportsInput(inputFormat)` 遍历选择逻辑，替换 M1-1 的占位错误；`ValidateInput` 在无显式 fallback 时只读探测 PDF 后端；非 PDF 渲染行为不变。
  - 测试：§11.1 `pdf_libreoffice_test.go`（fake runner 覆盖参数/隔离/Windows file URL/无输出/非 PDF/零页/退出码/启动失败、超时同时匹配 sentinel 与 DeadlineExceeded 且标记非致命、父取消、snap 目录失败、fallback 的 Output/Report、后端选择与可用性缓存）。**目标 `.pdf`→`.docx` 改名属于工具层，放在 M2 验证。**
  - 验证：同 M1-1 的 Go 侧检查 + `go test ./internal/docgen/...`（含 PDF fake runner 用例）+ 四平台 `CGO_ENABLED=0 go build ./internal/docgen`；因新增跨平台依赖与平台路径逻辑，提交前执行 §11.5.1 完整矩阵及 `bash scripts/build.sh` 四目标交叉编译。
  - **M1-2 状态（已实现，未提交）**：
    - `format=pdf` 仅接受 `document`，内部先渲染 DOCX，再按序选择首个可用且支持 DOCX 的 `PDFBackend`；`Config.PDFBackends == nil && Runner != nil` 时自动装配 LibreOffice，非 nil 空切片显式禁用。
    - LibreOffice 使用固定参数数组与独立 `profile/`，默认超时 90 秒、上限 120 秒；输入固定为 `in/input.docx`（`0o600`），输出经常规文件、大小、`%PDF-` 头与可解析页数 > 0 自验后返回，临时目录在成功/失败路径均清理。
    - 无后端或转换失败且显式 `fallbackFormat=docx` 时交付真实 DOCX，`Report` 标记 `RequestedFormat=pdf`、`ActualFormat=docx`、`Degraded=true`，首条 warning 为 `pdf_fallback`；父上下文取消原样返回，不降级。
    - 独立复核后补齐四个边界：后端探测期间取消原样传播且 PDF 自验返回前复核上下文；缓存命中复核可执行文件、启动失败清缓存并重探一次；Linux PATH 增加 `libreoffice`；普通 runner 错误保留底层 cause 供 `errors.Is/As`，但 `Error()` 仍只输出受控类别与退出码。
    - 验证通过：`gofmt`、`go build ./...`、`go vet ./...`、`go test ./...`、docgen 随机顺序重复测试、前端 build/test、四平台零 CGO 包编译与空 CGO 依赖检查；PDF fake runner 覆盖 §11.1 要求的主要边界。
    - 按用户要求未执行 `scripts/build.sh`；未启动真实 LibreOffice 做转换，真实命令兼容性、字体排版、snap 可达性与 Windows 进程回收仍留 M4 真机验收，不标记为通过。

### 12.4 M2：守卫扩展机制与 `document_render` 全链路（3 个原子提交）

按契约 §11.2“机制重构与业务功能分离”，把 `Entry.ValidateInput` 与 `NonFatalTimeout` 守卫分类分别独立成 refactor 提交；两者本身对既有工具行为零变更（除显式实现标记的测试错误外）。

- **Commit M2-1：`refactor(tools): 支持工具执行前参数纯校验扩展`**
  - 改动文件：
    1. `internal/tools/registry.go`：`Entry` struct（已核实位于 `registry.go:47`）新增 `ValidateInput func(ctx context.Context, argsJSON string) error` 字段，注释写明契约：**纯函数、无副作用、不访问网络/不执行命令/不写文件；不得返回或包装 `tools.ErrOperationScope`（也不包其他会被 `fatalToolError` 判致命的哨兵，保持普通 `fmt.Errorf` 中文原因即可）；返回非 nil 表示在写前拒绝（不触发 Hook/审批/journal）**。
    2. `internal/tools/guard.go`：在 `executeGuardedBusiness` 的 `file_write` 预检块（`guard.go:267-274`）之后、`preHook`（line 276）之前加入 §7.2 片段中的 `if e.ValidateInput != nil { if err := e.ValidateInput(ctx, rawArgs); err != nil { return reject(err) } }`（参数原始 JSON 变量名以该函数实际形参/局部变量为准；ADK `GuardedTool` 与 PTC `ExecuteGuarded` 都已核实共用 `executeGuardedBusiness`，**不要只在 `g.validate` 里加而漏掉 PTC 路径**）。
       - 若 `ValidateInput` 签名需要解析后的 argsJSON，确认 guard 链此处传给 Hook 的是同一份未经改写的原始入参；生产 PTC 经 `rc.InvokeTool → GuardedTool.InvokableRun`，直接 `ExecuteGuarded` 是另一条公开入口，二者都汇入 `executeGuardedBusiness`。
  - 测试（仅 `internal/tools` 包内）：虚拟 Entry 的 `ValidateInput` 固定报错，分别经 `GuardedTool.InvokableRun`、公开 `ExecuteGuarded` 与包内 `executeGuarded` 调用：
    - 公开入口断言 `"[工具调用已拒绝] ..."`、`err=nil`；`executed=false` 用包内入口或 tool/journal 计数器断言（公开 `ExecuteGuarded` 无 executed 返回值）；
    - 断言 `preHook`/`postHook` **均未被调用**、审批回调未被调用、`BeginOperation`/journal 落库次数为 0（用带计数器的 fake repo 或临时 DB 查询 `conversation_task_operations` 为空）；
    - 断言未设置 `ValidateInput` 的既有工具（如 `file_write` 普通路径、`shell_exec`）调用序列与改动前完全一致（回归锁定）；
    - 断言 `ValidateInput` 通过后工具正常执行，且 preHook 修改参数后的业务参数校验仍由原工具负责（明确 `ValidateInput` 只是写前预检，不替代业务内部二次校验）。
  - 验证：`gofmt -l internal/tools`、`go build ./...`、`go vet ./...`、`go test ./internal/tools/...`；准备提交前执行 §11.5.1 完整矩阵并按 §9.3 汇报。

- **Commit M2-1b：`refactor(tools): 支持领域超时非致命分类`**
  - 改动：`internal/tools/guard.go` 的 `fatalToolError` 在通用 `context.DeadlineExceeded` 判断前识别 `interface{ NonFatalTimeout() bool }`；仅标记为 true 的领域超时免除整轮致命，其他错误行为不变。不 import `docgen`，用测试内 fake error 验证，保持框架不依赖具体领域。
  - 测试：fake 同时 `Unwrap() context.DeadlineExceeded` 且实现标记 → `fatalToolError=false`；普通 DeadlineExceeded → 仍 true；普通 Canceled → 仍按原规则。
  - 验证：完整 §11.5.1 矩阵。

- **Commit M2-2：`feat: 新增文档生成工具并接入交付证据链`（跨模块横切，省略 scope，body 说明）**
  - 改动文件清单（逐一对照 §7.1–§7.6 矩阵，不多改也不少改）：
    1. `internal/tools/builtin/document_render.go`（新建）：`documentRenderInput` JSON Schema 结构体、`DocumentRender` 工具、`NewDocumentRender`、§7.3 固定执行流水线（§7.3 含 `ReportToolNotStarted` / `ReportToolEffect` 回执矩阵、**绝不返回 `tools.ErrToolRejected` 也绝不调用 `tools.ReportWriteConflict`**、`ErrPDFBackendTimeout` 与 `fileCommitUnknown` 的 `(text, nil)` 非致命处理、`ctx.Err()` 用户取消原样上抛、返回给模型的诚实中文摘要含降级/页数/素材警告/`evidence.Path` 相对路径与“交付证据失效请 overwrite=true 重新生成”提示）；`createArtifactFunc` 回调签名与 §7.5.2 产物面板同步（`PreviewText` ≤ 2 MiB 限制、失败仅记 warning 不影响已落盘文件 succeeded 状态）。
    2. `internal/tools/builtin/document_render_validate.go`（或同目录独立文件）：`DocumentRenderValidator` 实现 `Entry.ValidateInput`——纯参数/路径/扩展名/IR 大小与结构/`engine.ValidateInput` 纯规则校验 + §4.4 步骤 4 的轻量素材存在性/普通文件非 symlink/大小上限检查（经 `tools.OpenFileToolPath` 与 `target.Root.Lstat`）+ PDF 后端轻量 `Available` 预检（**绝不 spawn `soffice --version`**），**全程不写文件、不产生副作用、不包装 `ErrOperationScope`**；完整字节内容校验（PNG/JPEG `DecodeConfig` + 完整 `image.Decode`、CSV 列数、模板 ZIP 宏检查）留在工具第 3 步内存快照上执行，失败走 `ReportToolNotStarted` + `(text, nil)`。
    3. `internal/tools/builtin/commit_bytes.go`（或放 `file_write_commit.go` 同目录新文件）：`commitBytesFile`（无包级可变状态，纯无状态函数）。复用 `file_write_commit.go` 的 `fileCommitOutcome`、`fileCommitFingerprint`、`fingerprintFile`、`probeWritableFile`、`commitExistingFile`；新建分支用 `os.Root` 逐级 `Lstat` 拒 symlink 与 `MkdirAll` 后，临时文件 `.walle-write-<uuid>.tmp`（`O_CREATE|O_EXCL|O_WRONLY`，`0o600`）+ `Sync`/`Close` + `root.Link(tmp, path)` 原子防覆盖链接创建（失败 `errors.Is(err, fs.ErrExist)` 映射为已存在冲突 → `fileCommitNotCommitted`）+ `root.Remove(tmp)`，已存在覆盖分支 `root.Rename` + 提交前 fingerprint 复核。`file_write` 原有函数与逻辑一行不改。
       - **包禁止项合规说明（写进 commit body）**：`package-structure.md` §3 规定 `tools/builtin` 禁止“跨工具共享状态”。`commitBytesFile` 不新增任何包级 `var`（无全局缓存、无全局锁、无跨调用可变 map），所有状态都在单次调用的栈变量与 `os.Root` 句柄中；`DocumentRender` 的 `docgen.Engine` 字段并发只读（内部探测缓存若用，置于 `docgen` 内部并以 mutex 保护）。因此该 helper 是**无状态共享纯函数**，不违反“跨工具共享状态”禁令。
    4. `internal/app/docgen_runner.go`（新建，`package app`）：`managedCommandRunner` 实现 `docgen.CommandRunner`——`context.WithTimeout` + `tools.NewManagedCommand` + 两个 `NewBoundedBuffer(32*1024)`；父取消原样返回，子超时返回保留 `cctx.Err()`/`runErr` 链的 `&docgen.PDFBackendTimeoutError{Cause: ...}`。Windows 进程回收按现有 best-effort 实现，不宣称 Job Object。
    5. `internal/tools/task_effect.go`：扩展 `targetPath` 条件；为 `document_render` 计算 `ConflictTargetPaths`（请求路径 + PDF fallback 路径）并传入 journal；`ErrTaskWriteConflict` 分支返回文档工具固定文案；新增 `NonFatalTimeout` 标记识别（不改其他工具 fatal 语义）。
    6. `internal/storage/task_operation_repo.go`：`TaskOperationInput` 新增仅内存 `ConflictTargetPaths []string`；`BeginOperation` 为 `document_render` 增加未决写冲突参数化准入；`LatestTaskWrites` 放行 `document_render`。不新增表/列/迁移。
    7. `internal/storage/task_terminal_repo.go`：`HasSuccessfulFileWrite` SQL（line 169–175）改为 `tool_name IN (?, ?)` 参数化绑定 `task.ID, "file_write", "document_render"`。
    8. `internal/workitem/operation_review.go`：`DecideTaskOperationReview` line 54 `case storage.TaskOperationFailed` 内改为 `operation.ToolName == "shell_exec" || operation.ToolName == "document_render"`（line 51 `hasWriteRejection` 与熔断器逻辑一行不动）。
    9. `internal/app/app.go`：按 §7.1 在 artifactMgr/save_artifact 之后注册；用 `settings.Get` 读取 LibreOffice 路径并检查 `toolReg.Register` 错误；读取 `tool.document_render.enabled`，`false` 时 `SetEnabled`。**不调 `RegisterFullAccessBuiltin`**；`createArtifactFunc` 适配 `artifactMgr.Create`。
    10. `internal/agent/engine.go`：按 §7.7.2 条件化文档工具提示；技能索引按本轮实际工具集过滤；`document_render` 仅对 `managesConversationTask(options)` 为真的来源装配，其他来源在 `buildRunTools` 过滤；`internal/agent/full_access.go` 的 instruction digest 同样使用 `access.scope.ToolNames` 过滤结果。
    11. `internal/skills/skills.go` + `internal/skills/builtin/document-authoring/SKILL.md`：`Skill`/`Summary` 增加 `RequiredTools []string`（`yaml:"required_tools"`、`json:"-"`），新技能 frontmatter 写 `required_tools: ["document_render"]`；更新 skills 测试。**不再修改 `preset.Skills`**：该字段当前未被提示组装使用，`"skills": []` 不构成白名单。
    12. 测试代码（全部随本提交一起落地，含 §11.2、§11.3）：
        - `internal/tools/builtin/document_render_validate_test.go`（工具层路径/扩展名/路径段长度、轻量素材存在性与大小、PDF 后端准入、完整内容校验不混入前置阶段的边界）；
        - `internal/tools/builtin/document_render_test.go`（§7.3 分支回执、外部改文件 `beforeCommit` CAS 拒写、目标预存在且 `overwrite=false` 拒绝且无 journal 失败以外的文件变更、`run_files` `Source:"document_render"`/`DiffState:"excluded"`/`UndoState:""` 字段断言、预览产物同步失败不拖垮文件交付、降级 `.pdf`→`.docx` 路径改名在存在性检查之前）；
        - `internal/tools/builtin/commit_bytes_test.go`（硬链接 `overwrite=false` 并发双写只有一个成功、`overwrite=true` 替换成功（POSIX 断言原子替换；Windows 断言 CAS/指纹与最终字节，不把非原子 API 写成原子保证）、父目录 symlink 拒绝、`beforeCommit` 返回错误时不落目标文件）；
        - `internal/workitem/operation_review_test.go` 与 `internal/storage` 相关 repo 测试（`document_render` `failed` → `Settled=true, HasKnownFailures=true`、同键连续 3 次 `failed` 仍触发熔断 `DispatchBlocked`、带 `ReviewRequired=true` 的 unknown 仍阻塞、`HasSuccessfulFileWrite` SQL 参数化查询包含 `document_render` 且排除 `superseded=1`、`LatestTaskWrites` 按最高 `ResultRevision` 选中最新成功记录）；
        - `internal/agent` E2E 八个用例（§11.3 全部，含交付 pinning/stale/同 key 再生/失败不阻塞/前置拒绝零 journal/PTC/完全访问过滤/诊断轨迹缺失/进度批次）；
        - `internal/agent` 提示词快照测试：`standard`/`ptc` 含 `document-authoring`，`minimal`/`plan`/`creator`/完全访问不含；子 Agent、后台 task、compare、goal_criteria 等来源不装配 `document_render`/对应技能；
  - 提交 body 建议写明横切原因：“新增 `document_render` 工具需同时注册工具定义（`app`/`tools/builtin`）、写回执路径归属（`tools`）、交付与完成证据（`storage`）、已知失败结算归属（`workitem`）与运行时提示（`agent`），任一处单独落地都会导致交付卡死或结算阻塞，故按契约 §11.1 跨模块横切变更省略 scope 原子提交。”
  - 验证：完整跑一遍 §11.5.1 全量矩阵（`gofmt -l .`、`go build ./...`、`go vet ./...`、`go test ./...`、前端 build/test；未改平台代码时 `scripts/build.sh` 按契约要求仍执行并汇报），外加 `CGO_ENABLED=0` 编译检查。
  - **M2 状态（已实现，未提交）**：
    - M2-1/M2-1b 已落地：`Entry.ValidateInput` 在非完全访问分支的写前预检后执行，失败零 Hook/审批/journal；`fatalToolError` 识别 `NonFatalTimeout()`，普通超时与取消语义不变。
    - `document_render` 已实现准入校验、素材内存快照、DOCX/XLSX/MD/HTML/TXT/PDF 渲染、PDF→DOCX 实际路径降级、目标存在性/CAS 提交、`run_files` 交付证据、产物面板同步与固定模型文案；业务失败不返回 `ErrToolRejected`，不创建 `conflict_version`。
    - 字节提交器支持多级父目录创建、逐级 symlink 拒绝、硬链接原子新建、覆盖 CAS/暂存/替换、`beforeCommit` 复核与 Unknown 边界；不继承 setuid/setgid/sticky 特殊权限位。
    - M7/storage/workitem 已纳入 `document_render`：请求路径与 PDF fallback 候选路径参与未决写冲突准入，`LatestTaskWrites`/`HasSuccessfulFileWrite` 识别文档交付，failed 作为已知失败不阻塞完成，三次同键熔断与高风险 unknown 阻塞保持不变。
    - 应用已装配受管 LibreOffice runner、`document_render` 注册与 `tool.document_render.enabled` 开关；不注册为完全访问内置工具。`document-authoring` 技能与提示词按实际工具集过滤，standard/ptc/Goal 等允许来源可见，minimal/plan/chat/creator/子 Agent/后台 task/compare/goal_criteria/完全访问不可见。
    - 测试已覆盖守卫预检、领域超时、字节 CAS、文档工具回执/降级/证据/预览失败、storage/workitem 冲突与结算、app runner，以及 §11.3 的 8 个 Agent E2E 主场景及进度批次扩展场景。
    - 独立复核发现并修复 3 项边界：多级缺失父目录创建、覆盖不继承特殊权限位、渲染/暂存/产物同步失败保留脱敏诊断错误链；模型可见文案仍使用固定类别，不泄露宿主路径或正文。
    - 验证通过：`gofmt -l .` 无输出；`go build ./...`、`go vet ./...`、`go test ./...`、`git diff --check` 均通过；前端 build/test 通过（85 个文件/485 个测试 + 23 个导航测试）；四平台 `CGO_ENABLED=0 go build ./...` 通过。
    - 按用户要求未执行 `scripts/build.sh`；未启动真实 LibreOffice/Office/WPS，未运行原生 Windows EXE 真机验收；`go test -race` 仍受本机无 C 编译器限制，未计为通过。尚未提交。

### 12.5 M3：FileService、生成绑定与前端卡片（1 个原子提交）

- **Commit M3-1：`feat: 支持交付文档卡片打开、另存与定位`**（跨 `services` 与 `frontend`，省略 scope；也可拆为后端 + 前端两笔，但生成绑定必须随后端方法提交。本方案推荐单笔跨模块提交，三个动作一次交付）。
  - 后端部分（§8.2）：
    - `internal/services/file_service_open_file.go`（新建或并入现有 `file_service_open.go`）：`OpenWorkspaceFile(conversationID, path string) error`、`RevealWorkspaceFile(conversationID, path string) error` 与 `ExportWorkspaceFile(conversationID, path, targetPath string) error`。
    - 共用安全底座：§14.7 主根身份修复后的解析入口（仍只接主工作区）+ 相对路径/绝对路径拒绝 + 逐级 Lstat 拒 symlink/Junction + 普通文件 + `os.SameFile` + 持句柄 + `beginServiceOperation`/`defer op.Done()`。
    - 打开/定位走可注入 `s.openFileDefaultApp` / `s.revealFileInFolder`；Windows ShellExecute、macOS `open`/`open -R`、Linux `xdg-open`，统一 `startDetachedProcess(cmd *exec.Cmd)`，stdio 保持 nil；更新 `file_service_open_other.go` stub。前后端共用白名单 `.docx/.xlsx/.pdf/.pptx/.odt/.ods/.odp`，宏/旧版/可执行/未知格式拒绝。
    - `ExportWorkspaceFile`：只挂 GUI Service、不注册 Agent 工具；受控前端先弹 `Dialogs.SaveFile` 并快照 conversationId/path；源限主根、目标绝对路径；分块 context-aware 复制、目标同目录临时文件、保留源/目标权限位、`os.SameFile` 短路、取消清理、`os.Rename` 替换（Windows 不承诺原子）；不写 `run_files`/快照/M7。
  - 生成绑定（硬约束）：cwd=仓库根执行 `wails3 generate bindings -ts -d frontend/bindings ./...`（禁止手改 `frontend/bindings/` 下任何文件）。确认 `git status` 里 `frontend/bindings` 的变更**只来自这次生成器输出**（若生成器顺带重排了无关绑定，先检查工作区是否原本有未提交生成差异，在 commit 前确认 diff 干净可控并在汇报中说明）。
  - 前端部分（§8.4）：
    - 修改 `frontend/src/api/index.ts`：已核实 `FileService` 与 `Dialogs` 均已从该文件导出，**无需改动**（实施时读一眼确认行号，若未导出 `FileService` 才补导出，禁止前端组件直接 import `frontend/bindings` 绕过 `api/index.ts`）。
    - 修改 `frontend/src/composables/messageOutputs.ts`：`usesExternalOpen(file)` 正则 `/\.(docx|xlsx|pdf|pptx|odt|ods|odp)$/i`，其余签名/依赖注入按 §8.4.1；测试锁定参数顺序与对话框期间会话快照。
    - 修改 `MessageOutputs.vue`（已核实现有 `v-if`/`v-else-if` 链结构与 CSS）：
      - **不往 `<div v-if="error">` 与 `<section v-else-if="changes.length">` 之间插入任何兄弟节点**（否则会切断 Vue `v-if/v-else-if` 相邻链导致编译报错或分支错乱）；
      - 组件是三个根节点 fragment；错误提示 `<p>` 作为第四个根放在 `</ul>` 后，不插在错误 div 与变更 section 之间；
      - `open(item)`：统一 async 调 `openMessageOutputFile(item, deps, path => workspaceStore.openPrimaryFile(path))`；helper 内部仅对 `usesExternalOpen` 为 true 的文件调 `FileService.OpenWorkspaceFile`，`.md`/`.html`/`.txt` 仍走原 `fallbackOpen` 右侧预览；`busy` 防连点与 `actionError` 文案兜底；
      - “另存为”和“在文件夹中”两个次按钮使用统一 `.side-action` class，CSS 保证首个动作 `margin-left:auto`、`.side-action + .side-action`/`.side-action + .undo` 为 0；`document_render` 文件永远不进 `changes`、没有撤销按钮、不显示 `'无快照'`；
      - `conversationId?: string | null` prop 优先，回退 `workspaceStore.activeConversationId || ''`；父组件 `AssistantMessage.vue` 直接传其 `string|null` ID；弹对话框前快照 ID/path；
    - 测试：§11.4 全部前端/服务测试（含安全白名单、主根身份替换、取消/权限/Windows 句柄与 rename 语义、对话框会话快照、原始错误不泄露、多根 fragment/暗色/窄栏）。
  - 验证：§11.5.1 **完整全量矩阵**（Go `build/vet/test/gofmt`、`wails3 generate bindings` 幂等复查——再跑一次确认无新 diff、`pnpm --dir frontend build`、`pnpm --dir frontend test`），以及因改动平台专用代码（`windows.ShellExecute`、各平台进程打开）执行 **`bash scripts/build.sh`** 四平台交叉编译全部通过。
  - **M3 状态（已实现，未提交）**：
    - `FileService` 新增 `OpenWorkspaceFile`、`RevealWorkspaceFile`、`ExportWorkspaceFile`，复用主根身份解析、逐级 symlink/Junction 拒绝、普通文件与 `os.SameFile` 核验；打开格式白名单为 `.docx/.xlsx/.pdf/.pptx/.odt/.ods/.odp`，定位不受该白名单限制。
    - Windows 使用 `ShellExecute`/Explorer，并在最终路径核验后额外打开不含 `FILE_SHARE_DELETE` 的句柄；新句柄立即 `Stat` 并与原文件身份比对，关闭“最后一次 Stat 到持有句柄”的替换窗口。
    - 独立复核确认 macOS/Linux 的外部启动器会重新解析路径，零 CGO 条件下无法稳定传递已验证文件句柄；因此这两类平台的**一键打开/定位明确 fail-closed**，返回固定中文提示，导出功能不受影响。未以未验证的 `/dev/fd` 方案冒充安全实现。
    - 导出支持 200 MiB 上限、同文件短路、目标目录临时文件、context-aware 分块复制、权限保留、Sync/Chmod/Close/Rename 与取消清理，不写 M7/`run_files`。
    - Wails 绑定已由生成器产出并二次生成确认幂等；语义 diff 仅 `fileservice.ts` 新增 3 个方法、21 行，其他生成文件只有行尾变化。`api/index.ts` 无需修改。
    - 前端已实现 Office/PDF 外部打开、原生另存、定位、会话/路径快照、取消与固定错误脱敏、busy 门控、第四根节点错误提示及 `document_render` 交付卡片；卡片采用紧凑主行 +「更多操作」菜单承载另存/定位，长文件名仅显示 basename 并在提示中保留完整路径；md/html/txt 仍走右侧预览。
    - 验证通过：services 全量测试、Go build/vet/test、前端 build/test（85 个文件/541 个 Vitest 用例 + 23 个 Node 用例）、绑定幂等复查、四平台零 CGO 编译与 FreeBSD services stub 编译。
    - 按用户要求未执行 `scripts/build.sh`；未做 Windows/macOS/Linux 真实 GUI、Office/WPS/PDF 阅读器与文件管理器验收；`go test -race` 仍受本机无 C 编译器限制，未计为通过。尚未提交。

### 12.6 M4：文档同步、四平台构建与 Windows 真机验收收口

- **代码与文档同步提交：`docs(doc): 补充文档生成工具说明与实施状态`**（若 M3 真机验收发现问题产生代码修复，**修复代码单独走 `fix(...)` 原子提交，绝不塞进 `docs(doc)` 提交**）。
  - 更新本文档头部状态为“已实施”，记录各里程碑真实 commit hash、验收日期、§9.3 验证汇报摘要（含未验证平台项）。
  - 同步 `docs/architecture-design.md` 三处最小事实更新（已核对现有行位置）：
    1. `docs/architecture-design.md` 约 line 422 的服务表 `| FileService | ... |` 行：补充“按会话在工作区根内打开交付文档/在系统文件管理器中定位（及经确认的另存导出）”。
    2. 约 line 443 的风险分级表附近：如该表按档位列举工具，给中风险一行补充 `document_render`（生成工作区相对路径 Office/PDF 文档，需审批档位按 `RiskMedium` 处理），或在与 `file_write` 相关的说明处加一句“Office/PDF 文档生成由 `document_render` 承担，统一产出二进制文件并纳入任务交付指纹核验”。
    3. 约 line 174–182 包结构说明处：若该表列出 internal 领域包清单（读实际表格内容确认；若只列入口 `main.go`/`cmd/walle` 则不必硬加），补一行 `internal/docgen` 指向 `.rule/package-structure.md`。
  - 同步 `docs/ui-copywriting.md`（若其中登记了工具卡片动作文案规范）：补“打开 / 另存为 / 在文件夹中”三个动作，保持与组件实际渲染文案逐字一致。
  - **最终收口验收（MUST 真实执行并留痕）**：
    1. §11.5.1 全量命令矩阵全部通过。
    2. `bash scripts/build.sh` 四目标（`windows/amd64`、`darwin/amd64`、`darwin/arm64`、`linux/amd64`）全部成功，产物可执行文件清单与大小记录到验收记录。
    3. 用原生 Windows EXE（非 `wails dev`）按 §11.5.2 的 **15 个场景**逐项实测，记录构建 commit/SHA-256、隔离数据目录、模型/端点、会话/任务/Run ID、磁盘证据与调用日志（参照 `docs/m7-work-items.md`）。
  - **M4 状态（文档与构建已收口，真机未验证，未提交）**：
    - 已同步 `docs/architecture-design.md` 的 FileService 能力、`document_render` 中风险分级、`internal/docgen` 包职责与二进制交付边界；`docs/ui-copywriting.md` 已补充“打开 / 另存为 / 在文件夹中”及导出状态文案。
    - 已新增[文档生成验收记录](document-generation-acceptance.md)，记录基线提交、未提交工作区、Windows 原生 EXE/CLI 构建命令、SHA-256、大小、自动检查结果与 15 项真机未验证原因。
    - 手动构建原生 Windows GUI/CLI：`walle.exe` 68,982,272 字节，SHA-256 `954D4799934B7FD7DA8BFC4C65AB8832CF80B35A909293B232E1C90829FAA113`；`walle-cli.exe` 65,547,776 字节，SHA-256 `7646749043CBA8B0B0712E31DAC18312E022CA3AE456133D35343A6705D6D6E3`。
    - 自动门禁通过：gofmt、Go build/vet/test、前端 build/test、Wails 绑定幂等、四平台零 CGO 全包编译与 FreeBSD services stub 编译；新构建的 `walle-cli.exe --help` 冒烟通过。`scripts/build.sh` 按用户要求未执行；race 因无 C 编译器未执行。
    - §11.5.2 的 15 项均明确标记为“未验证”，原因是当前为非交互式 Agent 会话，无法操作原生窗口、真实模型、审批/保存对话框、Office/WPS/LibreOffice 与 Explorer；未将构建或单元测试通过冒充真机通过。

### 12.7 Python 可选文档后端（ReportLab PDF / python-pptx，已实施、真实渲染未验证）

- **M5 状态（未提交）**：已完成 `PythonRuntime`、`IRPDFBackend`/`ReportLabBackend`、`PPTXBackend`/`PythonPPTXBackend`、`DeckIR`、内嵌 Python 脚本、Engine 后端优先级、工具 schema/准入/错误分类、`docgen.python_path` 设置读取与 `document-authoring` 技能说明。
- **独立审查修复**：审查发现并修复规范化素材路径序列化、PPTX ZIP 条目/解压总量/取消、内容类型与关系闭包结构自验、图片总像素预算提前、blank 顶层标题/副标题冲突、Python 失败缓存失效重探、ReportLab 模板忽略提示、Deck runs 字符与长度校验、极端图表值溢出校验。
- **当前验证**：Go fake runner、Engine/工具集成测试、PPTX 结构自验测试与 Python AST 检查通过；ReportLab 图表调色板通过 dataviz light 模式校验。真实 `reportlab`/`python-pptx` 渲染、中文字体、图表视觉、超时进程回收与 PowerPoint/LibreOffice 打开验证未执行；不得标记为真机通过。
- **配置与降级**：`docgen.python_path` 为空自动探测，修改需重启；PDF 仍优先 LibreOffice，ReportLab 仅作补充并提示简化排版/模板忽略；PPTX 无 python-pptx 时准入拒绝；PPTX 转换超时被 `NonFatalTimeout` 分类，不杀死整轮 Run。

### 12.8 里程碑依赖图与回滚预案

```
M-1 格式基线决策/独立提交（§14.6）
M-2 主工作区目录身份修复（§14.7 已确认；M0 前完成）
  └─> M0 (.rule 包登记 [+ 选项A的§10.1澄清])
        └─> M1-1 (docgen IR+DOCX/XLSX/MD/HTML/TXT) ─> M1-2 (docgen PDF/LibreOffice)
              └─> M2-1a (tools Entry.ValidateInput) ─> M2-1b (tools NonFatalTimeout)
                    └─> M2-2 (document_render + 冲突守卫 + M7/storage/workitem/app/技能)
                          └─> M3-1 (FileService + 生成绑定 + 前端卡片，选项A/B只留其一)
                                └─> 真机验收修复 (fix) ─> M4 (docs 收口 + 最终验收记录)
```

- **每层独立可停**：M1 完成后未注册工具，线上行为与现状完全一致；M2-1 完成后未注册工具，线上行为与现状完全一致。M2-2 合入后即具备完整服务端能力（即使 M3 尚未做，模型也已能生成文件到工作区，只是卡片点击暂不能调系统应用打开），因此 **M2-2 与 M3-1 最好在同一个发布窗口内一起交付**，避免用户看到“点了没反应”的旧卡片体验（注：M3 之前卡片对 `document_render` 仍走 `workspaceStore.openPrimaryFile`，文本编辑器尝试打开二进制可能显示乱码——若发布节奏需要拆开，可在 M2-2 临时让 `open` 对二进制扩展名提示“请在工作区目录中打开”，M3 再替换；但**首选同窗口发布 M2-2+M3-1**）。
- **回滚首选“软关闭”，不回退代码**：
  1. 运营关闭：将 `tool.document_render.enabled` 写为 `"false"` 后重启。新 Run 不再装配工具，系统提示与技能索引恢复；当前 Run 的工具 schema/提示不会动态消失，但进程内调用 `SetEnabled(false)` 会 bump revision，使后续执行被守卫拒绝。已生成文件不受影响。
  2. M7 兼容层（`operation_review.go`、`LatestTaskWrites`、`HasSuccessfulFileWrite`、冲突守卫）保持开启，历史记录仍可结算/查询。
- **完整二进制回退的真实边界**：
  - **文档生成功能本身零 schema 迁移**；§14.7 已确认的 M-2 主根身份修复会另有独立迁移。回退到旧二进制前必须确认旧代码能兼容该 additive schema，不能笼统宣称“整个项目零迁移”。
  - 未完结任务若含 `document_render` 记录：旧 `operation_review.go` 会把 failed 行视为未解决而阻塞；旧 `LatestTaskWrites`/`HasSuccessfulFileWrite` 不认成功文档，空清单任务可能被误判 `Ended`，已有完成候选可能因文件集合变化转 Invalid/Ready；旧前端还会把二进制当文本预览。
  - 因此先处理所有含 `document_render` 的未完结任务，再回退；绝不手工删除审计行。

---

## 13. 风险登记与应对清单

### 13.1 格式、渲染与外部依赖风险

| 风险 | 触发场景与后果 | 本方案已内建防线 | 残余风险与兜底 |
| --- | --- | --- | --- |
| Word 报“发现无法读取的内容/需要修复” | XML/schema 顺序错误、重复 `docPr`/`numId`、控制字符、模板媒体/关系闭包缺失 | struct tag/token 流严格顺序 + 转义/控制字符清洗 + ID 分配 + 全部 part 关系闭包自验；模板按传递闭包保留 media/header/footer/footnote 等依赖 | well-formed 不等于 Word 合法；复杂嵌套仍须真机 Word/WPS 验收，禁止用 `xml:"...,any"` 乱序兜底 |
| `excelize` 精度/流式/公式坑 | 15 位数字精度、超长单元格截断、样式爆炸、CSV 合计超预算、危险公式 | 超 15 位数字强制字符串；UTF-16 长度/公式白名单；样式池；内联公式非流式且 ≤100k 格，CSV 纯数据流式 + 工作簿总预算；`Rows` 迭代自验 | Excel/WPS 真机验证公式重算、日期、长编号与无外链提示 |
| LibreOffice 未安装 / snap / 超时 / 残留 | 私有 `/tmp`、错误 file URL、冷启动超时、Windows 子进程残留 | 原生安装优先；snap 用检查过 error 的 `$HOME/walle-pdf-tmp` 且失败不写 CWD；Windows file URL 补前导 `/`；独立 profile；超时错误保留 cause + `NonFatalTimeout`；Windows 回收为 best-effort | snap/真实取消/RemoveAll 必须实测；不承诺零孤儿或像素级排版一致，页数只报真实解析值 |
| TOC 页码不更新 / 域显示空 | Word 目录域 `TOC \o "1-3"` 在生成时不含计算后的页码，需 Word 打开按 F9 或确认“更新域”；LibreOffice headless 转 PDF 不一定自动刷新 TOC 域 | 默认 `toc` 关闭（非默认开启）；开启时在 TOC 段写提示性占位文本“（目录域：在 Word 中右键‘更新域’可显示最新页码）”，并在 `Report.Warnings` 记 `toc_requires_field_update` 与返回模型文本说明；尝试在 `settings.xml` 写 `<w:updateFields w:val="true"/>` 提示 Word 打开更新（Word 可能弹更新确认框，属正常 Office 行为） | 不承诺“生成的 docx/pdf 目录页码一定已经填好”。若用户强依赖精确页码目录，推荐二期评估 LibreOffice 宏刷新或 `UpdateIndexes` 接口，一期文档与提示词写明此限制，绝不伪造目录页码数字 |
| 内置中文字体在 Linux 纯 Go 绘图中缺失 | `chart` 块用 Go 画 PNG 标签时写中文，服务器/容器无中文字体文件导致中文变方框或需引入庞大 TTF blob | §12.3 `chart.go` 策略：图形、图例色块、坐标轴、数字刻度用内置几何与点阵数字绘制；标签文本优先用 ASCII 数字/短标识，若标签含中文且未配置内嵌字体则绘制到图例/色块编号（`S1/S2` 编号 + 文档正文/图注说明映射）并在 `Warnings` 记 `chart_label_fallback`，**绝不因此引入数 MB 的第三方中文字体二进制进仓库或许可证不清的字体文件** | 一期 `chart` 定位为基础数据可视化辅助；精美复杂图表由模型用 HTML 产物或用户本机 Excel 处理 |
| 用户模板混入样例/样式丢失/悬空关系 | 样例正文混入、页眉 Logo 丢失、header/footer 外链、危险域 | 双分支正文规则 + 种子 part 关系传递闭包 + 全 rels/域扫描 + attachedTemplate 剥离 + 样式/numbering schema 顺序合并 | 冷门模板仍须 Word/WPS 真开；缺失内部目标一律拒绝，不输出半损坏文档 |

### 13.2 运行时、M7 状态机与模型行为风险

| 风险 | 后果 | 防线与验证 |
| --- | --- | --- |
| 漏改 M7 耦合点 / 绕过写冲突 | 交付漏项、失败卡死、新工具覆盖未决 `file_write` 冲突、提交后误报未执行 | §7.6 锁定 `LatestTaskWrites`、已知失败、冲突候选路径、提交 Unknown 边界；E2E 覆盖钉版/stale/同 key 再生/失败不阻塞/冲突拒绝/未知回执。`target_path` 漏改主要影响规范化与审计；`LatestTaskWrites` 漏改会让采集/校验一致省略文档，不会靠数量匹配报错 |
| 模型用 `file_write` 写 `.docx` 或用 shell/Python 绕开 | 文本工具把 base64 或 XML 写成后缀 `.docx` 的假 Word（`file_write` 还会给 `run_files` 写 `DiffState` 引发前端 `isReviewFile` 误判二进制审查），绕过 `document_render` 自验与 IR 校验 | 系统提示词条件化（§7.7.2）+ `document-authoring` 技能明确“禁止用 `file_write` 写 `.docx/.xlsx/.pdf`”+ `document_render` 工具描述首句点明唯一入口。**一期不硬改 `file_write` 拦截 `.docx`**（避免误伤用户明确要求保存文本到 `.docx` 名的边缘场景或改变 `file_write` 既有契约）；若上线观测到高频误用，二期再评审给 `file_write` 增加 `.docx/.xlsx/.pdf` 文本内容拒写并提示改用 `document_render` 的独立规则变更 |
| `ValidateInput` 与工具内业务校验规则漂移 | 前置校验放行了工具内拒绝的坏 IR（或反之），造成报错时机不一致、浪费审批弹窗（用户先点批准再看到失败） | `Entry.ValidateInput` 的 IR 纯校验部分**直接调用 `docgen.Engine.ValidateInput` 同一函数**，工具内第 3 步再执行一次（审批等待期间工作区、素材或 PDF 后端状态可能变化）——同一个纯函数幂等执行两次无副作用，开销极小（IR ≤256 KiB，纯内存微秒级），彻底消除逻辑分叉；素材内容级检查只在工具内快照执行（§4.4） |
| 准入前拒绝被误称为 M7 熔断 | 重复非法参数零操作行，模型/技能却期待第 3 次持久化熔断 | journaled execution failure 计入同键三次熔断；pre-journal rejection 由每 Run `toolLoopGuard` 第 4 批兜底。若产品要求跨 Run 持久化预检失败计数，需另立存储/规则设计 |
| 模型在 `TaskComplete` 对 `document_render` 传 `correctedOperations`/`supersededOperationIds` | 触发 `task_completion_repo.go` 的 `file_write` 专属限制返回 `ErrTaskConflict` | 工具失败返回文本末尾由 `task_effect.go:356` 自动追加失败修正提示，且 `document_render` 自身返回文本与 `document-authoring` 技能都明确写“文档失败无需填写 superseded/corrected 参数”；`operation_review.go` 改动后普通失败本身就不阻塞完成，模型没有动机去传这些参数 |
| 大 IR / 大 CSV 撑爆上下文或内存 | 内联 10 万行、50 个 CSV sheet、高压缩比图片 | IR ≤256 KiB、内联 ≤100k 格、CSV 单文件 20 MiB/200k 行且工作簿总 64 MiB/1M 行/5M 格、图片数量/字节/总像素预算；大数据用 `csvPath`，所有长循环检查取消；超限拒绝，输出 150 MiB 兜底 |
| 同键 3 次失败熔断误伤正常重试 | 模型改了内容重试同一路径 | 完整规范化 JSON args 哈希：参数变化即新 key；仅已进入 journal 的失败累计三次，准入前拒绝不参与。相同错误参数应立即修正，重复无进展由每 Run loop guard 兜底 |

---

## 14. 已确认决策与实施前置

以下决策已于 2026-12-23 确认，作为后续实施与提交拆分的唯一依据；不再保留未选分支。

### 14.1 决策一：卡片同时支持打开、另存为与定位（已确认）

- 消息文件卡片固定提供三个入口：
  1. **打开**：Office/PDF 调系统默认程序，Markdown/HTML/TXT 走现有右侧预览；
  2. **另存为**：先弹 `Dialogs.SaveFile` 原生保存对话框，用户选目标后调 `ExportWorkspaceFile`；
  3. **在文件夹中**：调 `RevealWorkspaceFile`，在系统文件管理器中定位源文件。
- M0-2 以独立 `docs(rule): 明确桌面原生另存导出的边界` 提交，在 §10.1 原句后追加：
  > “桌面 GUI 中由用户通过系统原生保存对话框显式选定目标路径的导出操作（仅限对应 GUI Service 只读读取工作区内已核验文件并向所选目标流式写出，不注册为 Agent 工具、不接受模型传入目标路径），属于用户本机文件管理行为，不受前项工具写入范围限制；前端不得绕过原生保存对话框自行拼接目标路径调用。”
- `ExportWorkspaceFile` 只在 GUI `FileService` 暴露，不注册 Agent 工具；源文件限主工作区，目标必须为绝对路径。后端无法证明调用者经过对话框，安全模型是“信任受控前端 + 模型不能调用 Service + 评审/测试锁定唯一调用点”；未来接入不可信 WebView 时需另设一次性 capability 票据。
- 三个动作在窄栏下可把“在文件夹中”收进更多菜单，但能力与测试不删除。

### 14.2 决策二：PDF 仅走可选 LibreOffice + 显式 DOCX 降级（已确认）

- DOCX/XLSX/MD/HTML/TXT 由 `docgen` 原生生成；PDF 先生成 DOCX，再由可选 LibreOffice 转换。
- 不自造低质量纯 Go PDF，不要求 Python/Pandoc/Office 才能生成其他格式。
- 无 LibreOffice 且未传 `fallbackFormat="docx"` 时，在写前准入阶段拒绝并提示；显式允许降级时输出真实 `.docx`，`Report.Degraded=true`，模型必须如实说明未生成 PDF。
- LibreOffice 的安装、snap 隔离、超时与 Windows 进程回收残留按 §6.5/§11.5 真机验收，不承诺像素级一致或零孤儿进程。

### 14.3 决策三：一期预设开放范围（已确认）

- 开放：`standard`、`ptc`、legacy `auto`（工具集 `["*"]`）。
- 不开放：`minimal`、`plan`、`chat`、`creator`。
- `creator` 后续若开放，只需在 `creator.json` 的 `tools` 加 `"document_render"`；技能索引由 `required_tools` 按实际工具集自动过滤，不修改 `preset.Skills`。
- `document_render` 仅在 `managesConversationTask(options)` 为真的来源装配；子 Agent、后台 task、compare、goal_criteria、计划生成等来源过滤。

### 14.4 决策四：RiskMedium 且不进完全访问白名单（已确认）

- 注册 `RiskMedium` / `EffectReported` / `PostExecutionReviewNever`。
- `strict`/`balanced` 走既有审批链并支持会话内记住；`auto` 免逐次审批；所有模式保留路径、Hook、CAS、journal 与交付指纹。
- 不加入 §10.2 完全访问白名单，不调用 `RegisterFullAccessBuiltin`。完全访问装配阶段过滤该工具；幻觉调用走 unknown/capability handler，grant 保留。
- `admitFullAccess` 对非白名单 Entry 的拒绝只作为守卫单测，不冒充生产 Engine 路径。

### 14.5 决策五：用户 DOCX 模板处理细则（已确认）

1. 有 `{{walle:body}}`：保留占位符外固定内容，在标记处插入 IR 正文；标记跨 run 可识别，多个标记拒绝。
2. 无标记：丢弃模板样例正文，只保留样式、主题、编号、页眉页脚、页面设置等外壳 + 全新 IR 正文。
3. 继承模板 `Normal`/`Heading1`–`Heading6` 等样式；缺失定义补最小内置定义；字体只写名称，不内嵌字体文件。
4. `{{title}}`/`{{author}}`/`{{date}}`/`{{subject}}` 跨 run 替换；未知占位符记 `placeholder_leftover` warning，不阻断交付。
5. 宏/ActiveX/OLE/危险域/外部非 hyperlink 关系/路径穿越/重复 entry 一律拒绝；`attachedTemplate` 剥离并 warning；普通 hyperlink 保留。
6. 模板媒体、页眉页脚、脚注等依赖按内部关系传递闭包保留，并对所有 part 做关系闭合自验。

### 14.6 决策六：先做独立 gofmt 格式基线（已确认 A）

- 审计时基线为 316；M-1 基于最新 `f4f6eb2` 执行时格式化前为 308，执行后 `gofmt -l .` 为 0。
- 仓库 `core.autocrlf=true` 会归一化行尾；已新增根 `.gitattributes`（`*.go text eol=lf`）作为可复现基线，不创建空的 mass-style 提交。
- 前端测试 harness 已单独修复：响应式同步 `activePresetId`，计划模式断言禁用原因，纯对话断言隐藏入口。
- 完整 §9.1 矩阵已全部通过；M-1a/M-1b 尚未提交，需用户明确授权提交。

### 14.7 决策七：前置修复主工作区目录身份（已确认 A）

- 现有 `openPathAtRoot`/`workspace.OpenRoot` 未持久化主根目录身份，不满足契约 §5.4。
- M-2 独立前置改造：持久化平台目录身份/path key，在 resolver 与 FileService 打开时复核，增加“原目录移走、同路径换新目录”测试与迁移。
- 该迁移属于前置安全修复，不与文档生成功能混提；文档生成功能本身仍保持零 schema 迁移。
- M-2 完成前，M3 的系统打开、定位、导出不上线。
- **当前状态**：M-2 已实现并通过全量检查，包含 0050 迁移、旧数据首次打开回填、目录替换拒绝、项目重开身份校验、CLI/子 Agent 身份写入和 FileService 回归测试；尚未提交。

---

> **确认与执行说明**：§14.1–§14.7 已确认。M-1、M-2、M0、M1-1、M1-2、M2、M3 与 M4 文档/构建收口均已实现；Python 可选 ReportLab PDF 与 python-pptx 后端已实现并通过 fake runner、Engine/工具集成测试与 Python AST 检查。**按用户要求，本轮暂缓 `scripts/build.sh`（避免 GitHub 网络依赖）；所有工作区修改均未提交。**


