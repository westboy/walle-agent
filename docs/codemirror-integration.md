# CodeMirror 6 接入说明

> 对照当前工作区实现与 `frontend/dist` 构建结果。本文记录 CodeMirror 6（下称 CM6）的接入范围、降级策略和验证基线；工程规则仍以 [`.rule/`](../.rule/) 为准。

## 1. 结论与边界

CM6 只承担两类前端代码视图：

1. **产物代码编辑与预览**：右侧工作区产物面板中的 `code` 产物，预览模式只读，编辑模式可修改并保存为新版本。
2. **工作区只读源码**：文件树中的受支持文本文件，包括 Markdown 源码、SVG/XML 源码、CSS 和常见编程语言源码，均以只读编辑器展示。

CM6 **不替换**以下既有路径：

- 聊天消息、Markdown 文档和文件 Markdown 排版仍由 `markdown-it + highlight.js` 渲染；`mermaid` 代码块由统一 `MarkdownContent` 异步渲染为消毒后的 SVG，失败保留源码。
- Git diff、工具 JSON 与其他既有语法高亮继续使用 `highlight.js`。
- 工作区文件中 CM6 不支持的语言或超限内容按既有策略回退；语言加载失败时保留 CM6 无高亮源码，超限文件回退为转义纯文本。
- HTML 产物仍使用 `sandbox="allow-scripts"` 的 iframe 预览，Markdown 仍经 DOMPurify 消毒，SVG 文件仍走独立安全预览。

本次接入只改变前端编辑与源码展示层，不改变 `ArtifactService`、`FileService`、`StreamEvent`、DTO、存储 schema 或产物版本语义。CM6 也不是通用 IDE：当前不提供 LSP、语义补全、lint、自动格式化、协作编辑或后端语言服务。

## 2. 两阶段范围

| 阶段 | 入口 | 当前行为 | 明确不包含 |
|---|---|---|---|
| 阶段一：产物代码编辑 | [ArtifactsPanel.vue](../frontend/src/components/ArtifactsPanel.vue) | `code` 产物在预览模式下使用只读 CM6，在编辑模式下使用可写 CM6；保存仍经既有产物服务追加新版本 | 不把 Markdown、HTML 或 SVG 产物改成 CM6；不绕过产物会话归属校验 |
| 阶段二：工作区只读源码 | [FileTreePanel.vue](../frontend/src/components/FileTreePanel.vue) | 受支持且未超限的源码使用只读 CM6，提供行号、折叠、搜索和括号匹配；Markdown 默认预览不变 | 文件树不提供写回、保存或撤销；不执行 CSS、HTML、Vue 或 SVG 源码 |

两阶段均已完成前端接入。它们共用同一编辑器外壳、控制器、语言策略、阈值和主题，不维护两套 CodeMirror 配置。

## 3. 组件与组合式入口

| 文件 | 职责 |
|---|---|
| [CodeEditor.vue](../frontend/src/components/CodeEditor.vue) | 轻量外壳。挂载后才异步加载客户端；SSR 和 chunk 加载期间分别提供转义 `<pre><code>` 或原生 `<textarea>` 回退 |
| [CodeEditorClient.vue](../frontend/src/components/CodeEditorClient.vue) | CM6 客户端。创建控制器、监听 props、补注册 `searchKeymap`、注册编辑菜单适配器、处理选区右键菜单并发出 `ready` |
| [CodeEditorContextMenu.vue](../frontend/src/components/CodeEditorContextMenu.vue) | 编辑器选区右键浮层。提供添加到对话、复制与全选，支持 Esc、方向键和点击外部关闭 |
| [codeEditorSelection.ts](../frontend/src/composables/codeEditorSelection.ts) | 从 CM6 主选区读取正文与准确起止行号，处理选区结束于下一行行首的边界 |
| [composerCodeSelection.ts](../frontend/src/composables/composerCodeSelection.ts) | 将来源、语言、行号和选区格式化为 Markdown 代码块，并追加到会话草稿 |
| [useCodeMirror.ts](../frontend/src/composables/useCodeMirror.ts) | 控制器与 EditorView 装配：受控文档、语言竞态、只读、换行、历史、搜索、快捷键和销毁 |
| [codeMirrorLanguage.ts](../frontend/src/composables/codeMirrorLanguage.ts) | 语言选项、官方 `LanguageSupport` 与 legacy `StreamLanguage` 按需加载、缓存、标题识别和保守内容识别 |
| [codeMirrorEditBridge.ts](../frontend/src/composables/codeMirrorEditBridge.ts) | 不导入 CM6 运行时的结构化编辑菜单桥；维护活动适配器、可用状态和命令转发 |
| [useEditMenu.ts](../frontend/src/composables/useEditMenu.ts) | 复用既有应用编辑菜单；识别 CM6 目标后将命令交给适配器，不再走旧式 `execCommand` |
| [codemirror.ts](../frontend/src/theme/codemirror.ts) | CM6 品牌化主题与 Lezer 语法样式，只引用 walle 设计令牌 |
| [useCodeHighlight.ts](../frontend/src/composables/useCodeHighlight.ts) | 继续承载 highlight.js、文件名语言识别和共享大小阈值 |

