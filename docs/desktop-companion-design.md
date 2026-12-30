# 桌面卡通伙伴（小瓦）设计

> 文档版本：v1.4（2026-12-29）
> 状态：P0/P1/P2/P3 已实施；Windows 真机验收待执行
> 规则依据：[项目宪章](../.rule/project-charter.md)、[工程契约](../.rule/engineering-contract.md)、[包结构](../.rule/package-structure.md)
> 关联设计：[桌面系统托盘](system-tray-design.md)、[桌面原生运行时与辅助资源集成](desktop-runtime-resources-design.md)、[执行概览统一设计](execution-overview-design.md)、[UI 视觉设计](ui-visual-design.md)、[界面文案设计](ui-copywriting.md)、[会话任务与续作](m7-work-items.md)

## 1. 摘要

给 walle 增加一个常驻桌面的卡通伙伴“小瓦”：用表情和短气泡呈现当前任务状态，点击唤起主窗口，展开可对话，并在用户疲惫、失败或长任务时给出克制的安抚。

结论：

1. **伙伴是现有会话与任务状态的桌面入口，不是第二个助手。** 不新建会话体系、模型调用链或任务状态机。
2. **默认不感知屏幕、不监听键鼠、不读剪贴板、不操作电脑。** P3 仅提供独立授权的“是否有其他应用在前台”观察；不读取窗口标题、进程名、截图、AX 树或剪贴板，不发送桌面输入，也不随伙伴默认开启。
3. **形象层与能力层分离。** 形象、状态、气泡是 UI；对话复用 `ChatService`；状态来自现有 `StreamEvent` 与持久查询。
4. **独立透明置顶窗口**，由 `internal/app` 集中创建与编排（工程契约 §7.1），不散落到 Service。
5. **不新增数据库迁移**，设置走 `ConfigService` 的 `ui.companion.*` 键。

分期：P0 窗口与形象 → P1 对话入口与快捷键 → P2 任务联动与安抚 → P3 桌面感知（独立）。

## 2. 目标与非目标

### 2.1 目标

- 用户不切回主窗口，也能知道：有没有任务在跑、卡在哪一步、是不是在等自己确认、是否失败。
- 单击伙伴即可回到主窗口的当前会话；展开输入条可以直接说下一句。
- 长任务、等待审批、失败时有一句人话，减少“盯着屏幕等”的焦虑。
- 伙伴不打断工作：可静音、可隐藏、可退出，且不常驻录屏或录音。

### 2.2 非目标

- 不做 3D、Live2D、语音唤醒、口型同步。
- 不做第二个会话、记忆或任务系统，不绕过主窗口审批。
- 不做情绪识别、心理诊断或心理治疗。
- 不默认截屏、不读剪贴板、不监听键盘。
- 不改现有任务状态机、`StreamEvent` 冻结契约与数据目录锁语义。
- 不引入新的第三方依赖；角色使用项目内 SVG/CSS 绘制。

## 3. 角色定位与边界

### 3.1 名称与来源

- 角色名：**小瓦**。主窗口、托盘、通知中仍写 `walle`。
- 形象取自 `frontend/public/walle.svg`：方形机器人头、耳机、光标方块脸。视觉延续品牌紫 `#6E56F7` 与浅紫 `#F0EDFE`，与客户端品牌视觉保持一致。

### 3.2 与其他入口的分工

| 入口 | 职责 | 不承担 |
|---|---|---|
| 主窗口 | 完整会话、计划确认、审批、工作区审阅、设置 | 常驻可见 |
| 托盘 | 应用生命周期（关闭隐藏、显式退出） | 任务状态展示 |
| 系统通知 | 异步提醒（Windows） | 持续状态 |
| 桌面伙伴 | 当前任务状态、快捷对话、安抚 | 完整会话、审批决策 |
| 任务面板 | 任务、工作项、结果证据 | 桌面常驻 |

### 3.3 三条底线

1. **不伪装真人**：不说“只有我懂你”“我会一直陪着你”，不诱导情感依赖；伙伴是产品角色，不是拟人关系。
2. **不做心理治疗**：不诊断、不评估精神状态；遇到自伤等危机表述，固定话术引导联系专业机构或急救。
3. **不暗中观察**：不截屏、不读剪贴板、不监听键鼠、不默认开麦克风摄像头。任务状态只来自会话事件与持久查询；P3 前台观察须用户按次运行显式授权，且只返回其他应用是否在前台的布尔状态。

## 4. 视觉规范

### 4.1 基础参数

| 项 | 值 |
|---|---|
| 默认角色尺寸 | 160×160 DIP |
| 窗口尺寸 | 240×280 DIP（含气泡与输入条展开区），随缩放档位调整 |
| 缩放档位 | 0.75 / 1.0 / 1.25 / 1.5 |
| 主色 | `#6E56F7`；浅紫 `#F0EDFE`；深色底 `#161617` |
| 描边 | 角色 2px 深色描边；浅色主题 1px `#DCD4FC` |
| 字体 | 沿用[UI 视觉设计](ui-visual-design.md)的系统字体与等宽字体顺序 |

### 4.2 七个状态

