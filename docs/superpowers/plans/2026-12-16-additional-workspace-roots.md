# 只读附加工作区 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

> **状态**　待实施。本文列出的代码、规则、迁移、绑定及验收记录都是后续工作。勾选前须有对应的测试或原生验收结果。

**目标**　让桌面用户显式授权 `_hlc` 等链接指向的真实目录，在当前会话右侧浏览，并供普通聊天与手动续作的三个只读工具使用。保持主根、Shell 审批、Git、任务基线、计划及完全访问原有边界。

**依据**　[只读附加工作区设计](../specs/2026-12-16-additional-workspace-roots-design.md)规定行为、数据结构和失败语义。[工程契约](../../../.rule/engineering-contract.md)为唯一主规则。按 Task 1–7 推进，先修规则，再开放能力。中间版本的入口默认关闭，直到对应的身份复核、撤销、隐私和测试全部就绪。

**技术范围**　Go 1.26、现有 `os.Root`、`x/sys/windows`、SQLite、Eino 守卫、Wails v3、Vue 3、Pinia 和 Vitest。先复用现有能力，不新增平行分层。下列文件名为建议落点，平台与业务验收要求以设计和工程契约为准。

## 交付顺序与不变约束

| 阶段 | 交付 | 通过条件 |
| --- | --- | --- |
| 1 | 规则与现有基线 | 独立的规则修订明确项目外只读例外、风险及回退 |
| 2 | 平台目录识别 | Junction 与真实目录识别为同一身份，原主根仍拒绝越界 |
| 3 | 会话授权和生命周期 | 后端预检、可信确认、事务登记、撤销与重启复核闭环 |
| 4 | 统一只读访问及服务 | UI 和工具可共用受限读取，撤销能控制在途请求 |
| 5 | 文件面板 | 根选择、搜索、标签、Markdown、分页及迟到回包隔离 |
| 6 | Agent 和诊断 | 限定来源、快照交集、Hook 保护、日志和轨迹验证通过 |
| 7 | 原生验收与回退 | Windows 实际运行、跨平台验证、历史升级与关闭功能演练留证 |

- 先写能复现行为的测试，单元测试不启动数据库。涉及持久化、审批、Hook、消息和恢复的测试使用隔离 `WALLE_DATA_DIR`、临时目录、模拟模型和本地模拟服务。真实文件与真实进程只使用受控样例。不得以 mock 透传代替权限、状态、业务记录或文件事实断言。
- 所有平台专用函数提供其他平台实现或明确拒绝。保留现有主根 API，禁止临时替换 `WorkspacePath`。新增可选事件字段保持兼容，绑定只由 Wails 生成。跨包依赖方向遵守[包结构细则](../../../.rule/package-structure.md)。
- 每次提交前执行文末“提交检查”。先验证失败，再实现并跑回归，禁止提交未通过的中间状态。每次只暂存本任务文件。不得混入其他工作区改动、测试目录或凭据。

### Task 1　独立修订规则与固定基线

**规则文件**　`.rule/engineering-contract.md`、`.rule/contract-index.md`。规则提交只含这两份文件。复用现有包，不向 `AGENTS.md` 添加规则。

- [ ] **1.1 核对冲突。** 当前 §10.1 将项目外访问限定在 §10.2 的授权范围内。按[项目宪章](../../../.rule/project-charter.md) §7 将设计 §8 的新增条款写清楚，限定桌面用户授权、真实目录、会话、三个只读工具和右侧文件服务。写明模型可见信息、权限风险、失效与回退，保留单轮完全访问独立。
- [ ] **1.2 同步契约。** 在 §5.4、§5.6 明确关闭项目时一并撤销附加授权，保持主根原语义与 §10.2 完全访问撤回流程。在 §5.7–5.8、§6、§10.1–10.2 对齐续作、进度摘要、兼容事件和权限限制，更新主题及关键词索引。按工程契约 §11.2 独立提交 `docs(rule): 明确会话附加工作区只读授权`。修订生效前不实现项目外放行路径。
- [ ] **1.3 建立基线。** 在临时工作区运行以下现有用例，确认主根隔离、Junction 写保护及规划观察者行为。核实旧库迁移和实际 Windows 环境。按设计 §1.1 记录旧实现行为，区分复现与验收。

```bash
WALLE_INSECURE_MEM_KEYRING=1 go test -count=1 -v ./internal/workspace ./internal/services ./internal/tools/builtin \
  -run 'TestResolverModes|TestFileServiceUsesConversationWorkspace|TestFileServiceConcurrentConversationIsolation|TestFileWriteJunctionRejectsOutsideTarget|TestPlanningToolsRecordActualWorkspaceReads'
```

