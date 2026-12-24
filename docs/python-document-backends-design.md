# Python 可选文档后端设计

2026-12-23 · 配套[文档生成详细设计](document-generation-design.md)与[验收记录](document-generation-acceptance.md)

## 1. 目标

在保持纯 Go 主链路与零强制依赖的前提下，增加两个可选后端：

- **ReportLab**：从 `DocumentIR` 直接生成 PDF，作为 LibreOffice 不可用时的补充。
- **python-pptx**：从 `DeckIR` 生成 PPTX 演示文稿。

Python 不是强制运行时。未检测到解释器或对应模块时，后端不可用；PDF 仍可按显式策略降级为 DOCX，PPTX 明确拒绝。

## 2. 分层

```text
document-authoring 技能
  └─ document_render 工具
       └─ docgen.Engine
            ├─ LibreOffice：DOCX → PDF（优先）
            ├─ ReportLab：DocumentIR → PDF（可选）
            └─ python-pptx：DeckIR → PPTX（可选）
```

技能只负责教模型使用 `document_render`，不指示模型编写或执行 Python 脚本。

## 3. Python 运行时探测

- Windows 候选：`py -3`、`python3`、`python`。
- macOS/Linux 候选：`python3`、`python`。
- 可通过设置 `docgen.python_path` 覆盖。
- 先使用 `exec.LookPath` 定位解释器，再执行 `python -I -c "import module"` 验证 `reportlab` 或 `pptx` 模块。
- 解释器与模块结果缓存 30 秒；转换期模块消失时清缓存并重探一次。
- 不自动 `pip install`，不下载未知脚本，不执行用户提供的 Python 代码。

## 4. 执行安全

- 脚本由 walle 通过 `go:embed` 内置。
- 使用 `python -I` 隔离模式，不走 shell。
- 输入 JSON、图片素材、脚本与输出均位于独立临时目录。
- 素材路径由工具层先完成主工作区、symlink/Junction、普通文件与大小校验，再以内存快照写入临时目录。
- 受管 `CommandRunner` 负责超时、取消、进程树回收与 stdout/stderr 限量。
- 错误只返回固定类别，不把临时路径、脚本路径或 stderr 原文写入模型上下文与日志。
- 成功或失败均清理临时目录。

## 5. ReportLab PDF

- 输入为 `DocumentIR` 与图片素材，不读取 DOCX。
- 使用 ReportLab Platypus 支持标题、段落、富文本、列表、表格、图片、代码、引用、分页、目录、页眉页脚页码与基础图表。
- 中文使用内置 `UnicodeCIDFont(STSong-Light)`，不依赖外部字体文件。
- 图表中文标签使用编号并附数据表，避免缺字体方框。
- 输出仍由 Engine 执行 `%PDF-` 头与可解析页数大于 0 的强制自验。
- 已知限制：排版不与 Word/WPS 像素级一致；复杂目录域、分页与字体替换需人工核对。

## 6. python-pptx

- 新增 `DeckIR`：`schemaVersion`、`size`、可选 `theme`、`slides`。
- `theme` 支持 `default` 与 `party-history`；后者为红金党建展陈风，按封面、章节、内容页和双栏页应用不同背景、字体、装饰、卡片和页码。
- 布局支持 `title`、`title_content`、`two_column`、`section`、`blank`。
- 占位符支持纯文本、基本富文本与 PNG/JPEG 图片。
- 输出 ZIP 必须通过部件数量与解压总量上限、路径与重复部件检查、XML 语法检查、内容类型覆盖、officeDocument/slide/slideLayout/slideMaster/theme 关系闭包、slide 数量与顺序、主动内容（宏/ActiveX/OLE/customUI）拒绝检查。
- 已知限制：不做任意已有 PPTX 的无损编辑，不保留复杂动画、切换效果或第三方插件。

## 7. 后端选择

- PDF：优先 LibreOffice；不可用时选择 ReportLab；都不可用则按 `fallbackFormat=docx` 降级或拒绝。
- PPTX：仅选择可用的 python-pptx 后端。
- `Report` 记录实际 `Renderer` 与 `BackendUsed`，不会把 ReportLab PDF 冒充 LibreOffice PDF。

