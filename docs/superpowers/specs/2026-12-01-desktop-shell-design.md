# walle 桌面窗体布局设计

日期：2026-12-01

状态：已批准
范围：Windows / macOS 桌面窗体、侧栏、主区域页头与聊天页布局

## 1. 背景与结论

当前 walle 将 Windows 窗口按钮、侧栏品牌和聊天页标题压缩在同一条顶部区域，导致 32px 过紧、40px 又不够原生，logo 与标题的对齐也不稳定。

参考微信与 DeepSeek 截图后，确认两者都不是传统 Windows 原生标题栏，而是：

- 自定义顶部 Chrome 层；
- Windows 右侧保留原生风格窗口按钮；
- macOS 左侧保留原生交通灯按钮；
- logo 与应用名位于 Chrome 层左侧，侧栏和页面页头位于 Chrome 层下方。

因此采用修正版 A：**独立顶部 Chrome + DeepSeek 式侧栏与页头 + 微信式聊天密度**。

## 2. 目标

1. Windows 与 macOS 都保留各自平台的原生窗口操作按钮。
2. 顶部 Chrome、侧栏品牌、页面页头职责分离，不再互相挤压。
3. 侧栏支持会话、插件、自动化任务、工作区与设置的层级结构。
4. 插件与设置页具有 DeepSeek 式留白和卡片列表。
5. 聊天页保留微信式紧凑会话列表与底部输入区。
6. 明暗主题、键盘操作、窗口拖拽与缩放在各平台可用。

## 3. 非目标

- 不改造 Agent、会话、插件或任务的数据结构。
- 不新增路由页面；插件等设置内容仍保留在设置弹窗中，直到后续单独迁移。
- 不实现 Linux 桌面环境的完整视觉适配；Linux 暂时沿用 Windows 式自定义按钮作为回退。
- 不在本轮引入新的 UI 依赖。

## 4. 平台窗口策略

| 平台 | Wails 窗口配置 | 顶部 Chrome | 窗口按钮 |
|---|---|---|---|
| Windows | `Frameless: true` + `WebView2CompositionHosting` | 40px 自绘 Chrome，Wails 按 DOM 与 DPI 同步区域 | 自绘按钮 + 原生命中测试与 Snap Layouts |
| macOS | `Frameless: false` + `Mac.TitleBar: MacTitleBarHidden` + `Mac.InvisibleTitleBarHeight: 32` | 32px 拖拽区，左侧预留约 78px | 左侧原生红黄绿交通灯，不渲染自定义按钮 |
| Linux | `Frameless: true` | 32px 自定义拖拽区 | 右侧自定义按钮回退 |

macOS 必须使用 `MacTitleBarHidden`，不能使用 `Frameless: true`，否则 Wails 会隐藏原生交通灯按钮。Windows 通过 Wails Composition Hosting 将 `--wails-non-client-region` 映射到系统命中区域，菜单、Logo 和窗口按钮均由 Web 绘制，不需要额外窗口运行库或独立标题栏服务。

## 5. 应用外壳

```text
┌──────────────────────────────────────────────┐
│ Window Chrome：拖拽区 / 应用菜单     —  □ × │ 32px
├────────────┬─────────────────────────────────┤
│ Sidebar    │ Main                            │
│ 280px      │ ┌─────────────────────────────┐ │
│            │ │ Page Header                 │ │ 56px
│ brand 48px │ ├─────────────────────────────┤ │
│ new chat   │ │                             │ │
│ nav        │ │ Content / Chat / Cards      │ │
│ workspace  │ │                             │ │
│ conversations │                             │ │
│ settings   │ │                             │ │
└────────────┴─────────────────────────────────┘
```

### 5.1 顶部 Chrome

- 独立于侧栏和主区域页头。
- 左侧固定显示 walle logo 与应用名，点击返回对话页；右侧放窗口按钮。
- macOS 左侧为原生交通灯安全区，logo 与应用名从安全区右侧开始；应用菜单由系统菜单栏承担。
- 整个 Chrome 除按钮和菜单外为拖拽区域。
- Windows/Linux 自绘 Chrome 高度固定 40px，使用 `--w-chrome-height`；macOS 保持 32px。