### Task 2　统一目录身份和链接识别

**新增**　`internal/workspace/directory_identity_{windows,unix,other}.go`、对应的平台链接识别文件及测试。

**修改**　`internal/workspace/workspace.go`、`internal/agent/task_directory_{windows,unix,other}.go`。参考 `internal/tools/file_path_evidence_windows.go`，公共能力由 `workspace` 提供，避免 `workspace` 反向依赖 `tools`。

- [ ] **2.1 先做 Windows 失败用例。** 以临时主根、共享目录和两个不同的 Junction 作为样本。对照 `ReadDir` 的类型、`CanonicalizeDirectory` 的路径键和真实目录身份。断言无需 `ModeSymlink` 也能显示 Junction，两个别名和手选目录产生相同真实身份与路径键，枚举阶段不读取目标。
- [ ] **2.2 下沉身份函数。** 为路径和打开的目录句柄提供核验能力。Windows 使用最终路径、卷及文件身份，Linux/macOS 使用设备号与 inode。保留原 agent 包装和旧身份字符串，补齐 `linux || darwin`、`windows` 及其余平台的构建约束。用已有任务身份样本验证升级不会导致原任务全部需要重检。
- [ ] **2.3 区分入口。** 列表仅检查条目元数据，预检才在已验证的来源根内定位父目录和指定条目。支持普通链接与可证明的目录 Junction。测试未知重解析点、普通文件链接、断链、循环、路径别名、设备路径和检测失败。禁止把 `ModeIrregular` 一律视为链接，禁止切换全局 `winsymlink`。
- [ ] **2.4 覆盖竞态。** 在候选核验与打开之间替换同名目录，比较实际打开句柄与登记身份。使用同步点控制时序，禁止靠睡眠碰运气。重解析或真实路径无法证明时必须拒绝。主根原路径解析和文件写入越界保护继续通过。

```bash
go test -count=1 -v ./internal/workspace ./internal/agent ./internal/tools/builtin \
  -run 'DirectoryIdentity|TaskWorkspaceIdentity|WorkspaceLink|Junction|CanonicalizeDirectory|WorkspaceRoot'
```

### Task 3　建立两阶段授权和撤销生命周期

| 层次 | 主要文件 | 交付 |
| --- | --- | --- |
| 存储 | `internal/storage/migrations/0034_conversation_workspace_roots.sql`、`workspace_root_repo.go`、`project_repo.go` 及对应测试 | 两张表、条件唯一索引、事务和预期修订 |
| 领域 | `internal/workspace/additional_roots.go`、`workspace.go`、`additional_roots_test.go` | 预检、快照、重叠判定、引用消费、失效和撤销 |
| 服务与装配 | `internal/services/project_service.go`、`workspace_root_service_test.go`、`chat_service.go`、`internal/app/app.go`、桌面确认回调 | 服务入口、窗口归属、生命周期、共享依赖 |
| 事件 | `internal/events/stream_event.go`、既有 `eventbus` 发布入口 | 提交后发送 `workspace_roots_changed`，不含宿主路径 |

- [ ] **3.1 存储先行。** 按设计 §4 实现追加迁移。检查 `0033` 任务工作区修订和其他并行迁移，`0034` 已占用时使用下一可用编号。测试空库、旧库升级、重复启动、外键级联、并发同目录登记、别名冲突、撤销后重加、终态不逆转与事务回滚。主根不产生附加记录。
- [ ] **3.2 首先拒绝无资格来源。** 校验会话、主根模式和身份、项目状态及受信桌面入口。测试未绑定、项目关闭、主根替换、`legacy` 默认目录变化、跨会话 ID、伪造来源和不可访问目录。主根失效不应妨碍用户撤销旧授权。
- [ ] **3.3 实现预检。** 手选与链接入口互斥。覆盖设计 §3.2 所有重叠关系，包含同名不同父目录、路径前缀相似但互不包含、同目标双别名与嵌套根。预检后不产生可用根，记录零正文读取、零模型调用。短时引用只放内存，有效期 2 分钟，使用可控时钟测试过期。
- [ ] **3.4 确认与登记。** 复用应用层原生确认模式，确认内容取自服务端快照，默认取消。测试取消、同一引用并发使用、窗口切换、用途变更、预检后换目标、确认中关项目、提交失败。两份独立同目标确认只产生一个活跃根。绝不据旧引用复活撤销记录。
- [ ] **3.5 生命周期。** 将 `ProjectRepo.SetClosed` 的单条更新扩展为事务，关闭项目时一并撤销所属会话的附加授权。保留现有完全访问的关闭门控。检查项目重开、会话删除、应用停机、异常后重启和仅一个附加目录失效。持久化更新按会话修订排序。事件仅在提交后发出，失败不能报告成功。
- [ ] **3.6 装配。** 在 `internal/app/app.go` 给现有共享 Resolver 注入 Repo、项目状态和授权管理能力。由 ProjectService 提供 `ListWorkspaceRoots / PrepareWorkspaceRoot / ConfirmWorkspaceRoot / RevokeWorkspaceRoot`。不得暴露直接传路径即可登记的接口。CLI、远程和模型工具无确认回调或变更权限。重新生成绑定并核实 DTO。

