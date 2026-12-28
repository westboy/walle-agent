# 附件任意文件支持设计（方案 A 文本抽取 + 方案 B 工作区交付）

2026-12-23 · 已实施（未提交）· 配套[对话图片与附件](chat-attachments-design.md)

## 1. 原拦截点与决策

原附件为纯"内容副本"信任模型：字节在 `StageAttachment` 阶段校验后直接内联进模型上下文，只允许 `.png/.jpg/.jpeg/.webp/.txt/.md/.markdown`，其他类型在 `DecodeAttachment` 报"暂支持 PNG、JPEG、WebP、TXT 和 Markdown"拒绝，前端 `acceptAttachments` 同步限制后缀。

用户确认采用 **A + B 组合**：

- **方案 A（服务端文本抽取）**：Office（`.docx/.xlsx/.pptx`）、带文本层 PDF 和常见文本/代码文件在上传阶段转为 UTF-8 文本，走现有内联链路，纯文本模型可直接使用。
- **方案 B（工作区文件交付）**：扫描件 PDF 及其他任意类型保留原始字节，Run 启动时写入会话工作区受控目录，模型收到路径指引后用 `file_read`/`shell_exec` 等工具自取。

## 2. 方案 A：上传时文本抽取

### 2.1 类型映射与复用

| 后缀 | 处理 | MediaType |
|---|---|---|
| `rag.IsTextExtension` 为 true 的所有后缀（`.txt/.md/.markdown/.json/.csv/.log/.yaml/.yml/.toml/.py/.go/.sql/.xml` 等） | 复用 `rag` 单一扩展名表；UTF-8/无 NUL/非空校验，≤128 KiB | `text/markdown`（md/markdown）或 `text/plain` |
| `.pdf` | `rag.ParsePDFBytes`（复用 `ledongthuc/pdf` 与 `rag.extractPDFTextWithLimit`，纯内存解析，页数上限 2000，单页内容流解压上限 4 MiB，总文本预算 128 KiB）抽取文本层；预算截断或跳过超限页时追加截断提示 | `text/plain` |
| `.docx` `.xlsx` `.pptx` | 标准库 `archive/zip` + `encoding/xml` 抽取（`internal/agent/attachment_extract.go`） | `text/plain` |
| 其他（含扫描件 PDF、损坏 Office/PDF） | 方案 B | `application/pdf` / 对应 OOXML MIME / `application/octet-stream` |

设计过程中发现 `internal/rag/parse.go` 已有 PDF 解析且 `ledongthuc/pdf` 已是直接依赖（纯 Go、BSD 许可、无 CGO），因此 PDF 由原本"仅走 B"升级为"优先走 A、扫描件回退 B"，并通过在 `rag` 新增 `ParsePDFBytes` 与 `IsTextExtension` 直接复用既有 `extractPDFText` 和 `textExtensions`，不重复实现。

- Office 抽取实现（`internal/agent/attachment_extract.go`）：
  - docx/pptx 共用 `collectParagraphText`：按 `<w:p>`/`<a:p>` 聚合文本，支持 `<w:tab>`/`<w:br>`；段落 builder 用栈处理文本框等嵌套段落（外层文本先落盘为独立行，避免与文本框文字粘连）；`mc:AlternateContent` 内的 `mc:Fallback` 整棵子树跳过（避免 Choice 内容重复）；
  - xlsx：共享字符串 + `workbook.xml`/`workbook.xml.rels` 解析 sheet 顺序与目标部件（缺失时按 `sheetN.xml` 自然数序回退），单元格按 `r` 引用保留稀疏列位置（制表符分隔），sheet 标题行 `【Sheet: 名称】`；共享串与 inlineStr 均排除 `<rPh>` 拼音注音子树；非 `inlineStr` 只取 `<v>`、`inlineStr` 只取 `<is>` 下 `<t>`，避免两者串扰；
  - pptx：按 `slideN.xml` 自然数排序，聚合 `<a:t>`，每页前加 `【第 N 页】`；
  - XML 匹配按 `Name.Local` 兼容 Transitional/Strict 命名空间，`encoding/xml` 本身不解析外部实体。
- 命名与大小：`Name` 保留原文件名（如 `简历.docx`），`Data` 为抽取文本，卡片标注"文档 · 大小"。正文直接流式写入受限 `extractWriter`（预算 `maxTextBytes` 减去截断提示字节数），达到预算即按 UTF-8 rune 边界截断并追加 `…（正文已截断，完整内容请打开原文件）`（总长 ≤128 KiB），不做先拼接后截断。

### 2.2 不可信输入防护（含防解压/引用放大）