## 8. 验收

- fake runner 覆盖探测参数、`-I`、输入/素材/输出布局、模块缺失、执行失败后的缓存失效与重探、取消、超时与失败脱敏。
- Engine/工具集成测试覆盖 PDF 后端选择、ReportLab 成功与模板忽略提示、fallback、PPTX 成功与不可用拒绝、PPTX 超时、交付证据与输入互斥。
- PPTX 自验测试覆盖 ZIP 炸弹类资源上限、取消、内容类型、关系闭包、slide/master/layout/theme 结构、宏/ActiveX/OLE/customUI 拒绝。
- ReportLab 图表调色板已通过 dataviz 校验器在 light 模式运行（8 个系列色无 FAIL；低对比色通过紧邻数据表与直接标签满足 relief）。
- 真实 Python 环境需另行验证 ReportLab/python-pptx 版本兼容性、中文字体、图表、超时与跨平台进程回收；未实测不得标记为通过。

## 9. 当前实现状态（2026-12-23，未提交）

- 已完成 `PythonRuntime`、`ReportLabBackend`、`PythonPPTXBackend`、内嵌脚本、`DeckIR` 与 Engine/工具/技能集成。
- 本机 `python` 可执行，但 `reportlab` 与 `pptx` 模块未安装；未自动安装依赖，真实渲染冒烟与本机 PowerPoint/LibreOffice 打开验证均标记为未验证。
- 已执行 Go fake runner/集成测试与 Python AST 语法检查；`scripts/build.sh` 按用户要求未执行。
- 全量质量门已通过：`gofmt`/`go build`/`go vet`/`go test ./...`（全包）、`pnpm --dir frontend build` 与 `test`（541 Vitest + 23 Node）、四平台 `CGO_ENABLED=0` 交叉编译（非 Windows 带 `-tags purego`）、FreeBSD services 编译、Wails 绑定二次生成幂等、`git diff --check` 干净。
- Windows GUI/CLI EXE 已按构建身份表手动重建（未走 `scripts/build.sh`），CLI `--help` 冒烟通过；哈希与大小见[验收记录](document-generation-acceptance.md) §1。
- 独立安全审查报告的 9 项缺陷（路径归一化、ZIP 上限、OOXML 结构自验、像素预算前置、blank 冲突、缓存失效、模板忽略提示、runs 校验、图表数值范围）已全部修复并通过全量测试门。
- 复审确认 8/9 项成立，并指出第 9 项仍有残留：跨度有限但巨大的范围（如 `[0, 1e307]`、`[-1e308, -1e-308]`）会在 ReportLab 坐标缩放的**乘法阶段**溢出。已二次修复：Go 校验对笛卡尔图增加跨度/绝对量级上限（`maxChartValueSpan`/`maxChartValueMagnitude` = 1e300，饼图豁免——两个渲染器均按最大值归一化，可安全渲染极大值）；Python 脚本坐标计算改为先除后乘（归一化到 [0,1] 再乘像素）并对非有限坐标主动报错；饼图求和改为按最大值归一化后累加；表格列宽同样改为先除后乘。复审给出的场景已加入 `TestChartExtremeFiniteRangeIsRejectedAndPieRemainsBounded`。
- 第二轮复审在二次修复中又发现 2 个边界缺陷，均已修复：①饼图 8 分类以上聚合（C8+）在归一化**之前**求和，9 个 `1e308` 会静默退化为占位圆——已改为先按峰值归一化再聚合求和；②ReportLab 表格列宽对原始权重求和溢出，`weights=[1e308,1e308]` 会退化为全 8pt 列——已改为按峰值归一化后再求比例。经核对，Go 侧 HTML/PNG 饼图（`render_html.go`/`chart.go`）与表格宽度（`tableWidthFractions`）本就采用先归一化再求和，无同类问题。
- 第三轮（最终）复审确认上述 2 项修复成立，未再发现仍然明确存在的缺陷；两轮复审共确认 9+1+2 项缺陷全部闭环。
