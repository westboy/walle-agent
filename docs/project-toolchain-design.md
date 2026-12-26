# 项目工具链识别与命令前置校验

> 关联设计：[运行环境与项目上下文地图](runtime-project-context-design.md)

## 1. 背景

Agent 维护跨技术栈项目时，不能依赖模型记忆选择包管理器或执行目录。历史故障表现为：在仓库根目录运行前端命令、使用 npm 代替 pnpm，并把未实际执行的验证记为通过。

本机制把项目事实、命令准入和验证证据分开处理：

- 项目事实由 `workspace` 领域包从标记文件检测。
- 每次 Run 创建 ADK Agent、组装系统提示时重新检测并注入结果。
- `shell_exec` 在进程启动前校验目录与包管理器。
- Phase 4A 通过 `internal/hostprobe` 确认项目所需 CLI 是否可执行，并对已知不可用工具在启动前拒绝。
- 工程契约要求汇报实际命令、目录、退出码和结果摘要。

## 2. 项目画像

`internal/workspace/project_profile.go` 在工作区受限深度内扫描常见标记，跳过 `node_modules`、`vendor`、`dist`、`target` 等依赖和产物目录。

当前识别：

| 类型 | 标记 | 提供的执行事实 |
|---|---|---|
| Node | `package.json` | 项目路径、脚本名、包管理器 |
| Go | `go.mod` / `go.work` | 常用 build/vet/test 命令 |
| Rust | `Cargo.toml` | 常用 cargo 命令 |
| Python | `pyproject.toml` / `requirements.txt` / `Pipfile` | 项目路径与标记 |
| Java | `pom.xml` / Gradle 文件 | 常用测试命令 |
| 其他 | Makefile、Taskfile、Docker、Ruby、PHP 等 | 项目路径与常用命令 |

Node 包管理器按以下优先级确定：

1. `package.json.packageManager` 的显式声明。
2. 唯一锁文件：`pnpm-lock.yaml`、`yarn.lock`、`bun.lock`、`package-lock.json`。
3. 未声明且无法唯一确认时保持未知，不默认猜测。

发现多个锁文件时保留未知并给出警告，要求先清理冲突，而不是静默选择某一个。

## 3. Agent 提示注入

`internal/agent/project_context.go` 调用检测器，并把以下信息加入系统提示：

- 项目相对路径。
- 项目类型。
- 包管理器及其证据来源。
- 可用脚本名和常用命令。
- 使用 `shell_exec.cwd` 进入子项目的要求。
- 未知项目先检查标记、不得默认 npm 的约束。

模型需要目录细节时可按需调用 `project_map`；地图只提供有预算的目录元数据，不读取文件正文，也不替代 `shell_exec` 的目录与包管理器前置校验。

提示只注入脚本名和受控生成的命令，不注入 `package.json` 中任意脚本正文，降低项目文件内容对系统提示的污染风险。

## 4. Shell 前置校验

`shell_exec` 新增可选 `cwd` 参数：

- 默认使用工作区根目录。
- 只接受工作区相对目录。
- 目录规范化和符号链接复核后设置为进程启动目录。
- 越界、绝对路径或链接逃逸返回可纠正的工具拒绝。

`internal/workspace/shell_command.go` 在进程启动前解析常见命令段，支持：

- `cd frontend && pnpm build`。
- `pnpm --dir frontend build` / `pnpm -C frontend build`。
- `npm --prefix frontend run build`。
- `sh -c`、`bash -c`、PowerShell 与 `cmd /c` 的常见嵌套形式。
- 环境变量前缀和 `sudo`、`env`、`command` 等常见包装。

检测到 pnpm 项目却调用 npm 的项目命令时，返回：

- 冲突的项目路径。
- 项目声明的包管理器及证据。
- 建议的执行目录和替换命令；目录参数已计入 `cwd` 时从建议命令中移除，避免重复拼接项目路径。

校验失败通过 `ReportToolNotStarted` 记录“未启动”回执，不把拒绝伪装成命令执行失败或结果未知。

对白名单内的已知可执行名称，`shell_exec` 还会调用 `hostprobe` 做快速 `LookPath` 复核。只有所有候选均确认不可用时才拒绝；未知命令、Shell 内建命令和 `./gradlew` 等包装脚本保持既有行为。版本探测与执行前检查分离，执行前检查不重复运行版本命令。

会话级完全访问保留宿主目录语义；工作区内已识别项目的包管理器冲突仍会被校验。

## 5. 验证与边界

本机制不试图成为完整 Shell 沙箱，也不解析任意脚本语言。它解决的是高频、可静态识别的项目工具链错误：

- 不自动执行安装命令。
- 不代替审批链。
- 不绕过工作区与完全访问权限。
- 不把未知项目强行映射到某一包管理器。
- 不保证识别所有小众构建工具；未知项目应先读取 README 和构建文件。

工程契约 §9.3 进一步要求验证汇报记录实际命令、目录、退出码和结果摘要，未执行或无法确认的验证必须标记为未验证。
