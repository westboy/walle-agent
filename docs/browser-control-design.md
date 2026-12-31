# 浏览器总体设计：WebView2 用户浏览、开发预览与自主验收

> 2026-12-31 · **已实现的是用户浏览；开发预览和自主验收是待评审设计。** §1–§11 记录正式浏览器与历史边界，§12–§14 描述目标和实施顺序。本文不授予新权限，也不表示 S0 已通过。
>
> Windows 正式浏览器已切换到 WebView2。旧 Edge/Chrome + 外部 CDP + `SetParent` 链路已移除；`internal/browser/webview2poc` 包名保留为历史路径，但当前承载正式 WebView2 原生核心。
>
> 关联：[WebView2 验证记录](webview2-poc.md)、[工作区设计](workspace-design.md)、[桌面运行时](desktop-runtime-resources-design.md)、[工程契约](../.rule/engineering-contract.md)、[包结构](../.rule/package-structure.md)。

| 想解决的问题 | 阅读入口 | 状态 |
|---|---|---|
| 如何打开网页，今天能做什么？ | 本文 §1–§11 | Windows 正式链路，有待真机复验项 |
| 从哪个工作包开工，如何盲测，什么条件下能接入工作区？ | [静态网页预览与自主验收 · 详细开发方案](browser-preview-validation-development-plan.md) | v0.4 评审稿：S0-A 至 G、两轮盲测与 S1–S6 交接条件 |
| 写完 `demo/index.html`，如何连同样式和脚本一起预览？ | [工作区静态网页预览](browser-static-preview-design.md) | S0 验证技术，S1 接入界面 |
| Walle 如何点击、输入和观测，又不碰用户的标签？ | [浏览器受控自动化](browser-automation-design.md) | 仅拟用于隔离验收实例 |
| 什么才算改对了？失败后如何修复、复测、提交证据？ | [前端自主验收](frontend-self-validation-design.md) | 含 S0 故障样本和 S6 完成条件 |
| 如何区别页面正确、侧栏空白、设计变更和意外回归？ | [前端视觉回归](frontend-visual-regression-design.md) | 本地确定性检查优先，模型辅助另评审 |

## 1. 当前范围

- Windows 使用 WebView2 Runtime 在 Walle 右侧工作区提供真实网页表面。
- 所有标签共享一个 `ICoreWebView2Environment`，每个标签持有独立 `ICoreWebView2Controller`。
- 支持新建、激活、关闭、导航、刷新和返回。
- 真实网页底部提供 25%–500% 的网页内容比例调整，默认 100%，每次调整 10 个百分点；比例按标签保存并在导航后恢复。底部左侧展示“正在加载页面 / 正在准备网页 / 网页已就绪 / 页面显示异常”等动态页面状态，右侧保留比例调整。
- [聊天外链](../frontend/src/composables/chatWebLinks.ts)中的 HTTP/HTTPS 链接默认进入右侧浏览器；识别出的 OAuth、SAML 和设备授权链接使用系统浏览器。
- 正式界面和 `BrowserService` 不提供正文、DOM、页面截图、阅读视图或自动交互入口。标签标题和 URL 属于桌面导航摘要，不等于网页正文。
- 不将正文、DOM、截图写入业务库、日志、轨迹、事件总线或模型上下文。WebView2 自身的浏览数据与业务证据是两件事。
- 不注册 Agent 工具，不加入完全访问，不提供远程或 CLI 浏览器控制入口。
- macOS、Linux 当前不提供内嵌网页；受管浏览器不可用时普通网页链接回退系统浏览器。

### 现在如何预览 HTML

| 输入 | 当前路径 | 边界 |
|---|---|---|
| 已启动的本地 HTTP 服务或 HTTPS 页面 | 在右侧网页地址栏输入实际地址，例如 `http://127.0.0.1:5173/` | Walle 不自动启动服务或编译 Vue/React |
| 工作区 `.html` 文件 | [文件面板](../frontend/src/components/FileTreePanel.vue)只读源码 | 地址栏不接受 `file://`，文件树不执行脚本 |
| 已保存的 HTML 产物 | [产物面板](../frontend/src/components/ArtifactsPanel.vue)使用 `sandbox="allow-scripts"` 的 `srcdoc` iframe | 不提供工作区资源映射，也不是独立验收实例 |

例如在本仓库根目录运行 `pnpm --dir frontend dev`，打开终端给出的实际地址可检查前端界面；这不能验证 Wails 绑定、原生表面或桌面窗口层级。

## 2. 架构