数据流：`ArtifactsPanel` / `FileTreePanel` → `CodeEditor` → 异步 `CodeEditorClient` → `useCodeMirror` → 按需 `codeMirrorLanguage`。编辑菜单则经 `codeMirrorEditBridge` 直接调用同一个 `EditorView`。选区右键经 `codeEditorSelection` 读取主选区，由 `composerCodeSelection` 格式化后写入 `workspace` store 的当前会话草稿，并请求 `ChatView` 聚焦输入框。

## 4. 按需加载与样式来源

- `CodeEditor.vue` 本身不导入 CM6 运行时，仅在 `onMounted` 后通过 `defineAsyncComponent` 加载 `CodeEditorClient.vue`。编辑器核心因此进入独立 chunk，而不是首屏入口。
- 每种语言使用动态 `import()`，同一语言只发起一次加载，并缓存同一个 `Promise`；失败结果也缓存，避免渲染时反复重试。
- 异步语言切换使用代次校验，只应用最后一次请求，避免快速切换产物或语言时旧回包覆盖新状态。
- 当前锁定的核心版本为 `@codemirror/view@6.44.3`、`@codemirror/state@6.7.6`、`@codemirror/language@6.13.1`、`@codemirror/commands@6.11.2`、`@codemirror/search@6.7.3`、`@codemirror/legacy-modes@6.5.5`。
- **所安装 CM6 版本的基础样式由 `EditorView` 在运行时注入，包内没有需要额外导入的独立 CSS 文件。** 项目不引入 `codemirror.css` 或 `@codemirror/view` 的独立样式入口；`theme/codemirror.ts` 只补充品牌化外观。
- 构建中的 `CodeEditorClient-CtdmTVGF.css` 为 90 B，来自 Vue 组件的 scoped host 样式，不是 CM6 依赖样式表。

## 5. 语言矩阵

语言名称沿用 `useCodeHighlight.ts` 的单一事实来源，产物手动选择项与文件扩展名识别不另建映射。

| 规范值 | 界面名称 | 实现 | 包或加载器 |
|---|---|---|---|
| `javascript` | JavaScript | 官方 `LanguageSupport` | `@codemirror/lang-javascript` |
| `typescript` | TypeScript | 官方 `LanguageSupport` | `@codemirror/lang-javascript`，启用 TypeScript |
| `python` | Python | 官方 `LanguageSupport` | `@codemirror/lang-python` |
| `java` | Java | 官方 `LanguageSupport` | `@codemirror/lang-java` |
| `rust` | Rust | 官方 `LanguageSupport` | `@codemirror/lang-rust` |
| `c` | C | 官方 `LanguageSupport` | `@codemirror/lang-cpp` |
| `cpp` | C++ | 官方 `LanguageSupport` | `@codemirror/lang-cpp` |
| `json` | JSON | 官方 `LanguageSupport` | `@codemirror/lang-json` |
| `html` | HTML / XML | 官方 `LanguageSupport` | `@codemirror/lang-html` |
| `css` | CSS | 官方 `LanguageSupport` | `@codemirror/lang-css` |
| `markdown` | Markdown | 官方 `LanguageSupport`，仅用于源码编辑/预览 | `@codemirror/lang-markdown` |
| `sql` | SQL | 官方 `LanguageSupport` | `@codemirror/lang-sql` |
| `go` | Go | legacy `StreamLanguage` | `@codemirror/legacy-modes/mode/go` |
| `bash` | Shell | legacy `StreamLanguage` | `@codemirror/legacy-modes/mode/shell` |
| `powershell` | PowerShell | legacy `StreamLanguage` | `@codemirror/legacy-modes/mode/powershell` |
| `yaml` | YAML | legacy `StreamLanguage` | `@codemirror/legacy-modes/mode/yaml` |
| `diff` | Diff | legacy `StreamLanguage`；不改变 Git diff 的 highlight.js 路径 | `@codemirror/legacy-modes/mode/diff` |
| `ini` | INI / TOML | legacy `StreamLanguage`，使用 properties 模式 | `@codemirror/legacy-modes/mode/properties` |
| `dockerfile` | Dockerfile | legacy `StreamLanguage` | `@codemirror/legacy-modes/mode/dockerfile` |
| `makefile` | Makefile | legacy `simpleMode` 自定义规则 | `@codemirror/legacy-modes/mode/simple-mode` |

