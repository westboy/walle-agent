# Desktop Shell Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [x]`) syntax for tracking.

**Goal:** 实现独立顶部 Chrome、DeepSeek 式侧栏与页头，并兼容 Windows 和 macOS 窗口按钮。实施调整：logo 与应用名放在 Chrome 左侧，侧栏不再保留品牌行；PageHeader 属于内容区，空会话隐藏重复标题。

**Architecture:** 顶部 Chrome 成为应用外壳的第一层，侧栏和主区域位于其下方。Windows/Linux 使用自定义右侧按钮；macOS 使用 Wails `MacTitleBarHidden` 保留左侧原生交通灯。聊天页和功能页复用统一 PageHeader。

**Tech Stack:** Go 1.26、Wails v3.1.0、Vue 3、TypeScript、Vite、Naive UI。

## Global Constraints

- Windows：`Frameless: true`，顶部 Chrome 32px，右侧按钮 3×46px。
- macOS：`Frameless: false`，`Mac.TitleBar = application.MacTitleBarHidden`，`Mac.InvisibleTitleBarHeight = 32`，左侧预留 78px，不渲染自定义窗口按钮。
- Linux：沿用 Windows 式自定义按钮回退。
- 侧栏宽度 280px，页面页头最小高度 40px。
- 不新增路由，不新增依赖，不修改业务数据和事件契约。
- 不自动提交 Git；所有验证通过后保留工作区改动。

---

### Task 1: 平台窗口配置与顶部 Chrome

**Files:**
- Modify: `internal/app/app.go`
- Modify: `frontend/src/api/index.ts`
- Create: `frontend/src/components/WindowChrome.vue`
- Delete: `frontend/src/components/WindowControls.vue`
- Modify: `frontend/src/theme/tokens.css`

**Interfaces:**
- Produces: `WindowChrome.vue` 平台感知顶部组件；`System` 从 API 出口导出。
- Produces: `--w-chrome-height`、`--w-page-header-height`、`--w-sidebar-width`、`--w-window-controls-width`、`--w-mac-controls-width`。

- [x] **Step 1: 修改 Go 窗口选项**

在 `internal/app/app.go` 引入 `runtime`，将窗口创建改为：

```go
options := application.WebviewWindowOptions{
	Title:            "walle",
	Width:            1280,
	Height:           800,
	MinWidth:         960,
	MinHeight:        600,
	BackgroundColour: application.NewRGB(22, 22, 23),
	URL:              "/",
}
if runtime.GOOS == "darwin" {
	options.Mac.TitleBar = application.MacTitleBarHidden
	options.Mac.InvisibleTitleBarHeight = 32
} else {
	options.Frameless = true
}
app.Window.NewWithOptions(options)
```

- [x] **Step 2: 导出 Wails System API**

`frontend/src/api/index.ts` 末尾改为：

```ts
export { Events, System, Window } from '@wailsio/runtime'
```

- [x] **Step 3: 更新设计令牌**

`frontend/src/theme/tokens.css` 中替换侧栏和标题栏令牌：

```css
--w-sidebar-width: 280px;
--w-chat-max-width: 820px;
--w-chrome-height: 32px;
--w-page-header-height: 56px;
--w-window-controls-width: 138px;
--w-mac-controls-width: 78px;
```

删除 `--w-titlebar-height`。

- [x] **Step 4: 创建 WindowChrome.vue**

