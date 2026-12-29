# walle M6 · 高级与发布 —— 详细设计与任务拆解

> 2026-12-14 对照 `daee62d` 更新。Windows、macOS 和 Linux 二进制可交叉编译。自动更新、签名和发布流水线仍在规划中。第 5 节分别记录本地验证、自动化覆盖和待验收项。

## 1. 范围

### 1.1 本阶段交付

- `task_batch` 并发委派，支持在符合条件的 Git 根目录创建独立 Worktree、审阅、合并或丢弃。
- 飞书长连接接收指令，飞书和企业微信群机器人 Webhook 推送结果。
- 模型请求重试、备用模型故障转移和历史摘要压缩。
- GUI 和 CLI 共用装配，Windows 任务通知，三个操作系统共八个 GUI / CLI 二进制。

### 1.2 尚未交付的能力

`serve` 启动桌面窗口。常驻 HTTP 服务、个人微信接入、企微入站、非 Windows 系统通知和自动更新尚未提供。安装包、签名、公证和 CI 自动发布见 §3.8–3.9 的原定方案。

### 1.3 关键设计决策

**D1 并行由 `task_batch` 管理。** 常规工具调用仍顺序执行。单批最多五个独立子任务，默认并行三个，按输入顺序汇总，单项失败保留其余结果。子预设受父级工具集和权限约束，不能继续派生子任务。

**D2 Worktree 目录固定 `<workspace>/.worktrees/<task-id>`。** 分支命名 `walle/task-<task-id>`。隔离子 Run 的内置文件工具以该 checkout 为根，Shell 以该目录作为初始工作目录。任意 Shell 命令、插件和 MCP 仍由各自权限规则管理。无法创建已请求的 worktree 时，该子任务报错，调用方可以另行选择以共享工作区重试。

**D3 IM 按方向配置。** 飞书通过 SDK 建立长连接，无需提供公网回调。`help` 与 `bind` 可在绑定前使用，其他任务指令要求已绑定。飞书和企业微信群机器人 Webhook 用于推送结果。

**D4 故障转移使用 ADK 的 `ModelFailoverConfig`。** 备用链保存在 `failover.chain`。网络错误、限流、部分服务端错误和鉴权、额度错误可触发切换，实际判定见[故障转移策略](../internal/agent/failover.go)。用户取消、框架中断或已有部分输出时停止切换。

**D5 GUI 与 CLI 共享应用装配。** 根 `main.go` 是 GUI 入口。`cmd/walle` 解析 `serve`、`run` 和 `update`，GUI 与 CLI 均复用 `internal/app`。常驻部署的原方案见 §3.1。

**D6 自动更新仍为占位。** CLI 的 `update` 和 `update --check` 仅显示版本及提示，不请求 Release 服务。

**D7 系统通知按平台实现。** `internal/app` 向任务管理器注入 `notify.Show`。当前 Windows 发送系统通知，其他平台跳过。应用内任务通知独立工作。

**D8 历史摘要独立配置。** 摘要失败时保留原历史。实际请求的压缩状态和计量通过业务记录查询。

**D9 迁移已入库。** [0009_im_channels.sql](../internal/storage/migrations/0009_im_channels.sql) 定义渠道与绑定，[0010_worktrees.sql](../internal/storage/migrations/0010_worktrees.sql) 定义独立工作树记录。

**D10 事件沿用冻结契约。** `model_retry` 和 `model_failover` 区分重试与切换。子任务事件可携带工作树路径、分支和工作树 ID。具体类型见 [StreamEvent](../internal/events/stream_event.go)。

## 2. 子任务与实施状态