| 状态 | 触发（见 §6.2） | 角色表现 | 默认气泡 | 气泡停留 |
|---|---|---|---|---|
| `idle` 待机 | 无活动 | 呼吸、眨眼 | “在呢。” | 4 秒 |
| `thinking` 思考 | Run 进行中、尚无工具调用 | 歪头、天线转 | “我想一下。” | 6 秒 |
| `working` 执行 | 工具调用进行中 | 敲键盘、进度环 | “第 3 步，正在跑测试。” | 6 秒 |
| `waiting` 等你确认 | 等待审批、计划确认或验收 | 举牌、轻跳 | “有个操作等你点头。” | 不自动消失，直到处理或静音 |
| `done` 完成 | 任务完成或本轮结束 | 举手、打勾 | “搞定，结果在这。” | 8 秒后回 `idle` |
| `error` 出错 | Run 失败、待核验 | 耷拉、问号 | “这次没成，原因在这。” | 8 秒 |
| `resting` 休息 | 用户选休息 | 趴下、Zzz | “先歇会儿，进度我存着。” | 不自动消失 |

`waiting` 与 `resting` 是持续显示的状态；其余气泡按 §6.4 节流。

### 4.3 动效与性能

- 可见时动画帧率上限 30fps；窗口隐藏或最小化时停止动画循环（前端 `visibilitychange` + 应用层隐藏事件）。
- 尊重 `prefers-reduced-motion`：减少动态时只保留状态色与静态表情，不做位移和循环动画。
- 角色素材使用内联 SVG + CSS 关键帧；不在桌面伙伴中使用粒子或复杂特效，避免常驻耗电。
- 空闲 60 秒后降到低帧率（≤ 5fps）呼吸；有新事件时恢复。

## 5. 交互设计

### 5.1 悬浮层组成

```text
┌─────────────────────┐
│  （气泡）在呢。      │   ← 气泡：最多 1 条，可点击关闭
│                     │
│        ╭───╮        │
│        │小瓦│       │   ← 角色：拖拽移动、单击打开主窗口
│        ╰───╯        │
│   [对话] [打开] [更多] │   ← 悬停时出现的三个按钮
└─────────────────────┘
```

- 悬停显示三个按钮：**对话**（展开输入条）、**打开**（唤起主窗口）、**更多**（菜单）。
- 右键菜单：打开 walle、对话、静音/取消静音、休息/唤醒、设置、隐藏小瓦。
- P3 已授权时，在气泡与角色之间显示一行固定观察状态；只说明“其他应用不在前台”或“其他应用在前台”，不展示窗口身份或内容。
- 拖拽：按住角色移动，松开后保存位置；移动时显示半透明边界提示，不吸附到屏幕边缘以外的区域。
  - 角色使用 Wails 原生拖拽区域；应用层监听 `WindowDidMove`，防抖后读取 `GetScreen()` 与 `RelativePosition()`，统一按 DIP 夹取并写回 `ui.companion.position`。

### 5.2 点击与快捷键

- **单击角色**：显示主窗口并定位到当前会话；不新建会话。
- **悬停 → 对话**：展开迷你输入条（单行，最多 3 行自适应），回车发送，Esc 收起。
- **全局快捷键**：默认 `Ctrl+Shift+Space`，呼出/收起伙伴输入条；可在设置中关闭或修改，`off` 表示关闭。
  - 注册失败（被占用）时给出提示，不静默失败，也不自动改键。
  - 快捷键只在应用运行时生效；退出应用时必须注销。
- **托盘菜单**（P1 扩展）：新增“显示/隐藏小瓦”。修改托盘菜单需同步更新[桌面系统托盘设计](system-tray-design.md)。

### 5.3 对话

- 输入条复用当前会话：调用 `ChatService.SendMessageWithApproval`，模型与预设取当前会话的 `modelRef` / `presetId`，审批档位取当前会话设置。
- 发送前检查 `ChatService.IsGenerating(conversationID)`；正在执行时禁用发送并显示“正在执行”。
- 没有当前会话时，先走与主窗口一致的创建逻辑（`ChatService.CreateConversation`），不另建空会话规则。
- 伙伴只显示**最近一条**用户输入和状态摘要，不渲染完整消息流；完整内容在主窗口。
- 需要审批、确认计划或查看变更时，伙伴只提示“等你确认”，点击打开主窗口对应位置；**决策只能在主窗口完成**。
- 伙伴窗口不显示 API Key、文件路径、工具原始参数和模型输出正文。

### 5.4 安抚

触发条件（满足其一，且非静音）：

- 任务运行超过 5 分钟仍未结束；
- 同一任务连续两次失败或进入 `needs_review`；
- 用户在对话里明确表达疲惫、烦躁、焦虑（仅基于用户输入文本，不做情绪识别）；
- 等待审批超过 2 分钟。

话术规则：

- 每条不超过 24 个汉字，陈述事实 + 给一个下一步，不说教。
- 同一类安抚 30 分钟内最多一次；总气泡频率见 §6.4。
- 不诊断、不承诺“一定成功”；失败时给原因与可选动作，不空泛鼓励。
- 危机表述（自伤、轻生等）：固定话术，建议立即联系当地急救或专业心理危机干预机构，不展开安慰式对话，不提供方法细节。
- 话术表放在 `frontend/src/components/companion/copy.ts`，集中维护，便于审校。

