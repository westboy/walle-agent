<div align="center">

# walle

**住在你电脑里、替你干活的个人智能体**

<p>
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white" alt="Go 1.26" />
  <img src="https://img.shields.io/badge/Wails-v3-DF0000" alt="Wails v3" />
  <img src="https://img.shields.io/badge/Vue-3.5-4FC08D?logo=vuedotjs&logoColor=white" alt="Vue 3.5" />
  <img src="https://img.shields.io/badge/TypeScript-5.9-3178C6?logo=typescript&logoColor=white" alt="TypeScript 5.9" />
  <img src="https://img.shields.io/badge/Naive_UI-2.45-18A058" alt="Naive UI" />
  <img src="https://img.shields.io/badge/SQLite-modernc-003B57?logo=sqlite&logoColor=white" alt="SQLite" />
  <img src="https://img.shields.io/badge/platform-Windows%20%7C%20macOS%20%7C%20Linux-lightgrey" alt="platform" />
</p>

</div>

---

## 特性

| 域 | 能力 |
|---|---|
| **对话** | 多模型对话与切换 · 多模型同屏对比与接力 · 流式输出 · 会话搜索 · 临时故障重试提示 |
| **Agent** | ReAct 工具循环 · 内置文件/Shell/搜索/抓取工具 · 工具审批 · [有序对话进度](docs/conversation-progress-design.md) · [会话任务续作和结果核验](docs/m7-work-items.md) |
| **自主执行** | Goal 目标模式（人工验收，轮次、累计 Token 与活动时长上限均选填，默认不限）· 子智能体 · 后台任务 · cron 定时与闲时任务 |
| **能力可生长** | Skills · Hooks · 脚本插件（热插拔，Agent 可自生成并固化）· PTC 程序化编排 · MCP Host |
| **知识** | 跨会话个人记忆 · 项目记忆（`AGENTS.md`）· [知识库检索与编号引用](docs/m5-knowledge.md#32-rag-知识库t2t3) · 在设置中查看文档分块 |
| **可观测** | 诊断轨迹回放 · [会话用量、上下文和输出速度](docs/conversation-observability-design.md) · 分币种费用统计 |
| **产物** | 在右侧工作区预览文档、代码和 HTML，编辑后保存为新版本，按来源打开历史版本 |
| **文件** | 工作区文件树：目录浏览 + 只读文本预览 + 分段加载 |
| **项目与计划** | 本地项目绑定 · 原会话只读计划生成与细化 · 不可变计划版本 · 显式确认后实施 · 基线/配置过期复核 |
| **右侧工作区** | 消息文件清单、历史写入差异、实时 Git 变更和产物审阅。支持[本地文件撤销](docs/workspace-design.md#342-本地文件快照与撤销)，无需 Git，可按单文件或整轮操作，默认保留 30 天 |
| **远程** | 飞书长连接接收指令，飞书和企业微信群机器人 Webhook 推送结果 |
| **双形态** | GUI（Wails v3）+ CLI（`serve` 打开 GUI，`run` 单次无窗口执行） |
| **桌面托盘** | 关闭主窗口后继续运行 · 单击托盘恢复 · 右键菜单打开或退出 · macOS 同时保留 Dock |

消息分支和自动更新仍为预留入口。系统托盘支持 Windows、macOS 和 Linux；系统通知与闲时检测目前只在 Windows 实现。各模块的实现范围及验收记录见[开发路线图](docs/architecture-design.md#8-开发路线图)，托盘行为见[桌面系统托盘设计](docs/system-tray-design.md)。

---

## 技术栈

| 层 | 技术 |
|---|---|
| 后端 | Go 1.26 · Wails v3 · Eino / Eino ADK · `modernc.org/sqlite`（纯 Go，免 CGO）· goja · `zalando/go-keyring` |
| 前端 | Vue 3 · TypeScript · Pinia · Vue Router · Naive UI · UnoCSS · markdown-it + highlight.js（Markdown、Git diff、工具 JSON 及文件回退）· CodeMirror 6（[产物代码编辑/预览与工作区只读源码](docs/codemirror-integration.md)，按需加载） |
| CLI | `cmd/walle`（与 GUI 共享 `internal/app` 装配） |

---

## 环境要求

- Go **1.26+** · Node.js **24+** · pnpm **12.11.2**（由 `frontend/package.json` 的 `packageManager` 固定）
- `wails3` CLI（用于开发模式和重新生成 Windows 图标资源）
- Windows 开箱即用；macOS / Linux 交叉编译需 `-tags purego`

---

## 快速开始

**首次检出**

从仓库根目录执行以下命令。GUI 入口优先读取安装资源 `resources/frontend`，开发环境回退到仓库 `frontend/dist`，首次运行前先生成前端资源。

```bash
pnpm --dir frontend install
pnpm --dir frontend build
go run .                              # 启动 GUI（读取 frontend/dist）
```

**开发运行**

- `pnpm --dir frontend dev` 可单独预览前端。浏览器预览缺少 Wails 桌面服务，完整功能请在原生窗口中验证。
- 本地已配置 `build/config.yml` 时，可直接执行 `wails3 dev -config ./build/config.yml -port 9245` 启动热重载。根 [Taskfile.yml](Taskfile.yml) 引用的公共与平台任务文件尚未入库，因此 `task dev`、`task build` 等命令当前不可用；全新检出可用上面的 `go run .`。仓库提供 [dev-go.mjs](scripts/dev-go.mjs) 供本地开发配置调用，任务说明见 [Taskfile 使用与维护](docs/taskfile.md)。

**构建**

```bash
pnpm --dir frontend build           # 构建前端资源
go build -o bin/walle.exe .               # GUI 二进制（开发运行时读取 frontend/dist）
go build -o bin/walle-cli.exe ./cmd/walle # CLI 二进制
bash scripts/build.sh                     # 交叉编译并生成平台 zip
```

[构建脚本](scripts/build.sh) 为 Windows amd64、macOS amd64/arm64、Linux amd64 分别生成 GUI 和 CLI 二进制，并生成 `walle-<os>-<arch>.zip`。CLI 默认不进入平台包，需要时设置 `WALLE_BUNDLE_CLI=1`。安装包、签名、公证和自动发布仍待接入。

构建脚本默认先执行前端生产构建，并将 `frontend/dist` 复制为平台包内的 `resources/frontend`。rg/fd 从仓库 `assets/bin/<os>-<arch>/` 复制到 `resources/bin/<os>-<arch>/`，不再实时下载；`grep` 和 `dir_list` 会自动发现并优先使用它们，并在不可用时回退到内置实现。详见 [rg / fd 集成与分发](docs/search-tools.md) 与 [桌面分发与升级设计](docs/desktop-distribution-design.md)。

GitHub Actions 已接入：[CI](.github/workflows/ci.yml) 在 Push/PR 上执行格式、测试和打包冒烟；[Release](.github/workflows/release.yml) 在 `v*` Tag 上构建四平台 zip、`version.json` 校验文件和 SHA-256，并发布到 GitHub Release。Tag 版本必须与 `build/config.yml` 的 `info.version` 一致。

Windows 的 GUI 构建会自动链接对应架构的 `walle_gui_windows_*.syso`。更新 [应用图标](internal/app/appicon.png) 后，在 PowerShell 中用与 `go.mod` 对应的 `wails3` 版本运行 `./scripts/generate-windows-icon.ps1`，并随图标提交重新生成的资源。

**运行**

```bash
./bin/walle.exe                                     # 启动 GUI
./bin/walle-cli.exe serve                           # 可选 CLI：与 GUI 共用资源解析
./bin/walle-cli.exe run --prompt "总结当前目录结构"   # Headless 单次执行，流式输出后退出
```

平台 zip 的典型结构：

```text
walle-windows-amd64.zip
├── walle.exe
└── resources/
    ├── frontend/
    ├── bin/windows-amd64/
    │   ├── rg.exe
    │   └── fd.exe
    └── version.json
```

`run` 选项：`--model providerID::modelID`（缺省取第一个可用模型）、`--preset` 运行模式 ID（默认 `auto`）、`--workspace` 显式绑定本地工作目录。

**首次使用**

1. 打开 **设置 → 模型供应商**，填写 BaseURL 与 API Key（OpenAI 兼容协议，内置 DeepSeek / GLM / Kimi 等端点模板），测试连通性
2. API Key 存入 OS Keychain，数据库只存引用
3. 侧栏点击 **新会话** 开始对话；输入 `/` 触发技能命令

数据默认位于 `~/.walle/`，可用 `WALLE_DATA_DIR` 覆盖。同一数据目录同一时间只允许一个 GUI 或 CLI 进程运行。独立数据目录有各自的会话和供应商配置。

**排查执行失败**

展开失败回复的 **技术详情 → 复制诊断信息**，再到 **设置 → 日志与诊断 → 打开日志目录**。用复制内容里的完整 `run_id` 在 `walle.log` 或解压后的历史归档中查找对应记录。默认日志目录为 `~/.walle/logs/`，设置过 `WALLE_DATA_DIR` 时使用该目录下的 `logs/`。

控制台和文件默认使用本地时间与文本格式，异常堆栈逐行显示。控制台简写 Run 和请求编号，文件保留完整标识。需要机器采集时，启动前设置 `WALLE_LOG_FORMAT=json`，文件改为 UTC 时间的逐行 JSON，控制台仍为文本。恢复默认可用 `WALLE_LOG_FORMAT=text`。切换格式后，非空的原日志会先归档。

默认记录 DEBUG 及以上级别，便于本机直接定位异常。打开 **设置 → 日志与诊断 → 应用日志级别** 可在 DEBUG、INFO、WARN、ERROR 间即时切换，仅限本次运行。需要降低日志量时可设置 `WALLE_LOG_LEVEL=info`。使用 `WALLE_LOG_FILE=0` 可关闭文件输出。执行详情默认保存到本地，明确凭据会自动脱敏，保留 90 天且不上传。详见[执行故障诊断](docs/logging-design.md)。

会话绑定的目录用于文件工具和右侧审阅。当前 Skills、Hooks 与插件的项目级加载位置仍是应用全局工作区的 `.agent/`，全局工作区默认取用户主目录，可用 `WALLE_WORKSPACE` 指定。切换会话目录不会自动加载该目录的可执行扩展。

**知识库使用边界**

在设置的知识库中选择支持 `/embeddings` 的模型，再导入单个 TXT、Markdown、支持的代码文件或带文本层的 PDF。对话模型与嵌入模型按用途分开；旧版未分类模型仅在它仍等于当前知识库配置时继续兼容。当前知识库在同一数据目录内共享。文档分块和检索词会发给所选嵌入服务，模型调用 `knowledge_search` 时还会收到命中片段。**供应商停用后，新的导入、重嵌入和检索会被拒绝**，导入敏感内容前请核对实际端点。回答中的编号暂不能直接跳转到原文。详见 [M5 已知问题](docs/m5-knowledge.md#5-已知问题与验收边界)。

---

## 项目结构

```
walle-agent/
├── main.go                     # GUI 薄入口（加载 resources/frontend → internal/app 装配 → Run）
├── cmd/walle/                  # CLI 入口，update 仅输出占位提示
├── assets/bin/                 # 随包原生工具资产（rg/fd）
├── scripts/                    # 构建、打包与维护脚本
├── internal/
│   ├── services/               # Wails Services（编排层）
│   ├── workitem/               # 会话任务、工作项与续作状态规则
│   ├── agent/                  # Agent 运行时：Engine / Goal / 子智能体 / 运行模式
│   ├── app/                    # 应用装配：依赖创建与生命周期
│   ├── lifecycle/              # 应用 Operation 登记、取消与停机等待
│   ├── workspace/              # 项目绑定、目录规范化与会话有效根
│   ├── plan/                   # 计划版本、基线复核与实施配置快照
│   ├── gitdiff/                # 受管写入差异、根内实时 Git 变更和分页
│   ├── provider/               # 模型 Provider 注册表与端点模板
│   ├── tools/                  # 工具框架：注册表 / 审批 / 守卫（builtin/ 内置工具）
│   ├── hooks/  skills/  memory/# 声明式扩展与记忆
│   ├── plugin/  ptc/  mcp/     # 脚本插件 / PTC 运行时 / MCP Host
│   ├── storage/                # SQLite：db / models / 各 repo / migrations（只追加）
│   ├── eventbus/  events/      # 事件总线 / StreamEvent 前后端契约（冻结）
│   ├── remote/                 # IM 远程控制
│   ├── secret/                 # OS Keychain 封装
│   └── artifact/  task/  notify/  trajectory/  rag/
├── frontend/
│   ├── bindings/               # wails3 生成的 TS 绑定（禁止手改）
│   └── src/                    # api / components / composables / stores / theme / views
├── .rule/                      # 工程规则
├── docs/                       # 设计文档
└── scripts/build.sh            # 三平台打包
    └── fetch-search-tools.sh   # 下载并校验 rg/fd 旁路工具
```

---

## 运行模式

运行模式是程序内置的能力组合，定义在 `internal/agent/presets/*.json` 并随应用打包。用户只需为当前对话选择，不需要编辑 JSON、工具白名单或迭代上限。

| 运行模式 | 说明 |
|---|---|
| 标准 | 日常问答、文件处理与多步骤任务 |
| 创造 | 创建、测试并注册可复用工具插件 |
| 编排（PTC） | 用程序编排多个工具调用，处理复杂流程 |
| 极简 | 提供基础文件、命令与任务进度记录能力 |

旧版「计划」和「自动」预设仅用于已有会话兼容，不再出现在新选择器中。

桌面输入区常规审批档位为**请求批准**和**仅高风险需批准**，两档都审批高风险操作。符合条件的 Windows 桌面普通对话还可申请[单轮完全访问](docs/full-access-design.md)，单独确认后仅对该轮有效，可随时撤回。CLI 单次运行无法弹出人工审批，需要新授权的操作会被拒绝。

---

## 测试

```bash
go build ./... && go vet ./... && go test ./...      # 后端与 CLI
pnpm --dir frontend build                            # 前端类型检查和构建
pnpm --dir frontend test                             # Vitest 与 Node 测试
```

E2E 测试使用临时 `WALLE_DATA_DIR` + mock OpenAI 服务器，不依赖真实模型。

---

## 更多文档

- [总体架构](docs/architecture-design.md) · [项目、计划与工作区](docs/phase2-implementation-plan.md) · [会话任务与续作](docs/m7-work-items.md) · [执行概览](docs/execution-overview-design.md) · [项目工具链识别](docs/project-toolchain-design.md)
- [UI 设计规范](docs/ui-design-spec.md) · [字体、配色、尺寸与主题（提案）](docs/ui-visual-design.md) · [界面文案设计（提案）](docs/ui-copywriting.md) · [桌面卡通伙伴（提案）](docs/desktop-companion-design.md)
- 工程规则（提交前必读）：[`.rule/`](.rule/)（project-charter、engineering-contract、package-structure）

---

<div align="center">
  <b>Enjoy!</b> 😄
</div>
