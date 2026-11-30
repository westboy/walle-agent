package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"

	"github.com/google/uuid"
)

// ApprovalRequest 是发起审批时推送前端的数据。
type ApprovalRequest struct {
	ToolCallID  string          `json:"toolCallId"`
	ToolName    string          `json:"toolName"`
	Input       json.RawMessage `json:"input"`
	Risk        RiskLevel       `json:"risk"`
	Description string          `json:"description"` // 人类可读的操作摘要
}

// ApprovalDecision 用户的审批决策。
type ApprovalDecision struct {
	Allow    bool `json:"allow"`
	Remember bool `json:"remember"` // 本会话总是允许该工具
}

// PermissionMode 权限模式。
type PermissionMode string

const (
	PermStrict   PermissionMode = "strict"   // 所有非 low 工具逐次审批
	PermBalanced PermissionMode = "balanced" // low 放行，medium/high 审批
	PermAuto     PermissionMode = "auto"     // 全放行（Hooks 仍可拦截）
)

// ApprovalManager 管理高风险工具的阻塞式审批。
type ApprovalManager struct {
	bus *eventbus.Bus

	mu      sync.Mutex
	pending map[string]*pendingApproval

	// sessionAllow 记录"本会话总是允许"的工具（conversationID → toolName set）
	sessionMu    sync.Mutex
	sessionAllow map[string]map[string]bool
}

type pendingApproval struct {
	ch   chan ApprovalDecision
	mode PermissionMode
}

// NewApprovalManager 创建审批管理器。
func NewApprovalManager(bus *eventbus.Bus) *ApprovalManager {
	return &ApprovalManager{
		bus:          bus,
		pending:      make(map[string]*pendingApproval),
		sessionAllow: make(map[string]map[string]bool),
	}
}

// Request 对一次工具调用请求审批并阻塞等待决策。
// ctx 取消（Run 取消）时自动返回拒绝。
func (m *ApprovalManager) Request(ctx context.Context, conversationID, runID, messageID, toolName string, input json.RawMessage, risk RiskLevel) (ApprovalDecision, error) {
	toolCallID := uuid.NewString()

	// 本会话已记住允许 → 直接放行
	m.sessionMu.Lock()
	allowed := m.sessionAllow[conversationID][toolName]
	m.sessionMu.Unlock()
	if allowed {
		return ApprovalDecision{Allow: true}, nil
	}

	ch := make(chan ApprovalDecision, 1)
	m.mu.Lock()
	m.pending[toolCallID] = &pendingApproval{ch: ch}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.pending, toolCallID)
		m.mu.Unlock()
	}()

	// 推送 interrupt 事件给前端
	m.bus.Publish("chat:event", events.StreamEvent{
		ConversationID: conversationID,
		MessageID:      messageID,
		RunID:          runID,
		Type:           events.EventInterrupt,
		Seq:            0,
		Payload: ApprovalRequest{
			ToolCallID: toolCallID,
			ToolName:   toolName,
			Input:      input,
			Risk:       risk,
		},
		Timestamp: nowMs(),
	})

	select {
	case d := <-ch:
		if d.Remember {
			m.remember(conversationID, toolName)
		}
		return d, nil
	case <-ctx.Done():
		return ApprovalDecision{Allow: false}, ctx.Err()
	case <-time.After(5 * time.Minute):
		return ApprovalDecision{Allow: false}, fmt.Errorf("approval timed out")
	}
}

// Resolve 前端提交审批决策。
func (m *ApprovalManager) Resolve(toolCallID string, d ApprovalDecision) error {
	m.mu.Lock()
	p, ok := m.pending[toolCallID]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("approval %s not found or expired", toolCallID)
	}
	p.ch <- d
	return nil
}

// DenyAllForRun 取消 Run 时拒绝所有等待中的审批。
func (m *ApprovalManager) DenyAllForRun(runID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, p := range m.pending {
		p.ch <- ApprovalDecision{Allow: false}
		delete(m.pending, id)
	}
}

// ClearSessionAllow 会话结束时清理"总是允许"记忆。
func (m *ApprovalManager) ClearSessionAllow(conversationID string) {
	m.sessionMu.Lock()
	delete(m.sessionAllow, conversationID)
	m.sessionMu.Unlock()
}

func (m *ApprovalManager) remember(conversationID, toolName string) {
	m.sessionMu.Lock()
	defer m.sessionMu.Unlock()
	if m.sessionAllow[conversationID] == nil {
		m.sessionAllow[conversationID] = make(map[string]bool)
	}
	m.sessionAllow[conversationID][toolName] = true
}

// NeedsApproval 判断工具调用在当前权限模式下是否需要审批。
func NeedsApproval(mode PermissionMode, risk RiskLevel) bool {
	switch mode {
	case PermAuto:
		return false
	case PermStrict:
		return risk != RiskLow
	default: // balanced
		return risk == RiskMedium || risk == RiskHigh
	}
}

func nowMs() int64 { return time.Now().UnixMilli() }
