# 受管浏览器控制设计（B0 / B1 已实现，B2+ 规划）

> 2026-12-30 · B0 验证生命周期与 CDP 链路，B1 增加侧边栏只读网页视图、标签页导航、正文提取与来源引用。B1 不等于交互式浏览器自动化。
> 关联：[桌面运行时](desktop-runtime-resources-design.md) §4.2、§6.7、[工程契约](../.rule/engineering-contract.md)、[包结构](../.rule/package-structure.md)。

## 1. 当前范围

### 1.1 B0：生命周期基础设施

- 在固定安装位置发现 Microsoft Edge、Google Chrome 或 Chromium；不扫描磁盘，也不从 `PATH` 补找。
- 使用 walle 数据目录下的独立配置目录启动浏览器，不复用用户现有浏览器配置。
- 仅允许连接 `127.0.0.1`、`localhost` 或 `::1` 上的浏览器级 WebSocket 端点。
- 完成 `Browser.getVersion` CDP 握手，确认进程与协议连接均可用。
- 提供状态查询、启动和停止入口；停止时优先 `Browser.close`，超时后回收整个进程树。
- Windows 使用 Job Object，Unix 使用独立进程组。

### 1.2 B1：侧边栏智能阅读

- 右侧工作区新增“浏览器”标签，对话页头与空态提供统一入口。
- 通过 CDP Target 管理受管浏览器标签页：新建、激活、关闭、导航、刷新和返回。
- 侧边栏展示地址栏、加载状态、安全错误、页面可视区域快照与正文阅读视图。
- 正文读取优先提取 `article`、`main` 或 `[role="main"]`，最多返回 60,000 个字符。
- 页面快照通过 `Page.captureScreenshot` 生成，仅在当前桌面界面内存中展示。
- 阅读视图保留页面标题与来源 URL，可复制 `[标题](URL)` 引用。
- 浏览器摘要变更是由应用层桥接的 `browser:changed` 事件；前端按修订号回查并过滤迟到快照。

B1 明确不做：

- 不注册 Agent 工具，不加入完全访问白名单，不参与模型规划或工具审批。
- 不在侧边栏嵌入可交互 iframe，也不执行页面点击、输入、表单提交或下载。
- 不读取 Cookie、本地存储、密码、扩展数据或用户现有浏览器资料。
- 不持久化页面正文或截图；正文与截图不进入日志、轨迹、事件总线或模型上下文。标签页标题和 URL 只用于当前桌面界面状态同步，不写入日志、轨迹或模型上下文。
- 不接管用户已经打开的 Edge/Chrome 窗口。

## 2. 架构与包职责

```text
frontend/src/api/index.ts
  → BrowserService（Wails 生成绑定）
  → internal/services.BrowserService
  → internal/browser.Manager
      ├── managedProcess（stderr 端点解析、进程组/Job Object）
      ├── websocketCDP（Browser / Target / Page / Runtime 域）
      ├── 标签页会话与导航历史
      └── 正文提取与页面快照
```

- `internal/browser` 管理受管浏览器、CDP Target、只读导航和页面读取，不依赖 `services`、`agent`、模型或存储业务。
- `internal/services.BrowserService` 只做应用生命周期准入、DTO 转换和脱敏诊断记录。
- `internal/app` 集中创建管理器、注册 Service、桥接 `browser:changed`，并在停机时等待浏览器回收。
- 前端只通过 `frontend/src/api/index.ts` 访问生成绑定，不手写 Wails 协议。
- 页面正文与截图只存在于当前 Wails 调用响应和前端内存；`browser:changed` 只包含状态、标签页摘要和修订号。

## 3. 服务契约

`BrowserService` 暴露以下方法：

- `GetStatus() -> BrowserStatusDTO`
- `Start() -> BrowserStatusDTO`
- `Stop() -> BrowserStatusDTO`
- `GetWorkspace() -> BrowserSnapshotDTO`
- `OpenTab(rawURL) -> BrowserSnapshotDTO`
- `ActivateTab(tabID) -> BrowserSnapshotDTO`
- `CloseTab(tabID) -> BrowserSnapshotDTO`
- `Navigate(tabID, rawURL) -> BrowserSnapshotDTO`
- `Reload(tabID) -> BrowserSnapshotDTO`
- `GoBack(tabID) -> BrowserSnapshotDTO`
- `ReadPage(tabID) -> BrowserPageDTO`

`BrowserSnapshotDTO` 包含浏览器状态、标签页摘要、当前标签页 ID 和单调递增修订号。`BrowserTabDTO` 只包含 ID、标题、URL、加载状态、是否可返回、安全错误和更新时间；不包含 CDP session、调试端点或宿主路径。

`BrowserPageDTO` 包含标签页 ID、标题、来源 URL、正文、截断标记、JPEG Data URL 快照和读取时间。该 DTO 不落库，也不进入任何诊断轨迹。

所有 Service 方法均经过应用生命周期准入；进入 stopping 后拒绝新操作。未知底层错误统一返回固定中文兜底，原始根因只进入脱敏本机诊断。

## 4. 标签页与导航