```text
frontend/src/components/MarkdownContent.vue
  → frontend/src/composables/chatWebLinks.ts
      ├── frontend/src/stores/workspace.ts（顶层工作区标签）
      └── frontend/src/stores/browser.ts（串行操作、URL 复用、显隐队列）
          → BrowserService（Wails 生成绑定）
          → internal/services.BrowserService
              ├── internal/browser.Manager
              │     ├── URL / Profile / DTO 投影
              │     ├── 标签页与导航生命周期
              │     └── internal/browser/webview2poc.Host
              │           ├── 共享 Environment
              │           ├── 每标签 Controller
              │           ├── 安全导航与权限事件
              │           └── 资源测量与关闭回收
              └── internal/app.browserSurfaceController
                    └── Walle 自有原生表面窗口
```

- `internal/browser` 管理受管浏览器状态、标签页、URL 白名单和安全导航，不依赖 `services`、`agent`、模型或存储业务。
- `internal/browser/webview2poc` 只持有 WebView2 COM 对象和原生页面控制能力，不接触 Wails Service 或窗口停靠。
- `internal/app` 创建原生表面、换算客户端/屏幕坐标、绑定主窗口事件并负责停机回收。
- `internal/services.BrowserService` 只做生命周期准入、DTO 转换和脱敏诊断。
- 前端只通过 `frontend/src/api/index.ts` 访问生成绑定。

## 3. 服务契约

`BrowserService` 暴露：

- `GetStatus() -> BrowserStatusDTO`
- `Start() -> BrowserStatusDTO`
- `Stop() -> BrowserStatusDTO`
- `GetWorkspace() -> BrowserSnapshotDTO`
- `AttachSurface(rect) -> BrowserSurfaceDTO`
- `SetSurfaceVisible(visible) -> BrowserSurfaceDTO`
- `OpenTab(rawURL) -> BrowserSnapshotDTO`
- `ActivateTab(tabID) -> BrowserSnapshotDTO`
- `CloseTab(tabID) -> BrowserSnapshotDTO`
- `Navigate(tabID, rawURL) -> BrowserSnapshotDTO`
- `Reload(tabID) -> BrowserSnapshotDTO`
- `GoBack(tabID) -> BrowserSnapshotDTO`
- `SetZoomFactor(tabID, zoomFactor) -> BrowserSnapshotDTO`

[`BrowserSnapshotDTO`](../internal/services/browser_service.go) 是**状态快照，不是页面截图**。它只包含状态、标签摘要、当前标签 ID 和单调递增修订号，不携带正文、DOM 或像素。标签摘要包含当前 `zoomFactor`；`0` 表示原生比例暂时无法确认，前端显示未知并禁用调整。

[Windows Host](../internal/browser/webview2poc/host_windows.go) 仍保留 `NavigateToString`、`Eval` 和隔离检查等底层方法，[原生测试](../internal/browser/webview2poc/host_windows_integration_test.go)会用固定脚本检查测试页。它们不在 [Manager 的运行时接口](../internal/browser/manager.go)或正式 Wails 服务中。向活动标签直接传脚本既不是静态站点加载方案，也不是验收 API。

## 4. 生命周期与标签页

- 启动时创建一个共享 Environment，并可预创建一个空白 Controller。
- `OpenTab` 优先消费启动时预创建的空白页，否则创建新 Controller。
- 单个运行时最多保留 12 个受管标签；弹窗也走同一配额。
- 关闭标签会移除事件、关闭 Controller、释放 COM 引用并隐藏原生子窗口；不池化已关闭页面。
- 关闭当前标签后按创建顺序选择相邻标签。
- `Stop` 关闭全部 Controller 并释放 Environment。常规浏览使用[应用装配](../internal/app/app.go)提供的[持久 profile](../internal/browser/profile.go)（数据目录下的 `browser/profile`）；只清理 Host 自建且持有的临时 profile，不删除常规浏览数据。
- 主窗口移动或尺寸变化时，表面几何与 Controller bounds 异步刷新，避免 UI 线程自等待死锁。

## 5. 网页比例

- 比例通过 `ICoreWebView2Controller.GetZoomFactor/PutZoomFactor` 设置和回读，不使用 CSS 变换，也不改变原生表面几何或 DPI 栅格化比例。
- 允许范围为 25%–500%，默认 100%； Manager 与原生核心都校验有限数值和范围。
- 比例是标签状态的一部分：切换标签互不影响，导航完成后按该标签的比例重新应用并回读实际值。
- 写入后回读失败时发布校准后的快照；无法确认实际比例时投影 `zoomFactor=0`，前端显示“—”并禁用控件，不把旧缓存当作真实值。
- 用户调整失败时前端静默回查一次浏览器状态，确保原生已写入但确认失败时不会继续显示旧比例。
- 空白标签不显示比例条；原生表面未挂载或不支持时控件不可用。

