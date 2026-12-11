# 项目代码坏味道分析记录

> - 分析日期：2026-12-10（Asia/Shanghai）
> - 代码基线：`7c706f929aaeafacf2f7c8dffce5ec6f25b33b6e`（`main`）
> - 修复验收日期：2026-12-11（Asia/Shanghai）
> - 状态：CS-01～CS-19 的代码修复及 Windows 原生场景验收已完成；非 Windows 进程树运行时与全仓基线格式限制见第 7.4 节
> - 范围：当前工作树中的 Go 后端、Vue 前端及相关测试，重点抽查运行引擎、计划、工具、插件和工作区链路

## 1. 分析结论与判定方式

当前问题主要集中在三个方面：关键持久化错误未进入失败处理，状态规则分散在多个层级，以及异步状态和界面副作用缺少统一入口。部分问题已经形成可复现的错误行为，其余属于代码路径明确的缺口或维护性风险。

本记录以 [.rule/project-charter.md](../.rule/project-charter.md)、[.rule/engineering-contract.md](../.rule/engineering-contract.md) 和 [.rule/package-structure.md](../.rule/package-structure.md) 为判定依据。文中整改与验收内容是建议，不构成新增工程规则或已批准的迁移方案。

分析采用代码阅读、调用链核对、现有构建与测试，以及两个前端问题的临时脚本验证。未逐行审计全仓，也未对所有故障条件进行注入或原生界面验收。文件行号对应上述代码基线；后续代码变化时可按函数名定位。

证据分为三类：

- **已脚本复现**：在当前代码和实际依赖上，通过隔离脚本观察到了问题行为；不代表已经完成原生应用验收。
- **代码路径确认**：实现与调用关系已核实，所述故障后果仍需专项故障注入或集成测试确认。
- **维护性判断**：存在职责、重复或耦合问题，不等同于已发生的功能故障。

优先级用于安排处理顺序：P1 优先处理数据与资源可靠性问题；P2 处理行为正确性及核心维护风险；P3 处理重复工作与性能优化。优先级不代表已确认的事故等级。

## 2. 发现总览

| 编号 | 优先级 | 发现 | 证据类型 | 当前状态 |
|---|---|---|---|---|
| CS-01 | P1 | 正文和计划终态的持久化错误被忽略 | 代码路径确认 | 代码已修复，验收见第 7 节 |
| CS-02 | P1 | 子进程输出先无界收集、后截断 | 代码路径确认 | 代码已修复，验收见第 7 节 |
| CS-03 | P2 | 计划旧查询或旧动作回包覆盖新修订 | 已脚本复现 | 代码已修复，验收见第 7 节 |
| CS-04 | P2 | grep 将部分搜索失败当成无匹配 | 代码路径确认 | 代码已修复，验收见第 7 节 |
| CS-05 | P2 | 插件重载失败留下部分注册表 | 代码路径确认 | 代码已修复，验收见第 7 节 |
| CS-06 | P2 | 领域状态规则分散在 Service 与存储层 | 规则偏离、维护性判断 | 代码已修复，验收见第 7 节 |
| CS-07 | P2 | runADK 同时承担过多职责并共享可变状态 | 维护性判断 | 代码已修复，验收见第 7 节 |
| CS-08 | P2 | Git 面板监听失效，Vue 类型检查存在缺口 | 已脚本复现、检查配置确认 | 代码已修复，验收见第 7 节 |
| CS-09 | P3 | 打开文件的副作用由多个层级重复执行 | 代码路径确认、维护性判断 | 代码已修复，验收见第 7 节 |

## 3. 发现详情

### CS-01：正文和计划终态的持久化错误被忽略

**代码证据**

