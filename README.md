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
| **对话** | 多模型对话与切换 · 多模型同屏对比/接力 · 流式输出 · 消息分支 · 会话搜索 |
| **Agent** | ReAct 工具循环 · 内置文件/Shell/搜索/抓取工具 · 工具审批 · [有序对话进度](docs/conversation-progress-design.md) · [会话任务续作和结果核验](docs/m7-work-items.md) |
| **自主执行** | Goal 目标模式（人工验收 + 轮次、用量与时间预算）· 子智能体 · 后台任务 · cron 定时与闲时任务 |
| **能力可生长** | Skills · Hooks · 脚本插件（热插拔，Agent 可自生成并固化）· PTC 程序化编排 · MCP Host |
| **知识** | 跨会话个人记忆 · 项目记忆（`AGENTS.md`）· 本地知识库（RAG + 引用溯源） |
| **可观测** | 运行轨迹回放 · token 与成本统计 |
| **产物** | Artifacts 面板：文档/代码/HTML 版本化存储与实时预览 |
| **文件** | 工作区文件树：目录浏览 + 只读文本预览 + 分段加载 |
| **项目与计划** | 本地项目绑定 · 原会话只读计划生成与细化 · 不可变计划版本 · 显式确认后实施 · 基线/配置过期复核 |
| **右侧工作区** | 文件、当前 Git 变更、产物版本与 Run 执行结果同栏审阅 · 拖宽/折叠 · 窄窗切换 · 会话级标签与草稿恢复 |
| **双形态** | GUI（Wails v3）+ CLI（`serve` / `run` headless 单次执行） |

---

## 技术栈

| 层 | 技术 |
|---|---|
| 后端 | Go 1.26 · Wails v3 · Eino / Eino ADK · `modernc.org/sqlite`（纯 Go，免 CGO）· goja · `zalando/go-keyring` |
| 前端 | Vue 3 · TypeScript · Pinia · Vue Router · Naive UI · UnoCSS · markdown-it + highlight.js |
| CLI | `cmd/walle`（与 GUI 共享 `internal/app` 装配） |

---

## 环境要求

- Go **1.26+** · Node.js **24+**
- `wails3` CLI（用于开发模式和重新生成 Windows 图标资源）
- Windows 开箱即用；macOS / Linux 交叉编译需 `-tags purego`

---

## 快速开始

**开发运行**

```bash
cd frontend && npm install   # 安装前端依赖
wails3 dev                   # 完整应用开发模式（前端热重载 + Go 后端）
cd frontend && npm run dev   # 仅前端 UI 调试（不接后端）
```

> `Taskfile.yml` 中的平台子文件（`build/`）尚未入库，`task dev/build` 暂不可用，请使用上方直接命令。

**构建**

```bash
cd frontend && npm run build              # 前端产物 → frontend/dist（GUI 内嵌它）
go build -o bin/walle.exe .               # GUI 二进制
go build -o bin/walle-cli.exe ./cmd/walle # CLI 二进制
bash scripts/build.sh                     # 三平台打包
```

Windows 的 GUI 构建会自动链接对应架构的 `walle_gui_windows_*.syso`。更新 [应用图标](internal/app/appicon.png) 后，在 PowerShell 中用与 `go.mod` 对应的 `wails3` 版本运行 `./scripts/generate-windows-icon.ps1`，并随图标提交重新生成的资源。

**运行**

```bash
./bin/walle.exe                                     # 启动 GUI
./bin/walle-cli.exe serve                           # CLI 形态启动 GUI
./bin/walle-cli.exe run --prompt "总结当前目录结构"   # Headless 单次执行，流式输出后退出
```

`run` 选项：`--model providerID::modelID`（缺省取第一个可用模型）、`--preset` 运行预设 ID（默认 `auto`）、`--workspace` 显式绑定本地工作目录。

**首次使用**

1. 打开 **设置 → 模型供应商**，填写 BaseURL 与 API Key（OpenAI 兼容协议，内置 DeepSeek / GLM / Kimi 等端点模板），测试连通性
2. API Key 存入 OS Keychain，数据库只存引用
3. 侧栏点击 **新会话** 开始对话；输入 `/` 触发技能命令

数据默认位于 `~/.walle/`（可用 `WALLE_DATA_DIR` 覆盖）；项目级扩展（Skills / Hooks / 插件）位于 `<workspace>/.agent/`。

---

## 项目结构

```
walle-agent/
├── main.go                     # GUI 薄入口（内嵌前端资产 → internal/app 装配 → Run）
├── cmd/walle/                  # CLI 入口：serve / run / update
├── internal/
│   ├── services/               # Wails Services（编排层）
│   ├── agent/                  # Agent 运行时：Engine / Goal / 子智能体 / 预设
│   ├── app/                    # 应用装配：依赖创建与生命周期
│   ├── lifecycle/              # 应用 Operation 登记、取消与停机等待
│   ├── workspace/              # 项目绑定、目录规范化与会话有效根
│   ├── plan/                   # 计划版本、基线复核与实施配置快照
│   ├── gitdiff/                # 会话根限定的当前 Git 变更与逐文件 diff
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
```

---

## 运行模式（预设）

预设 = 系统提示词 + 工具白名单 + 权限档位 + 技能组合 + 迭代上限，可导入导出为单个 JSON。

| 预设 | 权限档 | 说明 |
|---|---|---|
| 标准 | balanced | 全量工具，中高风险需审批 |
| 计划 | strict | 只读分析并输出实施计划，不做修改 |
| 创造 | balanced | 启用插件元工具（create/test/register） |
| 编排（PTC） | balanced | 用 `run_program` 编写程序编排多个工具调用 |
| 极简 | strict | 基础文件与命令工具（模型评测用） |
| 自动 | auto | 中低风险工具直接运行，高风险工具需批准 |

桌面输入区提供**请求批准**和**仅高风险需批准**。两档都对写文件、执行 Shell 等高风险工具应用审批。命令行单次运行无法请求人工批准，需要新授权的操作会被拒绝。

---

## 测试

```bash
go build ./... && go vet ./... && go test ./internal/...   # 后端
cd frontend && npm run build                                # 前端
```

E2E 测试使用临时 `WALLE_DATA_DIR` + mock OpenAI 服务器，不依赖真实模型。

---

## 更多文档

- 架构与详细设计：[`docs/`](docs/)（architecture-design、m1–m6 里程碑、ui-design-spec）
- 工程规则（提交前必读）：[`.rule/`](.rule/)（project-charter、engineering-contract、package-structure）

---

<div align="center">
  <b>Enjoy!</b> 😄
</div>
