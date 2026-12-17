# 项目工具链系统性审计报告

> - 审计日期：2026-12-17（Asia/Shanghai）
> - 代码基线：`main` 分支 `8985ace`，以及审计时工作树中尚未提交的项目工具链整改代码
> - 审计范围：项目根目录识别、包管理器检测、Agent 提示注入、Shell 前置校验、验证证据记录与相关测试
> - 审计方式：规则核对、调用链阅读、边界用例推演、针对性测试和现有构建/测试结果复核
> - 状态：审计完成；PTC-02 已随本次工具链提交修复，PTC-06 已完成回归验证，其余 P0/P1 问题待整改
> - 关联设计：[项目工具链识别与命令前置校验](project-toolchain-design.md)

## 1. 结论摘要

walle 已经具备解决“跨项目维护时猜包管理器、猜执行目录、把无效调用记为验证通过”问题的基础框架：项目标记检测、系统提示注入、Shell 启动前拒绝和未启动回执都已落地，方向正确。

但当前实现还不能视为系统性问题已经解决。主要缺口集中在三处：

1. **验证证据缺少执行目录身份**：相同命令在不同目录执行时，可能被归入同一个验证项。
2. **项目识别与 Shell 解析存在边界绕过**：monorepo 子包不继承父级包管理器，多种常见命令形式无法静态识别。
3. **失败与纠正路径仍有缺口**：项目扫描失败被静默吞掉；包管理器纠正建议的目录重复问题已修复，但其他解析边界仍需继续收紧。

此外，审计时 Git 暂存区处于不一致状态，直接提交会破坏 Node 项目锁文件与包管理器声明的一致性，应先修复再提交。

## 2. 判定依据与边界

本报告以以下规则为依据：

- [.rule/project-charter.md](../.rule/project-charter.md)
- [.rule/engineering-contract.md](../.rule/engineering-contract.md)，重点为 §9.1～§9.3 的检查与验证证据要求
- [.rule/package-structure.md](../.rule/package-structure.md)
- [docs/project-toolchain-design.md](project-toolchain-design.md)

本次不是全仓逐行审计，也没有对所有 Shell 方言做穷举测试。文中“代码路径确认”表示实现和调用关系已经核实；“维护性判断”表示风险来自设计边界或扩展性，不等同于已经发生的事故。文件行号对应审计时工作树，后续代码变化时优先按函数名定位。

## 3. 发现总览

| 编号 | 优先级 | 发现 | 证据类型 | 状态 |
|---|---|---|---|---|
| PTC-01 | P0 | 验证证据没有记录 `cwd` 或项目身份 | 代码路径确认 | 未整改 |
| PTC-02 | P0 | Git 暂存区缺少 pnpm 锁文件和包管理器声明 | Git 状态确认 | 已修复 |
| PTC-03 | P1 | monorepo 子包不继承父级包管理器 | 代码路径确认 | 未整改 |
| PTC-04 | P1 | Shell 解析遗漏多种可绕过形式 | 代码路径确认 | 未整改 |
| PTC-05 | P1 | 项目扫描失败被静默吞掉 | 代码路径确认 | 未整改 |
| PTC-06 | P1 | 包管理器纠正建议可能不可执行 | 代码路径确认 | 已修复并回归通过 |
| PTC-07 | P2 | Node 之外的生态主要停留在标记识别 | 设计边界判断 | 待通用化 |
| PTC-08 | P2 | 每轮全量扫描缺少缓存与失效策略 | 维护性判断 | 待优化 |

## 4. 发现详情

### PTC-01：验证证据没有记录 `cwd` 或项目身份

**证据**

- [internal/storage/run_result_repo.go](../internal/storage/run_result_repo.go) 的 `RunValidation`（第 23～37 行）和 `runValidationColumns`（第 76～77 行）没有 `cwd`、工作区或项目标识字段。
- [internal/tools/builtin/shell_exec.go](../internal/tools/builtin/shell_exec.go) 的 `shellValidation`（第 181～221 行）只比较 `validation.Commands[itemID]` 与 `in.Command`，不比较执行目录。
- [internal/tools/task_effect.go](../internal/tools/task_effect.go) 的 `recordedValidationScope`（第 333～364 行）只使用 `PlanID + PlanVersion + ItemID` 生成验证作用域。

