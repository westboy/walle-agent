# 只读附加工作区 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 让桌面端用户显式添加真实目录为会话级只读附加工作区，使 `_hlc` 等链接可安全预览和被普通聊天只读工具访问，同时保持主根、写入和 Plan 权限不变。

**Architecture:** `workspace.Resolver` 统一负责主根与附加根解析，附加根使用独立 `os.Root`、稳定 rootId 和目录身份复核。FileService 与 Agent 的 `file_read/dir_list/grep` 共用解析结果；`file_write`、Shell、Plan/Goal/子 Run 和其他执行来源拒绝附加根。多根写入不在本计划内。

**Tech Stack:** Go 1.26、SQLite 追加迁移、`os.Root`、Wails v3、Vue 3 + Pinia + Vitest，无新增依赖。

## Global Constraints

- 设计来源：`docs/superpowers/specs/2026-12-16-additional-workspace-roots-design.md`，先同步 `.rule/engineering-contract.md` §5.4、§5.6、§10.1、§10.2。
- 主工作区路径、会话绑定、Plan 基线、Git、写入、Shell 和完全访问语义不变。
- 只允许桌面端普通聊天和右侧文件/搜索使用附加根；其他执行来源没有附加根解析器即拒绝。
- 只有用户显式操作可以添加或撤销根，模型不得调用这些服务。
- 附加根仅接受真实目录，授权按目录身份复核；禁止透明跟随链接或 `EvalSymlinks` 后直接 `os.Open`。
- 相对路径只相对主根；附加根工具只接受登记根内绝对路径，前端使用 `rootId + relativePath`。
- 附加根写入、Shell、Git diff、撤销、Plan/Goal/子 Run、后台和远程执行均拒绝。
- 不记录链接目标、宿主绝对路径、正文或完整工具参数到应用日志。
- 每次提交前执行 `gofmt -l main.go cmd internal`、`go build ./...`、`go vet ./...`、`WALLE_INSECURE_MEM_KEYRING=1 go test ./internal/...`、`cd frontend && npm run build && npm test`，全部通过才提交。
- 迁移编号 `0034` 被占用时使用下一可用编号，禁止复用；绑定只能生成，不能手改。

---

## 文件结构

### 新增

- `internal/storage/migrations/0034_conversation_workspace_roots.sql`
- `internal/storage/workspace_root_repo.go` 与 `workspace_root_repo_test.go`
- `internal/workspace/directory_identity_other.go`、`directory_identity_windows.go`
- `internal/workspace/additional_roots_test.go`
- `internal/services/workspace_root_service_test.go`
- `internal/agent/additional_roots_test.go`
- `frontend/src/components/WorkspaceRootSelector.vue`
- `frontend/src/components/AddWorkspaceRootDialog.vue`

### 修改

- `.rule/engineering-contract.md`
- `internal/workspace/workspace.go`：根模型、添加/撤销/解析、目录身份复核。
- `internal/agent/task_directory_other.go`、`task_directory_windows.go`：保留原函数包装。
- `internal/services/project_service.go`：根管理 API 与 DTO。
- `internal/services/file_service.go`：`AtRoot` 方法和 `isSymlink/rootId`。
- `internal/tools/guard.go`：RunContext 附加根解析器。
- `internal/tools/file_tool_path.go`：附加根只读路径。
- `internal/agent/run_tools.go`：只为普通聊天注入解析器。
- `frontend/src/stores/file.ts`：根状态、请求代次和缓存隔离。
- `frontend/src/components/FileTreePanel.vue`：根选择、链接确认、只读提示。
- `frontend/src/components/WorkspaceTabs.vue`：附加根禁用 Git/写入入口。
- `frontend/src/api/index.ts`：仅重新导出生成绑定。
- `docs/workspace-design.md`、`docs/full-access-design.md`、`docs/architecture-design.md`。

---

### Task 1: 建立附加根存储、目录身份和领域解析

**Files:**
- Create: `internal/storage/migrations/0034_conversation_workspace_roots.sql`
- Create: `internal/storage/workspace_root_repo.go`、`workspace_root_repo_test.go`
- Create: `internal/workspace/directory_identity_other.go`、`directory_identity_windows.go`、`additional_roots_test.go`
- Modify: `.rule/engineering-contract.md`
- Modify: `internal/workspace/workspace.go`
- Modify: `internal/agent/task_directory_other.go`、`task_directory_windows.go`