- [internal/agent/engine.go](../internal/agent/engine.go)：`runADK` 内的 `flush`，第 1348–1361 行。正文和思考缓冲先被清空，随后 `MessageRepo.AppendPart` 的错误被忽略；第 1555 行仍可能提交成功终态。
- 同文件 `ConversationProgressVersion`，第 762–770 行，明确将 `plan_generation`、`compare` 分配到旧格式，因此正文问题存在实际入口。
- [internal/services/plan_service.go](../internal/services/plan_service.go)：`runImplementation` 第 462–468 行，忽略 `confirmed → done/cancelled/needs_update` 的写入错误；`failBeforeStart` 第 558–570 行也有忽略 Run 和 Plan 收尾错误的路径。

**影响与边界**

正文落库失败后，实时输出与 Run 终态仍可能显示成功，历史回读却缺少内容。计划写入失败时，Run 和 Plan 可能不同步，未结束计划也可能继续阻止后续操作。

新格式正文有 `conversationProgress` 的独立持久化保护，不能把旧格式正文问题扩大为全部聊天正文丢失。[PlanRepo.RecoverConfirmedFromRuns](../internal/storage/plan_repo.go) 第 347 行起提供启动恢复，能修复部分计划错位；当前证据不支持“永久无法恢复”的结论。

**规则关联**：工程契约 §4.1 禁止丢弃 error；相关终态处理还涉及 §5.5、§5.8 的持久化语义。

**处理建议与验收方向**：让刷新返回错误，保存成功后再释放缓冲；让终态失败可观测并可补偿。注入一次正文写入失败和一次计划终态写入失败，检查历史内容、Run/Plan 状态和错误通知，确认不会无声报告完整成功。补偿应区分并发冲突与真实存储失败，避免盲目重放。

### CS-02：子进程输出先无界收集、后截断

**代码证据**

- [internal/hooks/hooks.go](../internal/hooks/hooks.go)：`runCommand` 第 168–184 行使用 `bytes.Buffer`，命令结束后才截断为 16 KiB。
- [internal/plugin/executor.go](../internal/plugin/executor.go)：`execute` 第 70–72 行无界收集 stdout/stderr，第 95–98 行才截断 stdout。
- [internal/tools/builtin/shell_exec.go](../internal/tools/builtin/shell_exec.go)：第 112 行先调用 `CombinedOutput`，第 119–120 行才限制返回长度。

**影响与边界**

当前上限约束的是返回文本，不能限制执行期间的内存占用。持续大量输出可能在超时前造成显著内存增长甚至应用退出。此次未运行耗尽内存实验。

Windows 完全访问 Shell 已有 [shellJobOutput](../internal/tools/builtin/shell_managed_windows.go) 的有界输出实现，可作为复用思路；不能据此假定普通 Shell、Hook 和插件已经受到同样保护。

**规则关联**：工程契约 §10.1 要求 Hook/插件遵守输出限制。这里的缺口是限制未覆盖收集阶段，未发现据此绕过审批的证据。

**处理建议与验收方向**：采用有界 writer，超额数据继续排空或按明确策略中止，避免管道阻塞；保留超时、取消和真实退出结果。用受控的大输出进程验证内存不会随累计输出持续增长，并检查截断提示和取消行为。

### CS-03：计划旧查询或旧动作回包覆盖新修订

**代码证据**

[frontend/src/stores/plan.ts](../frontend/src/stores/plan.ts) 存在三个状态写入口：第 25–31 行 `upsert` 不比较修订号；第 34–49 行 `load` 只检查查询序号和当前会话，直接替换整个列表；第 91–105 行 `applyChanged` 又直接将事件中的状态和版本写入对象。

**已执行的脚本验证**

1. 使用实际 store，替换 `PlanService.ListPlans` 为可延迟返回的查询。
2. 发起查询并保持挂起。
3. 通过 `upsert` 写入同一计划的 `revision=2、status=confirmed`。
4. 让旧查询返回 `revision=1、status=awaiting`。
5. 观察到 store 回退为 `revision=1、status=awaiting`。