示例：

| 场景 | 话术 |
|---|---|
| 长任务 | “还在跑，我盯着，你先忙别的。” |
| 等待审批 | “有个操作等你确认，不急。” |
| 失败 | “这次没成，原因在这，要不要我看日志？” |
| 用户说累 | “先歇会儿，任务进度我存着。” |

### 5.5 安静与免打扰

- **静音**：只保留状态色与角标，不弹气泡；设置持久化。
- **休息**：角色进入 `resting`，停止气泡与安抚；任务事件仍更新持久快照。休息只由用户显式唤醒，不被后台活动自动退出。
- **安静时段**：用户可设置每日开始与结束时间（`HH:MM`），支持跨午夜；空值表示关闭。时段内只保留角色状态，不显示气泡或安抚。
- **全屏/专注**：P2 不检测前台应用或系统专注状态，避免新增桌面权限；后续与只读 CUA 能力同期评估。
- 伙伴可完全隐藏，只留托盘入口。

### 5.6 位置与多显示器

- 默认位置：主屏工作区右下角，距边 24 DIP。
- 位置保存：`{ screenId, x, y }`（DIP，相对该屏幕工作区左上角）。
- 启动时按 `screenId` 恢复；屏幕不存在时回退主屏右下角并夹取到工作区内。
- DPI 变化、分辨率变化、任务栏位置变化时重新夹取，不允许完全移出可视区域。
- 拖拽与位置写入由应用层执行，前端只上报目标坐标。

## 6. 状态模型

### 6.1 状态与优先级

优先级：`waiting` > `error` > `working` > `thinking` > `done` > `idle`；`resting` 仅由用户动作进入，后台任务事件只更新快照，不自动退出休息，也不改变静音偏好。

### 6.2 来源映射

状态不新增持久字段，全部从现有事实派生：

| 事实来源 | 条件 | 伙伴状态 |
|---|---|---|
| 会话任务状态 `waiting_approval` | 当前会话存在该状态任务 | `waiting` |
| 会话任务状态 `awaiting_plan` / `awaiting_acceptance` | 当前会话 | `waiting` |
| `interrupt` 事件 | 携带待审批工具调用 | `waiting` |
| 会话任务状态 `needs_review` | 当前会话 | `error` |
| `error` 事件 | 当前会话当前 Run | `error` |
| `tool_call` / `tool_result` 事件 | Run 执行中 | `working` |
| `thinking` / `delta` / `model_retry` 事件 | Run 执行中 | `thinking` |
| 会话任务状态 `completed`，或 `done` 事件 | 当前会话 | `done` |
| 无活动任务 | — | `idle` |

数据来源与事件契约：

- 复用 `StreamEvent` 的 `conversation_task_changed`、`plan_changed`、`work_items_changed`、`interrupt`、`tool_call`、`tool_result`、`thinking`、`delta`、`error`、`done`，**不新增事件类型**；若后续确需新增，只按工程契约 §6.1 兼容新增并更新[契约索引](../.rule/contract-index.md)。
- 事件只用于触发刷新；最终状态以 `CompanionService.GetSnapshot()` 的持久查询为准（事件可丢失或乱序）。
- `GetSnapshot` 返回：状态、会话 ID、任务 ID、Run ID、任务标题（已截断）、当前步骤文案、是否等待确认、是否需要复核、修订号、更新时间、开始时间、等待起始时间、失败分类与连续失败次数。不返回消息正文或工具原始参数。
- 当前步骤只展示通用进度文案（如“正在处理第 2/5 项”），不渲染工作项正文、文件路径或工具参数。
- `working` / `thinking` 的细分由最近一次活动事件提示，但只有持久查询仍显示活动任务时才允许覆盖；重启或事件丢失时默认回退为 `thinking`。

### 6.3 派生与恢复

- 主窗口在切换会话时调用 `CompanionService.SetActiveConversation(conversationID)`；应用层通过 `companion:refresh-snapshot` 通知伙伴窗口，伙伴只订阅该会话的事件。
- 伙伴窗口显示时调用 `GetSnapshot()` 对账；隐藏期间丢失的事件在再次显示时补齐。应用层通过 `companion:visibility` 通知前端停止或恢复定时对账。
- 设置变化通过 `companion:settings-changed` 同步到伙伴窗口，避免主窗口修改静音、休息或安静时段后伙伴仍使用旧值。
- 快照按 `conversationId + 任务修订` 隔离迟到响应，旧修订不得覆盖新状态。
- 不把伙伴状态写入数据库；`resting` 与静音属于用户偏好，写入设置键。

### 6.4 气泡节流

| 规则 | 值 |
|---|---|
| 同屏气泡数 | 1 |
| 同类气泡最短间隔 | 30 秒 |
| 气泡最短展示 | 3 秒 |
| `done` 后回 `idle` | 8 秒 |
| 静音时 | 不显示气泡，仅状态色 |

## 7. 技术架构

### 7.1 窗口

