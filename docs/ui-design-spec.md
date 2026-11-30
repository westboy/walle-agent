# walle UI 设计规范

> 配套文档：《walle 架构设计文档》《M1 详细设计》
> 定位：**设计令牌 + 关键组件样式约定**。不做高保真视觉稿，视觉细节以本规范为唯一事实来源（Single Source of Truth）
> 文档版本：v1.2（2026-11-30）

---

## 1. 设计原则

1. **内容优先**：界面chrome（边框/阴影/装饰）保持克制，注意力留给消息内容与 Agent 执行过程
2. **语义化颜色**：所有颜色通过语义令牌引用（`--w-color-*`），禁止组件内写死色值——暗色主题与后续换肤依赖这一点
3. **状态可辨**：Agent 的运行状态（流式中/待审批/执行中/成功/失败）必须一眼可辨，颜色 + 图标双通道（不只靠颜色，照顾色弱）
4. **桌面密度**：作为桌面生产力工具，信息密度高于普通网页，默认字号与间距偏紧凑

## 2. 设计令牌（Design Tokens）

### 2.1 品牌与基础色

walle 的品牌色采用**暖橙**（呼应 WALL·E 的机身色），辅以中性灰阶。

| 令牌 | 浅色模式 | 暗色模式 | 用途 |
|---|---|---|---|
| `--w-color-primary` | `#E07A3F` | `#F0924F` | 品牌色：主按钮、选中态、链接 |
| `--w-color-primary-hover` | `#C96532` | `#F5A56B` | 主色 hover |
| `--w-color-primary-soft` | `#FDF1E8` | `#3A2A1E` | 主色浅底（选中会话、标签底） |
| `--w-color-bg` | `#F7F7F8` | `#161617` | 应用背景 |
| `--w-color-surface` | `#FFFFFF` | `#1E1E20` | 卡片/面板背景 |
| `--w-color-surface-2` | `#F0F0F2` | `#262629` | 次级背景（输入区、代码块、工具卡片） |
| `--w-color-border` | `#E4E4E7` | `#333336` | 分隔线/边框 |
| `--w-color-text` | `#1F2329` | `#E8E8EA` | 正文 |
| `--w-color-text-2` | `#646A73` | `#9C9CA3` | 次要文字（时间、说明） |
| `--w-color-text-3` | `#8F959E` | `#6B6B72` | 弱化文字（占位符） |

### 2.2 语义色（状态）

| 令牌 | 浅色 | 暗色 | 语义 |
|---|---|---|---|
| `--w-color-success` | `#2EA44F` | `#4CC26A` | 工具执行成功、Goal 达成、测试连通通过 |
| `--w-color-warning` | `#D48806` | `#E5A63A` | 待审批、Goal blocked、闲时等待 |
| `--w-color-danger` | `#D4380D` | `#F0603C` | 错误、高风险工具、删除操作 |
| `--w-color-info` | `#1677FF` | `#5B9BFF` | 运行中、进行中状态 |
| `--w-color-thinking` | `#722ED1` | `#A67EF5` | 推理/思考流专属色 |
| `--w-color-agent` | `#0E9F9F` | `#3EC5C5` | 子智能体标识色 |

### 2.3 字体与排版

| 令牌 | 值 | 用途 |
|---|---|---|
| `--w-font-family` | `system-ui, -apple-system, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif` | 全局 |
| `--w-font-mono` | `"JetBrains Mono", "Cascadia Code", Consolas, monospace` | 代码/命令/参数 |
| `--w-font-size` | `13px` | 桌面端正文基准 |
| `--w-font-size-lg` | `15px` | 消息正文（阅读舒适度） |
| `--w-font-size-sm` | `12px` | 辅助信息、工具卡片 |
| `--w-line-height` | `1.7` | 消息正文行高 |

标题层级：页面标题 18px/600，面板标题 15px/600，卡片标题 13px/600。

### 2.4 间距、圆角、阴影