`loadSequence` 能过滤查询之间的乱序，不能过滤查询与动作回包之间的乱序。临时验证脚本未保存为仓库测试，后续需转为正式回归用例。

**影响与边界**：已确认计划可能重新显示待确认或显示旧版本。后端仍有版本与准入校验；现有证据支持界面错误和重复操作，不支持权限绕过结论。

**规则关联**：工程契约 §6.3 要求事件触发持久查询，并拒绝旧响应覆盖当前计划。

**处理建议与验收方向**：所有查询和动作回包经过统一的 `planId + revision` 合并入口，事件只触发回查并记录所需修订。覆盖查询与确认、细化、取消交错，以及会话切换、重复事件和旧事件等场景。

### CS-04：grep 将部分搜索失败当成无匹配

**代码证据**

[internal/tools/builtin/grep.go](../internal/tools/builtin/grep.go)：第 50–51 行忽略遍历错误；第 60 行忽略 `filepath.Match` 对非法 glob 的错误；第 88–89 行跳过读取失败；第 100–101 行在无结果时统一返回 `（无匹配）, nil`。

**影响与边界**

非法 glob 或不可读取的搜索内容可能被解释为“没有相关代码”。工具输出会进入模型判断，尤其影响只读调查和计划生成。二进制文件、超大文件、忽略目录属于已有的主动排除策略，不能把这些排除一并认定为错误。

**规则关联**：工程契约 §4.1 的错误传递要求。

**处理建议与验收方向**：提前校验 glob；区分完整无结果、部分搜索失败和无法执行搜索。覆盖非法 glob `[`、目标不可读和遍历中途失败，同时保留合法排除规则。此次未对这些故障条件进行工具级注入。

### CS-05：插件重载失败留下部分注册表

**代码证据**

- [internal/plugin/plugin.go](../internal/plugin/plugin.go)：`Registry.Reload` 第 93–110 行先清空 `byName`，再分批加载内置、用户与项目插件；任何一步失败都直接返回，已经写入的部分结果保留。
- [internal/services/plugin_service.go](../internal/services/plugin_service.go)：`ReloadPlugins` 第 113–120 行只有重载成功才触发 `OnReload`。

**影响与边界**

重载期间读者可能看到空或部分插件列表；重载失败后，插件注册表可能只更新了一部分，执行工具注册表则保留旧状态。这是快照替换和跨组件同步的问题，不是 map 缺少互斥保护。

**处理建议与验收方向**：在临时注册表完成全部扫描和校验，成功后一次替换；失败保留旧快照。测试无效 `plugin.json`、读取失败和并发查询，检查插件列表、提示词索引与执行工具身份保持一致。此次未做重载故障注入。

### CS-06：领域状态规则分散在 Service 与存储层

**代码证据**

- [internal/services/plan_service.go](../internal/services/plan_service.go)：第 184 行起决定可细化状态；`watchGeneration` 和 `runImplementation` 决定失败后的状态与 Run 到 Plan 的终态映射。`plan` 包提供 `TransitionAllowed` 等局部规则，但完整状态决策仍在 Service。
- [internal/storage/task_terminal_repo.go](../internal/storage/task_terminal_repo.go)：`finishTaskAttempt` 第 48–73 行决定任务进入 `needs_review`、`awaiting_plan` 或 `completed`，并核对完成证据。
- [internal/storage/task_operation_repo.go](../internal/storage/task_operation_repo.go)：`ResolveOperation` 决定操作结果的合法转换及任务恢复状态；[internal/workitem/recovery.go](../internal/workitem/recovery.go) 又负责恢复动作投影。

**影响与边界**

修改一条状态政策需要同时理解 Service、领域层、存储收尾和恢复投影，容易出现写入规则与读取投影不一致。存储层承担事务、条件更新和修订核验是必要职责，问题在于业务决策也被固定在其中。

