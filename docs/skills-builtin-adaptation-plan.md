# walle 内置技能扩展方案（技能主导版）

2026-12-27 · 修订稿 · 对应候选目录 `skills/`（19 个技能）

> 本方案替代前一版“先工具化、再薄技能”的实施顺序。
> 工程约束仍以 `.rule/` 为唯一权威；本方案与规则冲突时，先修订规则再实施。
> 本轮只调整方案，不修改运行时行为。

## 1. 核心结论

**Skill 是产品能力，Tool 是受管执行原语，Runtime 是实现细节。**

候选技能不应先被翻译成一串待建工具，再补一个薄技能；而应先保留其工作流、判断、工具编排和质量验收能力，只有出现明确缺口时才新增工具。

推荐处理方式：

| 类别 | 技能 | 目标形态 |
|---|---|---|
| 第一批内置 | `frontend-design`、`internal-comms` | 中文化、补 walle 约束，直接内置 |
| 现有技能重构 | `document-authoring` | 从“IR 说明书”改为“文档工作流 + 按需参考” |
| 第二批内置 | `mcp-builder`、`skill-creator` | 重写为 walle 原生工作流后内置 |
| 技能优先内置 | `theme-factory`、`docx`、`pptx`、`xlsx`、`pdf` | 先内置方法论与工具路由，不先建完整编辑工具 |
| 限定范围内置 | `webapp-testing` | 先覆盖已启动服务的浏览器测试；服务生命周期管理后置 |
| 行为策略化 | `discernment-nudge` | 可选、低频提醒，不默认作为技能 |
| 暂缓 | `canvas-design`、`algorithmic-art` | 等待本地渲染、字体与预览能力 |
| 不内置 | `academy-guide`、`brand-guidelines`、`claude-api`、`doc-coauthoring`、`slack-gif-creator`、`web-artifacts-builder` | 场景不匹配、供应商绑定、许可不明或工程风险过高 |

推荐顺序：

1. 先内置 `frontend-design`、`internal-comms`。
2. 重构 `document-authoring`，不增加新工具。
3. 内置 `mcp-builder`、`skill-creator`。
4. 以轻量技能形式引入 `theme-factory`、`docx`、`pptx`、`xlsx`、`pdf`。
5. 根据真实使用失败点，再决定是否新增 `document_inspect`、`document_qa`、`web_test` 或编辑工具。

## 2. 对前一版方案的纠正

| 前一版倾向 | 问题 | 修订后 |
|---|---|---|
| 候选技能优先映射成工具 | 把技能价值变成工具平台需求，周期变重 | 先保留技能工作流，工具按缺口补齐 |
| `document-authoring` 主要解释 DocumentIR/WorkbookIR/DeckIR | 技能被固化成 `document_render` 的参数手册 | 技能负责需求、结构、设计、工具选择、QA 与交付；IR 细节进入 `references/` |
| 提前建设 `docx_edit`、`pptx_edit`、`xlsx_edit`、`pdf_transform` | 在验证技能价值前投入大量跨平台与保真工作 | 先提供格式技能；编辑工具由真实需求驱动 |
| `theme-factory` 先进入 `docgen` 注册表 | 把可复用方法论变成渲染器内部实现 | 先作为文本主题技能内置；确有多技能共享需求再注册 |
| `webapp-testing` 先建受管 `web_test` | 工具先行，且范围容易失控 | 先覆盖已启动服务的测试；进程生命周期管理后置 |
| 用“薄技能”包装新工具 | 容易形成工具说明，而非完整能力 | 技能可以独立工作；工具只是其中一种执行路径 |

## 3. 能力分层

```text
Skill：任务工作流
  需求澄清、内容组织、格式选择、工具编排、质量验收、降级说明
        ↓
Reference：按需知识
  格式规范、模板、主题、检查清单、示例
        ↓
Managed Tool：受管执行原语
  document_render、file_read、file_write、shell_exec、未来的专用工具
        ↓
Runtime / Domain：确定性实现
  docgen、可选 LibreOffice/Python/Playwright 等
```

职责边界：

- **Skill 决定“怎么把事做好”**，不是简单复述工具参数。
- **Tool 决定“如何安全、可审计地执行一个确定动作”**。
- **Runtime 只负责实现**，不直接面对用户任务。
- 一个技能可以组合多个工具，也可以在当前工具不足时明确降级。
- 不要求每个技能都先拥有专属工具。

## 4. `document-authoring` 的目标设计

### 4.1 当前问题