- 所有输入字节 ≤ 8 MiB；只从内存 `zip.Reader` 按固定部件名读取，绝不落盘解压，`../` 条目名不会触发任何路径写入。
- ZIP 条目 ≤ 200；单部件解压后 ≤ 8 MiB；累计解压 ≤ 32 MiB；`readPart` 经 `io.LimitReader` 读取并核对实际字节数与剩余预算。
- 流式正文预算（防止 sharedStrings 引用 × 行列、`mc:Fallback` 重复等展开放大）：
  - 全局正文 `extractWriter` 上限 `maxTextBytes`（128 KiB），单段落 builder 上限 `min(剩余预算, 单段上限)`，段落栈深度 ≤64，单行单元格 ≤100；
  - 每个 sheet 的子 writer 上限为当前全局剩余预算，写满即停止解析后续 sheet；
  - `sharedStrings.xml` 除受 8 MiB 部件预算外，共享字符串条数 ≤200000，且使用受限 writer 累积；
  - 所有 XML 元素文本累积均经 `writeBoundedString`/`extractWriter`，不产生无界临时字符串。
- PDF 抽取（`rag.ParsePDFBytes(data, maxTextBytes)` 返回 `(text, truncated, err)`）：
  - 页数上限 2000；
  - 总字节预算 `maxBytes`：累计正文（含换行）超出预算即按 `utf8.RuneStart` 边界截断并返回 `truncated=true`，附件侧据此追加 `attachmentTruncateNote`（总长 ≤128 KiB）；
  - **单页内容流解压预检**：`GetPlainText` 内部会一次性物化整页字符串，因此先通过 `pageStreamGuard` 对 `/Contents`（单流或数组流，支持过滤器链）做惰性解压限量读取（`io.CopyN(io.Discard, rc, remaining+1)`，固定缓冲不保留内容，`recover` 兜底异常过滤器）：
    - 单页解压上限 `maxPDFPageContentBytes = 4 MiB`；数组流个数上限 `maxPDFContentStreamsPerPage = 256`；每次迭代在独立闭包内只打开当前一个流 reader 并立即释放引用，绝不预建 reader 切片（防上万个 `zlib.NewReader` 状态同时驻留数 GB 内存）。
    - 全文档预检累计解压扫描预算 `maxPDFTotalGuardScanBytes = 64 MiB`：超出即停止翻页，防止上千页共享同一超限流反复 inflate 造成 CPU 放大。
    - 超限页处理：附件路径跳过该页并标记 `truncated=true`（若因此没有任何正文则返回 `ErrNoExtractableText` 回退工作区交付原件），RAG 知识库导入路径（`maxBytes <= 0`）显式报错不静默丢页。
  - **页树 O(1) 预收集**：库的 `Reader.Page(i)` 每次从 `/Pages` 根沿 `Kids` 线性索引到第 `i` 页，2000 页循环为 O(N²) 对象/字典解析（实测单页预检跳页时 2000 页可达 ~11.5 GB 分配、15–20s）。`newNativePDFReader` 在读取器初始化时用显式栈按文档顺序一次性 DFS 收集叶子页 `pdf.Value`（限深度 ≤64、访问节点 ≤20000、收集页数 ≤2001），`page(i)` 仅做切片访问，2000 页完整抽取从 ~15s 降至数十毫秒级。
  - RAG 原路径 `extractPDFText` 保持原签名且不启用总字节截断（保留单页 4 MiB / 数组 256 流 / 全局 64 MiB 预检安全上限与 O(1) 页树收集），正常知识库导入行为不变。
- **抽取失败、超出部件预算或抽取结果为空一律回退方案 B**（保留原始字节交付工作区），不拒绝用户上传。

## 3. 方案 B：工作区文件交付

### 3.1 存储模型

- 迁移 `internal/storage/migrations/0051_attachment_workspace_delivery.sql`：`chat_attachments` 增加 `delivery TEXT NOT NULL DEFAULT 'inline'`（`inline` / `workspace`）。
- `storage.AttachmentInfo` 增加 `Delivery` 字段（JSON `delivery`，Wails 绑定已重新生成）；`StageAttachment`、单条读取、历史附件查询、候选查询、消息附件加载全部读写该字段；`StageAttachment` 拒绝非法 `delivery` 值。
- 原对象存储（`<WALLE_DATA_DIR>/attachments` 内容寻址）完全复用，不改表结构归属语义。

### 3.2 交付时机、路径与安全