**规则关联**：工程契约 §5.5、§7.1 要求计划状态机位于领域包；§5.7 要求 `workitem` 负责任务状态规则；包结构细则禁止 `storage` 承担业务逻辑。

**处理建议与验收方向**：在现有 `plan`、`workitem` 包收拢纯状态决策，通过不产生反向依赖的接口传递事务内事实与决策结果；存储保留原子提交和并发校验。用纯逻辑测试覆盖状态矩阵，再以 SQLite 集成测试验证事务、恢复和并发冲突。迁移不得拆散现有终态事务。

### CS-07：runADK 同时承担过多职责并共享可变状态

**代码证据**

[internal/agent/engine.go](../internal/agent/engine.go) 的 `runADK` 位于第 911–1561 行，约 650 行。内部同时处理错误与取消分类、任务证据、模型和预算包装、工具与 Hook 守卫、故障转移、ADK 装配、工具分片、正文持久化、计量和终态提交；闭包共享 `result`、`metrics`、`progress`、`fullText`、缓冲及工具跟踪状态。

**维护成本**

修改刷新、取消或计量逻辑，需要同时理解事件顺序、任务证据与终态约束。CS-01 的错误处理缺口隐藏在这一流程中。判断依据是多个变化原因及共享状态，不是单纯文件或函数行数。

旧格式路径还保留了创建后无人消费的 `ticker`（第 1346 行），而新格式使用独立的进度计时器。这体现了双轨流程的维护负担，不能推断普通聊天的定时保存整体失效。

**处理建议与验收方向**：在现有 `agent` 包内逐步拆出流消费、工具上下文装配和终态提交，保持 Engine 的编排职责。按一次只分离一个职责的方式推进，保留准备、认领、审批、事件与持久化顺序；用流分片、工具并发、取消、存储失败和终态回归验证行为。该项属于重构建议，没有函数长度的硬性规则依据。

### CS-08：Git 面板监听失效，Vue 类型检查存在缺口

**代码证据**

- [frontend/src/components/WorkspaceDiffPanel.vue](../frontend/src/components/WorkspaceDiffPanel.vue) 第 84 行：`watch(conversationStore.activeId, ...)` 接收到的是 Pinia 已解包的字符串，而非 getter/ref。
- [frontend/src/views/ChatView.vue](../frontend/src/views/ChatView.vue) 中 `WorkspacePanel` 使用 `v-show` 且无会话 key；同类 diff 标签切换会话时子组件可复用。
- [frontend/src/stores/gitdiff.ts](../frontend/src/stores/gitdiff.ts) 第 22–31 行在切换会话时清空结果，但上述 watcher 不会因此重新加载。
- [frontend/package.json](../frontend/package.json) 第 9 行只运行 `tsc --noEmit && vite build`；[vite-env.d.ts](../frontend/src/vite-env.d.ts) 将 `.vue` 声明为通用组件。检查 `tsc --noEmit --listFiles` 时，没有 `.vue` 文件进入类型检查。

**已执行的脚本验证**

用实际 Vue 依赖创建响应式对象，将字符串值传入 `watch`。输出了 `Invalid watch source`；启用 `immediate` 后，切换 ID 的回调计数仍为 1。脚本确认了监听机制失效；组件复用路径由代码核对，未执行 Windows 原生界面切换验收。

**影响与边界**：两个会话均停留 diff 标签时，切换后可能保持空白，直到手动刷新或组件重建。当前前端构建通过不足以证明 SFC 内部类型正确。

**规则关联**：涉及工程契约 §5.6 的会话工作区状态隔离及 §8.7 的真实界面验证；使用何种 Vue 类型检查工具属于建议，不是现有规则指定的实现。

**处理建议与验收方向**：使用 getter/ref 监听，或由 store 统一负责清空与加载；补充 Vue SFC 类型检查。增加同类标签跨会话切换、有效根变化和旧请求返回的回归，并在目标原生窗口验证。