```bash
WALLE_INSECURE_MEM_KEYRING=1 go test -count=1 ./internal/storage ./internal/workspace ./internal/services ./internal/app \
  -run 'WorkspaceRoot|AdditionalRoot|CloseProject|ProjectConversation|FullAccess'
wails3 generate bindings -ts -d frontend/bindings ./...
```

### Task 4　建立受限读取对象并接入 FileService

**涉及文件**　`internal/workspace/read_root.go`、`read_policy.go` 及测试，`internal/services/file_service.go`、`file_service_test.go`、`file_service_workspace_test.go`、`workspace_root_service_test.go`。核对 `file_service_open.go` 仍限定主根。

- [ ] **4.1 拆分元数据和访问能力。** `ListRoots / ResolveRoot` 只展示，`ResolveAbsolutePath` 只定位。`OpenReadRoot` 按设计 §5 验证会话、主根身份、项目、授权 ID 和单根修订。打开独立 `os.Root` 并基于同一对象的目录句柄核验最终路径和身份。读取方只能得到有界、只读、可关闭的访问对象。
- [ ] **4.2 验证路径边界。** 新版方法要求显式 `primary` 或活跃根 ID，旧方法只代理主根。拒绝空 ID、伪造或过期修订、跨会话 ID、绝对 UI 路径、上级逃逸、附加根内再跳转链接和无权限目标。缺少解析器时附加访问直接失败。禁止用错误字符串判断越界，禁止失败后回退。
- [ ] **4.3 同时测试准入和交付。** 在打开前、句柄取得后、遍历中、分页中及交付前暂停请求，分别触发撤销、关闭项目、目录替换、会话删除、应用停机。验证新请求被拒绝、派生句柄回收、未交付正文被丢弃、无关会话不中断。模拟撤销落库失败，确认本进程保持阻断且界面不会收到成功通知。
- [ ] **4.4 为 UI 与 Agent 提供同一读取策略。** 逐项覆盖设计 §7.3 的排除列表与预算。检查目录枚举、文件名搜索、直接点读、递归及单文件 grep。加入二进制、超长单行、读取时文件增长、跨页、达到上限前后一个单位、大目录和取消场景。禁止先无限读取再截断输出。
- [ ] **4.5 暴露服务。** 按设计 §6.1 增加 `ListDirectoryAtRoot / ReadFileAtRoot / SearchFilesAtRoot`，响应包含根 ID 和单根修订。链接元数据、分页下一行号 `nextOffset`、停止原因和稳定错误码经 DTO 传递。Junction 和符号链接都要设置界面链接标记。保留 `ListDirectory / ReadFile / SearchFiles` 行为。Git、历史、外部编辑器和终端不接受附加根作为目标。重新生成并检查绑定。

```bash
WALLE_INSECURE_MEM_KEYRING=1 go test -count=1 ./internal/workspace ./internal/services \
  -run 'ReadRoot|RootReadPolicy|FileService|WorkspaceRoot|AdditionalRoot'
wails3 generate bindings -ts -d frontend/bindings ./...
```

### Task 5　接通文件面板、标签和全部跳转来源

**新增**　`frontend/src/components/WorkspaceRootSelector.vue`、`AddWorkspaceRootDialog.vue` 和相应测试。以下路径相对 `frontend/src/`。桌面最终确认由应用层负责，前端选择器不自行授予权限。