### 5.2 侧栏

- 宽度由 264px 调整为 280px。
- 侧栏不再保留品牌行，从新会话入口开始。
- 顺序：新会话 → 插件 / 自动化 / 更多 → 工作区与会话列表 → 设置 / 主题 / 账号。
- 会话列表继续按“今天 / 昨天 / 更早”分组。
- 侧栏底部保留设置与主题切换。

### 5.3 主区域页头

- 聊天页与功能页统一使用最小 40px 的内容区页头，不使用深色整条背景，但保留细下边框区分标题区与内容区，避免与顶部 Chrome 形成第二条标题栏。
- 左侧为页面标题和可选描述，右侧为页面操作。
- 空会话不显示“新会话”页头，直接展示欢迎区；有会话时显示标题与操作按钮。
- 聊天页右上角保留轨迹、文件、产物入口。

### 5.4 内容区

- 插件、设置等内容使用 DeepSeek 式卡片列表，内容最大宽度约 960px，并保留充足留白。
- 本轮插件入口仍打开现有设置弹窗；卡片布局先应用于弹窗内容和任务页，待后续独立路由迁移后再进入主区域。
- 聊天页消息区保持较宽，输入卡最大宽度沿用 820px；浅色模式聊天区使用纯白背景，暗色模式保持深色背景。
- 会话列表采用微信式紧凑行高、时间和未读/状态信息。

## 6. 组件与文件边界

- `WindowChrome.vue`：平台感知的顶部 Chrome，负责自绘按钮、拖拽区及 `--wails-non-client-region` 标记。
- `MainLayout.vue`：`WindowChrome + Sidebar + Content` 的外壳布局。
- `ConversationSidebar.vue`：品牌、新会话、导航、工作区/会话列表、底部设置。
- `PageHeader.vue`：统一 56px 页面页头。
- `ChatView.vue`：复用 PageHeader 的聊天页结构，移除为窗口按钮预留的右侧间距。
- `internal/app/app.go`：按 `runtime.GOOS` 设置 Windows/macOS 窗口选项。

## 7. 样式令牌

新增或调整：

- `--w-chrome-height: 40px`（Windows/Linux）
- `--w-page-header-height: 56px`
- `--w-sidebar-width: 280px`
- `--w-window-controls-width: 138px`（仅自绘回退）
- `--w-mac-controls-width: 78px`
- Windows 使用 Wails 运行时采集的 DOM 区域和 DPI 换算，不新增原生互操作层。

移除当前与融合标题栏相关的 `--w-titlebar-height`，避免 Chrome 与应用页头共用同一高度。

## 8. 交互与可访问性

- Windows 按钮使用原生 `button`，提供“最小化 / 最大化 / 还原 / 关闭”可访问名称。
- macOS 不渲染自定义窗口按钮，避免与交通灯重复。
- 拖拽区域不接收键盘焦点，不覆盖按钮和菜单。
- 页面页头保持语义化 `header` 和标题层级。
- 明暗主题下按钮、边框和拖拽区均通过设计令牌取色。

## 9. 验证策略

- Windows：检查 40px 自绘 Chrome、侧栏从 Chrome 下方开始、页头 56px、按钮与菜单输入、拖拽、Snap Layouts、DPI 与明暗主题。
- macOS：检查交通灯保留、左侧 78px 安全区、无自定义右侧按钮、拖拽和全屏行为正常。
- 前端：`npm run build` 通过。
- Go：`go build ./...`、`go vet ./...`、`go test ./internal/...` 通过。
- 视觉：明暗主题分别检查聊天页、任务页和设置弹窗。

## 10. 回滚策略

窗口外壳改动集中在 `WindowChrome.vue`、`MainLayout.vue`、侧栏、页头和 `internal/app/app.go`。若平台适配出现问题，可先恢复 `Frameless` 与窗口按钮配置，再逐步回退侧栏和页头样式，不影响业务数据和事件契约。