```vue
<template>
  <div class="window-chrome" :class="{ 'is-mac': isMac }">
    <div class="chrome-drag" aria-hidden="true"></div>
    <div v-if="!isMac" class="window-controls" role="toolbar" aria-label="窗口控制">
      <button type="button" class="window-button" title="最小化" aria-label="最小化" @click="minimise">
        <Icon name="minimize" />
      </button>
      <button type="button" class="window-button" :title="maximised ? '还原' : '最大化'" :aria-label="maximised ? '还原' : '最大化'" @click="toggleMaximise">
        <Icon :name="maximised ? 'restore' : 'maximize'" />
      </button>
      <button type="button" class="window-button window-close" title="关闭" aria-label="关闭" @click="close">
        <Icon name="close" />
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { Events, System, Window } from '../api'
import Icon from './Icon.vue'

const isMac = System.IsMac()
const maximised = ref(false)
const unsubscribers: (() => void)[] = []

async function minimise() { await Window.Minimise() }
async function toggleMaximise() { await Window.ToggleMaximise() }
async function close() { await Window.Close() }

onMounted(async () => {
  if (isMac) return
  unsubscribers.push(
    Events.On('common:WindowMaximise', () => { maximised.value = true }),
    Events.On('common:WindowUnMaximise', () => { maximised.value = false }),
  )
  maximised.value = await Window.IsMaximised()
})

onUnmounted(() => unsubscribers.forEach((unsubscribe) => unsubscribe()))
</script>

<style scoped>
.window-chrome {
  height: var(--w-chrome-height);
  flex-shrink: 0;
  display: flex;
  justify-content: flex-end;
  background: var(--w-color-surface);
  border-bottom: 1px solid var(--w-color-border);
  user-select: none;
}
.chrome-drag {
  flex: 1;
  height: 100%;
  --wails-draggable: drag;
}
.is-mac .chrome-drag { margin-left: var(--w-mac-controls-width); }
.window-controls { display: flex; height: 100%; }
.window-button {
  width: 46px;
  height: 100%;
  display: grid;
  place-items: center;
  border: 0;
  background: transparent;
  color: var(--w-color-text);
  font: inherit;
  font-size: 12px;
  cursor: default;
}
.window-button:hover { background: var(--w-color-surface-2); }
.window-button:active { background: var(--w-color-border); }
.window-button:focus-visible { outline: 2px solid var(--w-color-text); outline-offset: -3px; }
.window-button .w-icon { stroke-width: 1.2; }
.window-close:hover, .window-close:active { background: var(--w-color-danger); color: #fff; }
</style>
```

- [x] **Step 5: 删除旧 WindowControls.vue**

删除 `frontend/src/components/WindowControls.vue`，避免两套窗口按钮同时存在。

- [x] **Step 6: 构建验证**

Run: `npm --prefix frontend run build && go build ./...`

Expected: 前端与 Go 均构建成功。

---

### Task 2: 应用外壳分离 Chrome 与主体

**Files:**
- Modify: `frontend/src/App.vue`
- Modify: `frontend/src/layouts/MainLayout.vue`

**Interfaces:**
- Consumes: `WindowChrome.vue`。
- Produces: `.app-root` 为纵向 flex，`.app-content` 承载原路由出口。

- [x] **Step 1: 在 App.vue 接入 WindowChrome**

将 `WindowControls` 导入替换为：

```ts
import WindowChrome from './components/WindowChrome.vue'
```

模板改为：

```vue
<div class="app-root">
  <WindowChrome />
  <div class="app-content">
    <!-- 原有 n-config-provider、router-view、SettingsDialog、CommandPalette 保持不变 -->
  </div>
</div>
```

- [x] **Step 2: 更新 App.vue 布局样式**

```css
.app-root { height: 100%; display: flex; flex-direction: column; }
.app-content { flex: 1; min-height: 0; }
```

- [x] **Step 3: 保持 MainLayout 高度链**

`MainLayout.vue` 继续使用 `height: 100%` 与 `grid-template-rows: minmax(0, 1fr)`，无需修改模板。

- [x] **Step 4: 构建验证**

Run: `npm --prefix frontend run build`

Expected: 构建成功，Chrome 占据独立 32px，主体从下方开始。

---

### Task 3: DeepSeek 式侧栏与统一页头

**Files:**
- Modify: `frontend/src/components/ConversationSidebar.vue`
- Modify: `frontend/src/components/PageHeader.vue`
- Modify: `frontend/src/views/ChatView.vue`
- Modify: `frontend/src/style.css`

**Interfaces:**
- Produces: 侧栏品牌行 48px，新增插件入口。
- Produces: PageHeader 最小高度 56px；ChatView 复用 PageHeader。

- [x] **Step 1: 调整侧栏品牌与菜单**

`ConversationSidebar.vue` 菜单数组改为：

```ts
const mainMenuItems = [
  { key: 'new', label: '新建会话', icon: 'plus', shortcut: 'Ctrl+N' },
  { key: 'search', label: '搜索', icon: 'search', shortcut: 'Ctrl+K' },
  { key: 'plugins', label: '插件', icon: 'package' },
  { key: 'tasks', label: '自动化', icon: 'target' },
]
```

`onMainMenuSelect` 改为：

```ts
function onMainMenuSelect(key: string) {
  if (key === 'new') {
    void onNew()
  } else if (key === 'search') {
    openPalette()
  } else if (key === 'plugins') {
    openSettings('plugins')
  } else if (key === 'tasks') {
    void router.push('/tasks')
  }
}
```