**影响**

相同字符串 `pnpm test` 在 `frontend/` 和另一个项目中可能代表不同验证动作。当前系统只能证明“某条命令字符串执行过”，不能证明“在哪个项目目录执行过”。这会削弱验证证据的可信度，也可能让后续回放、去重或审计产生误判。

**整改建议**

- 在验证输入和持久化证据中增加规范化后的工作区相对 `cwd`；必要时增加稳定的项目身份。
- 验证项匹配同时考虑命令、目录和项目身份，不能只比较命令字符串。
- 对历史数据保留兼容语义，但新记录必须能够区分目录。
- 在任务完成证据和 Run 结果 DTO 中展示实际执行目录。

**验收方向**

覆盖同一命令在两个目录分别执行的场景，确认两条证据可以独立存在；覆盖命令相同但目录不同的错误匹配，确认不会错误记为验证通过。

### PTC-02：Git 暂存区曾处于不一致状态（已修复）

**审计时快照**

- `frontend/package-lock.json` 的删除已暂存。
- `frontend/package.json` 的修改未暂存。
- `frontend/pnpm-lock.yaml` 尚未跟踪、未暂存。

**影响**

如果此时直接提交，会出现“删除 npm 锁文件，但没有加入 pnpm 锁文件和 `packageManager` 声明”的中间状态，破坏项目工具链事实的完整性。

**整改建议**

重新检查本轮全部相关改动，将 `frontend/package.json`、`frontend/pnpm-lock.yaml`、`frontend/package-lock.json` 删除以及工具链代码、测试和文档作为同一原子变更审核后再提交。不要把 `.cache/`、构建产物和无关计划文档带入提交。

**验收方向**

提交后 `packageManager` 声明、pnpm 锁文件和删除 npm 锁文件三者一致；从干净工作区执行 `pnpm install --frozen-lockfile`、`pnpm --dir frontend build` 和 `pnpm --dir frontend test` 均通过。

**修复结果**

本次提交将 `frontend/package.json`、`frontend/pnpm-lock.yaml`、`frontend/package-lock.json` 删除以及相关脚本和文档作为同一原子变更提交，消除了只删除 npm 锁文件的中间状态。

### PTC-03：monorepo 子包不继承父级包管理器

**证据**

- [internal/workspace/project_profile.go](../internal/workspace/project_profile.go) 的 `DetectProjectAt`（第 143～188 行）从目标目录向父目录查找，找到第一个包含项目标记的目录后立即返回。
- 如果子目录只有 `package.json`，既没有 `packageManager` 也没有锁文件，则子项目 `PackageManager` 为空。
- [internal/workspace/shell_command.go](../internal/workspace/shell_command.go) 第 85～87 行在 `profile.PackageManager == ""` 时直接放行。

**影响**

在 pnpm workspace 中，若根目录声明 pnpm、子包未单独声明包管理器，子包命令不会继承根级事实，可能再次放行 npm。模型提示中也会把子包显示为“包管理器未声明”。

**整改建议**

- 为 Node 项目定义明确的 workspace 继承规则：子包未声明时，可沿父目录查找最近的 Node 项目根并继承其包管理器。
- 区分“本目录直接证据”和“继承证据”，在提示和错误中注明来源。
- 当父级包管理器未知或冲突时保持未知，不强行猜测。

**验收方向**

构造“根目录 pnpm、子目录仅 package.json”的 monorepo，确认子目录命令继承 pnpm；构造根目录未知或多锁文件冲突场景，确认不会静默选择包管理器。

### PTC-04：Shell 解析遗漏多种可绕过形式

**证据**

[internal/workspace/shell_command.go](../internal/workspace/shell_command.go) 当前实现覆盖常见形式，但仍存在以下缺口：

- `packageManagerTargetDirectory`（第 120～141 行）只处理分离参数，如 `--dir frontend`，未处理 `--dir=frontend`、`-Cfrontend` 等等价形式。
- `nestedShellCommand`（第 299～316 行）未识别 `bash -lc`、`cmd /d /c` 等组合参数。
- `shellCommandTokenIndex`（第 250～273 行）遇到 `env` 时只跳过命令名，不跳过 `-i` 等参数，因此 `env -i npm ...` 可能不会被识别为 npm。
- `corepack pnpm ...` 等包装命令没有进入包管理器校验。
- 当前解析器不是完整 Shell 语法树，变量展开、别名和脚本内部命令不能全部静态确认。

