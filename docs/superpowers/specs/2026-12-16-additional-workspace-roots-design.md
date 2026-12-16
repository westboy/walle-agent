# 只读附加工作区设计

## 1. 背景与目标

`_hlc` 等指向项目外目录的符号链接当前会被 `os.Root` 阻止。直接跟随链接会破坏工作区隔离，而主流 Agent 通常通过“用户明确授权的附加目录”支持这类共享代码场景。

本设计引入**会话级只读附加工作区**：用户在文件树中显式添加真实目录后，右侧文件浏览和普通聊天中的 `file_read`、`dir_list`、`grep` 可以访问该目录。主工作区身份、项目归属和现有写入权限不变。

### 1.1 目标

- 支持 `_hlc` 等符号链接和 Windows Junction 的显式授权读取。
- 附加根在数据库中稳定登记，重启后经目录身份复核可继续使用。
- 右侧预览和 Agent 只读工具使用同一套根解析与路径边界。
- 未授权链接仍然失败，并提供可操作的添加入口。
- 权限、错误、日志和事件均可区分主根与附加根。

### 1.2 非目标

- 不让 `os.Root` 默认跟随越界链接。
- 不改变主工作区路径、会话绑定模式和 Plan 基线。
- 不支持附加根写入、Shell、Git diff、撤销、产物写入或多根任务基线。
- 不允许模型、后台任务、远程入口、Goal、子 Run 或计划执行自行添加、撤销附加根。
- 不把附加根授权升级为完全访问，也不扩大完全访问范围。

附加根写入继续使用现有单轮完全访问。多根写入、快照和撤销另立设计。

## 2. 方案比较与最终选择

| 方案 | 优点 | 主要问题 | 结论 |
| --- | --- | --- | --- |
| 透明跟随符号链接 | 实现最少 | 任意链接都可改变权限边界，Junction、替换竞争和敏感目录访问不可控 | 拒绝 |
| 会话级只读附加根 | 用户授权明确，改动集中在解析器、只读工具和文件树 | 需要新增持久结构、DTO 和前端根选择 | 本阶段采用 |
| 直接实现多根读写 | 功能完整 | 同时影响 RunFile、快照、撤销、Plan、任务检查点和权限快照，风险过大 | 后续独立设计 |

最终原则：**先解析并授权真实目录，再以独立 `os.Root` 访问；授权针对目录，不针对链接名称。**

## 3. 使用范围与不变约束

- 附加根只服务于桌面端普通聊天及其只读工具，以及右侧文件和文件名搜索。
- 普通聊天续作可继续使用有效附加根；Plan、Goal、自动化、远程、CLI、子 Run、后台任务默认拒绝，返回明确的范围错误。
- 会话必须已有 `bound` 或 `legacy` 主工作区；`unbound` 会话不能添加附加根。
- 相对路径始终相对主工作区。附加根只接受已登记根内的绝对路径，前端则使用 `rootId + relativePath`。
- 主根的 Git、写入、Shell、任务和 Plan 行为完全不变。
- 附加根授权不继承到完全访问、其他会话、其他项目或新会话。

## 4. 数据模型

新增迁移 `0034_conversation_workspace_roots.sql`；若其他分支先占用该编号，使用下一可用编号，禁止复用。

```sql
CREATE TABLE conversation_workspace_roots (
  id TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  path TEXT NOT NULL,
  path_key TEXT NOT NULL,
  display_name TEXT NOT NULL,
  source TEXT NOT NULL CHECK (source IN ('manual','symlink')),
  status TEXT NOT NULL CHECK (status IN ('active','revoked','invalid')) DEFAULT 'active',
  identity TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL,
  revoked_at DATETIME
);

CREATE UNIQUE INDEX idx_workspace_roots_active_path
  ON conversation_workspace_roots(conversation_id, path_key) WHERE status = 'active';

CREATE INDEX idx_workspace_roots_conversation
  ON conversation_workspace_roots(conversation_id, status, created_at, id);
```

字段规则：

- `path` 是 `CanonicalizeDirectory` 后的真实目录，不是链接路径。
- `path_key` 使用现有平台等价规则，Windows 小写并统一分隔符。
- `identity` 是稳定目录身份摘要。将 `agent.taskDirectoryIdentity` 的平台实现移动到 `workspace` 领域包，保留原 agent 包装以兼容调用方。
- `source` 只记录 `manual` 或 `symlink`，不记录敏感目标内容。
- `revoked` 保留审计但不返回可用根；`invalid` 表示目录丢失、类型变化或身份不符。
- 主工作区不写入该表，避免根身份重复和语义漂移。