- 路径由 `file.ID` 前 8 位与清理后的文件名确定：`.walle/attachments/<id8>-<安全文件名>`（正斜杠相对路径）。确定性好处理两点收益：跨轮自动继承/历史重建时 `attachmentPart` 无需查库即可给出一致路径；不同附件天然不冲突。
- 文件名清理：去控制字符和路径分隔符、去前导 `.`、UTF-8 字节数 ≤180，空前缀回退内容 SHA-256 前 4 字节。
- `attachmentPart` 对 `workspace` 附件返回文本指引（`attachmentWorkspaceNotice`），说明文件名、MIME、大小、相对路径及可用 `file_read` / `shell_exec`（Python 等）读取，涉及联网/写操作仍按审批规则执行。消息本体仍只持久化用户输入文字，不内联二进制。
- 物理写入挂在 `Engine.startPrepared`（`RunWithOptions` 与 `RunPrepared` 的共同入口）启动 goroutine 之前：
  1. 先执行 `ValidateWorkspace`（若配置），再调 `deliverWorkspaceAttachments`；
  2. 无 workspace 或目录不存在 → 拒绝并报固定文案（不含宿主机路径）；
  3. 使用 `os.OpenRoot(workspace)` 限定在根内，`.walle/attachments` 为符号链接逃逸到工作区外时被拦截（已有测试覆盖）；
  4. 目标已是普通文件且大小+SHA-256 一致 → 跳过重写（保留 mtime）；否则写 `.partial-*` 临时文件后 `Rename` 原子替换，权限 `0o700`/`0o600`；
  5. 写失败撤销完全访问 grant，并以固定脱敏文案返回；检查 `ctx.Err()` 支持取消。
- 启动前失败的 Run/消息收尾（`failUnstartedPreparedRun`）：附件已在 `Prepare` 阶段绑定到 Run，若在 goroutine 启动前失败（工作区校验失败、交付失败），仅返回 error 会让 Run 永久停留 `running`、助手占位消息停留 `streaming` 且附件保持占用。现统一调用 `RunRepo.Finish`（`MessageStatus=StatusError`、`FailurePhase="prepare"`、`FailureReason` 为固定中文文案、独立 10s 超时 context），并发布 `events.EventError`（`Code="run_prepare_failed"`、`OmitDiagnostics=true`）。前置 `ValidateWorkspace` 失败走同一收尾。

### 3.3 边界与跨轮继承

- 附件仍仅普通对话（`ordinaryAttachmentRun` 判定不变），计划/目标/任务/多模型对比仍拒绝附件，不触碰契约 §5.5 计划执行链禁用 Shell 的规定。
- 投递文本类附件不要求工作区，也不要求模型视觉能力；工作区交付附件不受模型图片能力限制。
- 跨轮自动继承：当本轮会话未绑定工作区（`attachmentWorkspaceBound` 为 false）时，自动继承候选中的 `workspace` 附件按既有 `skip` 路径跳过并在 `turn.input` 提示"会话未绑定工作区"，不阻断纯文本消息；用户显式传 `AttachmentIDs` 指定的工作区附件仍进入交付并在未绑定时明确报错。

## 4. 前端实现

- `acceptAttachments = ''`：文件选择器不限后缀，后端错误直接显示在草稿卡片。
- `attachmentIssue(..., workspaceBound)`：新增工作区交付附件在未绑定工作区时提示"部分附件需交付到工作区由工具读取，请先绑定会话工作区"；`Composer.vue` 传入 `workspaceBound`。
- `Composer.vue` 「+」菜单：icon `file`，文案"支持图片、Office、PDF 及任意文件，最多 20 个"（已同步 `docs/ui-copywriting.md`）。附件校验提示位于输入卡内附件列表下方，避免与附件草稿分离；单个文件错误只在文件卡上显示原因，不再重复生成整轮校验提示，但仍阻止发送。
- `AttachmentCard.vue`：副标题经 `attachmentKindLabel` 显示"图片 / 文本 / 文档 / 文件 · 存工作区"；工作区交付附件点击预览弹出说明而不把二进制字节当文本解码，也不拉取原件。
- `docs/ui-design-spec.md` 与 `docs/chat-attachments-design.md` 已同步新行为，原 P1 规划标记为已完成。

## 5. 用户可见错误边界（契约 §4.2）

| 场景 | 行为/文案 |
|---|---|
| 任意二进制文件（PDF/zip/exe/无后缀等） | **不再拒绝**；走内联抽取或工作区交付 |
| 文本类后缀含 NUL、非 UTF-8 或空白 | 沿用"请选择有正文的 UTF-8 文本文件" / 大小超限提示（文本类暂不支持以工作区方式交付） |
| 图片后缀内容损坏 | 沿用图片错误提示（防止伪造图片内容进多模态请求） |
| 单个 >8 MiB / 合计 >20 MiB / >20 个 | 沿用原限制文案 |
| 工作区交付附件未绑定工作区 | 前端预提示；自动继承跳过并提示；显式指定或发送时未绑定的由后端拒绝（错误不含宿主机路径），且 Run/消息被正确收尾为失败 |

## 6. 独立安全复核与修复记录

首轮实现后经独立审查代理复核（审查代理用 `go test -overlay` 做了 PoC 验证），确认并修复 7 项缺陷：

