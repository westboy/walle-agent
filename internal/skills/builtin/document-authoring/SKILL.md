---
name: document-authoring
description: 生成 Word、Excel、PDF、PowerPoint 或结构化 HTML 文档。需要交付报告、合同、方案、表格、清单、台账或演示文稿时，先加载本技能再调用 document_render。
triggers:
  - 文档生成
  - Word
  - Excel
  - PDF
  - PowerPoint
  - PPTX
  - 演示文稿
  - 报告
  - 表格
  - document_render
required_tools: ["document_render"]
---

# 文档生成技能

## 工具选择

- 生成 `.docx`、`.xlsx`、`.pdf`、`.pptx`、`.html`、`.md` 或 `.txt` 时，使用 `document_render` 一次完成结构校验、渲染与工作区落盘。
- 普通纯文本可以用 `file_write` 直接写；用户明确要求排版预览时，使用 `document_render` 的 `html` 格式。
- 禁止自己用 `shell_exec`、Python、openpyxl、python-docx、python-pptx、LibreOffice 脚本或 base64 重定向拼造 Office/PDF/PPTX 文件。walle 的可选 Python 后端会使用内置脚本执行；只有用户明确要求用脚本处理复杂既有文件逻辑时，才走正常 Shell 审批与只读检查流程。
- `document`、`workbook`、`deck` 三选一：文档类格式传 `document`，`format="xlsx"` 传 `workbook`，`format="pptx"` 传 `deck`。路径扩展名必须与格式匹配。

## 最小 DocumentIR 示例

以下参数可直接作为 `document_render` 的输入，按用户内容替换文字与目标路径。

```json
{
  "path": "报告/季度报告.docx",
  "format": "docx",
  "overwrite": false,
  "document": {
    "schemaVersion": 1,
    "meta": { "title": "季度报告", "author": "项目组", "date": "2026-12-23" },
    "page": { "size": "A4", "pageNumbers": true },
    "blocks": [
      { "type": "heading", "level": 1, "text": "一、本季度进展" },
      { "type": "paragraph", "runs": [
        { "text": "结论：", "bold": true },
        { "text": "各项交付按计划推进。" }
      ] },
      { "type": "heading", "level": 2, "text": "二、重点事项" },
      { "type": "list", "ordered": true, "items": ["完成需求评审", "完成联调验证"] },
      { "type": "table", "header": ["事项", "状态", "负责人"], "widths": [2, 1, 1], "rows": [
        ["需求评审", "已完成", "产品组"],
        ["联调验证", { "text": "进行中", "align": "center", "bold": true }, "研发组"]
      ], "caption": "表 1：重点事项" },
      { "type": "quote", "text": "本报告依据当前工作区中的交付记录整理。" }
    ]
  }
}
```

## DocumentIR 字段速查

- `schemaVersion` 必须为 `1`；每个 block 必须显式写 `type`。
- block 类型：`heading`、`paragraph`、`list`、`table`、`image`、`chart`、`code`、`quote`、`page_break`、`toc`。
- `text` 与 `runs` 互斥。普通文本不会解析 Markdown；需要粗体、斜体、下划线、删除线、等宽或颜色时使用 `runs`。`code` block 保留原文。
- `heading` 使用 `level`（1–6，建议 1–3）；`paragraph` 可用 `align`，`justify` 仅适用于段落。
- `list.items` 支持字符串简写，也支持 `{ "text": "...", "level": 0 }`；层级范围为 0–2。有序列表设置 `ordered: true`。
- `table` 使用 `header` 与 `rows`，每行单元格数必须等于表头数。单元格可为字符串或 `{ "text": "...", "align": "left", "bold": true }`。
- `image.path` 只能是工作区相对路径的 PNG/JPEG，不能使用 URL 或宿主绝对路径；可用 `widthCm` 控制宽度。
- `runs[].link` 只允许 `http://`、`https://`、`mailto:`。
- `page.toc: true` 与显式 `{ "type": "toc" }` 不能同时使用。页码和目录域通常在 Word/WPS 打开时更新。

## 最小 WorkbookIR 示例

```json
{
  "path": "报表/销售明细.xlsx",
  "format": "xlsx",
  "overwrite": false,
  "workbook": {
    "schemaVersion": 1,
    "sheets": [
      {
        "name": "销售明细",
        "columns": [
          { "title": "月份", "width": 12, "format": "text" },
          { "title": "收入", "width": 14, "format": "currency" },
          { "title": "成本", "width": 14, "format": "currency" },
          { "title": "毛利", "width": 14, "format": "currency", "formula": "=B{row}-C{row}" }
        ],
        "rows": [
          ["2026-10", 120000, 78000, null],
          ["2026-11", 135000, 82000, null]
        ]
      },
      {
        "name": "合计",
        "columns": [
          { "title": "项目", "format": "text" },
          { "title": "金额", "format": "currency" }
        ],
        "rows": [
          ["收入合计", { "formula": "=SUM('销售明细'!B2:B3)" }],
          ["毛利合计", { "formula": "=SUM('销售明细'!D2:D3)" }]
        ]
      }
    ]
  }
}
```

## WorkbookIR 与公式规则