| 令牌 | 值 | 说明 |
|---|---|---|
| `--w-space-1/2/3/4/6/8` | `4 / 8 / 12 / 16 / 24 / 32px` | 4px 栅格 |
| `--w-radius-sm` | `6px` | 按钮、输入框、小卡片 |
| `--w-radius-md` | `10px` | 消息气泡、工具卡片 |
| `--w-radius-lg` | `14px` | 弹窗、产物面板 |
| `--w-shadow-pop` | `0 4px 24px rgba(0,0,0,.12)`（暗色 `rgba(0,0,0,.4)`） | 弹层/下拉，其余场景尽量不用阴影 |
| `--w-sidebar-width` | `264px` | 侧栏宽度（可拖拽 220–400px） |
| `--w-chat-max-width` | `820px` | 消息流最大宽度，居中 |

### 2.5 暗色模式

- 默认**跟随系统**，设置页可强制浅色/暗色
- 实现：CSS 变量挂 `:root` 与 `[data-theme="dark"]`，Naive UI 用 `darkTheme` + `themeOverrides` 同步切换，代码高亮主题同步切换
- 暗色模式下避免纯黑背景（用 `#161617` 而非 `#000`），降低长时间使用的视觉疲劳

## 3. 关键组件样式约定

### 3.1 消息气泡

| 项 | 约定 |
|---|---|
| 用户消息 | 右对齐（或全宽但带底色），背景 `--w-color-primary-soft`，圆角 `--w-radius-md`，无头像，右侧"我" |
| 助手消息 | 全宽无气泡，左对齐，正文 15px/1.7；头部显示预设名 + 模型名（12px 次要色） |
| 流式中 | 末尾显示闪烁光标 `▍`（主色，1s 呼吸动画）；停止/完成后消失 |
| 错误消息 | 左侧 3px `--w-color-danger` 边条 + 错误图标 + 重试按钮 |
| 消息操作 | hover 浮现（复制/重新生成/分支，M1 仅复制），图标按钮 12px 次要色 |

### 3.2 工具卡片（M2 用，样式现在冻结）

```
┌─ [图标] file_read · ./src/main.go ──────── [状态] ─┐
│  参数（可展开，mono 12px）                         │
│  结果（可展开，默认折叠，超 20 行内部滚动）         │
└───────────────────────────────────────────────────┘
```

- 背景 `--w-color-surface-2`，圆角 `--w-radius-md`，内边距 12px
- 状态色：`pending` 次要色 / `running` info 色 + 旋转图标 / `done` success 色 ✓ + 耗时 / `error` danger 色 ✗
- 高风险工具卡片头部加 danger 色"高风险"标签

### 3.3 审批弹层（M2 用）

- 位置：消息流内嵌（不遮挡上下文），而非全局模态
- 边框 1px `--w-color-warning`，背景 surface，工具名 + 完整参数展示
- 按钮组：主按钮"允许一次"（primary）、"本会话总是允许"（描边）、"拒绝"（danger 文字按钮）
- 危险操作（shell 命令）参数区等宽字体 + danger 左边条

### 3.4 思考区块（M2 用）

- 折叠态：一行"已思考 N 秒"（thinking 色图标 + 次要文字）
- 展开态：文字颜色 `--w-color-text-2`，字号 13px，左侧 2px thinking 色边条，与正文明确区分

### 3.5 输入区（Composer）

