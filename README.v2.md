# walle · README v2

> 文档版本：v2 · 2026-12-15
> 本文件是新版项目首页；现有 [README.md](README.md) 保留。实现状态以仓库代码为准，工程规则以 [`.rule/`](.rule/) 为准。

**walle 是一个本地优先的个人智能体工作台。**
它把大模型对话、工具执行、项目工作区、计划实施和可扩展能力整合在一个桌面应用中，既能在窗口里使用，也能通过 CLI 执行单次任务。

walle 不只是聊天客户端：它可以读写工作区文件、执行命令、调用插件、检索知识、运行目标与定时任务，并保留每次执行的过程、结果和用量记录。

---

## 核心能力

| 领域 | 当前能力 |
|---|---|
| **对话** | 多模型切换、同屏对比与接力、流式输出、会话搜索、聊天附件、故障重试提示 |
| **Agent** | ReAct 工具循环、文件/Shell/搜索/网页抓取、工具审批、有序对话进度、会话任务续作与结果核验 |
| **自主执行** | Goal 目标模式、子智能体、后台任务、cron 定时任务、闲时任务 |
| **扩展** | Skills、Hooks、脚本插件、创造模式、PTC 程序化编排、MCP Host |
| **知识** | 跨会话个人记忆、项目指令 `AGENTS.md`、知识库检索与编号引用 |
| **项目与计划** | 本地项目绑定、只读计划生成、不可变计划版本、显式确认后实施、基线与配置过期复核 |
| **右侧工作区** | 文件树、只读预览、本轮写入差异、实时 Git 变更、产物版本、本地文件撤销 |
| **可观测性** | 脱敏诊断轨迹、应用日志、会话用量、上下文窗口、输出速度与分币种费用 |
| **远程** | 飞书长连接接收指令，飞书和企业微信群机器人 Webhook 推送结果 |
| **双形态** | Wails GUI 与 CLI 共用 `internal/app` 装配；CLI 支持 `serve` 和 `run` |

### 当前边界

- 消息分支和自动更新仍为预留入口；`walle update` 当前只输出版本和占位提示。
- 系统通知与闲时检测目前只在 Windows 实现。
- 安装包、签名、公证和自动发布尚未接入。
- 知识库回答中的编号暂不能直接跳转到原文；文档分块和检索词会发送到所选的嵌入服务。