| 改动范围 | 必须保持的行为 |
| --- | --- |
| `api/index.ts`、`stores/project.ts`、`stores/conversation.ts` | 从生成绑定导出 API、目录选择、预检和确认、按会话与修订消费状态事件 |
| `stores/file.ts`、`stores/workspace.ts` | 文件缓存、标签 ID 和请求上下文绑定根，保留原会话草稿、附件、Run、产物和主根状态 |
| `composables/useWorkspaceFile.ts`、`useFileSearch.ts` | 文件打开、目录定位、Markdown 链接、搜索防抖及迟到回包 |
| `components/FileTreePanel.vue`、`WorkspacePanel.vue`、`WorkspaceTabs.vue`、`views/ChatView.vue` | 从条目到标签都传递 `WorkspaceFileRef`，包含搜索命中、加载更多和导航恢复 |
| `MessageOutputs.vue`、`RunResultPanel.vue`、`TaskOverviewResults.vue`、`WorkspaceDiffPanel.vue`、`ChatHeader.vue`、`composables/directoryMenu.ts` | 审阅全部主根入口。旧路径默认主根，禁用针对附加根的外部操作，不影响原主根操作 |

- [ ] **5.1 先写交互测试。** 两个根均有 `README.md`，同时打开后内容、路径、选中态和分页互不覆盖。根内 Markdown 相对链接和锚点留在原根，越界链接拒绝。附加根处于选中状态时，历史 Run、消息输出、Git 和任务证据仍打开主根文件。
- [ ] **5.2 实现添加流程。** 区分手选目录、点击 Junction、普通链接和不受支持的条目。展示设计 §2 的真实目标、会话、跨重启期限、模型传输及撤销边界。预检和取消不读文件。独立打开新工作区时再次核对该用途，不顺带授权原会话。切换会话后的旧确认不得切走当前根。
- [ ] **5.3 实现请求隔离。** 覆盖搜索防抖、目录加载、标签关闭再开、迟到分页、同名不同根、同路径撤销再加、乱序或遗漏事件、窗口重新激活。使用服务端 `nextOffset` 续读，不根据拼接后的正文推算页码。旧回包不能覆盖新状态。撤销后移除受影响标签与缓存，不把旧路径交给主根重读。
- [ ] **5.4 确认界面一致性。** 只读标识、禁用原因、取消和失败恢复在根选择器、树、标签和菜单一致。遵守现有主题与键盘交互，验证窄窗、长路径、重名根和空状态。未完成 Task 6 前，不对用户宣称模型读能力已经开放。

```bash
(cd frontend && npx --no-install vitest run src/stores/file.test.ts src/stores/workspace.test.ts \
  src/composables/useFileSearch.test.ts src/composables/useWorkspaceFile.test.ts src/components/FileTreePanel.test.ts)
(cd frontend && npm test && npm run build)
```

### Task 6　接入普通聊天与隐私保护

**涉及文件**　`internal/services/{chat_service.go,conversation_task_service.go}`、`internal/agent/{engine.go,run_tools.go,task_auto_continue.go,run_stream.go}`、`internal/tools/{guard.go,file_tool_path.go,workspace_observer.go}`、`internal/tools/builtin/{file_read.go,dir_list.go,grep.go,file_write.go}`、`internal/ptc/runtime.go`、`internal/trajectory/recorder.go`。检查 `internal/hooks/hooks.go`、审批事件与其他直接发布入口。以对应领域、工具、服务及集成测试覆盖。

- [ ] **6.1 先保护数据流。** 用模拟路径和正文标记复现普通工具事件在诊断开启时的原有留存。将保护判定提前到首个模型调用及其参数分片之前。检查 `EventToolCall`、`EventToolResult`、审批、错误、正文增量及独立事件入口。复用 `OmitDiagnostics`，验证持久进度、计量与业务查询正常。不得等 `OpenFileToolPath` 返回后才开始脱敏。
- [ ] **6.2 限定来源和快照。** 仅由受信桌面普通发送或手动续作标记资格。用真实 Run 覆盖 `Source` 为空、自动续作复制 `RunOptions`、对比、子 Run、CLI、远程、后台、Goal、计划和完全访问。对 PTC 内层调用移除附加根能力，保留原工具守卫。拒绝来源既拿不到根清单也无法按已知路径读取。
- [ ] **6.3 保护 Hook。** 在匹配的执行型 PreToolUse 或 PostToolUse 得到真实参数之前完成检查。以 `hooks.Engine.Matching` 等既有能力识别脚本，无法安全满足必需 Hook 时阻断该次附加读取。测试通配匹配、运行中配置变化、脚本标记未出现、主根 Hook 仍有效。禁止跳过必需 Hook 后放行。
- [ ] **6.4 接入受管读取。** 将快照与当前授权的交集注入 `tools.RunContext`。只让已开放的 `file_read / dir_list / grep` 使用 `OpenReadRoot`。禁止沿用直接 `Root.ReadFile`、`Root.FS()` 或 `fs.ReadFile` 形成未受限的附加路径。更新模型指引、工具描述、搜索结果归属和观察标识。保留主根相对路径和完全访问分支。
- [ ] **6.5 区分只读拒绝。** `file_write` 访问已登记附加根时给出可判定的只读错误，不扩大审批、不触发写入、不生成成功证据。Shell 的初始目录和审批行为保持不变，不断言任意宿主命令都无法访问该目录。保持 `file_write`、Git、计划观察者和完全访问已有测试通过。
- [ ] **6.6 集成验收。** 模拟模型记录实际收到的目录清单和读结果。运行中新增根不会对当前 Run 生效，撤销立即阻止后续读取和未送达数据的派发。验证取消时的收尾、手动续作重取快照、自动续作无权限。开启和关闭诊断各跑一次，重启后检查日志、`run_events`、进度摘要、历史详情和 Hook 捕获内容，区分受控业务数据和用户聊天历史。