扩展名别名继续复用既有规则，例如 `js/jsx/mjs/cjs → javascript`、`ts/tsx/mts/cts → typescript`、`xml/svg/vue → html`、`scss/less → css`、`toml → ini`、`mk/mak/make → makefile`；`Dockerfile`、`Containerfile`、`Makefile`、`GNUmakefile` 按完整文件名识别。别名只决定语法高亮，不改变文件内容或执行方式。

## 6. 标题识别、保守内容识别与会话内语言选择

### 6.1 识别顺序

`detectCodeLanguage(title, content)` 先按产物标题的文件名或扩展名识别。标题无法识别时，只接受以下保守特征：

- Python、Node.js 或 Shell shebang；
- 可完整解析为对象或数组的 JSON；
- 明确的 HTML/XML 根特征，如 `<!doctype html>`、`<html>`、`<head>`、`<body>`、`<svg>` 或 `<?xml`。

空内容、超限内容、不完整 JSON 和没有明确特征的普通文本保持纯文本，不根据缩进、括号或单个关键词猜测语言。

### 6.2 会话内手动选择

产物工具栏提供与上述矩阵一致的语言选择器，包括「纯文本」。选择结果按 `artifact.id` 保存在当前产物面板实例中，优先于自动识别；切换版本不丢失该产物的选择，切回其他产物时使用各自的选择。

该覆盖只存在于前端内存，不写产物数据库、不跨会话共享、不跨应用重启保留。它只影响语法解析，不改变产物标题、类型、版本或保存内容。

## 7. 阈值与两类降级

共享阈值定义在 `useCodeHighlight.ts`，按 JavaScript 字符串长度计算：

| 阈值 | 值 | 判定 |
|---|---|---|
| 总字符数 | `256 * 1024`（262,144） | 大于阈值即超限 |
| 单行字符数 | `16 * 1024`（16,384） | 任意行大于阈值即超限 |

恰好等于阈值仍允许语法解析。两类入口对超限的处理不同：

| 场景 | 超限或无法识别时的行为 |
|---|---|
| 产物 `code` | 保留 CM6 的编辑或只读预览能力，只清空 language compartment、关闭语法解析，并显示「内容较大，已关闭语法高亮。」；保存为新版本不受影响 |
| 工作区文件 | 不使用 CM6，回退到 `highlightCodeResult`；超限时返回转义纯文本并显示关闭高亮说明 |
| 工作区未知语言 | 回退为转义纯文本 |
| 工作区已知但 CM6 不支持的语言 | 继续使用 highlight.js；若高亮失败也回退转义纯文本 |
| CM6 语言动态加载失败 | 保留当前 CM6 视图，但移除语言扩展，显示无高亮源码；不在 FileTreePanel 的渲染层再次切换到 highlight.js |
| Markdown、Git diff、工具 JSON | 继续使用既有 markdown-it/highlight.js 路径及其消毒、转义和限流策略 |

产物在编辑中跨越阈值时会重新计算语言：超过阈值立即关闭解析，回到阈值内后重新请求所需语言。工作区分页追加保留只读编辑器与滚动位置；一旦合并后的内容超限，则按文件回退规则显示纯文本。