### CS-09：打开文件的副作用由多个层级重复执行

**代码证据**

- [frontend/src/components/FileTreePanel.vue](../frontend/src/components/FileTreePanel.vue) 第 186–192 行先 `await fileStore.openFile`，再发出 `open-file`。
- [frontend/src/components/WorkspacePanel.vue](../frontend/src/components/WorkspacePanel.vue) 第 63 行打开标签，第 59–60 行的标签 watcher 再调用 `revealFile`，后者再次读取文件。
- [frontend/src/views/ChatView.vue](../frontend/src/views/ChatView.vue) 第 472–473、723–724 行也同时执行打开标签与显式 `revealFile`，与上述 watcher 的职责重叠。

**影响与边界**

首次打开新文件可能触发两次读取；部分入口还会并行读取。请求序号能拒绝迟到结果，不能消除重复 IPC、目录定位和文件读取。此次未测量真实磁盘或网络目录下的耗时，不能给出性能改善比例。

**处理建议与验收方向**：指定一个入口负责切换标签并读取文件，其他层只发送打开意图。覆盖文件树、代码路径和消息预览等入口，观察一次打开意图对应的实际读取次数，同时保留显式刷新能力。

## 4. 验证记录

以下结果来自本聊天上一轮代码分析阶段，代码基线与本记录一致。本轮新增文档后只复核内容、代码定位和链接，不重复执行完整构建与测试。

| 检查 | 工作目录 | 结果 |
|---|---|---|
| `go build ./...` | 仓库根目录 | 通过 |
| `go vet ./...` | 仓库根目录 | 通过 |
| `go test ./internal/...` | 仓库根目录 | 通过 |
| `npm test` | `frontend/` | 通过：40 项 Vitest 测试、13 项 Node 测试 |
| `npm run build` | `frontend/` | 通过；有大于 500 kB 的 chunk 警告 |
| CS-03 旧计划回包验证 | 前端实际 store + 替换后的 API | 状态回退已复现 |
| CS-08 监听机制验证 | 实际 Vue 依赖 | 无效监听已复现 |
| `tsc --noEmit --listFiles` 的 SFC 覆盖核对 | `frontend/` | 未发现 `.vue` 文件进入类型检查 |

Go 首次执行曾被本机临时目录配置中的无效路径阻断，使用仅对检查进程生效的 `GOTMPDIR` 重试后通过，未更改仓库配置或全局环境。前端两项临时验证脚本未归档为正式测试。

本次未进行存储故障注入、内存压力实验、插件重载故障注入、Windows 原生 GUI 验收或跨平台产物验收。现有测试全绿仅表明已有用例通过，不能证明本记录列出的边界已被覆盖。

## 5. 建议处理顺序

1. **先处理可靠性问题**：CS-01、CS-02。分别补齐关键错误传播与执行期输出限制，再验证存储失败和大输出条件。
2. **修复具体行为问题**：CS-03、CS-04、CS-05、CS-08。分别保留最小回归场景，验证状态修订、搜索错误、注册表替换和会话切换。
3. **在行为基线稳定后调整职责**：CS-06、CS-07。以模块内小步重构推进，维持事务、授权和恢复语义，避免同时改业务政策。
4. **统一重复副作用入口**：CS-09。完成读取次数核对后，再评估性能收益。

上述阶段是后续工作建议，本次未实施修复、依赖调整、绑定生成、数据库迁移或 Git 提交。后续改动仍按工程契约执行对应构建、测试和验收。

## 6. 后续跟踪

后续可按 `CS-xx` 编号关联 issue、修复提交和验证证据。关闭发现时记录实际修复范围、回归结果及残余限制；如果复核证据推翻判断，应注明理由并调整结论。

本记录保留分析时的事实与边界，不能代替 `.rule/`，也不能作为扩大工具权限、重写既有架构或修改冻结契约的授权。


## 7. 二次复核、修复提交与验收证据（2026-12-11）