## 6. 原生表面

- Windows 使用 Walle 自有无边框原生表面作为 WebView2 Controller 的父窗口。
- 不再启动独立 Edge/Chrome 浏览器或依赖远程调试端口、窗口发现和 `SetParent` 停靠；WebView2 Runtime 自身仍会使用子进程。
- 原生表面的创建、几何更新、显隐和销毁必须通过 Wails UI 调度器执行，确保 HWND 与 WebView2 Controller 处于同一线程；状态锁不得跨越 UI 调度等待。
- 启动、挂载和标签切换时同时控制原生表面与 WebView2 子窗口，避免只显示一侧造成空白或残影。
- 前端显隐请求串行结算；后续隐藏或显示不会被在途挂载丢弃。
- 主窗口移动、缩放、最大化和还原后重新计算表面几何。
- 工作区最大化、还原或窗口尺寸变化引起的几何同步必须继续排队结算，不能因 `surfaceBusy` 为真而丢弃；否则原生网页会保留旧位置或旧尺寸。
- `WorkspacePanel` 将最大化状态显式传给 `BrowserPanel`，状态切换后在 DOM 布局完成后主动重新读取表面矩形并挂载；窗口 resize 与 `ResizeObserver` 作为补充，不承担唯一同步入口。

## 7. 安全边界

- [Manager 地址规范化](../internal/browser/url.go)支持 HTTP/HTTPS 和空白页，未写协议的地址按 HTTPS 处理；校验用户信息、控制字符、地址长度等，不提供 `file:`、`javascript:`、`data:` 或 `chrome:` 导航能力。
- 原生 `NavigationStarting` 对非内部可信导航按[协议与主机规则](../internal/browser/webview2poc/helpers.go)检查，以 BOOL 值 ABI 设置 `Cancel`。这是导航限制，不是拦截网页所有子资源的离线策略。
- `NewWindowRequested` 标记为已处理，并在受管配额内打开新标签。
- 权限请求默认拒绝；关闭 DevTools、WebMessage、HostObject、默认上下文菜单和默认脚本对话框。
- 不注入 Wails JavaScript 绑定，不开放远程调试端口。
- `browser:changed` 传递标签状态摘要（含标题和 URL），不是内容采集通道。正文、DOM 和截图不进入应用日志、诊断轨迹、事件总线或模型上下文。
- 识别出的授权链接在聊天点击、地址栏导航和页面 URL 变化时转系统浏览器，并做去重；不承诺识别所有登录流程。

## 8. 前端交互

- 每个受管网页投影为右侧工作区顶层标签，不再保留面板内第二层标签栏。
- “新建网页”使用占位标签；待处理期间不被既有快照替换，真实标签返回后按结果替换。
- `about:blank` 标签显示 Walle 自己的 DOM 新标签页，不挂载或显示原生 WebView2，避免空白文档默认底色显示为黑屏；用户输入网址后才挂载真实网页。
- 标签切换先完成原生激活，再提交工作区选中状态；失败时保留原页面。
- 文档级 URL 复用忽略 hash，但 hash 不同会对命中标签执行完整导航。
- 不再提供页面快照、正文阅读、复制引用或降级预览；原生表面不可用时只显示重试和系统浏览器出口，非 Windows 直接使用系统浏览器。
- 原生表面显隐由统一展示状态控制：只有当前标签是真实网页且没有浮层遮挡时才显示。工作区「+」菜单、浏览器更多菜单和页头项目菜单通过带引用计数的遮挡标识隐藏原生表面，最后一个浮层关闭后才恢复；恢复前再次核对当前标签，避免迟到请求重新显示旧页面。
- 浮层显隐与表面挂载共用串行队列；挂载后的可见性修正在队列内直接结算，不能在同一队列内等待自身。快速开关浮层时，后续显示请求必须排在在途隐藏请求之后。

## 9. 验证

自动化覆盖：