更多实现范围与验收记录见[开发路线图](docs/architecture-design.md#8-开发路线图)。

---

## 技术栈

| 层 | 技术 |
|---|---|
| 后端 | Go 1.26 · Wails v3 · Eino / Eino ADK · `modernc.org/sqlite`（纯 Go，免 CGO）· goja · Zap |
| 前端 | Vue 3 · TypeScript · Pinia · Vue Router · Naive UI · UnoCSS · markdown-it · highlight.js |
| 存储 | SQLite + 只追加迁移；API Key 默认存入 OS Keychain |
| 入口 | 根目录 `main.go`（GUI）· `cmd/walle`（CLI） |

架构上，前端通过生成的 Wails 绑定调用服务，通过 `StreamEvent` 接收流式更新；后端按 `services → 领域包 → 基础设施包` 分层。`internal/events/stream_event.go` 是冻结的前后端事件契约，`frontend/bindings/` 由工具生成，禁止手改。

---

## 环境要求

- Go **1.26+**
- Node.js **24+** 与 pnpm（版本由 `frontend/package.json` 声明）
- `wails3` CLI：仅在需要热重载开发或重新生成 Windows 图标资源时使用
- Windows 可直接运行；macOS / Linux 交叉编译使用 `-tags purego`

---

## 快速开始

### 1. 首次检出并启动

GUI 入口优先读取安装资源 `resources/frontend`，开发环境回退到仓库 `frontend/dist`，首次运行前需要先生成前端资源。

```bash
pnpm --dir frontend install --frozen-lockfile
pnpm --dir frontend build
go run .
```

如果只预览前端界面：

```bash
pnpm --dir frontend dev
```

浏览器预览不包含 Wails 桌面服务，完整功能请在原生窗口中验证。

若工作区已有 `build/config.yml` 且安装了 `wails3`，也可以启动热重载开发：

```bash
wails3 dev -config build/config.yml
```

### 2. 配置模型

1. 打开 **设置 → 模型供应商**。
2. 填写 BaseURL 与 API Key，选择 OpenAI 兼容协议；内置 DeepSeek、GLM、Kimi 等端点模板。
3. 测试连通性后保存。
4. 点击 **新会话** 开始对话，输入 `/` 可触发技能命令。

API Key 优先存入系统凭据库，数据库只保存引用。walle 本身不内置模型；是否离线取决于你配置的模型服务。若使用本机 OpenAI 兼容服务，可将模型请求保留在本机。

### 3. 数据目录

默认数据目录为 `~/.walle/`，可通过环境变量覆盖：

```bash
export WALLE_DATA_DIR=/path/to/walle-data
```

同一规范化数据目录同一时间只允许一个 GUI 或 CLI 执行进程。需要并行运行时，请显式使用不同的数据目录。

全局工作区默认取用户主目录，也可通过 `WALLE_WORKSPACE` 指定。项目级 Skills、Hooks 与插件当前仍从该全局工作区加载，不会因切换会话目录自动加载另一目录中的可执行扩展。

---

## 构建与运行

### 构建二进制

```bash
pnpm --dir frontend build
mkdir -p bin
go build -o bin/walle .
go build -o bin/walle-cli ./cmd/walle
```

Windows 下可将输出路径分别改为 `bin/walle.exe` 与 `bin/walle-cli.exe`。

### 交叉编译

```bash
bash scripts/build.sh
```

脚本生成 Windows amd64、macOS amd64/arm64、Linux amd64 的 GUI 与 CLI 二进制，并生成对应平台 zip。CLI 默认不进入平台包，需要时设置 `WALLE_BUNDLE_CLI=1`。

### 运行

```bash
./bin/walle
./bin/walle-cli serve
./bin/walle-cli run --prompt "总结当前目录结构" --preset standard --workspace .
```

CLI 说明：

- `serve`：启动 GUI，与 GUI 入口共用资源解析；安装包读取 `resources/frontend`，开发环境回退 `frontend/dist`。
- `run`：无窗口执行一次，正文增量写入 stdout，诊断信息写入 stderr。
- `--model providerID::modelID`：指定模型；省略时取第一个可用模型。
- `--preset`：运行模式 ID，默认 `auto`（旧版兼容）；新使用建议显式选择 `standard`、`creator`、`ptc` 或 `minimal`。
- `--workspace`：本次执行的工作目录；省略时只使用文本能力。
- `run` 不启动 MCP 管理器、调度器或 IM 长连接。
- CLI 无法弹出人工审批，需要新授权的操作会被拒绝。

---

## 运行模式

运行模式定义在 `internal/agent/presets/*.json`，随应用打包。用户只需选择模式，不需要编辑工具白名单或迭代上限。

| 模式 | ID | 适用场景 |
|---|---|---|
| 标准 | `standard` | 日常问答、文件处理与多步骤任务 |
| 创造 | `creator` | 创建、测试并注册可复用工具插件 |
| 编排 | `ptc` | 用程序编排多个工具调用，处理复杂流程 |
| 极简 | `minimal` | 只提供基础文件与命令能力 |

旧版 `auto` 与 `plan` 预设仅用于已有会话兼容，不再出现在新选择器中。

桌面输入区提供 **请求批准** 和 **仅高风险需批准** 两档常规审批。符合条件的 Windows 桌面普通对话还可申请[单轮完全访问](docs/full-access-design.md)，单独确认后仅对该轮有效，可随时撤回。

---

## 工作区与安全边界

- 新普通会话默认 **未绑定目录**；项目内创建或用户显式选定目录后才绑定工作区。
- 会话目录绑定后固定。目录失效、被替换或不可访问时返回错误，不会回退到应用默认根。
- 文件、搜索、Git 差异和产物审阅都按会话有效根校验权限。
- `AGENTS.md` 从会话有效根读取；Skills、Hooks 与插件仍从全局工作区加载。
- 计划生成只允许只读能力；确认后实施会复核目录、文件基线、模型与工具权限。
- 文件和命令必须经过工作区范围校验；高风险工具不能绕过审批链。
- 单轮完全访问不扩大操作系统权限，也不扩大右侧工作区的读取范围。
- 日志与轨迹禁止记录密钥、用户内容、原始工具参数与输出、完整 URL 和宿主路径。
- 导入知识库前应核对嵌入端点；停用供应商后，已保存的嵌入配置仍可能向该服务发送请求。

更多安全约束见[工程契约 §10](.rule/engineering-contract.md#10-安全红线契约)。

---

## 项目结构

```text
walle-agent/
├── main.go                     # GUI 薄入口：加载 resources/frontend → internal/app → Run
├── cmd/walle/                  # CLI：serve / run / update（占位）
├── internal/
│   ├── app/                    # 应用装配、生命周期、数据目录锁
│   ├── lifecycle/              # Operation 登记、取消与停机等待
│   ├── services/               # Wails Services：参数校验、事务编排、DTO 转换
│   ├── agent/                  # Agent 运行时、Goal、子智能体、预设
│   ├── workitem/               # 会话任务、工作项与续作状态规则
│   ├── workspace/              # 项目绑定、目录规范化、会话有效根
│   ├── plan/                   # 计划版本、基线复核、实施配置快照
│   ├── gitdiff/                # 根内 Git 变更、本轮差异、分页读取
│   ├── provider/               # 模型注册表、端点模板、请求计量
│   ├── tools/                  # 工具框架、审批、守卫与内置工具
│   ├── hooks/ skills/ memory/  # 声明式扩展与记忆
│   ├── plugin/ ptc/ mcp/       # 脚本插件 / PTC / MCP Host
│   ├── storage/                # SQLite、repo、只追加迁移
│   ├── eventbus/ events/       # 事件总线 / 冻结的 StreamEvent 契约
│   └── remote/ secret/ artifact/ task/ notify/ trajectory/ rag/
├── frontend/
│   ├── bindings/               # wails3 生成绑定，禁止手改
│   └── src/                    # api / components / composables / stores / views
├── .rule/                      # 唯一工程规则来源
├── docs/                       # 架构与里程碑设计文档
└── scripts/build.sh            # 三平台 GUI + CLI 交叉编译
```

完整包职责与禁止项见[包结构细则](.rule/package-structure.md)。

---

## 开发与验证

后端和前端提交前检查：

```bash
pnpm --dir frontend build
go build ./...
go vet ./...
go test ./internal/...
pnpm --dir frontend test
```

平台相关代码变更还需运行：

```bash
bash scripts/build.sh
```

E2E 测试使用临时 `WALLE_DATA_DIR`、mock OpenAI 服务器和 fake model，不依赖真实模型服务。

前端绑定由工具生成，禁止手工修改：

```bash
wails3 generate bindings -ts -d frontend/bindings ./...
```

提交信息遵循 Conventional Commits，例如 `docs(doc): 新增 README v2`。规则变更、功能变更和文档变更应保持原子提交。

---

## 故障诊断

1. 展开失败回复的 **技术详情 → 复制诊断信息**。
2. 打开 **设置 → 日志与诊断 → 打开日志目录**。
3. 使用完整 `run_id` 搜索 `walle.log` 或解压后的历史归档。

默认日志目录为 `~/.walle/logs/`；设置 `WALLE_DATA_DIR` 后使用该目录下的 `logs/`。默认记录 DEBUG 及以上级别，可通过 `WALLE_LOG_LEVEL=info` 降低日志量；`WALLE_LOG_FILE=0` 可关闭文件输出。需要机器采集时设置 `WALLE_LOG_FORMAT=json`。

详见[应用日志与执行故障诊断](docs/logging-design.md)。

---

## 文档导航

- [总体架构](docs/architecture-design.md)
- [项目、计划与工作区](docs/workspace-design.md)
- [会话任务与续作](docs/m7-work-items.md)
- [对话进度与工具批次](docs/conversation-progress-design.md)
- [会话用量、上下文与输出速度](docs/conversation-observability-design.md)
- [Goal 与计划验收](docs/goal-plan-acceptance.md)
- [单轮完全访问](docs/full-access-design.md)
- [知识库](docs/m5-knowledge.md)
- 工程规则：[项目宪章](.rule/project-charter.md) · [工程契约](.rule/engineering-contract.md) · [包结构](.rule/package-structure.md)

---

<div align="center">
  <sub>本地优先 · 一次执行一个 Run · 结果可核对</sub>
</div>
