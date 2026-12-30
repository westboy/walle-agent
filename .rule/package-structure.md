# walle 标准包结构（Package Structure）

> 本文是工程契约 §3.1 的配套细则，把「长什么样」说具体。冲突时以工程契约 §3.1 为准。

## 1. 总体原则

GUI 与 CLI 入口共用 `internal/app` 装配，应用代码按职责分层。

- 根目录只放 GUI 入口 `main.go`、配置与文档。`main.go` 嵌入桌面资源，`cmd/walle` 负责 CLI 参数与子命令分发。
- 后端业务代码在 `internal/` 下按职责分包，依赖方向为 `services` → 领域包 → 基础设施包。
- 新增能力必须落入现有包；确需新包时，在本文登记并说明职责。

## 2. 标准目录树

```
walle-agent/
├── main.go                      # GUI 薄入口（加载安装前端资源 → internal/app 装配 → Run）
├── cmd/walle/                   # CLI 入口：serve（GUI）/ run（headless 单次）/ update（占位）
├── .rule/                       # 工程规则（唯一权威）
├── docs/                        # 设计文档（架构 + 里程碑）
├── assets/bin/<os>-<arch>/      # 随包原生工具源码资产（rg/fd），打包到 resources/bin
├── scripts/                     # 构建、打包与维护脚本
├── frontend/                    # Vue 3 前端
│   ├── bindings/                # wails3 生成的绑定（禁止手改）
│   └── src/
│       ├── api/index.ts         # 前端 API 唯一出口
│       ├── components/          # 展示组件（PascalCase）
│       ├── composables/         # useXxx 组合式函数
│       ├── layouts/             # 页面布局
│       ├── router/              # 路由
│       ├── stores/              # Pinia store（useXxxStore）
│       ├── theme/               # 设计令牌（tokens.css）
│       └── views/               # 页面级视图
└── internal/
    ├── services/                # Wails Services（编排层，不写业务逻辑）
    ├── agent/                   # Agent 运行时：Engine / Goal / 子智能体 / 预设
    ├── workitem/                # 会话任务、清单归属和续作状态规则
    ├── task/                    # 后台执行、周期与一次性调度、闲时检测
    ├── trajectory/              # 诊断轨迹订阅、脱敏记录和保留期清理
    ├── plugin/                  # 脚本插件加载、执行、创建与固化
    ├── ptc/                     # goja 程序化工具编排
    ├── mcp/                     # MCP 客户端连接、工具注册与移除
    ├── rag/                     # 文档解析、分块、嵌入编排和向量检索
    ├── artifact/                # 产物领域：长文档/代码/HTML 版本化存储与事件
    ├── browser/                 # WebView2 受管浏览器编排、标签页生命周期、URL 规范化与只读页面读取
    │   └── webview2poc/         # 正式 WebView2 原生核心（历史包名）：共享 Environment、独立 Controller、安全导航与进程内 CDP
    ├── docgen/                  # 统一文档 IR 校验与 DOCX/XLSX/MD/HTML/TXT 渲染、可选 PDF/PPTX 后端编排
    ├── app/                     # 应用装配：依赖创建、生命周期、GUI/Headless 入口
    ├── lifecycle/               # 应用 Operation 登记、取消与停机等待
    ├── workspace/               # 项目持久化编排、目录规范化、项目工具链识别、项目简报/地图与会话有效根解析
    ├── hostprobe                # 宿主机 CLI 白名单探测、版本脱敏、进程内缓存与执行前可用性检查
    ├── plan/                    # 计划链状态机、不可变版本、基线复核与实施配置快照
    ├── gitdiff/                 # 会话根限定的当前 Git 变更列表与逐文件只读 diff
    ├── notify/                  # OS 级系统通知（Windows go-toast；其余平台 no-op）
    ├── provider/                # 模型注册表、端点模板、嵌入客户端与请求计量
    ├── tools/                   # 工具框架：注册表 / 审批 / 守卫包装
    │   └── builtin/             # 内置工具（file/shell/grep/skill/memory…）
    ├── hooks/                   # Hooks 事件钩子执行器
    ├── skills/                  # Skills 体系（SKILL.md）
    │   └── builtin/             # 内置技能（嵌入）
    ├── memory/                  # 跨会话记忆
    ├── storage/                 # SQLite：db / models / 各 repo / 迁移
    │   └── migrations/          # {NNNN}_{desc}.sql（只追加）
    ├── eventbus/                # 进程内事件总线
    ├── events/                  # StreamEvent 前后端契约（冻结）
    ├── remote/                  # IM 远程控制：飞书长连接 inbound + 群机器人 Webhook outbound
    └── secret/                  # OS Keychain 封装
```

## 3. 包职责与禁止

