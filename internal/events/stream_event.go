package events

// EventType 是 StreamEvent 的类型。契约冻结：只允许新增，不允许修改或删除既有值。
type EventType string

const (
	// M1 实现
	EventDelta EventType = "delta" // {text: string}
	EventUsage EventType = "usage" // {inputTokens, outputTokens}
	EventDone  EventType = "done"  // {status: "done"|"cancelled", finishReason}
	EventError EventType = "error" // {code, message, retryable}

	// M2+ 预留（前端忽略未知类型）
	EventThinking        EventType = "thinking"            // {text: string}
	EventToolCall        EventType = "tool_call"           // {toolCallId, name, input, status}
	EventToolResult      EventType = "tool_result"         // {toolCallId, output, error, durationMs}
	EventInterrupt       EventType = "interrupt"           // {toolCallId, name, input, riskLevel}
	EventSubagentStart   EventType = "subagent_start"      // {childRunId, brief}
	EventSubagentEnd     EventType = "subagent_end"        // {childRunId, summary}
	EventGoalProgress    EventType = "goal_progress"       // {goalId, turn, status, detail, revision, stopReason, activeDurationMs}
	EventPluginChanged   EventType = "plugin_changed"      // {pluginId, action}
	EventTaskNotify      EventType = "task_notify"         // M3+：{taskId, type, status, summary}
	EventArtifactCreated EventType = "artifact_created"    // M5+：{artifactId, type, title}
	EventArtifactUpdated EventType = "artifact_updated"    // M5+：{artifactId, version}
	EventRagDocStatus    EventType = "rag_document_status" // M5+：{documentId, name, status, error?}
	EventRagImportStatus EventType = "rag_import_status"   // M5+：{id, kind, status, stage, completed, total, errorCode?}
	EventModelFailover   EventType = "model_failover"      // M6+：{from, to, reason}
	EventModelRetry      EventType = "model_retry"         // {id, attempt, error, code}
	EventPlanChanged     EventType = "plan_changed"        // Phase 2：{conversationId, runId, planId, version, status, revision}

	EventWorkItemsChanged                 EventType = "work_items_changed"                 // 工作项已落库，按事件的会话和 Run 重新查询。
	EventRunMetrics                       EventType = "run_metrics"                        // 当前 Run 的实时计量快照。
	EventFullAccessChanged                EventType = "full_access_changed"                // 一轮完全访问的业务状态变更。
	EventFullAccessSessionChanged         EventType = "full_access_session_changed"        // 会话级完全访问授权已提交，按会话和修订回查。
	EventConversationTaskChanged          EventType = "conversation_task_changed"          // 会话任务已落库，按归属和修订查询。
	EventConversationTitleChanged         EventType = "conversation_title_changed"         // Title 已保存，按会话 ID 回读，不推送正文。
	EventConversationProgressChanged      EventType = "conversation_progress_changed"      // 对话进度已落库，按消息和修订重新查询。
	EventConversationObservabilityChanged EventType = "conversation_observability_changed" // 会话计量已落库，按会话和修订重新查询。
	EventContextCompressionStatus         EventType = "context_compression_status"         // 历史摘要开始，仅用于前端临时状态提示。
	EventRunFileChanged                   EventType = "run_file_changed"                   // 文件已真实写入，仅通知界面刷新文件变更卡片。
	EventChatQueueChanged                 EventType = "chat_queue_changed"                 // 对话输入队列已提交变更，按会话和修订回查快照。
)

// StreamEvent 是后端推送前端的唯一流式事件协议。
// 契约规则（冻结）：
//  1. 一个 assistant 消息：delta* → usage? → done | error
//  2. 前端以 MessageID 定位消息、Seq 排序去重；delta.text 为增量
//  3. done/error 到达前消息 status=streaming；Seq <= lastSeq 的事件丢弃
//  4. 字段只增不改不删，新增事件类型向后兼容
type StreamEvent struct {
	ConversationID string      `json:"conversationId"`
	MessageID      string      `json:"messageId"`
	RunID          string      `json:"runId"`
	RunSegmentID   string      `json:"runSegmentId,omitempty"`
	Type           EventType   `json:"type"`
	Seq            int64       `json:"seq"`
	Payload        interface{} `json:"payload"`
	Timestamp      int64       `json:"timestamp"`
	// OmitDiagnostics applies only to the in-process recorder and is outside the wire contract.
	// It is reserved for explicitly protected or temporary events; permission mode alone must not set it.
	OmitDiagnostics bool `json:"-"`
}