- 容器：单一悬浮卡片（surface 背景 + 1px border，圆角 `--w-radius-lg`），聚焦时 border 变 primary + 柔光环；空态整体居中悬浮（带 `--w-shadow-pop`），会话态停靠消息流底部；**输入框背景透明**（`--n-color*` 全部设为 transparent），不在卡片内再叠一层灰底
- 卡片结构：上部为多行输入框（Enter 发送 / Shift+Enter 换行，`/` 触发技能浮层）；下部为底栏
- 底栏（左→右）：「+」快捷菜单 → 权限模式芯片 → 模型选择 → 发送/停止（primary 圆形 ↑，生成中为 danger 方形 ■）
- **「+」菜单只放「发起动作」**：目标（设定目标并持续推进）、对比模式（多模型并行回答）。轨迹、产物属查看面板，不放此处——放对话页页头右侧图标按钮（无 Run 时轨迹禁用）
- **权限模式芯片**：以权限级别为主语言（对齐成熟桌面 Agent），三级——始终询问（计划模式：仅自动读取并输出计划）/ 必要时询问（标准：高危操作、提问和计划仍会询问）/ 完全自动（自动：所有操作直接完成，计划模式的计划仍会审阅）；芯片显示当前级别名
- 模式菜单结构：`权限` 分区（三级，当前项打勾）+ `专用模式` 分区（极简/创造/编排等非权限语义的 workflow 预设）；选择级别即切换到对应内置预设（plan/standard/auto）
- 斜杠命令弹层：输入 `/` 触发，锚定输入框顶部展开，列表项含图标 + 名称 + 描述（与 ComposerMenu 同款行结构）

### 3.6 代码块

- 背景 `--w-color-surface-2`，圆角 sm，等宽字体 12.5px
- 头部条：语言名（次要色 12px）+ 复制按钮（hover 显示）
- 行内 code：surface-2 底色 + 2px 圆角 + 0.9em 字号

### 3.7 侧栏

- 会话列表项：圆角 sm，hover surface-2，选中 primary-soft 底 + primary 左边条
- 置顶会话带图钉图标；时间显示相对时间（"5 分钟前"）
- 底部设置入口固定在侧栏下方

### 3.8 通知与空态

- 系统通知沿用 OS 样式；应用内反馈用 Naive UI `message`（成功/失败）与 `dialog`（破坏性操作二次确认）
- 空态统一插画位 + 一句话引导 + 主按钮（如"配置你的第一个模型"）

### 3.9 文件树面板（FileTreePanel）

- 形态：右侧抽屉（`placement="right"`，宽 560），左侧目录树（约 36%）+ 右侧只读文本预览
- 目录优先 + 名称不区分大小写排序；按需展开并缓存；顶部提供刷新
- 文件预览等宽字体，超 2000 行截断并显示「加载更多」（offset 按已返回行数累加）
- 二进制文件不预览，错误在对应 pane 内展示；路径统一显示 workspace 相对路径
- 入口在 ChatView 页头（文件夹图标），与轨迹/产物图标按钮并列；所有颜色/间距/圆角引用 `--w-*` 令牌

## 4. 与 Naive UI 的集成

```ts
// frontend/src/theme/index.ts
const themeOverrides: GlobalThemeOverrides = {
  common: {
    primaryColor:        '#E07A3F',
    primaryColorHover:   '#C96532',
    borderRadius:        '6px',
    fontSize:            '13px',
    bodyColor:           'var(--w-color-bg)',
    cardColor:           'var(--w-color-surface)',
    textColorBase:       'var(--w-color-text)',
    borderColor:         'var(--w-color-border)',
    fontFamily:          'var(--w-font-family)',
    fontFamilyMono:      'var(--w-font-mono)',
  },
  Button: { heightMedium: '32px' },
  Input:  { heightMedium: '32px' },
}
```

- 所有 `--w-*` 令牌定义在 `frontend/src/theme/tokens.css`，组件样式一律引用令牌
- 组件库只覆盖基础令牌；walle 自有组件（消息/工具卡片/审批层）的语义色（thinking/agent 等）不进 Naive UI 配置，只走 CSS 变量
- UnoCSS 配置 `theme.colors` 映射同名令牌，模板里可用 `bg-surface text-text-2` 等工具类

## 5. M1 范围说明

M1 需要落地的部分：**全部设计令牌（第 2 章）、消息气泡、输入区、代码块、侧栏、暗色切换、Naive UI 集成（第 4 章）**。

工具卡片/审批弹层/思考区块（3.2–3.4）M1 不实现，但样式约定现在冻结，M2 开发时不再讨论视觉方案。
