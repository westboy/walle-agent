package storage

import "time"

// 消息角色常量。
const (
	RoleUser      = "user"      // 用户消息
	RoleAssistant = "assistant" // 助手消息
	RoleSystem    = "system"    // 系统提示（不进消息表，由 Agent 组装）
)

// 消息状态常量。assistant 消息的完整生命周期：
// streaming → done / error / cancelled；异常退出（应用崩溃）的 streaming
// 会在启动时被 MarkStreamingInterrupted 标记为 error。
const (
	StatusStreaming = "streaming"
	StatusDone      = "done"
	StatusError     = "error"
	StatusCancelled = "cancelled"
)

// 消息片段类型。一条消息由多个有序片段组成（text / thinking / error / retry）。
const (
	PartText             = "text"              // 正文文本（流式增量落库的主体）
	PartThinking         = "thinking"          // 推理模型的思维链内容
	PartThinkingFallback = "thinking_fallback" // 有序思考写入失败时的内部展示兜底，不进入模型上下文
	PartError            = "error"             // 错误信息（消息定稿为 error 时）
	PartRetry            = "retry"             // 模型请求重试前的错误与重试序号
)

// 会话工作区模式。
const (
	WorkspaceUnbound = "unbound" // 新普通会话：无本地目录能力
	WorkspaceBound   = "bound"   // 用户已显式绑定固定目录
	WorkspaceLegacy  = "legacy"  // 旧库空路径会话：兼容应用默认根
)

// Conversation 一次会话，绑定默认模型、运行模式预设与项目工作区。
type Conversation struct {
	ID                 string    // 主键（UUID）
	Title              string    // 标题（默认取首条用户消息前 30 字，可重命名）
	ModelID            string    // 模型引用，格式 "providerID::modelID"
	SystemPrompt       string    // 会话级系统提示（叠加在预设提示词之前由 Agent 组装）
	ProjectID          string    // 项目归属；空表示未分组
	WorkspacePath      string    // 会话绑定目录；legacy 可为空并使用应用默认根
	WorkspaceMode      string    // unbound / bound / legacy
	WorkspaceIdentity  string    // 主工作区目录身份；旧数据为空时由 Resolver 首次打开回填
	PresetID           string    // 运行模式预设 ID（standard / plan / minimal…）
	CreatedAt          time.Time // 创建时间（UTC）
	UpdatedAt          time.Time // 更新时间（每次生成结束 Touch）
	Pinned             bool      // 置顶（列表排序优先）
	Archived           bool      // 归档（列表过滤）
	CompareGroupID     string    // 多模型对比影子会话组 ID（M5：archived=1 的影子会话同组，主会话为空）
	LatestTaskID       string    // 侧栏摘要使用的最新任务标识；完整会话查询不填充
	LatestTaskStatus   string    // 侧栏摘要使用的最新任务状态
	LatestTaskRevision int64     // 侧栏摘要使用的最新任务修订号
}

// Message 一条消息。ParentID 预留给消息分支（M1 建列，UI 未用）。
type Message struct {
	ID             string    // 主键（UUID）
	ConversationID string    // 所属会话（级联删除）
	Role           string    // 角色：user / assistant
	Status         string    // 状态：streaming / done / error / cancelled
	ParentID       *string   // 分支父消息（编辑重生成场景，预留）
	RunID          string    // 产生本消息的 Run ID（串联轨迹/用量）
	CreatedAt      time.Time // 创建时间（UTC）
}

// MessagePart 消息的有序组成片段。同一消息内 Seq 单调递增。
type MessagePart struct {
	ID        string    // 主键（UUID）
	MessageID string    // 消息 ID
	Seq       int       // 消息内序号（追加时自动取 MAX+1）
	Type      string    // 片段类型：text / thinking / error
	Content   string    // 片段内容
	CreatedAt time.Time // 创建时间（UTC）
}

// Provider 模型供应商配置。API Key 与 OAuth token 不在此结构，存 OS Keychain。
type Provider struct {
	ID                  string     // 主键（UUID）
	Type                string     // 协议：openai-compatible / openai-codex
	Name                string     // 显示名（如 "DeepSeek"）
	BaseURL             string     // API 端点（如 https://api.deepseek.com）
	ModelsJSON          string     // 模型列表 JSON：[{id, name, contextWindow, capabilities}]
	Enabled             bool       // 是否启用
	CreatedAt           time.Time  // 创建时间（UTC）
	AuthKind            string     // 认证：api_key / openai-codex-oauth
	AccountID           string     // ChatGPT workspace/account ID；API Key 为空
	AccountLabel        string     // 账号邮箱或本地展示名
	AuthStatus          string     // ready / pending / catalog_required / reauth_required / logged_out / revoked
	AuthRevision        string     // 显式登录代次；常规 token 刷新不改变
	CredentialExpiresAt *time.Time // access token 过期时间；API Key 为空
	AuthMetadataJSON    string     // 非秘密认证元数据 JSON
}