工作区代码、CSS 与纯文本文件在 `256 KiB` 以内时，由文件 store 自动续页至 `truncated=false`，不再显示手动「加载更多」。Markdown、图片、SVG 与超过阈值的文本文件保持既有分页或资源读取边界；自动续页继续校验会话、有效根和请求代次，避免旧回包覆盖新文件。

## 8. 受控同步、CRLF、只读与撤销历史

- 编辑器是受控组件。本地输入通过 `update:modelValue` 回写父组件；相同文档的外部回写为 no-op，不重复触发变更。
- CM6 根节点固定为父容器高度，滚动容器设置 `min-height: 0`。若根节点随内容增高，外层 `overflow: hidden` 会裁切正文，同时让滚动容器的 `clientHeight` 等于 `scrollHeight`，导致滚轮无效。
- `CodeEditor` 的 `lineWrapping` 通过 `withDefaults` 显式默认为 `true`。Vue 的可选 Boolean prop 未传时会默认为 `false`，不能依赖类型可选性表达默认开启。
- 外部版本替换使用一个 EditorView 事务，并标注 `externalDocument`、`Transaction.addToHistory.of(false)` 和 `Transaction.remote.of(true)`；同步期间抑制 `onChange`，因此切换版本、外部回写和分页追加不会进入用户撤销历史。
- 分页追加采用插入事务，限制并钳制选区位置，同时保留 `scrollTop`，避免加载更多后视图跳回顶部。
- 初始文档和外部同步都按首个换行符设置 `EditorState.lineSeparator`。CRLF 文档在编辑和回写时保持 CRLF，末尾换行不会被丢弃；中文输入法组合输入按正常 EditorView 事务回写。
- 只读模式同时设置 `EditorState.readOnly` 和 `EditorView.editable.of(false)`，不仅改变外观。客户端补回 `tabindex=0`，保持只读内容可聚焦，因此 Ctrl+A/C 不会退化为页面全选；只读视图仍可选择、复制、全选、搜索和折叠，但菜单拒绝剪切、粘贴、删除、撤销和重做。
- 用户本地编辑进入 CM6 history，支持撤销/重做。产物按 `conversationId + artifactId + version` 重建编辑器，因此切换版本会建立新的编辑历史，不会把旧版本内容当作用户可撤销步骤。
- 当前「取消编辑」仍只切回预览，切换产物版本仍未增加未保存内容确认；这是既有产物交互边界，不由 CM6 接入改变。

## 9. 编辑菜单桥接与 Ctrl+K / Ctrl+B

`codeMirrorEditBridge.ts` 只保存结构化适配器，不导入 CM6 运行时：

- 以 `contentDOM` 为键登记适配器，支持从内部行节点反查目标；
- 记录最近聚焦或指针交互的编辑器，兼容只读编辑器不取得 DOM 焦点的情况；
- 向窗口菜单订阅选区、历史和只读状态变化，及时更新菜单可用性；
- 撤销、重做、剪切、复制、粘贴、删除和全选统一交给 `EditorView` 命令与事务；CM6 目标不走 `document.execCommand`；
- 剪贴板使用 Clipboard API，权限或环境不可用时给出可操作提示；
- 只读编辑器仅允许复制和全选，菜单与命令执行两层都做校验；
- 组件卸载时注销监听、移除适配器并销毁 EditorView，避免旧编辑器继续响应菜单。

编辑器在 `Prec.highest` 中让 `Mod-k` 和 `Mod-b` 返回 `false`，不吞掉事件，因此应用级 `Ctrl/Cmd+K` 命令面板和 `Ctrl/Cmd+B` 侧栏切换继续生效。CM6 自身搜索等默认快捷键仍由编辑器处理。

### 9.1 选区右键添加到对话

工作区源码与产物代码在存在非空主选区时拦截编辑器正文的 `contextmenu`，显示 walle 自定义菜单：

- **添加到对话**：把选区正文、文件相对路径或产物标题与版本、语言、起止行号格式化为 Markdown 代码块，追加到当前会话草稿，不直接发送；已有草稿保留，同一次选区重复添加不产生副本。
- **复制 / 全选**：复用既有 `executeCodeMirrorCommand`，仍走同一个 `EditorView` 事务与 Clipboard API。
- 菜单支持 Esc、方向键、Home/End 和点击外部关闭；组件卸载时移除监听与浮层。
- 无选区或入口未启用时不拦截事件，继续使用 WebView 原生右键菜单，避免缩小复制、打印等既有能力。
- 添加后 `ChatView` 请求聚焦当前输入框；窄窗从工作区切回对话，最大化工作区先还原。草稿按 `conversationId + rootId` 隔离，不写入文件、产物或后端存储。