前六节保留基线 `7c706f929aaeafacf2f7c8dffce5ec6f25b33b6e` 的分析原貌。二次复核扩展到 Run 恢复、会话任务、Provider、MCP、进程生命周期、产物和 Service 停机路径，新增 CS-10～CS-19。修复分支为 `fix/code-smells-2026-12-10`，共 18 个代码修复或重构提交，另有验收文档提交。

本节“代码已修复”表示实现和相应自动化回归已经落地，不表示所有目标平台、所有原生界面场景均已验收。未完成的验收保留在第 7.4 节，不以构建通过代替真实行为验证。

### 7.1 二次复核新增发现

| 编号 | 已确认的问题及证据 | 修复边界 |
|---|---|---|
| CS-10 | RAG 重嵌入先删除旧分块再写入新结果，模型切换与标记失效也不是同一事务；失败可能清空可用旧索引 | `storage.RAGRepo` 在一个事务内替换分块、文档状态和嵌入模型；失败保留旧索引 |
| CS-11 | 子代理按字面名称移除递归工具，`task*` 等通配展开后仍可能暴露 `task` / `task_batch` | 先展开注册表白名单，再按精确名称过滤递归和工作项工具，不扩大权限上限 |
| CS-12 | 插件 staging 进入共享注册表且缺少会话归属校验；固化与执行工具表可能部分同步 | staging 校验会话归属，不进入共享表；正式注册表候选完整后一次替换，同步失败返回错误 |
| CS-13 | Provider 保存/删除时 DB、Keychain、Registry 任一失败会留下不一致状态，缓存失效还波及其他 Provider | 保留旧 DB 并补偿，失败使目标模型及实例缓存失效，其他 Provider 不受影响 |
| CS-14 | MCP 更新采用删除后新建，配置可能丢失；同名工具覆盖及断开误删会破坏现有连接 | 单条条件 UPDATE、工具批量唯一注册、按注册快照条件删除，冲突失败并保留旧连接 |
| CS-15 | 文件目录和详情未按会话与有效目录代次隔离，目录失效后旧回包仍可能覆盖当前视图 | 以会话、目录、模式、错误和请求代次统一失效旧响应，不回退到默认根 |
| CS-16 | 产物列表、详情、保存和删除回包缺少统一的会话与选择代次校验 | 集中管理列表/详情请求，切换会话、产物、版本或关闭面板使旧 Promise 失效 |
| CS-17 | 取消、历史文本读取失败、后台任务/子代理/对比结果读取失败和 PDF 部分页失败可能被当作成功 | 仅 `done` 可返回成功；读取与解析错误显式传播；PDF 错误包含页码，CLI 取消不打印成功 |
| CS-18 | Hook、插件和普通 Shell 主要终止父进程，取消后后代仍可能存活并继续写入 | 统一受管进程树；Windows 使用进程树终止，Unix 使用独立进程组；保留完全访问 Job Object |
| CS-19 | 多类资源型 Service 操作绕过应用 `stopping` 门控，停机后仍可读写 DB、文件、Keychain 或启动执行 | 资源操作统一登记 Operation 并使用其上下文，后台收尾仍使用独立 `FinishContext` |

### 7.2 修复提交与回归证据