1. **xlsx sharedStrings 展开放大**：单个 4 KB 共享串被数千单元格引用可在截断前拼出数百 MB 字符串 → 改为全局/分 sheet 流式预算 `extractWriter` + 共享串条数上限。
2. **PDF 内容流放大（跨页 + 单页）**：多页引用同一 `/Contents` 流导致跨页累加放大 → `ParsePDFBytes` 增加 `maxBytes` 流式停止与 rune 边界截断，并返回 `truncated` 追加提示；第二轮复核进一步发现 `GetPlainText` 内部对**单页超大 Flate 流**仍会先全量物化（332 KB 单页 PDF 解压 100 MB 实测分配 1.27 GB）→ 增加单页 `/Contents` 解压字节预检（上限 4 MiB），超限页不进入 `GetPlainText`，同时修复预算截断漏加"正文已截断"提示的问题。
3. **3a 未绑定工作区时继承附件阻断纯文本**：历史轮工作区附件自动继承到未绑定工作区会话导致纯文本发送失败 → `prepareAttachmentTurn` 对未绑定工作区的继承候选跳过并提示。
4. **3b 启动前失败残留脏 Run**：`Prepare` 之后、`startPrepared` goroutine 之前失败留下永久 `running` Run 与 `streaming` 消息 → 新增 `failUnstartedPreparedRun` 调 `RunRepo.Finish` 原子收尾并发安全 `EventError`；同时覆盖既有的 `ValidateWorkspace` 启动前失败路径。
5. **xlsx `rPh` 拼音注音混入正文**：sharedStrings 与 inlineStr 解析均跟踪 `rPhDepth` 排除注音文本。
6. **xlsx `is/t` 与 `v` 缓冲混用**：按 `cellType` 严格区分 `<v>` 与 `<is><t>`，补回按 `r` 列号补齐空单元格。
7. **docx 嵌套段落粘连与 pptx `mc:Fallback` 重复**：段落 builder 栈先 drain 外层文本再入栈；`AlternateContent` 内跳过整个 `mc:Fallback` 子树。

审查同时确认：`.partial-` 符号链接预创建不能截断受害文件（`os.Root` 内先 Remove 再创建）、落盘错误与用户可见错误不泄漏宿主路径。二轮复核确认第 1、3a、3b、4、5、6 项与第 2 项跨页部分完全闭环；第 2 项后续轮次又发现单页 Flate 全量物化、预算截断丢提示、`/Contents` 数组预建 reader 驻留以及库 `Page(i)` O(N²) 遍历/重复 inflate CPU 放大，均已按本节加固并附独立 PoC 回归测试。**独立审查代理终验结论为全部闭环**（复测参考值：20,000 数组引用 TotalAlloc 由 ~1.9 GB 降至 ~2 MB；2000 页共享 5 MiB 流由 ~19.5s / 11.5 GB 降至 ~37ms / 13 MB；2000 个微小页由 ~15s / 11.7 GB 降至 ~47ms / 58 MB，1 页 100 MB Flate 流 ~1.5ms 拒绝且回退保留原文件）。

## 7. 验证结果

已通过：
- 抽取器单测：docx 段落/实体、xlsx 共享串/稀疏列/跨文件 sheet 映射顺序/空 sheet、pptx 自然数排序与截断、损坏/超大部件/空 Office 回退 B。
- PDF 测试：带文本层 PDF 抽取内联；无文本层 PDF 回退 B 并保留原始字节；`rag.ParsePDFBytes`/`IsTextExtension` 单测与共享流字节预算测试（`TestExtractPDFTextWithLimitStopsBeforeSharedStreamAmplification`）。
- 任意类型矩阵：`pdf/zip/exe/无后缀` 接受并走 B，消息部件只含路径指引不含二进制。
- 交付安全测试：原子写入、同内容不重写、篡改后恢复、无工作区拒绝、错误不含宿主机路径、`..` 清理、符号链接逃逸被 `os.Root` 拦截且外部目录零写入。
- 7 项复核回归测试（`internal/agent/attachment_review_fixes_test.go`、`internal/rag/parse_test.go`）：覆盖放大有界、`rPh`/`is` 分流、文本框嵌套/Fallback 跳过、未绑定继承跳过、交付失败 Run/消息终态收尾。
- 存储测试：`delivery` 默认 inline、非法值拒绝、Stage/读取/历史/候选查询全链路往返。
- 前端 Vitest（含工作区绑定校验与标签纯函数）与 `vue-tsc` 构建。

未执行/未验证项（如实标记）：
- 未运行 `go test -race`（当前环境未开启 CGO race 检测）。
- 真实复杂 Office 排版抽取效果（Word/WPS 生成文件实测）、扫描件 PDF 在工作区由模型调工具/Python 解析的端到端效果、真实 OCR 环境均未实测。按计划执行仍走既有工具审批与超时机制。