`WorkspaceRootRepo` 提供 `Add`、`GetActive`、`ListActive`、`Revoke`、`MarkInvalid`。`Add` 在事务内处理同目录并发，返回同一活跃根；撤销是状态更新，不删除历史。

## 5. 根解析与目录身份

扩展现有 `workspace.Resolver`，保持 `Resolve` 的主根语义，并新增：

```go
type RootKind string

const (
    RootPrimary    RootKind = "primary"
    RootAdditional RootKind = "additional"
)

type ResolvedRoot struct {
    ID             string
    Kind           RootKind
    ConversationID string
    ProjectID      string
    Path           string
    DisplayName    string
    Source         string
}

func (r *Resolver) ResolveRoot(ctx context.Context, conversationID, rootID string) (ResolvedRoot, error)
func (r *Resolver) ResolveAbsolutePath(ctx context.Context, conversationID, path string) (ResolvedRoot, string, error)
func (r *Resolver) ListRoots(ctx context.Context, conversationID string) ([]ResolvedRoot, error)
func (r *Resolver) AddRoot(ctx context.Context, conversationID, path, source string) (ResolvedRoot, error)
func (r *Resolver) RevokeRoot(ctx context.Context, conversationID, rootID string) error
```

`rootID == "" || rootID == "primary"` 走原 `Resolve`。`ResolveRoot` 供 UI 按 ID 定位，`ResolveAbsolutePath` 供工具按绝对路径定位并返回根内相对路径。附加根解析必须：

1. 校验会话、主根和活跃授权。
2. 重新执行 `CanonicalizeDirectory`。
3. 重新计算目录身份并与登记值比较。
4. 绝对路径先经 `filepath.Rel` 做词法包含检查，再由目标 `os.Root` 做真实打开校验；找不到包含根时返回范围错误。
5. 失效时标记 `invalid` 并返回 `ErrWorkspaceRootInvalid`，禁止回退到主根或应用目录。

添加链接目标时，`filepath.EvalSymlinks` 只用于用户显式选择的链接，随后仍需 `CanonicalizeDirectory` 和独立根句柄校验。浏览目录时不自动解析链接目标。

## 6. 服务与前后端契约

### 6.1 ProjectService

新增：

```go
ListWorkspaceRoots(conversationID string) ([]WorkspaceRootDTO, error)
AddWorkspaceRoot(conversationID, path string) (*WorkspaceRootDTO, error)
RevokeWorkspaceRoot(conversationID, rootID string) error
```

`WorkspaceRootDTO` 包含 `id/kind/displayName/path/source/status`。路径只在用户已授权的当前会话返回，不进入应用日志。

只有桌面端用户操作可以调用添加和撤销。模型工具表不注册这些能力。

### 6.2 FileService

保留现有主根方法，新增：

```go
ListDirectoryAtRoot(conversationID, rootID, path string) (FileListResultDTO, error)
ReadFileAtRoot(conversationID, rootID, path string, offset, limit int) (FileContentDTO, error)
SearchFilesAtRoot(conversationID, rootID, query string) (FileSearchResultDTO, error)
```

`FileEntryDTO` 增加 `isSymlink`。`FileContentDTO` 增加 `rootId`。目录列表继续把链接目录显示为非目录，避免隐式展开。

Wails 绑定必须重新生成，禁止手改 `frontend/bindings`。

### 6.3 Agent 只读工具

`tools.RunContext` 增加附加根解析函数，由 Engine 注入同一个 `workspace.Resolver`。普通聊天的只读上下文同时列出已授权的附加根规范路径，供模型构造绝对路径；该列表只描述当前用户已授权范围，不能新增权限，也不写入应用日志。

```go
type AdditionalRootResolver interface {
    ResolveAbsolutePath(context.Context, string, string) (workspace.ResolvedRoot, string, error)
}
```

`OpenFileToolPath` 的顺序：

1. 完全访问：沿用现有显式宿主路径流程。
2. 主工作区：沿用现有相对或绝对路径流程。
3. 普通聊天的附加根：仅对绝对路径调用 `ResolveRoot`，再使用独立 `os.Root` 打开。
4. 其他来源或未登记路径：返回范围错误。

`file_read`、`dir_list`、`grep` 使用该路径。`file_write` 遇到附加根时返回 `ErrWorkspaceRootReadOnly`，提示改用单轮完全访问。附加根不提供 Shell cwd 或任意命令授权；Shell 不解析命令中的路径，继续沿用主工作区和现有完全访问规则。