| 原任务 | 实现入口 | 状态 |
|---|---|---|
| T2 CLI | [cmd/walle](../cmd/walle/main.go)、[共享装配](../internal/app/app.go) | `serve` 和 `run` 已接入 |
| T3 通知 | [notify](../internal/notify/) | Windows 已接入 |
| T4、T5 子任务与隔离 | [并发派生](../internal/agent/subagent_parallel.go)、[Worktree](../internal/agent/worktree.go) | 有临时 Git 仓库与模拟模型测试，联合场景见 §5 |
| T6、T8 模型调用 | [重试](../internal/agent/model_retry.go)、[故障转移](../internal/agent/failover.go)、[压缩](../internal/agent/context_compress.go) | 已接入 |
| T7 远程控制 | [remote](../internal/remote/)、[IMService](../internal/services/remote_service.go) | 本地模拟覆盖指令和推送，真实渠道待复验 |
| T9、T10 更新与分发 | [构建脚本](../scripts/build.sh)、[分发设计](desktop-distribution-design.md)、[CI](../.github/workflows/ci.yml)、[Release](../.github/workflows/release.yml) | 支持跨平台 zip、资源清单、校验和与 GitHub Actions；安装器、签名和自动升级未完成 |
| T11 前端 | [IM 设置](../frontend/src/views/IMView.vue)、[模型偏好](../frontend/src/components/settings/SettingsBehavior.vue)、[会话设置](../frontend/src/components/settings/SettingsSession.vue) | 渠道、故障转移链和历史压缩可配置，更新区未实现 |

## 3. 详细设计

### 3.1 CLI/Headless 与装配抽取（T2）

```
go run .                                      # GUI
go run ./cmd/walle serve                       # CLI 启动 GUI
go run ./cmd/walle run --prompt "..." [--preset <id>] [--model p::m] [--workspace <目录>]
go run ./cmd/walle update [--check]             # 更新占位命令
```