## 10. 主题令牌

CM6 不复制 Naive UI 主题，也不建立第二套配色值。`theme/codemirror.ts` 通过 `EditorView.theme` 和 `HighlightStyle.define` 引用现有 CSS 变量，随 `[data-theme="dark"]` 一起切换。

| 区域 | 主要令牌 |
|---|---|
| 编辑器表面与文字 | `--w-color-surface-2`、`--w-color-text`、`--w-color-text-2`、`--w-color-text-3` |
| 字体与间距 | `--w-font-mono`、`--w-font-size-sm`、`--w-line-height`、`--w-space-*` |
| 焦点、光标与选区 | `--w-color-primary`、`--w-color-selection-bg`、`--w-color-selection-text` |
| 行号、边框与折叠 | `--w-color-border`、`--w-radius-sm`、`--w-color-surface` |
| 语法高亮 | 注释 `--w-hl-comment`；关键字 `--w-color-thinking`；字符串 `--w-color-success-text`；数字/布尔/null `--w-color-warning-text`；函数 `--w-color-info-text`；属性/类型 `--w-color-agent`；标签 `--w-color-primary`；无效语法 `--w-color-danger-text` |
| 搜索与弹出层 | `--w-color-primary-soft`、`--w-color-warning`、`--w-shadow-pop` |

编辑器正文与代码行不设置内边距，源码从行号槽右缘开始并占满可用宽度。工作区文件预览外层同样保持零边距；滚动条安全区由 CM6 自身的 `20px` 命中区与 `8px` 可见滑块提供，避免窗口右缘的原生缩放边框捕获拖拽，同时不在编辑器外围再增加留白。行号、折叠按钮和搜索面板保留各自的功能间距。搜索面板由 CM6 直接创建，因此在 `walleEditorTheme` 中显式隔离基础主题与全局控件样式：面板外壳、输入框、按钮、复选框和关闭按钮统一使用 walle 字体、字号、表面、边框、圆角、焦点与 hover 令牌，避免继承 CM6 的 `70%` / `80%` 字号、渐变按钮和默认浅色背景。

Naive UI 继续负责工具栏、选择器、按钮和消息提示；CM6 只负责编辑器内部 DOM。两者通过共享设计令牌保持一致，而不是通过 Naive 主题覆盖 CM6 内部类名。

## 11. 安全边界

- 源码只作为文本进入 EditorView，不使用 `v-html`；异步加载前的只读回退使用 Vue 插值转义，编辑回退使用原生 textarea。
- HTML、Vue、CSS、SVG/XML 在 CM6 中始终只是源码，不会注入宿主 DOM 或执行脚本、样式和组件。
- 语言包仅做语法解析，不执行文件内容、不访问外部服务、不通过 CDN 加载运行时；动态 `import()` 只请求应用本地构建资产。
- 产物保存仍经 `useArtifactBrowser` 和既有 API 出口，由后端校验会话与版本归属；工作区文件预览仍是只读，不新增写文件或绕过有效根的路径。
- 编辑菜单只操作当前活动适配器，不提升文件、会话或工作区权限。
- Markdown 消毒、HTML iframe 沙箱、SVG 消毒、Git 只读参数和既有 highlight.js 白名单保持不变；CM6 接入不扩大这些内容的可信边界。
- 文件正文、产物内容和剪贴板内容不进入应用日志或诊断轨迹。

## 12. 测试与包体数据

### 12.1 自动化基线

当前接入验证记录为：**82 个 Vitest 文件、463 项 Vitest 测试与 23 项 Node 测试全部通过，前端生产构建通过**。

CM6 相关回归重点包括：