侧栏样式调整：

```css
.sidebar {
  padding: var(--w-space-3);
  gap: var(--w-space-2);
}
.brand {
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  height: 48px;
  padding: var(--w-space-1) var(--w-space-2);
  text-decoration: none;
  color: inherit;
  cursor: pointer;
}
```

- [x] **Step 2: 统一 PageHeader 高度**

`PageHeader.vue` 样式改为：

```css
.page-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--w-space-4);
  min-height: var(--w-page-header-height);
  padding: var(--w-space-3) var(--w-space-6);
  border-bottom: 1px solid var(--w-color-border);
  background: var(--w-color-surface);
}
```

- [x] **Step 3: ChatView 复用 PageHeader**

在 `ChatView.vue` 引入：

```ts
import PageHeader from '@/components/PageHeader.vue'
```

将原 `.chat-header` 模板替换为：

```vue
<PageHeader :title="activeTitle">
  <template #actions>
    <n-tag v-if="sending" size="small" :bordered="false" type="info">生成中</n-tag>
    <div class="header-actions">
      <n-button quaternary size="small" class="header-btn" title="轨迹：查看执行步骤与工具调用" :disabled="!currentRunId" @click="trajOpen = true">
        <template #icon><Icon name="activity" /></template>
      </n-button>
      <n-button quaternary size="small" class="header-btn" title="文件" aria-label="文件" @click="filesOpen = !filesOpen">
        <template #icon><Icon name="folder" /></template>
      </n-button>
      <n-button quaternary size="small" class="header-btn" title="产物：浏览会话产出的文件" @click="artifactsOpen = true">
        <template #icon><Icon name="layers" /></template>
      </n-button>
    </div>
  </template>
</PageHeader>
```

删除 `.chat-header` 与 `.title` 样式，保留 `.header-actions` 和 `.header-btn`。

- [x] **Step 4: 调整内容区最大宽度**

`frontend/src/style.css` 中：

```css
.page-body {
  max-width: 960px;
}
```

- [x] **Step 5: 构建验证**

Run: `npm --prefix frontend run build`

Expected: 构建成功，侧栏、聊天页和任务页共享新的外壳与页头。

---

### Task 4: 文档同步与全量验证

**Files:**
- Modify: `docs/ui-design-spec.md`
- Modify: `docs/architecture-design.md`
- Modify: `docs/superpowers/specs/2026-12-01-desktop-shell-design.md`

**Interfaces:**
- Produces: 设计令牌、平台窗口策略与验证记录一致。

- [x] **Step 1: 同步 UI 规范**

将 `--w-titlebar-height` 替换为：

```md
| `--w-chrome-height` | `32px` | 独立顶部 Chrome 高度 |
| `--w-page-header-height` | `56px` | 应用页面页头最小高度 |
| `--w-sidebar-width` | `280px` | 侧栏宽度 |
| `--w-window-controls-width` | `138px` | Windows/Linux 右侧按钮总宽度 |
| `--w-mac-controls-width` | `78px` | macOS 交通灯安全区 |
```

- [x] **Step 2: 同步架构说明**

在 GUI 入口说明中补充：Windows/Linux 使用无独立标题栏窗体与自定义右侧按钮；macOS 使用 `MacTitleBarHidden` 保留原生交通灯；应用主体位于独立 32px Chrome 下方。

- [x] **Step 3: 全量构建与测试**

Run:

```bash
go build ./...
go vet ./...
WALLE_INSECURE_MEM_KEYRING=1 go test -count=1 ./internal/...
npm --prefix frontend run build
git diff --check
```

Expected: 全部通过。

- [x] **Step 4: Windows 实机视觉验证**

启动构建后的应用，确认：

- 顶部 Chrome 为独立 32px。
- 侧栏从 Chrome 下方开始，品牌行 48px。
- 聊天页页头 56px，右上角三个按钮位于 Chrome 内。
- 明暗主题下均无按钮遮挡、无双重标题栏。

- [x] **Step 5: macOS 配置静态验证**

确认 `internal/app/app.go` 在 `runtime.GOOS == "darwin"` 时设置 `MacTitleBarHidden` 与 `InvisibleTitleBarHeight: 32`，且前端 `System.IsMac()` 为 true 时不渲染右侧按钮。当前开发机为 Windows，macOS 实机验证需在 macOS 环境完成。