```bash
WALLE_INSECURE_MEM_KEYRING=1 go test -count=1 ./internal/agent ./internal/tools/... ./internal/ptc ./internal/hooks ./internal/trajectory ./internal/services
```

### Task 7　验收、功能回退与文档同步

- [ ] **7.1 升级与跨平台。** 在旧库副本和全新临时库分别运行迁移、测试和重启场景。按下表执行 Windows 原生 GUI、CLI 拒绝场景和测试 EXE。使用 macOS、Linux 原生环境复核平台身份、普通链接与取消路径。无法运行的环境标为未验证，不以交叉编译代替运行。
- [ ] **7.2 验收记录。** 实施时创建 `docs/superpowers/acceptance/2026-12-16-additional-workspace-roots.md`。按编号记录系统、架构、Go 版本、构建产物相对路径与 SHA-256、前置条件、实际结果、通过或未验证原因。只保存脱敏标记和计数。真实用户路径、文件内容、完整工具参数和确认引用不得写入记录。
- [ ] **7.3 一致性回归。** 对涉及的任务续作、对话进度和界面变化按工程契约 §8.4、§8.5、§8.7 执行相应 Windows 真机验收。对照 [工作区设计](../../workspace-design.md)、[完全访问设计](../../full-access-design.md)、[架构设计](../../architecture-design.md)和 [M7 任务续作](../../m7-work-items.md)，实施时同步受影响章节，保持 Shell 初始目录和授权边界一致。
- [ ] **7.4 回退演练。** 使用下方流程关闭功能、重启、再启用，检查活动授权数量、可见根、未交付结果和现有主根行为。任一关键授权、撤销、归属或数据隔离场景失败时，继续保持附加根入口关闭。

## 验收矩阵

使用隔离数据目录、主根 A、独立共享根 B 和 C、两个会话及同名 `README.md`。主根下创建指向 B 的 `_hlc` Junction，另备指向同一目标的别名以及普通符号链接。每个目录只放不同的合成标记。原生交互实际观察窗口、业务查询、工具调用、文件句柄和模拟模型接收结果，禁止只看按钮状态或字符串。