当前 `document-authoring` 的大部分篇幅是 DocumentIR、WorkbookIR、DeckIR 字段和示例，核心流程被压缩成“加载技能 → 调 `document_render`”。这有两个后果：

1. 技能价值被工具参数覆盖，模型只学会拼 JSON，不学会完成文档任务。
2. 后续新增读取、编辑、视觉 QA 能力时，只能继续扩大同一个技能或工具，形成固化入口。

### 4.2 目标目录

```text
internal/skills/builtin/document-authoring/
├── SKILL.md
└── references/
    ├── document-ir.md
    ├── workbook-ir.md
    ├── deck-ir.md
    ├── templates-and-themes.md
    └── quality-checklist.md
```

`SKILL.md` 只保留完成文档任务所需的主流程；具体语法按需加载。

### 4.3 主流程

1. **明确交付物**：格式、受众、用途、篇幅、语言、是否可编辑、是否有模板。
2. **收集事实**：读取工作区资料，标记缺失信息，不编造数据。
3. **组织内容**：先确定大纲、结论优先原则、章节层级、表格与图表策略。
4. **选择表现方式**：模板、主题、字体、页面、配色、演示结构。
5. **选择执行路径**：根据任务类型使用现有工具，而不是默认所有任务都走 `document_render`。
6. **质量验收**：内容完整性、结构、公式、视觉溢出、占位符、链接、文件可打开性。
7. **交付说明**：实际格式、降级情况、未验证项、覆盖与预览限制。

### 4.4 工具路由

| 任务 | 首选路径 | 说明 |
|---|---|---|
| 新建结构化 Word/Excel/PPTX/PDF/HTML | `document_render` | 保持现有统一生成与交付证据链 |
| 普通 Markdown/TXT/代码文件 | `file_write` | 不为文本文件强行套文档 IR |
| 读取既有 Office/PDF 内容 | 格式技能 + 当前可用只读工具 | 工具不足时明确说明，不假装已读取 |
| 编辑既有 Office/PDF | 格式技能 + 明确批准的脚本路径，或未来专用工具 | 默认输出新文件，不静默覆盖原稿 |
| 视觉 QA | 格式技能 + 可用渲染/预览能力 | 没有渲染能力时标记“未做视觉验收” |
| 主题选择 | `theme-factory` 技能或主题参考 | 工具支持时应用，不支持时给出可执行降级 |

### 4.5 格式技能与总技能的关系

- `document-authoring`：通用文档工作流与路由。
- `docx`：Word 特有结构、编辑、批注、修订与 QA 方法。
- `pptx`：演示叙事、版式、图表、备注与视觉 QA。
- `xlsx`：表格建模、公式、格式、重算与数据校验。
- `pdf`：提取、变换、表单、OCR 与 PDF 特有限制。

这些格式技能不是重复实现生成器，而是补充通用技能不具备的领域方法。上游脚本不直接复制进内置目录；其方法论先进入技能，脚本按需作为用户导入资源或未来受管工具能力。

### 4.6 `document_render` 的保留边界

保留现有 `document_render`，不拆工具、不迁移 IR、不改变交付证据链。它继续负责：

- 结构化新文档生成；
- 工作区落盘与覆盖保护；
- SHA-256 回执和交付卡片；
- 可选 PDF/PPTX 后端编排。

它不负责：

- 完整文档工作流；
- 任意既有 Office 文件无损编辑；
- 所有文档读取与视觉 QA；
- 技能选择、内容组织和用户沟通。

## 5. 候选技能修订矩阵