- URL 白名单、危险协议拒绝、标签上限与生命周期；
- WebView2 COM vtable 契约、BOOL 参数 ABI、真实 Windows 启动/导航/关闭；
- 原生表面显隐、几何更新、关闭回收和真实屏幕像素采样；
- Service DTO、生命周期准入、错误脱敏和页面内容隔离；
- 前端标签投影、占位替换、激活顺序、迟到回包、显隐队列和 OAuth 回退；
- 快照、正文阅读、页面缓存与 `ReadPage` 绑定已移除，原生表面失败只保留重试/系统浏览器出口；
- 空白标签默认页不挂载原生表面、网页专属操作禁用、浮层引用计数与快速开关竞态；
- 网页比例默认值、范围校验、按标签保持、导航后恢复、失败回查与未知状态禁用；
- 底部动态页面状态与比例控件分离，加载、准备、就绪和异常状态可访问 announce；
- 工作区「+」、浏览器更多和页头项目菜单的遮挡接线与卸载清理；
- 最大化/还原等尺寸变化在原生表面忙时仍补做几何同步，不丢失最后一次布局。

不能仅凭窗口句柄存在、页面可读取或 `NavigationCompleted` 推断用户已看到网页。

以下是现有的**可选测试入口**，不是本次运行结果。Windows 桌面环境在仓库根目录单独启用相应变量，并用 `-v -count=1` 检查实际执行与跳过状态：

| 环境变量 | 命令 | 证据边界 |
|---|---|---|
| `WALLE_WEBVIEW2_POC_INTEGRATION=1` | `go test -v -count=1 ./internal/browser/webview2poc -run TestWindowsRealWebView2` | 原生测试宿主、内置页面和测试 HTTP 服务；脚本赋值不证明真实 IME |
| `WALLE_BROWSER_WAILS_INTEGRATION=1` | `go test -v -count=1 ./internal/app -run TestWindowsWailsBrowserSurfaceIntegration` | [Wails 宿主测试](../internal/app/browser_surface_windows_integration_test.go)使用测试 HTML、屏幕采样和显隐断言，不是完整 Vue 工作区或业务流程验收 |

真机验收仍需覆盖：真实滚轮、IME 组合输入、多显示器/不同 DPI、下拉菜单在原生表面隐藏/恢复时的最终视觉、下载/文件选择策略和长时间资源回收。

## 10. 历史阶段

| 阶段 | 状态 |
|---|---|
| B0 Edge/CDP 生命周期 | 已退役 |
| B1 侧边栏智能阅读 | 已退役，快照/正文入口与读取链路移除 |
| B1.5a `SetParent` 原生停靠 | 已退役 |
| B1.5b 聊天链接右侧打开 | 保留并迁移到 WebView2 |
| WebView2 POC | 运行时与原生表面转为正式主链路；P14 不作为正式浏览器能力，未验项仍见历史记录 |
| B2+ 元素定位与自动操作 | 未实现，通用网页控制另行评审，不属于下文的隔离验收 |

## 11. 已知限制

- 仅 Windows 提供内嵌 WebView2；其他平台使用系统浏览器。
- 下载、文件选择、权限弹窗和复杂登录流程尚未形成完整产品策略。
- 当前是用户驱动的受管浏览器，不执行 Agent 自动点击、填表或跨站业务操作。
- 交叉编译和模拟测试不能替代真实 Windows 视觉、IME、DPI 与资源回收验收。

## 12. 目标架构：统一网页运行时，隔离三种权限（提案）

统一的是 WebView2 封装和调度方式，不是运行实例。用户打开的网页、正在预览的项目、Walle 测试的副本**不共享登录态、实例句柄或操作权**。不能把当前活动标签切换成验收模式。

```text
聊天链接 / 地址栏 ──→ 普通浏览实例 ──────────────────────→ 右侧网页标签

主工作区 HTML ──→ 根身份与资源授权 ──→ 站点版本
                                     ├─ 用户选择预览 ──→ 独立预览实例 ──→ 右侧预览标签
                                     └─ 任务授权验收 ──→ 隔离测试副本 ──→ 本地断言与证据
```

两条站点路径可独立启动。Walle 不必等用户打开预览才能验收，用户打开预览也不意味着允许自动操作。

| 维度 | 用户浏览（现状） | 开发预览（拟议） | 自主验收（拟议） |
|---|---|---|---|
| 入口 | 聊天链接、地址栏 | 主工作区 HTML 文件上的「预览网页」 | 已授权任务的冻结验收项 |
| 页面和网络 | HTTP/HTTPS、内部空白页 | 独立内部来源，仅批准的静态资源 | 同一站点版本、不同来源、合成测试数据 |
| 文件权限 | 不提供工作区文件桥 | 限站点资源清单，只读 | 限本次输入版本，只读；修复另走写工具 |
| 会话 | 受管浏览自己的持久 profile | 每个预览会话独立临时 profile | 每个执行实例独立临时 profile；用例间重置 |
| 交互 | 用户 | 用户；不允许 Agent 接管 | 仅执行器派发有范围的测试动作，不抢系统焦点 |
| 页面观测 | 桌面标签摘要 | 用户看页面，展示受限资源提示 | 本机计算断言，只输出受控指标和结论 |
| 无法运行 | 普通网页可交系统浏览器 | 保留源码，说明不可预览 | 标明未执行或结果未知，不降级为用户标签 |

