package storage

import (
	"errors"
	"time"
)

// 对话输入队列领域错误；Service 通过 errors.Is 映射为稳定业务错误码（§4.1、§5.12）。
var (
	ErrQueueFull            = errors.New("chat input queue is full")
	ErrQueueRevision        = errors.New("chat input queue revision conflict")
	ErrQueueRequestConflict = errors.New("chat input queue request conflict")
	ErrQueueItemLocked      = errors.New("chat input queue item is locked")
	ErrQueueState           = errors.New("chat input queue state conflict")
	ErrQueueInvalid         = errors.New("chat input queue input is invalid")
	ErrQueueAttachment      = errors.New("chat input queue attachment unavailable")
)

const (
	// MaxChatQueuePendingItems 限制单会话未派发等待项数量，防止无界占用本地存储。
	MaxChatQueuePendingItems = 50
	// MaxChatQueueAttachments 与普通单轮附件数量上限保持一致。
	MaxChatQueueAttachments = 20
)

// ChatQueueDelivery 标识普通排队或优先插话。
type ChatQueueDelivery string

const (
	ChatQueueDeliveryAuto  ChatQueueDelivery = "auto"
	ChatQueueDeliverySteer ChatQueueDelivery = "steer"
)

// ChatQueueItemState 是预 Run 队列项的持久状态；started 表示已物化为 Run，不代表 Run 终态。
type ChatQueueItemState string

const (
	ChatQueueItemQueued       ChatQueueItemState = "queued"
	ChatQueueItemInterrupting ChatQueueItemState = "interrupting"
	ChatQueueItemStarting     ChatQueueItemState = "starting"
	ChatQueueItemStarted      ChatQueueItemState = "started"
	ChatQueueItemBlocked      ChatQueueItemState = "blocked"
	ChatQueueItemCancelled    ChatQueueItemState = "cancelled"
)

// ChatQueueItem 是队项的持久事实；LeaseToken 仅供内部认领校验，不暴露到 Wails DTO。
type ChatQueueItem struct {
	ID                   string
	ConversationID       string
	RequestID            string
	RequestDigest        string
	Delivery             ChatQueueDelivery
	SteerBatchID         string
	State                ChatQueueItemState
	Position             int
	Revision             int64
	Content              string
	ModelRef             string
	PresetID             string
	ReasoningEffort      string
	ApprovalMode         string
	FullAccessSessionID  string
	TargetRunID          string
	TaskID               string
	TaskAction           string
	ExpectedTaskRevision int64
	LeaseToken           string
	RunID                string
	ReasonCode           string
	AttachmentCount      int
	Attachments          []ChatQueueAttachment
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// ChatQueueSnapshot 是一次一致读取得到的会话队列快照；Items 只包含未派发或交接中的项。
type ChatQueueSnapshot struct {
	ConversationID string
	Revision       int64
	Paused         bool
	PauseReason    string
	ActiveItemID   string
	Items          []ChatQueueItem
	Changed        bool // 仅由本次 SetPaused 返回，表示是否实际改变持久状态。
}

// ChatQueueStatus 是调度和通知所需的窄队列状态，避免读取完整队列及附件。
type ChatQueueStatus struct {
	Revision    int64
	Paused      bool
	PauseReason string
	ItemState   ChatQueueItemState
	LeaseToken  string
	TargetRunID string
	RunID       string
	ReasonCode  string
}

// ChatQueueAttachment 是队项有序附件引用的安全元数据。
type ChatQueueAttachment struct {
	ID        string
	Name      string
	MediaType string
	Size      int
	Source    string
	Ordinal   int
}

// ChatQueueItemDetail 返回单条队项完整正文、附件及读取时的队列修订，供编辑弹窗按需读取。
type ChatQueueItemDetail struct {
	Item          ChatQueueItem
	Content       string
	Attachments   []ChatQueueAttachment
	QueueRevision int64
}

// ChatQueueClaim 表示 worker 对队项持有的一次租约。
type ChatQueueClaim struct {
	ConversationID string
	ItemID         string
	LeaseToken     string
	Item           ChatQueueItem
}

// ChatQueueRunClaim 传入 RunRepo.Prepare，用于把 Run 创建与队项物化放在同一事务。
type ChatQueueRunClaim struct {
	ConversationID string
	ItemID         string
	LeaseToken     string
}

// ChatQueueDispatchResult 是队列项成功物化并启动 Run 后的执行身份。
type ChatQueueDispatchResult struct {
	RunID              string
	UserMessageID      string
	AssistantMessageID string
	Existing           bool
}

// ChatQueueSubmitResult 表示一次幂等入队结果；Snapshot 为入队后的最新队列快照。
type ChatQueueSubmitResult struct {
	Item     ChatQueueItem
	Snapshot *ChatQueueSnapshot
	Existing bool
}

// SubmitChatQueueItemInput 是队列仓储接收输入。
type SubmitChatQueueItemInput struct {
	ConversationID       string
	RequestID            string
	Delivery             string
	SteerBatchID         string
	Content              string
	ModelRef             string
	PresetID             string
	ReasoningEffort      string
	ApprovalMode         string
	FullAccessSessionID  string
	TargetRunID          string
	TaskID               string
	TaskAction           string
	ExpectedTaskRevision int64
	AttachmentIDs        []string
	RequestDigest        string // 可选的服务端预计算原始请求摘要；为空时保留旧仓储摘要兼容。
}

// UpdateChatQueueItemInput 是队项编辑的 CAS 输入；档位设置标记用于兼容旧客户端空串。
type UpdateChatQueueItemInput struct {
	ConversationID        string
	ItemID                string
	ExpectedQueueRevision int64
	ExpectedItemRevision  int64
	Content               string
	AttachmentIDs         []string
	ModelRef              string
	PresetID              string
	ReasoningEffort       string
	ReasoningEffortSet    bool
	ApprovalMode          string
	ApprovalModeSet       bool
}

// MoveChatQueueItemInput 调整等待项顺序；Direction 取 up / down / top。
type MoveChatQueueItemInput struct {
	ConversationID        string
	ItemID                string
	ExpectedQueueRevision int64
	ExpectedItemRevision  int64
	Direction             string
}

// DeleteChatQueueItemInput 移除未派发项，保留幂等墓碑。
type DeleteChatQueueItemInput struct {
	ConversationID        string
	ItemID                string
	ExpectedQueueRevision int64
	ExpectedItemRevision  int64
}

// ClearChatQueueInput 清空可编辑等待项，不影响已认领交接项。
type ClearChatQueueInput struct {
	ConversationID        string
	ExpectedQueueRevision int64
}

// SetChatQueuePausedInput 控制自动认领暂停状态；Reason 为空时手动暂停使用 manual。
type SetChatQueuePausedInput struct {
	ConversationID        string
	ExpectedQueueRevision int64
	Paused                bool
	Reason                string
	Force                 bool // 仅 Manager 内部在状态推进后使用；Wails 输入不开放。
}

// ChatQueueRecoveryReport 汇总启动恢复处理的队项与暂停会话数。
type ChatQueueRecoveryReport struct {
	ResetClaims        int64
	InterruptedClaimed int64
	PausedQueues       int64
	BlockedFullAccess  int64
}
