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
	EventGoalProgress    EventType = "goal_progress"       // {goalId, turn, status, detail}
	EventPluginChanged   EventType = "plugin_changed"      // {pluginId, action}
	EventTaskNotify      EventType = "task_notify"         // M3+：{taskId, type, status, summary}
	EventArtifactCreated EventType = "artifact_created"    // M5+：{artifactId, type, title}
	EventArtifactUpdated EventType = "artifact_updated"    // M5+：{artifactId, version}
	EventRagDocStatus    EventType = "rag_document_status" // M5+：{documentId, name, status, error?}
	EventModelFailover   EventType = "model_failover"      // M6+：{from, to, reason}
	EventPlanChanged     EventType = "plan_changed"        // Phase 2：{conversationId, runId, planId, version, status, revision}

	EventWorkItemsChanged EventType = "work_items_changed" // 工作项已落库，按事件的会话和 Run 重新查询。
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
	Type           EventType   `json:"type"`
	Seq            int64       `json:"seq"`
	Payload        interface{} `json:"payload"`
	Timestamp      int64       `json:"timestamp"`
}

// 各事件的 Payload 结构（M1 实现部分）。
type (
	DeltaPayload struct {
		Text string `json:"text"`
	}
	UsagePayload struct {
		InputTokens  int    `json:"inputTokens"`
		OutputTokens int    `json:"outputTokens"`
		ProviderID   string `json:"providerId,omitempty"` // M3 增量：供用量落库
		Model        string `json:"model,omitempty"`      // M3 增量：供用量落库
	}
	DonePayload struct {
		Status       string `json:"status"` // done / cancelled
		FinishReason string `json:"finishReason,omitempty"`
	}
	ErrorPayload struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		Retryable bool   `json:"retryable"`
	}
	PlanChangedPayload struct {
		ConversationID string `json:"conversationId"`
		RunID          string `json:"runId,omitempty"`
		PlanID         string `json:"planId"`
		Version        int    `json:"version"`
		Status         string `json:"status"`
		Revision       int64  `json:"revision"`
	}
)