- `sheets[].name` 不可重复（大小写不敏感），不能含 `\ / ? * [ ] :`，长度不超过 31。
- 表头来自 `columns[].title`；数据放在 `rows`，每行长度必须等于列数。
- 列级公式使用 `{row}` 表示实际 Excel 行号。定义公式的列在 `rows` 对应位置必须显式写 `null`。
- 非 CSV 的内联 `rows` 可用 `{ "formula": "=SUM(B2:B10)" }` 写单元格公式。
- 普通字符串即使以 `=`、`+`、`-`、`@` 开头也按纯文本写入；只有显式公式对象或列公式会执行。
- 显式公式只允许本地单元格/区域引用和白名单函数。禁止 `WEBSERVICE`、`HYPERLINK`、DDE、外部工作簿引用及未识别函数。
- 超过 15 位有效数字的编号必须写为字符串。百分比使用比例值，例如 `0.125` 表示 `12.50%`。
- `csvPath` 指向工作区中已存在的 UTF-8 CSV，与 `rows` 二选一。`hasHeader` 默认 `true`；Excel 表头仍以 `columns[].title` 为准。CSV 模式只支持纯数据，不支持公式列；数值写裸数字，日期写 `YYYY-MM-DD`。
- 大量数据优先写 CSV 后引用，不要把几万行直接塞进 JSON 参数。

## 最小 DeckIR 示例

```json
{
  "path": "汇报/季度复盘.pptx",
  "format": "pptx",
  "overwrite": false,
  "deck": {
    "schemaVersion": 1,
    "size": "16:9",
    "slides": [
      {
        "layout": "title",
        "title": "季度复盘",
        "subtitle": "2026 年第四季度"
      },
      {
        "layout": "title_content",
        "title": "本季度进展",
        "placeholders": {
          "body": { "text": "完成需求评审、联调验证与发布准备。" }
        }
      },
      {
        "layout": "two_column",
        "title": "问题与计划",
        "placeholders": {
          "left": { "text": "问题：外部依赖等待时间较长。" },
          "right": { "text": "计划：提前锁定依赖并并行验证。" }
        }
      }
    ]
  }
}
```

## DeckIR 规则

- `schemaVersion` 必须为 `1`；`size` 支持 `16:9` 与 `4:3`，`slides` 为 1–100 页。可选 `theme` 支持 `default` 与 `party-history`；`party-history` 为红金党建展陈风，会自动应用封面、章节、内容页和双栏页的不同背景、字体、装饰、卡片与页码，省略时使用 `default`。
- `layout` 支持 `title`、`title_content`、`two_column`、`section`、`blank`。
- `title`、`title_content` 与 `section` 的正文占位符键是 `body`；`two_column` 使用 `left` 和 `right`；这些布局都可使用 `image` 放图片。`blank` 可使用 `title`、`subtitle`、`body`、`left`、`right`、`image`。
- 顶层 `slide.title` / `slide.subtitle` 与 blank 布局同名占位符只能二选一，避免内容被静默覆盖。
- 占位符支持 `text`、`runs` 或 `imagePath`，三者互斥。`runs` 仅支持 `text`、`bold`、`italic`、`underline`，不要使用颜色、链接、删除线或代码样式。图片只能是工作区相对路径的 PNG/JPEG。
- PPTX 需要本机 Python 与 `python-pptx`；不可用时会明确拒绝，不会静默生成其他格式。

## 模板、PDF 与降级

- DOCX 的 `template` 可用 `default`、`report-cn`、`compact`，或工作区内用户 `.docx` 模板的相对路径。模板普通正文会被替换；需要保留固定段落时在模板中放置 `{{walle:body}}`。
- XLSX 的 `template` 可用空字符串、`default` 或 `compact`。PPTX 不使用 `template` 参数，主题通过 `deck.theme` 选择。不要使用 `.docm`、`.xlsm`、`.dotm` 等宏模板。
- `format="pdf"` 优先使用 LibreOffice；没有 LibreOffice 时会探测 Python ReportLab。两者都不可用且未设置 `fallbackFormat="docx"` 时会在执行前拒绝；设置后可能降级为 DOCX。此时必须在最终回答中明确说明已改为交付 Word 版本（.docx），不能把 DOCX 说成 PDF。
- ReportLab PDF 由结构化 IR 直接排版，效果可能与 Word/WPS 不完全一致；目录页码与复杂分页应在生成后核对。ReportLab 不使用 DOCX 模板；设置了 `template` 时会提示模板未生效，需要模板样式应改用 LibreOffice 或 DOCX。

## 覆盖、冲突与重试

- 默认 `overwrite=false`。用户确认覆盖时传 `true`；不确定时换新文件名，重要原稿不要直接覆盖。
- 若提示目标在生成期间被其他程序修改，不要硬覆盖；换文件名，或请用户关闭编辑程序后重试。
- 参数校验拒绝时阅读完整错误列表，一次性修正所有 JSON 路径与字段，不要逐项反复试错。
- 普通生成失败不要在 `TaskComplete` 中传 `supersededOperationIds`、`correctedOperations` 或 `acceptedFailureOperationIds`；这些参数只用于 `file_write` 冲突结算。修正后重试，或如实说明跳过原因。
- 已进入执行阶段的完全相同参数不要连续原样重试超过 2 次。准入前校验拒绝不产生操作记录，但同样应立即修正输入。
- 若 `TaskComplete` 提示已交付文件被外部修改、交付证据失效，使用 `overwrite=true` 重新生成该文档一次，刷新指纹后再提交完成。

## 交付与预览边界

- 二进制文档没有文本 diff，聊天卡片不提供撤销。本工具按 IR 生成新文档，不负责保留并局部修改用户上传的复杂 Word 原稿。
- `PreviewInPanel` 用于在右侧产物面板预览 HTML；内嵌大图片超过限制时不会自动同步，可在右侧文件树中打开工作区 HTML。
- `save_artifact` 只更新面板预览，不会同步改写工作区文件；工作区文件仍需用 `document_render` 或 `file_write` 更新。