| 参数 | 值 | 说明 |
|---|---|---|
| Name | `companion` | 窗口唯一标识 |
| URL | `/#/companion` | hash 路由新增独立路由 |
| Width × Height | 240 × 280（按缩放档位调整） | 仅覆盖角色与气泡，不铺满 |
| Frameless | true | 无系统边框 |
| AlwaysOnTop | true | 置顶显示，不主动抢焦点 |
| BackgroundType | `BackgroundTypeTransparent` | Windows 通过 WebView2 DirectComposition 宿主实现真正透明 |
| Windows.HiddenOnTaskbar | true | 伙伴不进入任务栏或 Alt+Tab，仅保留托盘入口 |
| Windows.WebView2CompositionHosting | true | 使用 DirectComposition 承载 WebView2，避免不透明矩形 |
| Windows.NonClientRegionSupport | true | 保留角色区域的原生拖拽命中 |
| Windows.DisableFramelessWindowDecorations | true | 不绘制原生圆角底板与阴影，背景保持全透明 |
| DisableResize | true | 固定尺寸 |
| Hidden | true | 启动不显示，按设置显示 |
| DefaultContextMenuDisabled | true | 使用自定义菜单 |
| IgnoreMouseEvents | false | 保持可点击；透明区域命中问题见 §11 |
| DevToolsEnabled | 生产关闭 | 与主窗口一致 |

> 以上能力均已在 Wails v3.1.0 的 `application.WebviewWindowOptions` 中确认存在。Windows 透明窗口必须同时启用 `WebView2CompositionHosting`，否则 WebView2 仍会绘制不透明底色；伙伴作为工具窗口不进入任务栏，透明区域命中与 DPI 表现仍需真机验证（见 §11）。

### 7.2 应用层编排

- 新增 `internal/app/companion_window.go`：创建窗口、恢复位置、绑定显隐、注册全局快捷键、扩展托盘菜单。
- 由 `internal/app/app.go` 在创建主窗口后调用，遵循工程契约 §7.1「窗口、托盘、菜单由应用层集中编排」。
- 生命周期：
  1. 启动：创建隐藏窗口 → 读取设置 → 决定是否显示 → 恢复位置。
  2. 显示/隐藏：托盘、快捷键、设置页、伙伴自身操作统一走控制器。
  3. 退出：随 Wails 应用退出销毁；全局快捷键在停机时注销。
  4. 主窗口关闭到托盘时，伙伴行为不变（不随主窗口隐藏）。
- P3 前台观察由应用层同步窗口可见性：显示且已授权时开始 1 秒轮询，手动隐藏时暂停并保留本次运行授权，关闭伙伴或应用退出时撤回授权并停止探针。
- 全局快捷键使用 `app.GlobalShortcut.Register`；在伙伴 WebView 的 `WindowRuntimeReady` 后注册，以便操作系统级占用错误能同步返回。
- 注册失败时通过 `companion:shortcut-status` 提示且保留用户按键；停机时显式 `Unregister`，不自动改键。

### 7.3 Service 契约

新增 `internal/services/companion_service.go`（`CompanionService`），在 `internal/app` 的 `a.services` 中注册。窗口操作通过应用层注入的回调完成，Service 不持有窗口对象。

| 方法 | 作用 | 备注 |
|---|---|---|
| `GetSettings() CompanionSettingsDTO` | 读取伙伴设置 | 含启用、静音、位置、缩放、快捷键、休息 |
| `SaveSettings(settings CompanionSettingsDTO) error` | 保存设置 | 参数校验后写设置键并应用窗口能力 |
| `SetActiveConversationContext(conversationID, approvalMode string) error` | 主窗口上报当前会话与审批覆盖 | 仅内存；避免伙伴发送静默放宽权限 |
| `IsGenerating() (bool, error)` | 查询当前会话执行状态 | 输入条据此禁用发送 |
| `SendMessage(content string) (*CompanionSendResultDTO, error)` | 从伙伴发送消息 | 复用 `ChatService`；无当前会话时用 `FirstModelRef` 创建/复用空会话 |
| `ShowMainWindow(conversationID string) error` | 唤起主窗口并定位会话 | 调应用层回调 |
| `OpenSettings() error` | 唤起主窗口并打开伙伴设置 | 调应用层回调 |
| `GetShortcutError() (string, error)` | 读取最近一次快捷键注册错误 | 纯运行时状态，不持久化 |
| `HideCompanion() error` | 隐藏伙伴 | 调应用层回调 |
| `GetSnapshot() CompanionSnapshotDTO` | 当前状态快照 | P2 接入；只读持久查询，不含正文 |
| `GetDesktopObservation() (CompanionDesktopObservationDTO, error)` | 读取前台观察状态 | P3；可见且已授权时执行一次轻量只读探针 |
| `SetDesktopObservationAuthorized(authorized bool) (CompanionDesktopObservationDTO, error)` | 开启或撤回本次运行授权 | 仅进程内存；不支持的平台拒绝授权 |

> P0/P1/P2 已实现设置、会话上下文、执行查询、发送、主窗口/设置导航、快捷键状态、显隐与 `GetSnapshot`。拖拽不暴露前端坐标协议，由应用层 `WindowDidMove` → `GetScreen` / `RelativePosition` → `SaveSettings` 完成。P3 的 `ConfigureCompanionDesktop`、`SetCompanionDesktopVisible`、`RevokeDesktopObservation` 仅由应用层调用，不生成前端绑定。