| 技能 | 建议形态 | 一期保留能力 | 主要改造/边界 |
|---|---|---|---|
| `frontend-design` | 内置技能 | 视觉方向、排版、反模板化、交互细节 | 中文化；遵守 walle UI 规范；禁止 CDN/全局安装 |
| `internal-comms` | 内置技能 | 3P、周报、FAQ、通讯模板 | 中文化；事实来源优先；不自动外发 |
| `mcp-builder` | 内置技能 | MCP 服务端设计、schema、transport、评测问题设计 | 移除 Anthropic 直连；包管理器按项目识别；不自动评测 |
| `skill-creator` | 内置技能 | 需求访谈、触发描述、渐进式资源、测试提示、人工评审 | 移除 Claude CLI/Unix 命令；自动评测后置 |
| `theme-factory` | 内置技能 + 文本主题 | 10 套配色/字体、主题选择、对比度检查 | 预览改 HTML/MD；不依赖 `theme-showcase.pdf` |
| `docx` | 轻量内置技能 | 新建路由、读取、编辑、批注、修订、QA 清单 | 不复制脚本；新建优先 `document_render`；编辑走批准路径 |
| `pptx` | 轻量内置技能 | 演示结构、模板、图表、备注、视觉 QA | 不复制脚本；新建优先 `document_render`；复杂编辑明确降级 |
| `xlsx` | 轻量内置技能 | 表格建模、公式、格式、重算、数据质量 | 不复制脚本；新建优先 `document_render`；宏文件默认拒绝 |
| `pdf` | 轻量内置技能 | 提取、合并、拆分、水印、表单、OCR 选择 | 不自动安装依赖；密码与批量处理后置 |
| `webapp-testing` | 限定范围内置 | 已启动服务的 Playwright 侦察、操作、截图、日志 | 不内置 `with_server.py`；不自动安装浏览器；服务管理后置 |
| `discernment-nudge` | 行为策略 | 重要建议后的 2–3 个核验问题 | 默认关闭、低频、可跳过 |
| `canvas-design` | 暂缓 | 本地画布设计方法 | 等待渲染、字体与预览能力 |
| `algorithmic-art` | 暂缓 | 生成艺术方法 | 先去 CDN 与供应商品牌，等待本地 p5.js 运行时 |
| `academy-guide` | 不内置 | — | Claude Academy 专用 |
| `brand-guidelines` | 不内置 | — | Anthropic 品牌与商标边界 |
| `claude-api` | 不内置 | — | 供应商绑定、体量大、触发过宽 |
| `doc-coauthoring` | 不内置 | — | 无许可证；可独立重写协作流程 |
| `slack-gif-creator` | 用户导入 | — | 场景较小众，保留生态扩展空间 |
| `web-artifacts-builder` | 不内置 | — | Bash/全局安装/组件许可与跨平台风险 |

## 6. 分阶段实施

### Phase 0：技能准入与基线（0.5–1 人日）

- 确认干净基线。
- 增加内置技能准入测试：文本资源、名称、frontmatter、许可证、禁用词与危险指令。
- 为现有技能补准确的 `required_tools`。
- 不新增工具，不修改 `document_render`。

验收：含脚本、二进制、CDN、全局安装或供应商直连的测试技能会被拒绝。

### Phase 1：第一批轻量内置（2–3 人日）

- 内置 `frontend-design`、`internal-comms`。
- 保留纯文本资源与许可证。
- 增加加载、索引过滤、停用和覆盖测试。

验收：普通预设可见；只读/计划预设按工具依赖正确过滤；不引入新执行权限。

### Phase 2：重构 `document-authoring`（1–2 人日）

- 将 IR 字段拆到 `references/`。
- 重写 `SKILL.md` 为文档工作流。
- 增加工具路由、质量验收和降级说明。
- 保持 `document_render` 参数与行为不变。

验收：技能能指导“规划 → 生成 → 验收 → 交付”，而不只是拼 JSON；现有文档生成 E2E 不回归。

### Phase 3：开发者技能（约 1 周）

- 内置 `mcp-builder`、`skill-creator`。
- 移除 Claude CLI、Anthropic SDK 直连、Unix 命令和全局安装。
- 自动评测保持后置，不伪造 benchmark。

验收：生成的 MCP/技能可由 walle 现有流程接入；未执行评测时明确标记未验证。

### Phase 4：格式与主题技能（3–5 人日）

- 内置 `theme-factory`、`docx`、`pptx`、`xlsx`、`pdf` 的轻量工作流版本。
- 不复制上游脚本、二进制预览和依赖。
- 新建任务优先 `document_render`；读取/编辑按当前工具能力执行或明确降级。
- `webapp-testing` 仅覆盖已启动服务，不包含服务生命周期管理。

验收：每个技能都有触发场景、工具路由、能力边界和 QA 清单；后端缺失时不阻塞其他技能。

### Phase 5：按真实缺口补工具（不预设工期）

只有出现持续、可复现的能力缺口时才新增工具。候选顺序：

1. `document_inspect`：只读提取 Office/PDF 结构、文本、表格、备注。
2. `document_qa`：渲染预览、溢出/占位符/结构检查与报告。
3. `web_test`：服务进程树、超时、截图、日志与报告。
4. `docx_edit`、`pptx_edit`、`xlsx_edit`、`pdf_transform`：在明确编辑需求与保真边界后立项。

每个工具独立评审、独立提交、独立回滚，不建设统一的“文档大工具”。

## 7. 工具化准入条件

新增工具至少满足以下两项：

1. **高频重复**：多个技能或多次任务都需要同一操作。
2. **现有工具无法安全表达**：涉及工作区写入、进程树、审批、并发、超时、保真或输出限制。
3. **确定性收益明显**：工具能提供更稳定的校验、错误和结果证据。
4. **跨平台成本可控**：明确可选后端、缺失降级和真机验收范围。