- [CodeEditor.test.ts](../frontend/src/components/CodeEditor.test.ts)：SSR 转义回退、异步挂载、受控输入、只读 DOM、CRLF/中文输入、源码不执行、卸载清理、父容器高度与默认换行、搜索面板主题隔离、选区右键载荷与原生菜单回退；
- [codeEditorSelection.test.ts](../frontend/src/composables/codeEditorSelection.test.ts)：主选区、行号边界与折叠选区；
- [composerCodeSelection.test.ts](../frontend/src/composables/composerCodeSelection.test.ts)：来源与语言格式化、Markdown 围栏、草稿追加与重复添加；
- [workspace.test.ts](../frontend/src/stores/workspace.test.ts)：代码选区草稿的会话隔离、重复添加与聚焦请求；
- [useCodeMirror.test.ts](../frontend/src/composables/useCodeMirror.test.ts)：外部同步不进历史、光标与滚动保留、只读菜单约束、CRLF、语言竞态、超限不请求语言包、销毁和菜单事务；
- [codeMirrorLanguage.test.ts](../frontend/src/composables/codeMirrorLanguage.test.ts)：标题与完整文件名识别、保守内容识别、全部语言按需加载与 Promise 缓存、阈值行为；
- [codeMirrorEditBridge.test.ts](../frontend/src/composables/codeMirrorEditBridge.test.ts)：活动目标、菜单状态刷新、命令转发、只读限制和注销；
- [filePreview.test.ts](../frontend/src/composables/filePreview.test.ts) 与 [file.test.ts](../frontend/src/stores/file.test.ts)：小体积代码/纯文本自动完整加载、Markdown 与大文件分页边界，以及自动续页期间切换文件的旧回包隔离；
- [ArtifactsPanel.test.ts](../frontend/src/components/ArtifactsPanel.test.ts) 与 [FileTreePanel.test.ts](../frontend/src/components/FileTreePanel.test.ts)：产物源码转义回退、工作区已知/未知语言分流、超限说明、CSS 源码不执行，以及源码编辑器外层零边距、代码正文贴边、滚动条安全命中区布局和文件/产物选区右键接入会话草稿。

本轮另已通过 `go build ./...`、`go vet ./...`、`go test ./...` 和 `WALLE_SKIP_SEARCH_TOOLS=1 scripts/build.sh`，生成 Windows/macOS/Linux 共 8 个 GUI/CLI 产物，并同步 `bin/walle.exe`。上述结果仍**不代表** Windows/macOS/Linux 原生窗口验收已经通过；CM6 的真实 WebView 交互、输入法、DPI、主题切换和菜单焦点仍需单独原生验收。

### 12.2 包体对比

以下 kB 按十进制换算；基线数据来自本次接入前构建，当前数据对应当前 `frontend/dist/assets`。

| 指标 | 基线 | 当前 |
|---|---|---|
| 入口 JS | `index-eLR7b7Wt.js`：1,776,119 B / gzip 495.22 kB | `index-Dn_B76Kz.js`：1,779,349 B（1,779.35 kB）/ gzip 496.44 kB |
| ChatView | 511,268 B | `ChatView-CbYEgDre.js`：389,584 B（389.58 kB） |
| CM6 客户端 chunk | — | `CodeEditorClient-DGOhIhF_.js`：53,065 B（53.07 kB） |
| CM6 语言 chunk | — | `codeMirrorLanguage-BUvqi4JU.js`：133,464 B（133.46 kB） |
| `dist/assets` 合计 | 2,501,225 B | 3,414,916 B（33 个文件） |

入口原体积增加 3,230 B，gzip 增加约 1.22 kB；ChatView 原体积减少 121,684 B，主要因为共享的语言识别/highlight.js 模块被拆到独立 chunk。资产总量包含所有动态 chunk，不等于首屏下载量；编辑器核心、各官方语言包和 legacy 模式只在对应视图或语言实际需要时请求。

## 13. 后续维护约束

- 新增语言必须同时维护 `CODE_MIRROR_LANGUAGE_OPTIONS`、`LANGUAGE_LOADERS` 和加载测试；优先使用官方包，确需 legacy 模式时保持动态导入。
- 不得把 CM6 运行时重新静态导入 `CodeEditor.vue` 或应用入口，也不得为 CM6 增加包外 CSS 依赖。
- 修改阈值时必须同时核对产物编辑与工作区文件两种降级，不能只保留一种路径。
- 新增源码类型仍只按文本处理；任何执行、消毒或沙箱语义都必须单独设计，不能由语法高亮推断安全。
- 修改选区右键时必须同时核对工作区文件与产物代码两个入口，并保持无选区时的 WebView 原生菜单回退；不得把添加动作改为自动发送或写入文件。