约束：

- 方法只做参数校验、转调与 DTO 转换；状态映射属于展示层，不在 Service 写状态机（工程契约 §7.1）。
- 新增绑定后必须执行 `wails3 generate bindings`，前端只经 `frontend/src/api/index.ts` 调用（工程契约 §6.2、§3.3）。
- 所有错误遵循工程契约 §4.2：带 `code` 与中文 `message`，不把 SQL、堆栈返回前端。

### 7.4 前端结构

```text
frontend/src/
├── App.vue                       # 按窗口路由分流 MainApp / CompanionView
├── MainApp.vue                   # 原主窗口外壳与会话状态初始化
├── views/CompanionView.vue          # 伙伴窗口根视图
├── components/companion/
│   ├── CompanionCharacter.vue       # 角色与状态动画
│   ├── CompanionBubble.vue          # 气泡与关闭
│   ├── CompanionInput.vue           # 迷你输入条
│   └── copy.ts                      # 状态气泡与安抚话术表
├── stores/companion.ts              # 状态派生、节流、设置
└── router/index.ts                  # 新增 /companion 路由（独立于 MainLayout）
```

- 组件命名遵循工程契约 §3.3（PascalCase、`useXxxStore`）。
- `CompanionView` 不加载主窗口 store 的完整数据，只订阅 `chat:event` 并调用 `CompanionService`。
- 复用现有主题变量与字体栈，不引入新的样式体系。

### 7.5 事件流

- 现有桥接 `app.Event.Emit("chat:event", ev)` 会广播到所有窗口，伙伴窗口直接订阅即可，无需新通道。
- 伙伴窗口订阅 `chat:event`，按 `conversationId` 过滤，并由 `conversation_task_changed`、`plan_changed`、`work_items_changed`、`interrupt`、工具与模型事件防抖触发 `GetSnapshot()` 对账。
- `companion:visibility`、`companion:settings-changed` 与 `companion:refresh-snapshot` 是应用层到伙伴窗口的 UI 通知，不属于 `StreamEvent` 业务契约。
- 不新增 `StreamEvent` 类型；不使用前端 `Events.Emit` 反向控制（现有代码未使用该通道，保持一致）。
- 单击“打开 walle”时，应用层通过 `eventbus` 的 `companion:open-main` 主题把会话 ID 广播到主窗口；该主题只承载 UI 定位指令，不进入任务状态契约或模型执行链。
- `companion:conversation-changed` 用于伙伴新建会话后同步主窗口导航；`companion:open-settings` 用于打开主窗口的伙伴设置页。
- `companion:toggle-input` 与 `companion:shortcut-status` 只发送到伙伴窗口，分别控制输入条和显示快捷键注册结果。
- `companion:desktop-observation-changed` 经 `eventbus` 桥接所有窗口，只携带 `CompanionDesktopObservationDTO` 的授权、运行状态与固定文案，用于设置页和伙伴窗口同步 P3 观察状态。

### 7.6 设置键

| 键 | 类型 | 默认 |
|---|---|---|
| `ui.companion.enabled` | bool | `false`（P0 默认关闭，设置中开启） |
| `ui.companion.muted` | bool | `false` |
| `ui.companion.position` | JSON `{screenId,x,y}` | 空（主屏右下角） |
| `ui.companion.scale` | number | `1` |
| `ui.companion.shortcut` | string | `Ctrl+Shift+Space`；`off` 表示关闭 |
| `ui.companion.resting` | bool | `false` |
| `ui.companion.quietStart` | string `HH:MM` | 空（关闭） |
| `ui.companion.quietEnd` | string `HH:MM` | 空（关闭） |

不新增迁移；沿用 `ConfigService.GetSetting/SetSetting` 的 `ui.*` 约定。P3 前台观察授权不写入设置键或数据库，进程重启后必须重新授权。

### 7.7 平台差异

- Windows：优先实现与验收（透明窗口、置顶、多显示器 DPI）；伙伴启用 WebView2 DirectComposition 宿主并隐藏任务栏入口，托盘菜单保持可用；P3 使用 `GetForegroundWindow` 与 `GetWindowThreadProcessId` 比较前台窗口进程身份。
- macOS：透明窗口与置顶可用；全局快捷键需验证；托盘模板图标已存在。P3 明确返回不支持，不访问桌面信息。
- Linux：透明窗口依赖合成器；无合成器时降级为不透明圆角面板。P3 明确返回不支持，不访问桌面信息。
- 任一平台不支持透明时，降级为不透明圆角小窗，不阻塞功能。

### 7.8 与跨平台 CUA 协作（提案，未实施）

[电脑使用专项设计](computer-use-design.md)中的“看一看 / 教教我 / 帮我做”是桌面普通会话的能力，不是对伙伴 P3 探针的扩权。Windows、macOS、Linux 共用同一交互；是否能选窗、标注或操作由 CUA 按当前目标判断，与 `otherAppActive`、伙伴是否开启无关。