**影响**

当 `shell_exec.cwd` 不直接位于目标 Node 项目内时，上述形式可能绕过包管理器冲突校验。不能将该解析器视为安全沙箱，只能把它视为高频错误的静态防护。

**整改建议**

- 优先覆盖常见且可静态识别的参数形式，尤其是 `--dir=`、`-C<dir>`、`bash -lc`、`cmd /d /c`。
- 对无法确定的包管理器命令采取保守策略：拒绝并提示改用明确目录和明确命令，而不是继续放行。
- 将解析器能力边界写入工具说明和测试，避免把“已覆盖若干形式”误解为“覆盖所有 Shell”。
- 后续可考虑按平台使用更完整的命令解析库，但仍需保留无法解析时的保守拒绝路径。

**验收方向**

为每种绕过形式增加表驱动测试；确认已知冲突会被拒绝，未知或不可解析形式不会静默按“无冲突”处理。

### PTC-05：项目扫描失败被静默吞掉

**证据**

- [internal/agent/project_context.go](../internal/agent/project_context.go) 第 10～13 行调用 `DetectProjects`，出错时直接返回空字符串。
- [internal/workspace/project_profile.go](../internal/workspace/project_profile.go) 的 `DetectProjects`（第 87～140 行）可能因工作区打开、目录遍历或项目标记读取失败而返回错误。

**影响**

系统提示中不会出现任何“项目检测失败”的信号，模型可能重新依赖默认经验选择 npm 或错误目录。失败从“可观测问题”退化为“无声降级”。

**整改建议**

检测失败时注入明确的降级提示：项目上下文不可用、不得默认包管理器、先通过 `dir_list`/`file_read` 核实标记，并给出可诊断的错误类别。不要把原始敏感路径或无关细节直接暴露给模型。

**验收方向**

注入扫描失败，确认系统提示包含明确的未知状态和核实步骤，而不是完全省略项目上下文。

### PTC-06：包管理器纠正建议可能不可执行（已修复）

**审计时证据**

[internal/workspace/shell_command.go](../internal/workspace/shell_command.go) 原先在已经使用目录参数算出目标项目后，仍把原参数拼接到建议命令中。例如 `npm --dir frontend run build` 会建议在 `cwd="frontend"` 下执行 `pnpm --dir frontend run build`，实际指向 `frontend/frontend`；npm 的 `--prefix` 参数也可能不适合直接复用到 pnpm。

**修复结果**

当前实现通过 `packageManagerArgsWithoutDirectory` 移除已经计入 `cwd` 的目录参数，统一输出“目标项目目录 + 最简替换命令”：

```text
cwd="frontend" + pnpm run build
```

[internal/workspace/project_profile_test.go](../internal/workspace/project_profile_test.go) 的 `TestValidateShellCommandSuggestionUsesSingleProjectDirectory` 覆盖 `npm --dir`、`npm --prefix` 和 `cd frontend && npm run build` 三种形式，断言建议中只出现一次项目目录。

**验收结果**

`go test ./internal/workspace ./internal/tools/builtin ./internal/agent` 退出码 `0`；内存 Keyring 模式下 `go test ./...` 全部通过。PTC-06 在本次复核范围内可视为已修复，PTC-04 的其他 Shell 解析边界仍需单独整改。

### PTC-07：Node 之外的生态主要停留在标记识别

**证据**

- [internal/workspace/project_profile.go](../internal/workspace/project_profile.go) 已能识别 Go、Rust、Python、Java、Docker、Ruby、PHP 等标记。
- 但 [internal/workspace/shell_command.go](../internal/workspace/shell_command.go) 的 `packageManagerExecutables`（第 9～14 行）只包含 npm、pnpm、yarn、bun。

**影响**

当前系统对 Python 虚拟环境、Java Gradle/Maven wrapper、.NET 等生态主要提供提示，不具备同等的执行前置校验。作为通用智能体工具，这会形成能力断层。

**整改建议**

先定义统一的“生态工具链策略”接口，再逐步接入：

- Python：解释器、虚拟环境、pip/poetry/uv 标记。
- Java：`mvnw`/`gradlew` wrapper 优先。
- .NET：`dotnet` 与全局配置。
- Rust：`cargo` 与 workspace 关系。