| 编号 | 修复提交 | 主要回归证据 |
|---|---|---|
| CS-01 | `0e26c28` | `TestLegacyTextPersistenceFailureDoesNotReportDone`、`TestPlanImplementationFinalizeFailureIsObservableAndRecoverable`；检查写入失败、错误事件与恢复对账 |
| CS-02 | `a1f3759` | `TestBoundedBufferNeverExceedsLimit`、Hook/Shell 大输出测试、`TestExecuteLargeJSONOutputReturnsExplicitError` |
| CS-03 | `257d6ec` | `frontend/src/stores/plan.test.ts` 覆盖查询/动作/事件交错、低修订回包和会话切换 |
| CS-04 | `917d78c` | `go test ./internal/tools/builtin -run TestGrep` 覆盖非法 glob、遍历/读取失败、无匹配与主动排除 |
| CS-05 | `cd8faa8` | `TestRegistryReloadIsAtomic`、插件注册表批量替换及执行工具同步回归 |
| CS-06 | `087cedd`、`f00dd8f` | Plan 纯映射、`TestDecideTaskTerminalMatrix`、`TestDecideTaskOperationMatrix`、SQLite/Engine 集成；真实装配取消回归发现并补齐 `RunOnce` 漏注入 |
| CS-07 | `4b24e38` | 流分片、工具调用、并发、取消、计量、持久化失败及 `go test ./internal/agent` 全量回归；流消费与工具上下文已分离 |
| CS-08 | `257d6ec` | `frontend/src/stores/gitdiff.test.ts` 覆盖会话/根切换和旧回包；`vue-tsc --noEmit` 已纳入生产构建 |
| CS-09 | `f28a619` | `useWorkspaceFile.test.ts` 验证一次打开意图一次定位；`file.test.ts` 验证目录作用域与旧响应失效 |
| CS-10 | `83e0280` | `TestRAGRepoReplaceEmbeddingRollback`、`TestRAGRepoSwitchEmbeddingModelRollback`、`TestReembedDocumentInsertFailureKeepsPreviousChunks` |
| CS-11 | `2fd6915` | 子代理通配、精确名称和权限交集测试，覆盖 `task*`、`Task*`、`*`、`mcp__*` |
| CS-12 | `cd8faa8` | staging 会话隔离、无效 manifest 保留旧快照、并发列表、固化后插件保留及同步失败回归 |
| CS-13 | `dfddc85` | Keychain/DB/Reload 失败补偿，以及 `TestInvalidateOnlyTargetProvider` |
| CS-14 | `442d9e7` | MCP 更新保留配置、同名连接冲突、断开条件删除、批量导入部分失败；前端构建通过 |
| CS-15 | `f28a619` | 目录失效、未绑定到绑定、跨会话及旧文件分页/读取回包测试 |
| CS-16 | `ffff909` | `useArtifactBrowser.test.ts` 覆盖延迟详情、会话切换、选择代次和保存/删除归属 |
| CS-17 | `b4136bc` | 取消、读取失败、PDF 部分页失败及 `cmd/walle` 回归；另完成第 7.3 节真实进程取消 |
| CS-18 | `7e63e3d` | Windows 原生进程树取消测试通过；`scripts/build.sh` 全目标构建通过；非 Windows 运行时仍未验收 |
| CS-19 | `6d565f2`、`e6dc69e` | `TestServicesRejectWhenStopping` 覆盖 21 类资源方法；`TestSendMessageKeepsRunAliveAfterAdmissionReturns` 修复准入 Operation 释放后误取消 Run 的回归，Service/App/Lifecycle 回归通过 |

### 7.3 已执行的验收