- 小瓦可以引导用户到主窗口选窗、展示固定状态和请求停止；选窗不等于授权，批准与恢复控制只在主窗口完成。普通拖拽仍只移动角色。
- 高亮由独立覆盖层绘制；不支持可靠定位时在主窗口标注预览或给文字步骤。伙伴不接收截图、控件树、原始标题、输入内容或 helper 句柄，不自行执行工具。
- 关闭参与本次交互的伙伴时收回本次 CUA 控制权；主窗口和独立急停入口不依赖伙伴。伙伴 P3 的授权、隐藏暂停和非 Windows 降级行为保持不变。

## 8. 安全与隐私

- 伙伴窗口不新增任何系统权限；不截屏、不读剪贴板、不监听输入。
- 不把气泡文本、任务标题、会话内容写入应用日志或诊断轨迹（工程契约 §4.3、§10）。
- 伙伴不能审批、不能确认计划、不能执行工具；所有副作用仍在主窗口经 `ExecuteGuarded` 与审批链。
- 子智能体、后台任务、定时任务、远程入口（飞书等）不得控制伙伴窗口或伪造伙伴状态。
- 完全访问模式不自动开放任何伙伴相关的桌面感知能力。
- P3 授权只存在当前进程内存中，不持久化、不跨会话共享；隐藏伙伴暂停探针，关闭伙伴或退出应用立即撤回。
- P3 只返回“其他应用是否在前台”的布尔值。Windows 探针仅在内存中比较进程 ID，不读取或保存窗口标题、进程名、截图、AX 树、剪贴板内容，也不调用键鼠输入 API。
- 角色素材与话术表随应用分发，不加载远程资源、不请求网络。

## 9. 分阶段实施

### P0：窗口与形象（最小可见）

1. `CompanionService` + 应用层窗口编排 + `/#/companion` 路由。
2. 透明置顶无边框窗口技术验证（Windows）：透明、点击命中、多显示器、DPI 150%、隐藏时无动画。
3. 角色 SVG 与七个静态状态；`idle` / `resting` 两个状态可用。
4. 单击唤起主窗口；托盘菜单新增“显示/隐藏小瓦”。
5. 设置页新增“桌面伙伴”开关与缩放档位。

验收：窗口可见且不抢焦点；关闭主窗口后伙伴仍在；隐藏后无动画帧；设置重启回读。

#### P0 实施记录（2026-12-28）

- `internal/app/companion_window.go`：创建隐藏的透明置顶无边框窗口，按设置显示/隐藏，恢复屏幕位置并按缩放档位调整尺寸；Windows 启用 WebView2 DirectComposition 宿主并隐藏任务栏入口，Linux 使用不透明背景降级。
- `internal/services/companion_service.go`：实现 `GetSettings`、`SaveSettings`、`SetActiveConversation`、`ShowMainWindow`、`HideCompanion`；设置继续走 `ConfigService` 的 `ui.companion.*` 键。
- `frontend/src/App.vue`：按路由拆分主窗口与伙伴窗口，伙伴窗口不会初始化主窗口 store、标题栏、设置、审批和通知组件。
- `frontend/src/views/CompanionView.vue`：静态小瓦与气泡，单击调用 `ShowMainWindow` 回到当前对话；P0 不包含循环动画。
- 设置页新增“桌面伙伴”分类，提供启用开关与 75% / 100% / 125% / 150% 四档缩放。
- 托盘菜单新增“显示/隐藏小瓦”；未启用时可从托盘直接开启。
- 已补充 Service 设置校验/回调测试、窗口显隐与定位测试、前端伙伴 Store 测试，并重新生成 Wails 绑定。

P0 暂缓项：`GetSnapshot`、`SendMessage`、全局快捷键、拖拽、对话输入与任务状态联动按 P1/P2 实施。Windows 透明区域鼠标命中、DPI 150%、多屏与隐藏后 CPU 表现仍需原生 EXE 真机验收，编译和单元测试不替代该结论。

### P1：对话入口与快捷键

1. 悬停按钮与迷你输入条；复用当前会话发送。
2. 全局快捷键呼出/收起；冲突提示。
3. 拖拽与位置记忆；多显示器恢复。
4. 静音与右键菜单。

验收：输入条发送进入同一会话；执行中禁用发送；快捷键冲突不改键；位置重启恢复。

#### P1 实施记录（2026-12-28）

- `CompanionView` 增加悬停操作、迷你输入条与右键菜单；输入条支持 Enter 发送、Shift+Enter 换行、Esc 收起和中文输入法组合态保护。
- `CompanionService.SendMessage` 复用当前会话的模型、预设与主窗口上报的审批覆盖；无当前会话时复用 `App.FirstModelRef` 与 `ChatService.CreateConversation`，不另建会话规则。
- `IsGenerating` 与 `chat:event` 终态刷新控制发送按钮，避免主窗口与伙伴重复提交。
- 全局快捷键在伙伴 `WindowRuntimeReady` 后注册；冲突通过 `companion:shortcut-status` 和 `GetShortcutError` 提示，保留用户按键，停机时显式注销。
- 角色使用原生拖拽区域；应用层监听 `WindowDidMove`，防抖后按屏幕 ID 与 DIP 相对坐标持久化，启动和缩放时继续夹取到工作区。
- 设置页新增静音、休息与快捷键编辑；`off` 关闭快捷键。右键菜单支持打开、对话、静音、休息、设置和隐藏。
- 已补充 Service 发送/审批/默认模型测试、快捷键冲突/注销/拖拽落盘测试、前端伙伴 Store 测试，并重新生成 Wails 绑定。