- `OpenTab` 在浏览器未运行时复用 B0 启动链路，然后调用 `Target.createTarget`。
- 每个页面 Target 按需附着为扁平 CDP session，并启用 `Page` 与 `Runtime` 域。
- `Workspace` 会调用 `Target.getTargets` 对齐真实 Target 列表，清理已关闭标签页并恢复当前标签。
- 导航仅接受 `http`、`https` 和内部创建的 `about:blank`；省略协议时补全为 `https`。
- 拒绝 `javascript:`、`file:`、`data:`、`chrome:`、带用户信息的 URL、控制字符和超长地址。
- 导航后等待 `document.readyState === 'complete'`，再读取标题、当前 URL 和导航历史。
- 返回操作使用 `Page.getNavigationHistory` 与 `Page.navigateToHistoryEntry`，不拼接前端历史。
- 受管浏览器最多保留 12 个标签页，防止侧边栏会话无限累积 Target。

## 5. 页面读取与快照

正文提取在页面内执行只读 JavaScript：

1. 优先选择 `article`、`main` 或 `[role="main"]`，否则回退到 `body`。
2. 克隆节点并移除脚本、样式、表单、导航、页脚、隐藏节点等非正文内容。
3. 规范化换行并截断到 60,000 个字符。
4. 返回标题、当前 URL、正文和截断标记。

快照使用当前可视区域生成 JPEG，不捕获视口之外的长图。快照失败只降级为“暂无页面快照”，不影响正文阅读；日志仅记录错误类型，不记录 URL、正文或 CDP 原始参数。

侧边栏是只读视图。用户需要点击、登录或填写表单时，应在受管浏览器窗口内操作；面板通过状态回查同步标题、URL 和加载状态。

## 6. 安全边界

- B1 仅由桌面用户通过侧边栏触发，不暴露模型工具、插件、PTC、远程或 CLI 执行入口。
- 不从环境变量或模型参数接受任意可执行文件路径。
- 独立配置目录位于 walle 数据目录；目录存在符号链接或不是目录时拒绝启动。
- 调试端点只接受回环地址，防止连接到外部主机。
- 页面内容不进入应用日志、诊断轨迹、事件总线或模型上下文。
- `browser:changed` 事件只承载界面刷新所需的安全摘要，不承载正文和截图。
- 前端不把快照或正文渲染为 HTML，避免页面脚本在 walle 主窗口执行。

## 7. 错误与诊断

在 B0 错误分类基础上新增：

- `ErrNotRunning`：当前没有运行中的受管浏览器会话；
- `ErrTabNotFound`：标签页不存在或已关闭；
- `ErrTabOperationFailed`：Target 创建、附着、激活或关闭失败；
- `ErrInvalidURL`：地址不符合只读导航白名单；
- `ErrNavigationFailed`：导航、刷新、返回或加载失败；
- `ErrPageReadFailed`：页面元信息、正文或快照读取失败；
- `ErrTabLimit`：标签页数量达到上限。

`browser.Error` 不实现 `Unwrap`，避免底层取消或 CDP 错误穿透成其他业务分类；原始根因通过 `DiagnosticCause()` 交给本机诊断遍历器。

## 8. 验证

自动化覆盖：

- URL 白名单、协议补全和危险地址拒绝；
- CDP session 调用、Target 标签页生命周期、导航历史与页面读取；
- 标签页同步、修订事件、迟到快照过滤和页面内容隔离；
- Service DTO 投影、生命周期停机关闭和未知错误脱敏；
- 前端浏览器 store、面板组件、工作区标签入口和对话页头集成。

2026-12-30 本机后端真实浏览器冒烟通过：自动发现 Microsoft Edge `Edg/159.0.4402.72`，启动、CDP 握手、打开本地测试页、读取标题与正文、生成 JPEG 快照、关闭标签页和停止均通过。

本轮完整验证结果：

- `go build ./...`、`go vet ./...`、`go test ./...` 全部通过；
- `pnpm --dir frontend build` 通过；
- `pnpm --dir frontend test` 通过，Vitest 988 项、Node 23 项；
- `scripts/build.sh` 的 Windows amd64、macOS amd64/arm64、Linux amd64 四目标构建通过；
- `gofmt -l` 与 `git diff --check` 无格式错误。

Windows 原生侧边栏视觉与交互验收仍需在目标窗口环境执行；当前前端结论来自组件测试、集成源码断言和生产构建，不替代真机视觉验收。

## 9. 后续阶段

| 阶段 | 目标 | 前置条件 |
|---|---|---|
| B2 可控导航 | 元素定位、高亮、单次审批、人工接管、结果核验 | 先解决现有审批复用与“一次只批准一个动作”的差距 |
| B3 交互操作 | 搜索、表单、多标签页、跨站操作 | 逐项评审登录态、下载、粘贴、未知结果与恢复 |
| 后续 | 接管用户现有浏览器、复杂业务技能 | 独立专项设计，不复用 B0 的进程管理假设 |

## 10. 已知限制

- 自定义安装位置的 Edge/Chrome 暂时无法发现；后续可由用户显式配置，但不得退回到任意 `PATH` 搜索。
- 侧边栏页面快照是静态 JPEG，不是可交互网页；交互仍需在受管浏览器窗口完成。
- 正文提取面向 HTML 页面，PDF、图片型内容和强动态页面可能只能取得快照或部分文本。
- 真实浏览器冒烟依赖测试机安装受支持的浏览器；交叉编译和模拟 CDP 测试不能替代真机结论。