// 各事件的 Payload 结构（M1 实现部分）。
type (
	DeltaPayload struct {
		Text      string `json:"text"`
		SegmentID string `json:"segmentId,omitempty"`
		Offset    int    `json:"offset,omitempty"` // 正文增量在片段内的 UTF-8 字节位置。
	}
	// RunFileChangedPayload 只携带界面刷新所需的安全摘要；文件内容与差异正文仍按需查询。
	RunFileChangedPayload struct {
		Path     string `json:"path"`
		Source   string `json:"source"`
		State    string `json:"state"`
		Added    int    `json:"added"`
		Removed  int    `json:"removed"`
		Recorded bool   `json:"recorded"`
		BatchID  string `json:"batchId,omitempty"`
		CallID   string `json:"callId,omitempty"`
	}
	// ContextCompressionStatusPayload 只表达摘要已开始，避免把临时 UI 提示误用为压缩结果。
	ContextCompressionStatusPayload struct {
		Status string `json:"status"` // running
	}
	// ConversationObservabilityChangedPayload 定位已提交的会话计量修订。
	ConversationObservabilityChangedPayload struct {
		RequestID string `json:"requestId,omitempty"`
		Revision  int64  `json:"revision"`
	}
	// ConversationProgressChangedPayload 定位已提交的片段或批次及消息修订。
	ConversationProgressChangedPayload struct {
		Revision int64  `json:"revision"`
		PartID   string `json:"partId,omitempty"`
		CallID   string `json:"callId,omitempty"`
	}
	UsagePayload struct {
		InputTokens  int    `json:"inputTokens"`
		OutputTokens int    `json:"outputTokens"`
		ProviderID   string `json:"providerId,omitempty"` // M3 增量：供用量落库
		Model        string `json:"model,omitempty"`      // M3 增量：供用量落库
	}
	// RunMetricsPayload 汇总当前 Run 观测到的指标，缺失的供应商统计保持空值。
	RunMetricsPayload struct {
		Source                string  `json:"source"`
		StartedAtMs           int64   `json:"startedAtMs"`
		Running               bool    `json:"running"`
		ElapsedMs             int64   `json:"elapsedMs"`
		FirstReplyMs          *int64  `json:"firstReplyMs,omitempty"`
		TotalTokens           int     `json:"totalTokens,omitempty"`
		InputTokens           int     `json:"inputTokens,omitempty"`
		OutputTokens          int     `json:"outputTokens,omitempty"`
		CacheHitTokens        int     `json:"cacheHitTokens,omitempty"`
		OutputTokensPerSecond float64 `json:"outputTokensPerSecond,omitempty"`
	}
	DonePayload struct {
		Status       string `json:"status"` // done / cancelled
		FinishReason string `json:"finishReason,omitempty"`
	}
	ErrorPayload struct {
		Code        string `json:"code"`
		Message     string `json:"message"`
		Retryable   bool   `json:"retryable"`
		FailureCode string `json:"failureCode,omitempty"`
	}
	ModelRetryPayload struct {
		ID      string `json:"id"`
		Attempt int    `json:"attempt"`
		Error   string `json:"error"`
		Code    string `json:"code"`
	}
	PlanChangedPayload struct {
		ConversationID string `json:"conversationId"`
		RunID          string `json:"runId,omitempty"`
		PlanID         string `json:"planId"`
		Version        int    `json:"version"`
		Status         string `json:"status"`
		Revision       int64  `json:"revision"`
	}
	// ConversationTaskChangedPayload 标识已经提交的会话任务修订。
	ConversationTaskChangedPayload struct {
		TaskID              string `json:"taskId"`
		Revision            int64  `json:"revision"`
		ActiveRunID         string `json:"activeRunId,omitempty"`
		ActiveMessageID     string `json:"activeMessageId,omitempty"`
		FinalizationPending bool   `json:"finalizationPending,omitempty"`
	}
	FullAccessChangedPayload struct {
		ConversationID string `json:"conversationId"`
		ProjectID      string `json:"projectId,omitempty"`
		RunID          string `json:"runId"`
		SessionID      string `json:"sessionId,omitempty"`
		State          string `json:"state"`
		Reason         string `json:"reason,omitempty"`
		Outcome        string `json:"outcome"`
		ReceiptError   bool   `json:"receiptError,omitempty"`
	}
	// ChatQueueChangedPayload 标识已提交的队列修订；事件不携带正文或授权材料，不是业务事实来源。
	ChatQueueChangedPayload struct {
		Revision        int64  `json:"revision"`
		ItemID          string `json:"itemId,omitempty"`
		State           string `json:"state,omitempty"`
		ReasonCode      string `json:"reasonCode,omitempty"`
		ActiveRunID     string `json:"activeRunId,omitempty"`
		ActiveMessageID string `json:"activeMessageId,omitempty"`
	}
	// FullAccessSessionChangedPayload 标识会话授权修订；事件不直接授予权限。
	FullAccessSessionChangedPayload struct {
		ConversationID string `json:"conversationId"`
		SessionID      string `json:"sessionId"`
		State          string `json:"state"`
		Reason         string `json:"reason,omitempty"`
		Revision       int64  `json:"revision"`
	}
)