P1 真机待验收：Windows 全局快捷键实际占用提示、角色原生拖拽与单击区分、DPI 150%/多屏位置恢复、输入法下 Enter 发送、隐藏后 CPU/内存。代码与单元测试通过不代表这些原生行为已经验证。

### P2：任务联动与安抚

1. 状态派生与 `GetSnapshot` 对账；七状态全部生效。
2. 气泡节流、`done` 回落、`waiting` 持续显示。
3. 安抚触发与话术表；危机固定话术。
4. 休息模式与安静时段。

验收：长任务状态推进可见；等待审批持续提示且点击回到主窗口；连续失败只安抚一次；静音后无气泡。

#### P2 实施记录（2026-12-28）

- `ChatService.GetCompanionSnapshot` 从会话任务、工作项与 Run 的持久记录投影安全摘要；`CompanionService.GetSnapshot` 只补充经持久状态校验的活动类型，不建立第二套任务状态机。
- 七个状态全部接入；`waiting` 持续显示，`done` 8 秒后回落 `idle`，`needs_review` 与失败 Run 投影为 `error`。
- 气泡支持关闭、3 秒最短展示、30 秒同类间隔与 30 分钟同类安抚冷却；长任务、等待超时、连续失败/待复核和用户疲惫输入触发克制安抚，危机输入使用固定求助话术。
- 静音、休息与每日安静时段抑制气泡；安静时段支持跨午夜，默认关闭。全屏/专注检测明确推迟，不新增桌面权限。
- 应用层在窗口显隐、设置变化和当前会话变化时通知伙伴前端；隐藏后停止定时对账，再次显示时重新读取持久快照。
- 已补充快照映射、SQLite 持久查询、等待审批/失败/完成、迟到响应、气泡节流、安抚去重与安静时段测试，并重新生成 Wails 绑定。

P2 真机待验收：长任务与等待审批的真实事件节奏、失败安抚只出现一次、静音/休息/安静时段行为、隐藏后定时器与 CPU 表现。代码与单元测试通过不代表这些原生行为已经验证。

### P3：桌面感知（独立，不随伙伴默认开启）

目标：在不读取桌面内容、不操作电脑的前提下，让伙伴与设置页知道“当前是否有其他应用在前台”。这是一项独立授权的只读能力，不接入 CUA 的点击、输入、截图或内容理解链路。

边界与契约：

- 仅 Windows 提供探针；macOS/Linux 返回 `unsupported`，不访问桌面信息。
- Windows 使用 `GetForegroundWindow` 获取前台窗口，再用 `GetWindowThreadProcessId` 比较进程 ID；进程 ID 只在内存中使用，不读取进程名、窗口标题或内容。
- `CompanionDesktopObservationDTO` 只包含 `supported`、`authorized`、`observing`、`otherAppActive`、固定 `state`/`message` 与状态变化时间。
- 状态固定为 `unsupported` / `unauthorized` / `paused` / `observing` / `unavailable`；只有 `observing` 时 `otherAppActive` 才有意义。
- 授权仅本次运行有效，不写入 `ui.companion.*`、数据库或日志；重启后必须重新授权。
- 伙伴可见且已授权时每 1 秒观察一次；手动隐藏只暂停并保留授权，关闭伙伴或退出应用撤回授权并停止探针。
- 不读取截图、AX 树、剪贴板或窗口正文，不监听键鼠，不发送任何桌面输入，不改变现有七个伙伴状态。

#### P3 实施记录（2026-12-29）

- 新增 `internal/services/companion_desktop.go` 与平台探针：管理进程内授权、可见性、轮询、降级和固定状态文案；Windows 只比较前台窗口进程 ID，非 Windows 明确返回不支持。
- `CompanionService` 新增 `GetDesktopObservation` 与 `SetDesktopObservationAuthorized`；应用层通过 `ConfigureCompanionDesktop`、`SetCompanionDesktopVisible`、`RevokeDesktopObservation` 注入探针并同步窗口生命周期。
- `internal/app/companion_window.go` 在显示时开始观察、手动隐藏时暂停、关闭伙伴或退出时撤回；状态经 `companion:desktop-observation-changed` 同步到设置页与伙伴窗口。
- 设置页新增“前台状态观察”开关与隐私说明；伙伴窗口只显示固定观察状态，不展示任何窗口内容。
- 已补充服务授权/隐藏暂停/撤回/故障降级/重启不恢复测试、窗口生命周期测试、前端 Store 与界面契约测试，并重新生成 Wails 绑定。

P3 真机待验收：Windows 前台应用切换时 `otherAppActive` 是否及时变化，隐藏后探针是否完全停止，关闭伙伴或退出后授权是否撤回，以及非 Windows 打包的不支持降级。代码与单元测试通过不代表这些原生行为已经验证。

#### 拟人动效增强（2026-12-29）