| 包 | 职责 | 禁止 |
|---|---|---|
| `main` | GUI 薄入口：加载 `resources/frontend`（开发环境回退 `frontend/dist`）→ internal/app 装配 → Run | 写业务逻辑 |
| `app` | 应用装配：依赖创建、生命周期与数据目录执行锁、GUI/Headless 入口、Windows WebView2 原生表面与几何/显隐/停机回收 | 写业务规则、直接 SQL |
| `lifecycle` | 应用 Operation 登记、取消、收尾上下文与停机等待 | 写业务规则、直接 SQL |
| `workspace` | 项目持久化编排、目录规范化、路径去重、项目工具链识别、项目简报、项目地图扫描/缓存、有界后台探索、项目地图 JSON/Markdown 持久化与会话有效根解析 | 直接 SQL、写 Wails DTO、读取文件正文生成地图、写入 `.walle/context/` 之外的项目路径、自动修改 `docs/` 或 `.gitignore` |
| `hostprobe` | 宿主机 CLI 白名单探测、固定版本命令、版本脱敏、进程内缓存、异步启动/工作区补探与 Shell 执行前可用性检查 | 通过 Shell 执行探测、自动安装或启动工具、扫描磁盘、保存宿主路径/完整 PATH/原始输出、import `services`/`agent`/`storage` |
| `plan` | 计划链状态机、不可变版本、结构化校验、基线复核与实施配置快照 | 直接 SQL、调用模型、写 Wails DTO |
| `gitdiff` | 固定只读 Git 参数、根内变更列表、逐文件 diff 分页与内容版本 | 修改工作区、调用外部 diff/textconv、写 Wails DTO |
| `notify` | OS 级系统通知：Windows go-toast 推送、其余平台 no-op | 知悉任务语义、弹交互对话框 |
| `task` | 后台任务、cron、一次性和闲时调度，按触发记录执行来源 | import `services`、直接 SQL |
| `trajectory` | 默认订阅并记录本地诊断轨迹，清理明确凭据并按保留期清理 | 记录未脱敏凭据、上传轨迹、把诊断轨迹替代业务记录 |
| `plugin` | 加载脚本插件，管理创建、测试、固化和子进程执行 | 绕过守卫、超时或输出限制 |
| `ptc` | 通过 goja 编排当前 Run 可用的工具 | 绕过工具白名单、审批和 Hook |
| `mcp` | 管理 MCP 连接与外部工具的登记、移除和关闭 | 绕过工具守卫、直接 SQL |
| `rag` | 文档导入与重嵌入、向量索引、检索与文档状态通知 | 直接 SQL、绕过事件总线 |
| `artifact` | 产物领域：长文档/代码/HTML 的版本化存储与 artifact_* 事件 | 执行产物内容、直接 SQL（经 storage.ArtifactRepo） |
| `browser` | WebView2 受管浏览器编排、独立配置目录、标签页生命周期、URL 规范化、只读导航与页面读取、受管原生表面配置 | 注册 Agent 工具、直接 SQL、调用模型、记录或日志化页面内容/URL/原始 CDP 参数、接管用户现有浏览器、执行 Wails 窗口停靠 |
| `browser/webview2poc` | 正式 WebView2 原生核心（包名保留历史）：共享 Environment、独立 Controller、隔离 UserDataFolder、页面读取、进程内 CDP、安全导航与资源测量 | 注册 Agent 工具、直接 SQL、调用模型、记录页面内容、执行 Wails 窗口停靠、开放远程调试端口 |
| `docgen` | 文档中间表示（IR）与限制校验、内置主题与用户模板处理、DOCX/XLSX/MD/HTML/TXT 纯 Go 渲染、可选 LibreOffice/ReportLab PDF 与 python-pptx 后端编排、渲染自验 | 直接 SQL、写 Wails DTO、自行打开工作区路径或发起网络请求、import `tools`/`services`/`agent`/`storage`/`artifact`/`eventbus`、引入 CGO/AGPL 依赖 |
| `services` | Wails Service：参数校验、DTO 转换、调用领域包 | 直接 SQL、直接调模型、写领域规则 |
| `agent` | Run 生命周期、ReAct 循环、预设、Goal/子智能体、续作上下文与执行检查点 | import `services`、直接 SQL |
| `workitem` | 会话任务与工作项状态、归属校验和旧清单兼容；续作按工程契约 §5.7 实施 | 直接 SQL、绕过任务归属跨 Run 读写 |
| `provider` | ChatModel 创建、缓存和连通性测试，模型协议与账户认证、账号模型目录、嵌入客户端与请求计量 | 知悉会话概念 |
| `tools` | 工具注册、白名单、审批、守卫链 | 调用模型、直接 SQL |
| `tools/builtin` | 单个工具实现（InvokableTool） | 跨工具共享状态 |
| `hooks` / `skills` / `memory` | 各自领域的加载与执行 | 相互依赖（经 agent 编排） |
| `storage` | 数据访问唯一入口 | 业务逻辑、事件发布 |
| `eventbus` | topic pub/sub | 知悉具体事件语义 |
| `events` | 事件类型与 payload 定义 | 逻辑代码 |
| `remote` | IM 远程控制：飞书长连接 inbound 监听、指令白名单执行、outbound Webhook 回推 | import `services`、直接 SQL |
| `secret` | Keychain 读写（含内存回退） | 缓存明文超进程需要 |

## 4. 前端结构职责

| 目录 | 职责 | 禁止 |
|---|---|---|
| `api/` | 重新导出生成绑定 + 事件订阅封装 | 手写调用协议 |
| `views/` | 页面级组件（路由目标） | 直接调绑定（经 store/api） |
| `components/` | 可复用展示组件 | 持跨页面状态 |
| `stores/` | 跨组件状态与动作 | UI 细节（样式归组件） |
| `theme/` | 设计令牌（唯一事实来源） | 组件内写死色值 |

## 5. 新增包的流程（MUST）

1. 确认现有包无法承载（工程契约 §2 复用优先）。
2. 在本文目录树登记包名、职责、禁止项。
3. 提交信息 scope 用新包名，并在 body 说明新增理由。