| 编号 | 对应设计 | 场景与通过条件 |
| --- | --- | --- |
| R01 | §1、§3 | Go 1.26 Windows 未授权的 `_hlc` 不能直接展开或读取，列表能识别 Junction。用户查看后才解析真实目标，普通链接另测，权限不足单列未验证 |
| R02 | §2 | 预检显示 B 的真实路径及模型风险。取消、关闭窗口和过期都不授权。选择新项目不会给旧会话新增根或改变主根 |
| R03 | §2–3 | 弹窗期间将链接从 B 改指 C，确认被拒绝。成功授权 B 后改指 C，旧记录仍只对应原 B，C 不可读 |
| R04 | §3–4 | 手选与两个别名并发添加同一目录只得到一个活跃 ID。主根本身、父目录、内部目录、互相嵌套的附加根按重叠表处理 |
| R05 | §4–5 | 未绑定、跨会话 ID、伪造路径、失效根、错修订及缺失解析器拒绝，不泄露目标或回退。主根与 B 同名替换分别测试 |
| R06 | §4 | 旧库无意外授权。正常重启复核后可读。项目关闭及重开不恢复访问，删除会话后无残余权限，其他会话不受影响 |
| R07 | §5 | 在打开句柄、递归搜索、读下一页和返回正文前分别撤销。没有迟到正文、悬挂句柄或新模型派发。撤销落库失败不能显示成功 |
| R08 | §5–6 | 同路径重新授权获得新 ID。延迟的旧请求和撤销操作不能影响新授权。多窗口乱序、丢失通知可通过修订回查恢复 |
| R09 | §6 | A 与 B 的同名文件并列打开，切换标签、分页、Markdown 链接、搜索、窄窗和键盘导航保持归属。历史证据和 Git 始终定位 A |
| R10 | §1、§7 | 普通聊天和用户手动继续能用三个授权工具读 B。相对路径始终归 A，`_hlc` 不能透明跨根。运行中加 C 只对下一次符合条件的手动 Run 生效 |
| R11 | §1、§7 | 自动续作、CLI、远程、对比、后台、Goal、子 Run、计划各阶段和 PTC 内层均不获得清单与读能力。完全访问沿用已有授权、撤回和工作区约束 |
| R12 | §1、§7 | 普通 `file_write` 被拒绝，外部标记不变，无成功写入或撤销证据。Git 和外部启动入口未扩权。Shell 工作目录仍是 A，原高风险审批照常触发 |
| R13 | §7.2 | 开启和关闭诊断分别覆盖成功、拒绝、错误、取消、参数分片和重启。受保护的路径、正文标记不出现在日志、轨迹、进度摘要和历史工具详情，必要计量保留 |
| R14 | §7.2 | 配置执行型前置、后置及通配 Hook 时受保护调用被阻断，脚本未收到路径和内容。主根 Hook 正常，拒绝未被当成成功 |
| R15 | §7.3 | 预览、目录、文件名搜索和三个工具均遵守同一排除表。覆盖直接指定敏感目标、根内链接、二进制、单个超大文件和超长行 |
| R16 | §7.3 | 对 8 MiB 文件、1 MiB grep 文件、256 KiB 单行、1 MiB 分页、20,000 条目、32 MiB 累计读取和 10 秒预算做边界测试。区分无匹配、限额、取消与撤销，返回偏移无重复 |
| R17 | §3、§5 | Linux、macOS 验证设备号与 inode、符号链接、父子拒绝、目录替换、重启和旧任务身份兼容。其余平台保持可编译并明确拒绝不支持能力 |
| R18 | §8 | 在有授权、待确认引用和在途读取的状态关闭功能。回退及重新启用后旧权限不会恢复，主根、历史、Git、计划与完全访问回归通过 |

## 提交检查

以下命令在未来实施提交前从仓库根目录使用 Bash 执行。Go 格式检查应无输出。前端命令在子 Shell 内执行，避免后续找不到构建脚本。涉及服务或 DTO 的提交先执行绑定生成。平台代码提交必须当次运行跨平台构建，最终验收再次执行。

```bash
set -e
gofmt -l main.go cmd internal
go build ./...
go vet ./...
WALLE_INSECURE_MEM_KEYRING=1 go test ./internal/...
(cd frontend && npm run build && npm test)
bash scripts/build.sh
```

核对 Windows amd64、Darwin amd64/arm64、Linux amd64 共 8 个 GUI/CLI 产物。并发准入和撤销测试在支持的环境另跑 `go test -race`，以真实时序断言为主。规则、平台、领域、服务、前端、Agent、验收文档按工程契约 §11 分开提交。禁止把规则和业务代码混提或整目录暂存无关改动。

## 功能回退与再次启用

1. 在应用装配统一关闭附加根入口。立即停止预检、确认及新的附加根读取，作废临时引用。取消在途访问，关闭句柄，阻止未交付数据进入模型或面板。无法安全剥离上下文时终止受影响的 Run 并等待收尾。
2. 在持锁实例中通过 Repo 事务撤销全部活跃附加授权，推进集合修订并通知各窗口。提交失败时保持功能关闭，报告未完成，禁止宣称已永久撤销或直接启用。界面丢弃关联缓存、请求、标签和选择，仅在主根有效时回到主根。
3. 保留追加迁移和历史状态，禁用入口后旧主根 API 独立可用。应用正常退出只释放资源，功能回退才批量撤销授权。禁止靠删除表、编辑已应用迁移或单纯隐藏组件回退。
4. 重新启用前重跑 R01–R18 中受影响的场景。曾被撤销或失效的根须由用户重新确认并获得新 ID。多根写入、任务基线扩展和进程沙箱继续另立设计。