每个生态明确哪些可以自动检测、哪些只能提示、哪些未知时必须拒绝。

### PTC-08：每轮全量扫描缺少缓存与失效策略

**证据**

[internal/agent/engine.go](../internal/agent/engine.go) 在构建指令时调用 `projectContextInstruction(workspace)`（当前工作树第 1083 行附近），后者每次都执行完整 `DetectProjects`。检测器有深度、条目数和项目数上限，但没有跨轮缓存。

**影响**

大型 monorepo 或文件系统较慢时，每轮对话都会产生额外 I/O 和延迟。当前上限可以控制最坏成本，但不能消除重复扫描。

**整改建议**

按工作区身份和文件系统变更信号缓存检测结果；在项目标记、锁文件或 `package.json` 变化时失效。缓存必须保留“未知、截断、检测失败”状态，不能把失败缓存成空项目列表。

## 5. 已有基础

以下能力已经实现，整改时应保留而不是推倒重来：

- 工程契约已明确前端固定使用 pnpm，并要求记录实际命令、目录、退出码和结果摘要。
- `frontend/package.json` 已声明固定 pnpm 版本，pnpm 锁文件已存在。
- `workspace` 包能够扫描常见项目标记，并对 Node 包管理器进行显式声明/唯一锁文件检测。
- Agent 系统提示可以注入项目路径、类型、脚本和包管理器证据。
- `shell_exec.cwd` 已支持工作区相对目录，并在启动前进行目录校验。
- 已识别的 Node 包管理器冲突会在进程启动前拒绝，并通过 `ReportToolNotStarted` 记录“命令未启动”。
- 现有测试覆盖了显式 pnpm 声明、唯一锁文件、多锁文件未知、直接 npm/pnpm 冲突等基础场景。

## 6. 审计期间验证结果

以下为审计期间已取得的验证证据，不是对后续代码变更的替代验收：

| 检查 | 实际目录 | 命令 | 结果 |
|---|---|---|---|
| Go 构建 | 仓库根目录 | `go build ./...` | 通过 |
| Go 静态检查 | 仓库根目录 | `go vet ./...` | 通过 |
| Go 格式 | 仓库根目录 | `gofmt -l` | 无输出 |
| Go 全量测试 | 仓库根目录 | `WALLE_INSECURE_MEM_KEYRING=1 go test ./...` | 通过 |
| 前端类型检查与构建 | `frontend/` | `pnpm build` | 通过，Vite 转换 3076 个模块 |
| 前端测试 | `frontend/` | `pnpm test` | 266 个 Vitest 用例、18 个 Node 用例通过 |

默认凭据存储模式下，全量 Go 测试会命中当前 Windows 环境的 Keychain 内存资源错误；该问题与项目工具链整改代码无直接关系，但属于独立的环境可靠性问题，不能简单忽略。

## 7. 推荐整改顺序

1. **修复 PTC-02**：先保证 Git 暂存区和锁文件一致，避免提交不可复现的中间状态。
2. **修复 PTC-01**：为验证证据加入规范化 `cwd` 和项目身份，这是验证可信度的核心。
3. **修复 PTC-03**：建立 monorepo/workspace 的包管理器继承规则。
4. **修复 PTC-04**：继续收紧 Shell 参数解析；PTC-06 的纠正建议目录重复问题已在本次复核中修复。
5. **修复 PTC-05**：让检测失败在系统提示中显式可见。
6. **推进 PTC-07、PTC-08**：在核心闭环稳定后，再做生态策略化和扫描缓存。

## 8. 完成标准

只有同时满足以下条件，才能认为“跨项目工具链识别”已形成系统闭环：

- 任意受支持项目都能从文件标记得到可解释的包管理器和执行目录事实。
- 无法确定时保持未知并显式提示，不默认 npm。
- 已知冲突在进程启动前被拒绝，且回执明确为“未启动”。
- 验证证据能够还原实际命令、执行目录、退出码和结果摘要。
- monorepo 子项目能够正确继承或明确声明自己的工具链。
- 常见 Shell 包装和参数形式有测试覆盖，不可解析形式不会静默放行。
- 从干净工作区按锁定依赖完成构建和测试，提交内容可复现。