| 检查 | 结果与证据 |
|---|---|
| `go build ./...`、`go vet ./...`、`go test ./internal/...` | 通过；最后代码修复为 `e6dc69e`，合并提交为 `f4e32c2`；合并后的 `main` 复验通过 |
| 故障场景专项回归 | 正文写入失败、Plan 终态失败、RAG 插入/模型切换失败、插件无效重载、Provider/Keychain 失败、Hook/插件/Shell 超限输出、PDF 部分页失败均通过定向测试 |
| `go test ./cmd/walle -count=1` | 通过 |
| `npm test` | 13 个 Vitest 文件共 52 项通过；13 项 Node 测试通过 |
| `npm run build` | `vue-tsc --noEmit` 与 Vite 生产构建通过；保留约 1.48 MB chunk 警告，未将其视为失败或静默忽略 |
| `scripts/build.sh` | Windows amd64、Darwin amd64/arm64、Linux amd64 的 GUI/CLI 共 8 个产物构建通过 |
| 真实 `walle run` 取消 | 使用隔离数据目录和本地模拟 Provider，启动实际 `bin/walle-cli-windows-amd64.exe run`，收到流式正文后发送 Ctrl+Break；退出码 1、无“完成”文案，错误为 `context canceled`，持久状态为 `cancelled / user_cancelled` |
| Windows 原生计划 | 计划生成期间 A→B→A 切换后，A 正确恢复 v1 待确认状态，B 未显示该计划；随后实施 Run 显示完成 |
| Windows 原生 Git | A、B 均打开“当前工作区变更”后往返切换，标签保留且自动展示 `alpha.txt`、`nested/beta.txt`，不再停留空白 |
| Windows 原生文件 | 单次打开 `alpha.txt` 只出现一个文件标签并显示 `CS19_ALPHA_CONTENT`；调用次数由 `useWorkspaceFile.test.ts` 锁定 |
| Windows 原生产物 | 快速切换产物 A、B 后分别显示 `CS19_ARTIFACT_A`、`CS19_ARTIFACT_B`，没有旧内容覆盖当前选择 |
| Windows 原生失效目录 | 页头显示“目录不可用”，工作区展示原失效路径的系统错误，未显示其他目录文件或回退到默认根 |
| Windows 原生停止 | 收到 `CS19_CANCEL_BEGIN` 和后续流式片段后点击“停止生成”，显示“已停止”；继续等待后正文不再增加 |
| 修改文件格式 | 本次修改的 Go 文件 `gofmt -l` 无输出，`git diff --check` 通过 |
| 全仓 `gofmt -l main.go cmd internal` | 仍列出大量未修改的 CRLF 基线文件；本轮没有为追求零输出而全仓转换换行，因此不能宣称该项达到全仓零输出 |

真实 CLI 验收的首次失败揭示了 `app.New` 的 `RunRepo` 漏注入任务策略，原有单元测试绕过了完整装配。已新增 `TestAssembledRunOncePersistsCancellation`，先复现失败、修复后通过，并以真实进程再次验收。控制台信号测试本身也验证了 [Windows 对共享控制台进程组的要求](https://learn.microsoft.com/en-us/windows/console/generateconsolectrlevent)，未把信号未送达误判为产品取消成功。

原生停止验收初期还发现 CS-19 门控改造的回归：`ChatService.sendMessage` 的短准入 Operation 在返回时释放，连带取消 Engine 的父上下文，普通聊天在收到正文前即停止。诊断日志确认没有前端 `CancelRun` 调用；`TestSendMessageKeepsRunAliveAfterAdmissionReturns` 先复现 `Status: cancelled`，再以 `context.WithoutCancel` 保留准入上下文值并让 Engine 独立管理 Run 生命周期，修复提交为 `e6dc69e`。临时诊断日志未进入提交，最终原生输出中停止场景通过。

### 7.4 尚未完成的验收与限制

- **文件读取次数**：前端测试已证明一次打开意图只调用一次定位入口，原生窗口也验证了单次打开只产生一个文件标签和正确预览；未额外测量实际 IPC/磁盘读取次数。
- **非 Windows 进程树运行时**：仅完成跨平台编译；当前环境没有可用的 Linux/macOS 运行时，未验证 Unix 进程组后代退出，不宣称全平台运行时验收。
- **基线格式债务**：全仓 Go 格式零输出门槛仍受未修改 CRLF 文件影响；本轮只保证修改文件格式，不进行无关的大规模换行迁移。
- 本轮未修改冻结事件字段、数据库迁移或授权边界；修复分支已通过 `f4e32c2` 合并回 `main`，合并后 Go 全量检查、52 项 Vitest、13 项 Node 测试及四平台构建均通过。后续关闭上述限制时应追加实际场景、目标平台及可重复证据。