预览与验收都不允许外网、回环服务、任意 `file://`、宿主绑定或真实业务写入。常规浏览的 OAuth 跳转、系统浏览器回退和弹窗转标签策略也不适用于这两种模式。这里的现场隔离不同于[桌面动作与人工接管](desktop-runtime-resources-design.md)或[已启动服务的 Playwright 技能规划](skills-builtin-adaptation-plan.md)。

### 职责与生命周期

- `app` 负责装配、窗口、UI 线程和停机。普通浏览沿用现状；预览按需创建、复用右侧单层标签与遮挡协调；验收独占测试表面，不投影为普通网页标签。只共享实现，不让普通 `GetWorkspace`、地址栏、URL 去重或 `browser:changed` 暴露新实例。
- 工作区授权由 `workspace.Resolver` 核实，受限资源读取与 WebView2 通过窄接口协作。`browser` 与 `browser/webview2poc` 不注册 Agent 工具、不调用模型、不直接写库、不记录页面内容，不负责 Wails 窗口停靠。若后续需要工具，走现有 `tools` 守卫体系，不能将 Service 当成工具调用。
- 每次启动先建立所有者、用途、根身份、资源版本与代次，再创建独立 Environment/Controller。隐藏不是撤权；关闭、根失效、取消或停机时先拒绝新请求和迟到回调，收尾在途操作，再解除订阅并回收本实例的 Controller、表面和临时目录。失败可追踪，不影响用户标签。
- 首轮只并行验证一个可见预览与一个按需验收实例，多尺寸串行，不常驻后台浏览器池。对照「仅普通浏览 → 加预览 → 加验收 → 释放」：同机、同版本、同页面尺寸，记录冷/热启动至可交互、整组进程数、工作集与私有内存、空闲 10 秒 CPU、关闭后 3 秒及稳定后残留。先测增量再定配额，不套用历史 POC 数值。

## 13. 实施路线与退出条件（均未实施）

| 阶段 | 交付目标 | 进入下一步所需证据 |
|---|---|---|
| S0 | 同时验证静态资源响应与自主验收最小原型；只用受控样本，无正式入口 | 正常样本通过，逐一检出[故障样本](frontend-self-validation-design.md)，修复后复测；跨会话、出网、撤权、真实宿主显示与回收有证据 |
| S1 | HTML 文件入口、顶层预览、刷新、返回源码与手动复验 | 新鲜资源可见；切换、关闭、遮挡、异常和不支持平台不越权、不残留 |
| S2 | 从需求生成并冻结验收计划与基线 | 能区分允许变化、必须不变、必验与建议；不能事后删项或降标准 |
| S3 | 受控交互、多视口、运行时及布局检查 | 每项有真实后置断言；无输出、结果错误和工具失败可区分 |
| S4 | 限次修复、关联回归 | 原故障、同类组件、关联页面及全部必验项在最终版本复测；无进展时停止 |
| S5 | 扩展视觉差异和设计稿对照 | 能区分预期变化、误报和不可比；未授权不向模型发送页面内容 |
| S6 | 持久验收证据与任务完成联动 | 服务端拒绝缺失、失效或不通过的必验凭据，重启可回查，终态复核有效 |

S0 从第一天就验证可见性和失败判定，S5 不是首次做像素检查。S6 前也不能把未验证项报为通过；S6 增加的是系统强制核验，不是首度要求如实汇报。

## 14. 实施前需评审的边界

1. 以[包职责](../.rule/package-structure.md)和[工程契约](../.rule/engineering-contract.md)为准。实施前先评审新增的站点读取、隔离执行器和证据归属。若需扩展包职责、工具权限、内容留存或完成条件，先提出对应 `.rule` 修订与索引更新；本文不放宽现有禁令。
2. S0 验证目标 Runtime 的资源拦截、离线隔离、输入与渲染能力。任一安全边界不能证明时，仅保留合成样本实验，不能对任意工作区 HTML 上线。不能以开放端口、目录映射、外部 Edge 或用户登录态补足。
3. 后续涉及接口时遵循工程契约 §5–§7：只追加迁移、经 repo 存取；事件经 `internal/events` 与 `eventbus`，绑定重新生成，由 `frontend/src/api/index.ts` 导出。新能力独立停用，先撤销会话并完成收尾，再撤入口，保留既有业务证据和用户浏览数据。