**Interfaces:**
- Produces: `WorkspaceRootRepo.Add/GetActive/ListActive/Revoke/MarkInvalid`、`Resolver.ResolveRoot/ResolveAbsolutePath/ListRoots/AddRoot/RevokeRoot`、`ResolvedRoot`。
- Consumes: 现有 `CanonicalizeDirectory`、ConversationRepo 和平台目录身份实现。

- [ ] **Step 1: 写存储和领域失败测试**

覆盖：同路径并发添加、撤销后不可用、跨会话 rootId、目录替换身份、Windows path_key、主根未绑定、绝对路径包含检查、Junction 目标。

```go
func TestAdditionalRootRequiresValidIdentity(t *testing.T) {
    // 添加真实目录后，替换为同名新目录。
    // ResolveRoot 必须返回 ErrWorkspaceRootInvalid，不能回退主根。
}

func TestAdditionalRootAbsolutePathUsesRegisteredRoot(t *testing.T) {
    // rootA 与 rootB 是不同目录。
    // rootB/file 必须返回 rootB 和 "file"，rootA/file 不属于 rootB。
}
```

- [ ] **Step 2: 运行测试并确认失败**

Run:

```bash
go test ./internal/storage ./internal/workspace -run 'TestWorkspaceRoot|TestAdditionalRoot' -count=1
```

Expected: FAIL，表、repo 和解析接口不存在。

- [ ] **Step 3: 实现迁移与 repo**

按设计创建 `conversation_workspace_roots`。`Add` 在事务内返回活跃同路径根；`Revoke` 保留历史；`MarkInvalid` 只更新当前会话根状态。禁止返回其他会话的根。

- [ ] **Step 4: 移动目录身份并实现 Resolver**

把平台目录身份代码移到 `workspace`，agent 原函数只调用 `workspace.DirectoryIdentity`。`ResolveRoot` 处理 primary/附加 ID；`ResolveAbsolutePath` 做词法包含、授权、身份复核并返回根内相对路径。失效只标记当前根，不回退。

- [ ] **Step 5: 更新工程契约并运行测试**

在 §5.4 增加附加根持久规则，在 §5.6 增加 `conversationId + rootId` 只读预览/搜索，在 §10.1 明确显式真实目录授权，在 §10.2 明确附加根不产生完全访问。

Run:

```bash
go test ./internal/storage ./internal/workspace ./internal/agent -count=1
```

Expected: PASS。

- [ ] **Step 6: 全量检查后提交**

Run:

```bash
gofmt -l main.go cmd internal
go build ./...
go vet ./...
WALLE_INSECURE_MEM_KEYRING=1 go test ./internal/...
cd frontend && npm run build && npm test
```

Expected: 全部通过后提交 `feat(workspace): 增加会话只读附加根解析`。

### Task 2: 提供根管理服务和 FileService AtRoot 契约

**Files:**
- Modify: `internal/services/project_service.go`
- Modify: `internal/services/file_service.go`
- Create: `internal/services/workspace_root_service_test.go`
- Modify: `internal/services/file_service_test.go`、`file_service_workspace_test.go`

**Interfaces:**
- Consumes: Task 1 的 Resolver 和 WorkspaceRootRepo。
- Produces: ProjectService 根管理 DTO/API、FileService 三个 `AtRoot` 方法、`FileEntryDTO.IsSymlink`、`FileContentDTO.RootID`。

- [ ] **Step 1: 写服务失败测试**

```go
func TestFileServiceReadsOnlyAuthorizedAdditionalRoot(t *testing.T) {
    // 添加前 ReadFileAtRoot 返回范围错误。
    // 添加后可读；撤销后同一请求返回 ErrWorkspaceRootRevoked。
    // 跨会话 rootId 不可读。
}

func TestSymlinkIsReportedWithoutBeingFollowed(t *testing.T) {
    // 目录列表只暴露 isSymlink，ReadFile 未添加前仍拒绝。
}
```