- GUI 运行前先构建前端。`serve` 与 GUI 入口共用资源解析：安装包读取 `resources/frontend`，开发环境回退仓库 `frontend/dist`；`run` 经 `App.RunOnceWithWorkspace` 执行一次，流式正文写入 stdout。缺省预设为 `auto`。未指定目录时仅使用文本能力，需要新人工审批的操作会被拒绝。
- `storage.Open` 在打开 SQLite 前获取规范化数据目录的独占锁。同目录第二个 GUI 或 CLI 进程会报告占用，不能执行迁移与恢复。独立运行可另配 `WALLE_DATA_DIR`。见[数据目录执行归属](architecture-design.md#421-数据目录执行归属)。
- **历史 HTTP 常驻部署方案，待实现。** 原 `RunServer(addr, token)` 设计包含 `POST /api/tasks`、`GET /api/tasks/{id}` 和 `GET /api/events`，部署目标为本地监听与可选 Bearer 认证。现行 `serve` 用于 GUI。
- CLI 中 `main.version` 默认值为 `dev`，可在构建时用 `-ldflags "-X main.version=x.y.z"` 注入。当前脚本没有注入版本，命令行尚无独立的 `--version` 子命令。

### 3.2 系统通知（T3）

[notify.Show](../internal/notify/notify.go) 将正文截到 120 字符，Windows 实现调用 `go-toast`，发送失败由应用层记录日志。[其他平台](../internal/notify/notify_other.go)的 `Available()` 返回 false，发送函数为空实现。应用内[任务通知](../frontend/src/components/TaskNotifications.vue)可按会话与当次 Run 定位结果，不能据此推断系统通知也具备点击跳转。

### 3.3 并行子智能体 task_batch（T4）

中风险工具 `task_batch` 接收 `tasks` 与可选 `maxParallel`。每项包含 `brief`，可选 `presetId`、`worktree`。每批 1–5 项，非正并行值按默认 3 处理，最终并行数不超过 5 和实际任务数。

[批量执行](../internal/agent/subagent_parallel.go)通过信号量限制并发，用 `sync.WaitGroup` 等待各项完成。每项走 `spawnOne`，使用独立会话和 Run。返回内容优先列出可审阅的 Worktree ID，再按输入顺序给出各项摘要或失败原因。

### 3.4 Git Worktree 隔离（T5）

当前管理器绑定应用全局工作区。`SupportsWorkspace` 比较规范化后的目录标识，只有请求根与管理器根一致且支持 Git 时才能建立隔离。显式要求隔离但创建失败时，该子任务不会在共享目录执行。

- 流程为创建独立 checkout、按该目录运行子任务、回传 `Diff` 摘要。`worktree_review` 可刷新摘要。只有干净的 checkout 才返回快照，绑定该 worktree、源提交、目标分支和目标提交。`worktree_merge` 需要该快照，合并时再次核对并使用准确的源提交。
- 当前快照复核和 Git 合并分开执行，外部 Git 命令仍可在其间切换分支或移动目标引用。待将目标分支与预期旧提交作为 Git 更新的前置条件。条件不满足或无法验证时停止合并，保留 checkout 供重新审阅。
- 子任务执行期间保留 checkout。未提交、未跟踪或被 Git 忽略的本机内容均阻止合并和清理。分支冲突、目录锁定等 Git 失败保留原目录。合并和清理均使用 Git 的非强制 checkout 移除。
- worktree 并发上限为 5，超限拒绝创建。应用启动时检查超期 checkout，自动清理只处理干净且源提交已纳入当前分支的 checkout。用户可通过高风险 `worktree_discard` 工具显式丢弃其他干净 checkout。
- 状态落库（迁移 `0010`）：`worktrees(id, task_id, run_id, conv_id, path, branch, status, summary, created_at, finished_at)`，`status ∈ active/merged/discarded/failed`。
- `.worktrees/` 建议加入用户仓库 `.gitignore`（工具描述与文档提示；walle 不替用户改 `.gitignore`）。

### 3.5 多模型故障转移（T6）

- **重试原模型**。ADK 的 `ModelRetryConfig` 默认最多重试 9 次（含首次共 10 次尝试），退避从 250 毫秒开始。仅处理可重试且还没有部分输出的失败。重试记录写入消息片段后发布 `model_retry`，界面由 [ModelRetryNotice](../frontend/src/components/ModelRetryNotice.vue) 提示。
- **切换模型**。`failover.enabled` 默认开启，`failover.chain` 为空或没有可切换目标时不启用转移。转移次数由 `failover.maxRetries` 和可用链决定。按来源固定模型的执行仍受其授权约束。
- **中断边界**。主动取消、框架中断或已经返回正文、思考和工具调用中任一种时，均不从头重放。转移成功选定备用模型会发布 `model_failover`。该事件与重试提示不同，当前前端未单独渲染模型切换提示。
- **计量**。同一逻辑请求的实际派发分别保存模型、令牌用量和上下文信息。详见[会话指标](conversation-observability-design.md)。

### 3.6 IM 远程控制（T7）

[IMService](../internal/services/remote_service.go) 提供渠道增删改、启停、重置配对码、列出绑定及解绑。应用启动后由 [remote.Manager](../internal/remote/manager.go) 管理飞书长连接，退出时停止监听。

1. 飞书通过 `bind` 配对，任务指令按绑定的 `open_id` 校验。`run` 下发后台任务，`status`、`list`、`cancel` 查询和管理任务，`help` 显示帮助。每个用户最多同时执行三个 IM 任务。
2. 结果经任务通知转交给已启用的飞书或企业微信群机器人 Webhook。企业微信只支持推送。
3. 应用密钥通过 Keychain 管理。Webhook URL 可能带密钥，展示和日志应脱敏。

### 3.7 上下文压缩（T8）

[运行时](../internal/agent/context_compress.go)使用 Eino ADK 的模型前置中间件。每次工具返回后，下一次模型调用都会重新考虑系统指令、历史、当前输入、工具定义和结果。默认触发阈值为模型窗口的 80%，未知窗口采用 32,000 的 80% 作为内部阈值。可以通过 `context.maxTokens` 覆盖，已知窗口和独立输入上限仍然有效。

1. `reduction` 按工具调用 ID 精简较早的结果，保留最近一批，不另存原始工具输出到宿主文件系统。
2. 如果仍超过阈值，`summarization` 对早期文本生成摘要。默认保留最近四轮。近期消息也过长时，优先保留当前指令与续作事实。系统消息和当前工具批次不交给摘要模型。超大的摘要输入仅选取首尾，保留原始消息记录。
3. 如果最近工具结果本身仍然过大，只对模型输入副本保留首尾节选。调用 ID、原始操作回执和执行状态不变。整理不创建新 Run，也不会重新调用已执行的工具。

普通对话默认使用当前模型，可通过 `context.summarizeModel` 指定摘要模型。固定模型和 Goal 沿用当前模型实例及端点，摘要计入目标用量。仅显式设置 Goal 累计 Token 上限时才限制剩余额度。主执行同一 Run 至多尝试一次历史摘要。摘要失败但原请求仍可容纳时继续，否则保留进度并报告压缩失败。关闭 `context.compressEnabled` 或多模型对比时不自动整理；会话级完全访问使用已确认端点，不得静默改向其他摘要端点。用量与异常分类见[会话上下文处理](conversation-observability-design.md#长任务上下文处理)。

历史摘要开始时发布一次 `context_compression_status`（`status=running`），助手消息临时显示「正在整理上下文…」。该事件只提示过程，不写入消息历史、不创建 Run 或工具调用，也不代表压缩结果；工具结果节选和未触发摘要时不发布。前端在 Run 终态、取消或超时后清理提示，最终结果仍以持久用量快照和 Run 状态为准。

### 3.8 自动更新（T9）

> 以下为尚未实施的设计。仓库没有更新器或对应的设置服务。

- `internal/updater/updater.go`：`Check(ctx) (*Release, error)` 读取发布清单，`Apply(ctx, rel) error` 下载平台包并校验签名/SHA-256，在用户数据目录之外的独立暂存目录完成校验后请求安装器或更新器替换。
- 版本：构建时向 CLI 注入 `version`，平台包生成 `resources/version.json` 与 `.sha256`；开发构建或清单缺失时跳过检查。
- 触发：设置页手动“检查更新” + 启动静默检查（间隔 `update.checkIntervalHours`，缺省 24h，上次检查时间存 settings）；发现新版本通过应用内通知提示，前端弹层与 OS 通知复用现有入口。
- 替换边界：升级单位是“程序 + `resources/frontend` + `resources/bin` + `version.json`”的完整平台包，不只替换单个 EXE。Windows 由安装器或独立 updater 处理运行中文件替换；macOS 替换 `.app`；Linux 按包管理器或解压包策略处理。任何失败都保留旧版本并可回滚，用户数据目录不得参与替换。

### 3.9 三平台打包签名（T10）

[构建脚本](../scripts/build.sh) 生成 Windows amd64、Darwin amd64/arm64 和 Linux amd64 的 GUI 与 CLI 二进制，并将 GUI、`resources/frontend`、`resources/bin` 和 `version.json` 打包为平台 zip。CLI 默认不入包，`WALLE_BUNDLE_CLI=1` 时携带。以下为尚未交付的安装包与发布方案。

- 补齐 `build/{windows,darwin,linux}/Taskfile.yml`（Wails v3 标准结构，当前仓库缺失，`Taskfile.yml` 已 include）：`task package` 出三平台产物。
- 纯 Go 链路（`modernc.org/sqlite` 免 CGO）→ 交叉编译可行；darwin 产物在 macOS  Runner 或 Wails 交叉环境构建，文档说明。
- 签名：Windows Authenticode（`signtool`，证书路径/密码走环境变量，禁入库禁日志）；macOS Developer ID 签名 + `xcrun notarytool` 公证（Apple ID 凭据走环境变量）；Linux 平台 zip + `sha256`（随 Release 供 T9 校验）。
- CI：`.github/workflows/ci.yml` 在 Push/PR 上执行格式、前端/Go 测试和 Windows 打包冒烟；`.github/workflows/release.yml` 在 `v*` Tag 上按四平台矩阵构建并上传 Release。
- 文档：签名与公证步骤写入 `docs/`（附录或独立小节），证书申请外链说明。

---

## 4. 集成边界

- [应用层](../internal/app/app.go)统一装配服务、工具与后台组件。两种入口共用数据目录锁和启动恢复。单次运行不启动 GUI、定时调度、IM 监听或 MCP 连接。
- `task`、`task_batch` 为中风险，`worktree_review` 为低风险，合并和丢弃为高风险。工具审批、限制与单轮授权见[工程契约 §10](../.rule/engineering-contract.md#10-安全红线契约)。
- IM 指令经远程管理器提交给后台任务管理器。应用内通知、系统通知和 Webhook 结果推送分别验收。

## 5. E2E 验收清单（T12）

2026-11-27 阶段记录覆盖 22 个测试包及四个编译目标。2026-12-14 在 Windows 上以 `daee62d` 对应工作区重新构建前端，在隔离目录运行 `scripts/build.sh`，得到 8 个二进制。用新生成的 Windows CLI、临时数据目录及本地模拟模型执行 `run --workspace`，模型收到真实 `dir_list` 结果，退出后重新打开数据库确认回答完整且 Run 为 `done`。`update --check` 只返回占位提示。

| 范围 | 已有自动化验证 | 待验证或待补齐 |
|---|---|---|
| 批量子任务 | [并发测试](../internal/agent/subagent_parallel_test.go)覆盖上限、按序聚合和单项失败，[权限测试](../internal/agent/subagent_permission_test.go)覆盖父级上限 | 两个独立 checkout 同时修改同一文件的完整联合场景 |
| Worktree | [Git 集成测试](../internal/agent/worktree_test.go)覆盖创建、差异、子任务读取、合并、冲突、丢弃、清理和已审阅快照变化 | 在最后复核与 Git 更新之间切换外部分支或推进目标引用 |
| IM | [远程管理测试](../internal/remote/manager_test.go)覆盖未绑定、绑定、指令、并发上限和推送，[Webhook 测试](../internal/remote/webhook_test.go)覆盖协议和错误 | 真实飞书长连接、手机下发任务与群内结果回推 |
| 重试与转移 | [重试测试](../internal/agent/model_retry_test.go)验证可恢复错误和部分输出，[故障转移测试](../internal/agent/failover_test.go)包含 429 后切换、禁用与取消策略 | 真实端点错误分类、链耗尽提示和桌面展示 |
| 历史压缩 | [压缩测试](../internal/agent/context_compress_test.go)覆盖触发、禁用、低于阈值和摘要失败回退 | 长会话真实端点表现 |
| CLI 与锁 | [命令测试](../cmd/walle/main_test.go)与[启动恢复](../internal/app/recovery_test.go)覆盖参数、目录占用和中断恢复 | 非 Windows 平台运行和并发退出 |
| 系统通知 | [通知测试](../internal/notify/notify_test.go)覆盖截断与平台能力约定 | Windows 实际送达。其他平台需先实现 |

以下为后续发布验收项，保留未勾选状态。

**自动更新**

- [ ] httptest mock GitHub Release：检查到新版本 → 下载 → sha256 校验通过 → 二进制替换 → 验证替换后的程序版本
- [ ] 校验失败/下载中断不替换原二进制，错误可读
- [ ] 已是最新版本时静默无操作

**三平台打包**

- [ ] `wails3 build`（windows/darwin/linux）产物齐全，CI 通过
- [ ] 签名/公证脚本就绪（证书经环境变量注入），产物附 sha256

---

## 6. 风险与注意点

- Worktree 仅隔离文件工作目录。外部进程、任意 Shell 命令与扩展仍有各自的权限边界。合并出现冲突或工作树包含本机内容时保留现场。
- 真实 IM 通道、系统通知、桌面窗口和进程退出依赖宿主环境。交叉编译只能证明对应目标可构建。
- 后续发布需分别验证安装包、签名与校验、失败回滚和升级后的数据兼容性。凭据不得写入仓库、日志或轨迹。