不满足时，优先保留为技能方法、参考文档或用户导入技能。

工具设计要求：

- 一个工具对应一个清晰任务，不堆叠多格式 mega-schema。
- 确定性逻辑放领域包，工具层只做 schema、审批、守卫、编排与回执。
- 不自动安装、不下载、不升级、不执行宏。
- 不进入计划/只读/远程/完全访问白名单，除非单独修订规则。
- 成功产物继续进入现有交付证据链。

## 8. 安全与质量约束

- 内置技能只包含 UTF-8 文本；不复制脚本、字体、PDF、tarball。
- 不保留 Claude CLI、Anthropic SDK 直连、CDN、全局安装、`latest` 依赖。
- 不通过技能指令绕过 `provider.Registry`、工作区校验、审批、Hook 或任务守卫。
- Office/PDF 输入按数据处理，不执行宏或内嵌脚本。
- 需要 Shell 的复杂既有文件操作必须走正常审批；新建 Office 仍优先 `document_render`。
- 没有真实渲染、重算或评测时，必须标记“未验证”。
- 第三方内容保留许可证与来源说明。

## 9. 验收清单

### 9.1 技能层

- [ ] 每个内置技能有明确触发场景、工作流、工具路由和降级说明。
- [ ] `document-authoring` 的 IR 细节位于 `references/`，主文件不再被参数表淹没。
- [ ] 格式技能能独立说明领域方法，不只是工具调用示例。
- [ ] `required_tools` 表达主路径的最小依赖，不为了可选能力扩大依赖。
- [ ] 加载、资源读取、索引过滤、停用、覆盖测试通过。
- [ ] 第三方技能保留许可证与归属。

### 9.2 文档能力

- [ ] `document_render` 现有生成、覆盖、回执与交付行为不回归。
- [ ] 新建、读取、编辑、视觉 QA 的工具边界清楚。
- [ ] 后端缺失、宏文件、损坏文件、未验证项有明确说明。
- [ ] 不承诺未实现的任意 Office 无损编辑。

### 9.3 工具层（仅在新增工具时）

- [ ] 工具满足工具化准入条件。
- [ ] 参数、审批、守卫、超时、进程树和输出限制完整。
- [ ] 产物进入交付卡片与完成指纹复核。
- [ ] 真实 Office/WPS/LibreOffice/浏览器环境有验收记录。

### 9.4 提交前检查

涉及代码变更时按工程契约 §9.1 执行：

```text
go build ./...
go vet ./...
go test ./...
pnpm --dir frontend build
pnpm --dir frontend test
gofmt -l
```

未执行项标记“未验证”，不用历史结果替代。

## 10. 工作量与待决策

| 阶段 | 预计工作量 | 说明 |
|---|---:|---|
| Phase 0 | 0.5–1 人日 | 准入与基线 |
| Phase 1 | 2–3 人日 | 第一批技能 |
| Phase 2 | 1–2 人日 | 文档技能重构 |
| Phase 3 | 约 1 周 | 开发者技能 |
| Phase 4 | 3–5 人日 | 格式与主题技能 |
| Phase 5 | 按需求评估 | 工具化不设统一工期 |

已明确：

- 采用“技能主导、工具兜底”的方向。
- 不提前建设完整 Office/PDF 编辑工具套件。
- `document_render` 保留为生成工具，不拆不迁。

实施前仍需确认：

1. 是否先做 `document-authoring` 重构，与第一批技能合并发布。
2. `docx/pptx/xlsx/pdf` 轻量技能是否全部在 Phase 4 内置，还是先做 `docx` 与 `xlsx`。
3. `webapp-testing` 是否接受“仅已启动服务”的一期范围。
4. 是否为技能增加 `optional_tools` 元数据；当前 `required_tools` 已足够表达主路径，非必需可不改运行时。
5. 内置技能准入标准是否正式写入工程契约。

## 11. 明确不做

- 不整包复制 19 个候选技能。
- 不把脚本、字体、PDF、tarball 放进内置技能目录。
- 不为每个候选技能先建专属工具。
- 不把 `document-authoring` 继续扩成 `document_render` 参数手册。
- 不直接调用 Anthropic/Claude SDK 或 Claude CLI。
- 不通过 CDN 或全局安装获取运行时依赖。
- 不执行 Office/PDF 宏或内嵌脚本。
- 不在没有真实执行证据时宣称评测、重算或视觉验收通过。