- [ ] **Step 2: 运行测试并确认失败**

Run:

```bash
go test ./internal/services -run 'TestFileServiceReadsOnlyAuthorizedAdditionalRoot|TestSymlinkIsReported' -count=1
```

Expected: FAIL，DTO 和 AtRoot 方法不存在。

- [ ] **Step 3: 实现服务 API**

ProjectService 只负责参数校验、生命周期和 DTO 转换。FileService 通过同一 `ResolveRoot` 取得根，保持现有限额、二进制、分页、搜索和敏感文件规则。`isSymlink` 只描述链接，不暴露目标。

- [ ] **Step 4: 运行服务测试并生成绑定**

Run:

```bash
go test ./internal/services -count=1
wails3 generate bindings -ts -d frontend/bindings ./...
```

Expected: 服务测试通过，绑定包含新 DTO 和方法，无手工编辑。

- [ ] **Step 5: 全量检查后提交**

Run:

```bash
gofmt -l main.go cmd internal
go build ./...
go vet ./...
WALLE_INSECURE_MEM_KEYRING=1 go test ./internal/...
cd frontend && npm run build && npm test
```

Expected: 全部通过后提交 `feat(services): 开放只读附加工作区文件契约`。

### Task 3: 实现文件树根选择、符号链接确认和状态隔离

**Files:**
- Create: `frontend/src/components/WorkspaceRootSelector.vue`、`AddWorkspaceRootDialog.vue`
- Modify: `frontend/src/stores/file.ts`
- Modify: `frontend/src/components/FileTreePanel.vue`、`WorkspaceTabs.vue`
- Modify: `frontend/src/api/index.ts`
- Test: `frontend/src/stores/file.test.ts`、`frontend/src/components/FileTreePanel.test.ts`

**Interfaces:**
- Consumes: Task 2 生成的绑定。
- Produces: 根选择、链接确认添加/新工作区打开、撤销、根级缓存和代次隔离。

- [ ] **Step 1: 写前端失败测试**

```ts
it('切换附加根后隔离目录、文件和迟到响应', async () => {
  // primary/a 与 additional/a 的缓存不能复用；切换后旧 ReadFile 不得覆盖当前文件。
})

it('符号链接只在用户确认后添加', async () => {
  // 点击链接不调用 ReadFileAtRoot。
  // 确认后调用 AddWorkspaceRoot 并切换根；取消不产生任何读取。
})
```

- [ ] **Step 2: 运行测试并确认失败**

Run:

```bash
cd frontend && npm test -- --run src/stores/file.test.ts src/components/FileTreePanel.test.ts
```

Expected: FAIL，根状态和确认交互不存在。

- [ ] **Step 3: 实现根状态和组件**

`scopeKey` 加入 `rootId`；所有 AtRoot 请求携带当前根和路径。链接点击先确认，不默认读取。附加根显示只读标记，Git/写入/撤销入口禁用。添加成功刷新根列表并切换，撤销后回主根。

- [ ] **Step 4: 运行前端测试与构建**

Run:

```bash
cd frontend && npm test && npm run build
```

Expected: 全部通过。

- [ ] **Step 5: 全量检查后提交**

Run:

```bash
gofmt -l main.go cmd internal
go build ./...
go vet ./...
WALLE_INSECURE_MEM_KEYRING=1 go test ./internal/...
cd frontend && npm run build && npm test
```

Expected: 全部通过后提交 `feat(frontend): 支持只读附加工作区浏览`。

### Task 4: 让普通聊天只读工具使用附加根

**Files:**
- Modify: `internal/tools/guard.go`
- Modify: `internal/tools/file_tool_path.go`
- Modify: `internal/agent/run_tools.go`
- Create: `internal/agent/additional_roots_test.go`
- Modify: `internal/tools/builtin/full_access_file_test.go`

**Interfaces:**
- Consumes: Task 1 的 `ResolveAbsolutePath` 和 Task 2 的 FileService 语义。
- Produces: `AdditionalRootResolver`、`OpenFileToolPath` 只读附加根路径、其他来源和写入拒绝。

- [ ] **Step 1: 写真实工具失败测试**