- `CompanionCharacter` 使用内联 SVG 分组与 CSS 关键帧增加待机呼吸、眨眼、视线游移、左右转头与探头、悬停好奇歪头、思考歪头与思绪点、执行点头、等待轻跳、完成角标弹跳和休息 Zzz 浮动。
- 小瓦为正面视角。保持原始无描边履带和每侧两条圆头短纹；仅执行时两侧纹路同步向下滚动，每 1.2 秒移动一排（SVG 坐标间距 11），上下边缘淡入淡出。不增加轮毂、横移或旋转。
- 动画只改变 `transform` 与 `opacity`，不参与伙伴窗口布局；消息气泡仍保持覆盖层，不会把机器人顶离原位。
- 悬停轻抬与按下回弹提供操作反馈；`prefers-reduced-motion` 下关闭循环动画和位移反馈。
- 应用层通知伙伴隐藏后，角色动画统一暂停；实际帧率、CPU/内存与 Windows 原生视觉表现仍需真机验收，代码与测试不替代该结论。

## 10. 验收标准

功能：

- [ ] 伙伴窗口启动、隐藏、显示、退出行为符合 §7.2。
- [ ] 伙伴背景真正透明，不显示不透明底板；Windows 任务栏与 Alt+Tab 不出现伙伴窗口，托盘入口仍可显示/隐藏。
- [ ] 七个状态与 §6.2 映射一致；事件丢失后 `GetSnapshot` 能恢复正确状态。
- [ ] 气泡符合 §6.4 节流；静音、休息不弹气泡。
- [ ] 点击伙伴打开主窗口当前会话；伙伴内不能完成审批。
- [ ] 设置项持久化并在重启后回读。
- [ ] P3 前台观察默认未授权；授权仅本次运行有效，重启后不恢复。
- [ ] P3 只返回其他应用是否在前台；隐藏暂停，关闭伙伴或退出撤回，不读取桌面内容或发送输入。

性能与视觉：

- [ ] 隐藏时动画循环停止（无持续 CPU 占用）。
- [ ] 可见时帧率不超过 30fps；`prefers-reduced-motion` 下无位移动画。
- [ ] 1440×900、1920×1080、DPI 100%/150%、双显示器下位置正确。
- [ ] 透明窗口不遮挡主窗口交互；透明区域点击命中问题有明确结论（见 §11）。

平台与质量：

- [ ] Windows 真机验收；macOS/Linux 至少完成编译与降级路径。
- [ ] `go build ./...`、`go vet ./...`、`go test ./...`、`pnpm --dir frontend build`、`pnpm --dir frontend test` 通过。
- [ ] 新增 Service 绑定已重新生成；未手改 `frontend/bindings/`。
- [ ] 无新增迁移；无新增第三方依赖。

## 11. 风险与待决策

| 风险 | 影响 | 应对 |
|---|---|---|
| 透明窗口在 Windows 的鼠标命中 | 透明区域可能拦截点击 | P0 真机验证；必要时降级为不透明圆角小窗，或按角色轮廓动态调整窗口尺寸 |
| 第二个 WebView2 窗口内存 | 常驻内存增加 | 实测内存增量；隐藏时释放动画；提供“关闭伙伴”开关 |
| 全局快捷键冲突 | 注册失败 | 返回错误并提示，不自动改键 |
| 多显示器 DPI 坐标换算 | 位置漂移 | 统一使用 DIP；屏幕移除时夹取回主屏 |
| 主窗口与伙伴同时发送 | 重复提交 | 发送前检查 `IsGenerating`，伙伴执行中禁用输入 |
| 角色形象与品牌一致性 | 视觉割裂 | 复用 `walle.svg` 与品牌色；客户端各入口共用素材 |
| 安抚话术越界 | 情感依赖或不当承诺 | 话术表审校；固定边界与危机话术 |
| 前台观察被误解为读取屏幕内容 | 隐私信任受损 | 设置页明确只读边界；只返回布尔状态；授权不持久化，隐藏暂停、退出撤回 |

待决策：

1. 伙伴默认是否开启（建议 P0 默认关闭，由用户在设置中开启）。
2. 角色是否需要在托盘图标中同步状态（建议不做，避免托盘语义膨胀）。
3. 是否允许伙伴窗口在“等待确认”时闪烁或置顶抢焦点（建议不抢焦点，只用角标与气泡）。
4. 全局快捷键默认值（`Ctrl+Shift+Space` 是否与其他应用冲突）。

## 12. 参考

- 规则：[项目宪章](../.rule/project-charter.md)、[工程契约](../.rule/engineering-contract.md)、[包结构](../.rule/package-structure.md)
- 设计：[桌面系统托盘](system-tray-design.md)、[桌面原生运行时与辅助资源集成](desktop-runtime-resources-design.md)、[执行概览统一设计](execution-overview-design.md)、[UI 视觉设计](ui-visual-design.md)、[界面文案设计](ui-copywriting.md)、[会话任务与续作](m7-work-items.md)
- 代码：`internal/app/app.go`、`internal/app/system_tray.go`、`internal/app/companion_window.go`、`internal/events/stream_event.go`、`internal/services/chat_service.go`、`internal/services/companion_service.go`、`internal/services/companion_desktop.go`、`internal/services/config_service.go`、`frontend/public/walle.svg`、`frontend/src/router/index.ts`