只读观察者记录 `additional://<rootID>/<relativePath>`，防止与主根路径冲突；该标识只用于本次 Run 的观察归属，不作为磁盘路径。

## 7. 文件树交互

- 文件树顶部增加根选择器：`主工作区` 和已添加的附加根。
- `FileEntryDTO.isSymlink=true` 的条目显示链接图标。点击越界链接时打开确认框：
  - 显示“该链接指向工作区外，添加后可只读访问”；
  - 提供“添加为只读工作区”和“在新工作区中打开”；
  - 默认不执行任何读取。
- 添加成功后切换到该附加根；撤销后回到主根并清理对应标签和缓存。
- `file` store 的 `scopeKey` 加入 `rootId`，目录、文件、搜索和请求代次按 `conversationId + rootId + path` 隔离。
- `open-file` 保留当前根上下文，加载更多携带同一 `rootId`。
- 附加根下禁用 Git、写入和撤销入口，并显示“只读附加工作区”。
- 所有生成绑定通过 `frontend/src/api/index.ts` 使用。

## 8. 权限、安全与错误

新增可判定错误：

- `ErrWorkspaceRootNotFound`
- `ErrWorkspaceRootRevoked`
- `ErrWorkspaceRootInvalid`
- `ErrWorkspaceRootReadOnly`
- `ErrWorkspaceRootSourceDenied`

安全要求：

- 链接目标只在用户确认后解析，目录身份变化立即失效。
- 不通过错误字符串判断越界；路径和授权错误使用领域错误。
- 敏感文件排除、二进制、大小和行数限制与主根一致。
- 日志不记录链接目标、宿主绝对路径、文件正文或工具参数。
- 项目关闭、主根失效、附加根撤销或身份变化时拒绝新的附加根调用。
- 附加根不是新的执行型 Hook、插件、MCP 或 Shell 授权来源。

## 9. 规则修订

实施前同步 `.rule/engineering-contract.md`：

- §5.4：增加会话附加根的稳定 ID、真实路径、目录身份和失效规则；主根绑定语义不变。
- §5.6：允许文件预览和文件名搜索按 `conversationId + rootId` 使用只读附加根；Git、历史快照和实时差异仍使用主根。
- §10.1：明确只有用户显式登记的真实目录可以成为只读附加根，禁止透明跟随链接或以附加根绕过写入审批。
- §10.2：附加根不属于完全访问，不产生宿主写入、Shell 或跨 Run 授权。

同步 `docs/workspace-design.md`、`docs/full-access-design.md`、`docs/architecture-design.md` 和相关前端交互规范。

## 10. 测试与验收

### 10.1 单元与存储测试

- 同目录并发添加返回同一根；撤销、失效和重新添加状态正确。
- Windows 大小写、盘符、分隔符、Junction 与普通符号链接路径归一。
- 目录被替换、删除、变成文件或身份变化后拒绝。
- 未绑定会话、跨会话 rootId、过期 rootId 和伪造绝对路径均拒绝。
- `OpenFileToolPath` 只读允许，`file_write`、Shell、Plan/Goal/子 Run 拒绝。

### 10.2 服务与前端测试

- 新 FileService 方法的主根兼容、附加根读取、搜索、分页和代次。
- 符号链接不会隐式展开或读取；确认后才添加。
- 根切换、撤销、迟到响应、加载更多和标签隔离。
- 绑定生成后的 TypeScript 类型检查与构建。

### 10.3 Windows 原生验收

1. 创建主工作区、外部目录及 `_hlc` Junction；未添加前仍报越界。
2. 用户确认添加后，文件树可展开、预览和搜索外部文本。
3. 普通聊天 `file_read/dir_list/grep` 可读取显式绝对路径。
4. `file_write`、Shell、Plan/Goal/子 Run 仍拒绝附加根。
5. 重启后授权可复用；替换目录身份后失效。
6. 撤销授权、关闭项目和跨会话访问均拒绝。
7. 日志不出现宿主路径、正文或工具参数。

## 11. 后续多根写入边界

多根写入必须另行设计并覆盖：

- `RunFile` 的根 ID、目录身份和路径唯一约束；
- `WriteHistory` 的根隔离键；
- 快照、撤销、Plan 基线、任务检查点和续作权限快照；
- 每根审批、Run 准入、关闭/撤销语义和结果证据；
- 多 Git 仓库的变更归属。

不得通过把 `WorkspacePath` 临时替换成附加根来规避这些工作。