```go
func TestAdditionalRootReadToolsAndWriteBoundaries(t *testing.T) {
    // 普通聊天上下文列出已授权附加根，file_read/dir_list/grep 可读取其绝对路径。
    // file_write 返回 ErrWorkspaceRootReadOnly；shell_exec 不获得附加根 cwd 或命令授权。
    // Plan/Goal/子 Run 没有解析器时，同一路径仍拒绝。
    // 完全访问继续走原宿主路径，不经过附加根。
}
```

- [ ] **Step 2: 运行测试并确认失败**

Run:

```bash
go test ./internal/agent ./internal/tools/builtin -run 'TestAdditionalRoot|TestFullAccess' -count=1
```

Expected: FAIL，附加根路径尚未接入。

- [ ] **Step 3: 实现只读路径**

`OpenFileToolPath` 先完全访问、再主根、最后附加根。附加根只接受绝对路径，并返回 `rootId` 与 `additional://<rootId>/<relative>` 的观察路径。`file_write` 遇附加根返回只读错误；Engine 只在普通聊天注入解析器，并在只读上下文中列出当前已授权的附加根规范路径，供模型构造绝对路径，列表不进入应用日志。附加根不提供 Shell cwd 或任意命令授权，Shell 继续沿用主工作区和完全访问规则，不解析命令中的路径。

- [ ] **Step 4: 运行工具与完全访问回归**

Run:

```bash
go test ./internal/agent ./internal/tools/... -count=1
```

Expected: 全部通过，完全访问行为不变。

- [ ] **Step 5: 全量检查后提交**

Run:

```bash
gofmt -l main.go cmd internal
go build ./...
go vet ./...
WALLE_INSECURE_MEM_KEYRING=1 go test ./internal/...
cd frontend && npm run build && npm test
```

Expected: 全部通过后提交 `feat(agent): 支持普通聊天只读附加工作区`。

### Task 5: 完成文档与 Windows 真机验收

**Files:**
- Modify: `docs/workspace-design.md`、`docs/full-access-design.md`、`docs/architecture-design.md`
- Create: `docs/superpowers/acceptance/2026-12-16-additional-workspace-roots.md`

**Interfaces:**
- Consumes: Task 1–4 的最终行为。
- Produces: 与代码一致的文档和可追溯 Windows 验收记录。

- [ ] **Step 1: 更新设计与权限文档**

明确主根不变、只读附加根授权、失败/撤销/失效规则、完全访问写入边界、多根写入后续工作。

- [ ] **Step 2: 运行全量检查**

Run:

```bash
gofmt -l main.go cmd internal
go build ./...
go vet ./...
WALLE_INSECURE_MEM_KEYRING=1 go test ./internal/...
cd frontend && npm run build && npm test
bash scripts/build.sh
```

Expected: 全部通过，8 个产物成功。

- [ ] **Step 3: Windows 原生验收**

在隔离 `WALLE_DATA_DIR` 和临时目录中执行：

1. 未添加时 `_hlc` Junction 越界，外部文件不变。
2. 用户确认后文件树展开、预览、搜索和加载更多成功。
3. 普通聊天 `file_read/dir_list/grep` 可读取，`file_write`、Shell、Plan/Goal/子 Run 拒绝。
4. 重启后授权可用，目录替换后失效，撤销和跨会话拒绝。
5. 普通符号链接无创建权限时单独记录，不能用 Junction 结果替代。
6. 日志无宿主路径、正文或完整工具参数。

把实际结果、EXE 路径与 SHA-256、跳过原因写入验收记录。

- [ ] **Step 4: 提交文档**

```bash
git add .rule/engineering-contract.md docs
git commit -m "docs(workspace): 明确只读附加工作区授权与验收"
```

## 回滚与后续边界

- 回滚按 Task 5 → 4 → 3 → 2 → 1 逆序；迁移只追加，无需 down migration。
- 旧版本忽略附加根表，不自动跟随链接；新增 DTO 字段向后兼容，旧主根方法保持不变。
- 多根写入必须另立计划，覆盖 RunFile、WriteHistory、快照撤销、Plan 基线、任务检查点和审批快照，不能通过临时替换 `WorkspacePath` 实现。
