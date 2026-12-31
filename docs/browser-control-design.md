# 受管浏览器设计（WebView2 主链路）

> 2026-12-30 · Windows 正式浏览器已切换到 WebView2。旧 Edge/Chrome + CDP + `SetParent` 链路已移除；`internal/browser/webview2poc` 包名保留为历史路径，但当前承载正式 WebView2 原生核心。
>
> 关联：[WebView2 验证记录](webview2-poc.md)、[桌面运行时](desktop-runtime-resources-design.md)、[工程契约](../.rule/engineering-contract.md)、[包结构](../.rule/package-structure.md)。

## 1. 当前范围

- Windows 使用 WebView2 Runtime 在 Walle 右侧工作区提供真实网页表面。
- 所有标签共享一个 `ICoreWebView2Environment`，每个标签持有独立 `ICoreWebView2Controller`。
- 支持新建、激活、关闭、导航、刷新和返回。
- 真实网页底部提供 25%–500% 的网页内容比例调整，默认 100%，每次调整 10 个百分点；比例按标签保存并在导航后恢复。底部左侧展示“正在加载页面 / 正在准备网页 / 网页已就绪 / 页面显示异常”等动态页面状态，右侧保留比例调整。
- 聊天 HTTP/HTTPS 链接默认进入右侧浏览器；OAuth、SAML 和设备授权链接使用系统浏览器。
- 不提供页面正文、DOM、截图、快照或阅读视图，也不保留相应降级入口。
- 页面内容不落库、不进入日志、轨迹、事件总线或模型上下文。
- 不注册 Agent 工具，不加入完全访问，不提供远程或 CLI 浏览器控制入口。
- macOS、Linux 当前不提供内嵌网页；受管浏览器不可用时回退系统浏览器。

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

`BrowserSnapshotDTO` 只包含状态、标签摘要、当前标签 ID 和单调递增修订号，不携带页面正文、DOM 或截图。标签摘要包含当前 `zoomFactor`；`0` 表示原生比例暂时无法确认，前端显示未知并禁用调整。

## 4. 生命周期与标签页

- 启动时创建一个共享 Environment，并可预创建一个空白 Controller。
- `OpenTab` 优先消费启动时预创建的空白页，否则创建新 Controller。
- 单个运行时最多保留 12 个受管标签；弹窗也走同一配额。
- 关闭标签会移除事件、关闭 Controller、释放 COM 引用并隐藏原生子窗口；不池化已关闭页面。
- 关闭当前标签后按创建顺序选择相邻标签。
- `Stop` 关闭全部 Controller、释放 Environment，并清理由运行时创建的临时 profile。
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
- 不再使用 Edge/Chrome 进程、远程调试端口、窗口发现或 `SetParent` 停靠。
- 原生表面的创建、几何更新、显隐和销毁必须通过 Wails UI 调度器执行，确保 HWND 与 WebView2 Controller 处于同一线程；状态锁不得跨越 UI 调度等待。
- 启动、挂载和标签切换时同时控制原生表面与 WebView2 子窗口，避免只显示一侧造成空白或残影。
- 前端显隐请求串行结算；后续隐藏或显示不会被在途挂载丢弃。
- 主窗口移动、缩放、最大化和还原后重新计算表面几何。
- 工作区最大化、还原或窗口尺寸变化引起的几何同步必须继续排队结算，不能因 `surfaceBusy` 为真而丢弃；否则原生网页会保留旧位置或旧尺寸。
- `WorkspacePanel` 将最大化状态显式传给 `BrowserPanel`，状态切换后在 DOM 布局完成后主动重新读取表面矩形并挂载；窗口 resize 与 `ResizeObserver` 作为补充，不承担唯一同步入口。

## 7. 安全边界

- 导航只接受 `http`、`https` 和内部创建的 `about:blank`。
- 拒绝 `javascript:`、`file:`、`data:`、`chrome:`、用户信息、控制字符和超长地址。
- `NavigationStarting` 使用 SDK 对应的 vtable 槽位，并以 BOOL 值 ABI 设置 `Cancel`。
- `NewWindowRequested` 标记为已处理，并在受管配额内打开新标签。
- 权限请求默认拒绝；关闭 DevTools、WebMessage、HostObject 和默认脚本对话框。
- 不注入 Wails JavaScript 绑定，不开放远程调试端口。
- 页面内容不进入应用日志、诊断轨迹、事件总线或模型上下文。
- 授权链接在聊天点击、地址栏导航和页面 URL 变化时统一转系统浏览器，并做去重。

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

真机验收仍需覆盖：真实滚轮、IME 组合输入、多显示器/不同 DPI、下拉菜单在原生表面隐藏/恢复时的最终视觉、下载/文件选择策略和长时间资源回收。

## 10. 历史阶段

| 阶段 | 状态 |
|---|---|
| B0 Edge/CDP 生命周期 | 已退役 |
| B1 侧边栏智能阅读 | 已退役，快照/正文入口与读取链路移除 |
| B1.5a `SetParent` 原生停靠 | 已退役 |
| B1.5b 聊天链接右侧打开 | 保留并迁移到 WebView2 |
| WebView2 POC | 已验证并转正式主链路 |
| B2+ 元素定位与自动操作 | 未实现，需独立审批与安全设计 |

## 11. 已知限制

- 仅 Windows 提供内嵌 WebView2；其他平台使用系统浏览器。
- 下载、文件选择、权限弹窗和复杂登录流程尚未形成完整产品策略。
- 当前是用户驱动的受管浏览器，不执行 Agent 自动点击、填表或跨站业务操作。
- 交叉编译和模拟测试不能替代真实 Windows 视觉、IME、DPI 与资源回收验收。
