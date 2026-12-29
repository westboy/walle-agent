<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/brand/walle-agent-dark.svg" />
  <img src="docs/brand/walle-agent.svg" width="112" alt="walle logo" />
</picture>

# walle

**一款跨平台 AI 智能助手**
<p>
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26" />
  <img src="https://img.shields.io/badge/Wails-v3-DF0000?style=flat-square" alt="Wails v3" />
  <img src="https://img.shields.io/badge/Vue-3.5-4FC08D?style=flat-square&logo=vuedotjs&logoColor=white" alt="Vue 3.5" />
  <img src="https://img.shields.io/badge/TypeScript-5.9-3178C6?style=flat-square&logo=typescript&logoColor=white" alt="TypeScript 5.9" />
  <img src="https://img.shields.io/badge/SQLite-003B57?style=flat-square&logo=sqlite&logoColor=white" alt="SQLite" />
  <img src="https://img.shields.io/badge/platform-Windows%20%7C%20macOS%20%7C%20Linux-lightgrey?style=flat-square" alt="platform" />
</p>

</div>

## 核心能力

| 图标 | 能力 | 说明 |
|:---:|---|---|
| 💬 | **多模型对话** | OpenAI 兼容供应商、流式输出、同屏对比与接力、聊天附件、会话搜索 |
| 🤖 | **Agent 执行** | 文件、Shell、搜索与网页抓取，支持工具审批、有序进度、任务续作和结果核验 |
| 🗂️ | **项目与计划** | 本地项目绑定、只读计划生成、确认后实施、Git 差异、产物版本与本地撤销 |
| 🧠 | **知识与扩展** | 个人记忆、`AGENTS.md` 项目指令、RAG 知识库、Skills、Hooks、脚本插件、PTC 和 MCP |
| ⚡ | **自动化** | Goal 目标模式、子智能体、后台任务、定时与闲时任务、远程通知 |
| 📊 | **可观测** | 诊断轨迹、应用日志、上下文窗口、Token 用量与费用统计 |
| 🖥️ | **双形态** | Wails 桌面 GUI 与 CLI 共用应用运行时，支持系统托盘常驻 |


## 项目结构

```text
walle-agent/
├── main.go                  # GUI 薄入口
├── cmd/walle/               # CLI：serve / run
├── internal/
│   ├── app/                 # 应用装配与生命周期
│   ├── agent/               # Agent 运行时、Goal、子智能体
│   ├── services/            # Wails 服务层
│   ├── tools/               # 工具框架、审批与守卫
│   ├── workspace/ plan/     # 项目工作区与计划实施
│   ├── storage/             # SQLite 与只追加迁移
│   └── events/ eventbus/    # 前后端事件契约与事件总线
├── frontend/                # Vue 3 前端，bindings/ 为生成代码
├── docs/                    # 架构与设计文档
└── .rule/                   # 工程规则
```

## 技术栈

| 图标 | 层 | 技术 |
|:---:|---|---|
| ⚙️ | 后端 | Go 1.26 · Wails v3 · Eino / Eino ADK · SQLite（纯 Go） · Zap |
| 🎨 | 前端 | Vue 3 · TypeScript · Vite · Pinia · Naive UI · UnoCSS |
| 🧩 | 扩展 | goja · MCP · Skills / Hooks |

## 环境要求

- Go **1.26+**
- Node.js **24+**
- pnpm **12.11.2**（由 `frontend/package.json` 固定）
- `wails3` CLI（可选，用于热重载开发和重新生成绑定）

## 快速开始

### 🖥️ 从源码启动

```bash
git clone https://gitee.com/westboy/walle-agent.git
cd walle-agent
pnpm --dir frontend install --frozen-lockfile
pnpm --dir frontend build
go run .
```

> 💡 GUI 在开发环境中读取 `frontend/dist`，因此首次运行前需要先构建前端。如果只预览界面，可运行 `pnpm --dir frontend dev`；浏览器预览不包含 Wails 桌面服务。

### 📦 构建

```bash
pnpm --dir frontend build
go build ./
bash scripts/build.sh
```
