package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"

	"github.com/google/uuid"
)

// ApprovalSource 是审批请求的真实执行来源，用于界面定位和授权绑定。
type ApprovalSource struct {
	ProjectID      string `json:"projectId,omitempty"`
	ConversationID string `json:"conversationId"`
	RunID          string `json:"runId"`
	MessageID      string `json:"messageId,omitempty"`
	Workspace      string `json:"workspace,omitempty"`
	WorkspaceMode  string `json:"workspaceMode,omitempty"`
	ToolIdentity   string `json:"toolIdentity"`
	ToolVersion    string `json:"toolVersion,omitempty"`
	ToolRevision   uint64 `json:"toolRevision,omitempty"`
}

// ApprovalRequest 是发起审批时推送前端的数据。
type ApprovalRequest struct {
	ToolCallID      string          `json:"toolCallId"`
	ToolName        string          `json:"toolName"`
	Input           json.RawMessage `json:"input"`
	Risk            RiskLevel       `json:"risk"`
	Description     string          `json:"description"` // 人类可读的操作摘要
	RememberScope   string          `json:"rememberScope"`
	ProgressBatchID string          `json:"progressBatchId,omitempty"`
	ProgressCallID  string          `json:"progressCallId,omitempty"`
	ApprovalSource
}

// ApprovalDecision 用户的审批决策。
type ApprovalDecision struct {
	Allow    bool `json:"allow"`
	Remember bool `json:"remember"` // 本会话总是允许该工具
}

// ApprovalWaitState projects overlapping approvals for a single Run to one durable task state.
type ApprovalWaitState struct {
	mu            sync.Mutex
	waiting       int
	finishContext context.Context
	setWaiting    func(context.Context, bool) error
}

// NewApprovalWaitState takes the current Run's authoritative task transition callback.
func NewApprovalWaitState(finishContext context.Context, setWaiting func(context.Context, bool) error) *ApprovalWaitState {
	return &ApprovalWaitState{finishContext: finishContext, setWaiting: setWaiting}
}

func (s *ApprovalWaitState) enter(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.waiting == 0 {
		if err := s.setWaiting(ctx, true); err != nil {
			return NewOperationEvidenceError(OperationEvidenceApprovalEnter, "", err)
		}
	}
	s.waiting++
	return nil
}

func (s *ApprovalWaitState) leave() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waiting--
	if s.waiting != 0 {
		return nil
	}
	if err := s.setWaiting(s.finishContext, false); err != nil {
		return NewOperationEvidenceError(OperationEvidenceApprovalLeave, "", err)
	}
	return nil
}

// PermissionMode 权限模式。
type PermissionMode string

const (
	PermStrict   PermissionMode = "strict"   // 所有非 low 工具经审批
	PermBalanced PermissionMode = "balanced" // low 放行，medium/high 审批
	PermAuto     PermissionMode = "auto"     // low/medium 放行，high 审批
)

type noApprovalPromptsKey struct{}

var errInteractiveApprovalUnavailable = errors.New("当前为非交互运行，无法请求批准，请在桌面对话执行该操作")

// WithoutApprovalPrompts 标记无法交互审批的执行。需要新授权的操作直接拒绝。
func WithoutApprovalPrompts(ctx context.Context) context.Context {
	return context.WithValue(ctx, noApprovalPromptsKey{}, true)
}

// ValidateApprovalMode 校验用户的审批覆盖项。空值沿用所选预设的默认档位。
func ValidateApprovalMode(mode PermissionMode) error {
	switch mode {
	case "", PermStrict, PermBalanced, PermAuto:
		return nil
	default:
		return fmt.Errorf("无效的审批档位 %q", mode)
	}
}

// ApprovalManager 管理高风险工具的阻塞式审批。
type ApprovalManager struct {
	bus *eventbus.Bus

	mu      sync.Mutex
	pending map[string]*pendingApproval

	// sessionAllow 记录"本会话总是允许"的授权，绑定来源目录与工具身份。
	sessionMu    sync.Mutex
	sessionAllow map[string]map[approvalAllowKey]bool
}

type approvalAllowKey struct {
	RunID         string
	ProjectID     string
	Workspace     string
	WorkspaceMode string
	ToolName      string
	ToolIdentity  string
	ToolVersion   string
	ToolRevision  uint64
	Risk          RiskLevel
}

type pendingApproval struct {
	ch     chan ApprovalDecision
	mode   PermissionMode
	source ApprovalSource
}

// NewApprovalManager 创建审批管理器。
func NewApprovalManager(bus *eventbus.Bus) *ApprovalManager {
	return &ApprovalManager{
		bus:          bus,
		pending:      make(map[string]*pendingApproval),
		sessionAllow: make(map[string]map[approvalAllowKey]bool),
	}
}

// admitFullAccess 校验受保护的本轮授权，独立于常规审批和会话授权记忆。
func (m *ApprovalManager) admitFullAccess(ctx context.Context, rc *RunContext, registry *Registry, entry Entry) (context.Context, func(), error) {
	if m == nil || registry == nil || rc.FullAccess == nil {
		return nil, nil, errFullAccessMissing
	}
	if disabled, _ := ctx.Value(noApprovalPromptsKey{}).(bool); disabled {
		return nil, nil, errInteractiveApprovalUnavailable
	}
	registry.mu.RLock()
	defer registry.mu.RUnlock()
	if err := registry.validateEntryLocked(entry); err != nil {
		rc.FullAccess.Revoke()
		return nil, nil, err
	}
	return rc.FullAccess.admit(ctx, rc, registry, entry)
}

// Request 对一次工具调用请求审批并阻塞等待决策。
// ctx 取消（Run 取消）时自动返回拒绝。
func (m *ApprovalManager) Request(ctx context.Context, conversationID, runID, messageID, toolName string, input json.RawMessage, risk RiskLevel) (ApprovalDecision, error) {
	return m.RequestWithSource(ctx, ApprovalSource{
		ConversationID: conversationID,
		RunID:          runID,
		MessageID:      messageID,
		ToolIdentity:   toolName,
	}, toolName, input, risk)
}

// RequestWithSource 保留真实执行来源，并按来源目录和工具身份校验 remembered 授权。
func (m *ApprovalManager) RequestWithSource(ctx context.Context, source ApprovalSource, toolName string, input json.RawMessage, risk RiskLevel) (ApprovalDecision, error) {
	if strings.TrimSpace(source.ConversationID) == "" || strings.TrimSpace(source.RunID) == "" || strings.TrimSpace(source.ToolIdentity) == "" {
		return ApprovalDecision{}, fmt.Errorf("approval source is incomplete")
	}
	toolCallID := uuid.NewString()
	allowKey := approvalAllowKey{
		ProjectID: source.ProjectID, Workspace: source.Workspace, WorkspaceMode: source.WorkspaceMode,
		ToolName: toolName, ToolIdentity: source.ToolIdentity, ToolVersion: source.ToolVersion,
		ToolRevision: source.ToolRevision, Risk: risk,
	}
	rememberScope := "conversation"
	if rc, _ := RunContextFrom(ctx); rc != nil && rc.RequireFreshApproval && rc.RunID == source.RunID {
		allowKey.RunID = source.RunID
		rememberScope = "run"
	}

	m.sessionMu.Lock()
	allowed := m.sessionAllow[source.ConversationID][allowKey]
	m.sessionMu.Unlock()
	if allowed {
		return ApprovalDecision{Allow: true}, nil
	}
	if disabled, _ := ctx.Value(noApprovalPromptsKey{}).(bool); disabled {
		return ApprovalDecision{}, errInteractiveApprovalUnavailable
	}
	var waiting *ApprovalWaitState
	if rc, _ := RunContextFrom(ctx); rc != nil && rc.RunID == source.RunID && rc.ConversationID == source.ConversationID {
		waiting = rc.ApprovalWaiting
	}
	if waiting != nil {
		if err := waiting.enter(ctx); err != nil {
			return ApprovalDecision{}, err
		}
	}

	ch := make(chan ApprovalDecision, 1)
	m.mu.Lock()
	m.pending[toolCallID] = &pendingApproval{ch: ch, source: source}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.pending, toolCallID)
		m.mu.Unlock()
	}()
	progress := progressCallFrom(ctx)
	var progressBatchID, progressCallID string
	if progress != nil {
		if err := progress.update(storage.ProgressCallWaitingApproval, "", nil); err != nil {
			if waiting != nil {
				err = errors.Join(err, waiting.leave())
			}
			return ApprovalDecision{}, err
		}
		progressBatchID, progressCallID = progress.identity.BatchID, progress.identity.CallID
	}

	m.bus.Publish("chat:event", events.StreamEvent{
		ConversationID: source.ConversationID,
		MessageID:      source.MessageID,
		RunID:          source.RunID,
		Type:           events.EventInterrupt,
		Seq:            0,
		Payload: ApprovalRequest{
			ToolCallID:      toolCallID,
			ToolName:        toolName,
			Input:           input,
			Risk:            risk,
			RememberScope:   rememberScope,
			ApprovalSource:  source,
			ProgressBatchID: progressBatchID,
			ProgressCallID:  progressCallID,
		},
		Timestamp: nowMs(),
	})

	var decision ApprovalDecision
	var waitErr error
	select {
	case decision = <-ch:
	case <-ctx.Done():
		waitErr = ctx.Err()
	case <-time.After(5 * time.Minute):
		waitErr = fmt.Errorf("approval timed out")
	}
	if waiting != nil {
		if err := waiting.leave(); err != nil {
			return ApprovalDecision{}, errors.Join(waitErr, err)
		}
	}
	if progress != nil && !progress.start.IsZero() && decision.Allow {
		if err := progress.update(storage.ProgressCallRunning, "", nil); err != nil {
			return ApprovalDecision{}, err
		}
	}
	if decision.Allow && decision.Remember {
		m.remember(source.ConversationID, allowKey)
	}
	return decision, waitErr
}

// Resolve 前端提交审批决策。
func (m *ApprovalManager) Resolve(toolCallID string, d ApprovalDecision) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.pending[toolCallID]
	if !ok {
		return fmt.Errorf("approval %s not found or expired", toolCallID)
	}
	delete(m.pending, toolCallID)
	p.ch <- d
	return nil
}

// DenyAllForRun 取消 Run 时拒绝所有等待中的审批。
func (m *ApprovalManager) DenyAllForRun(runID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, p := range m.pending {
		if p.source.RunID != runID {
			continue
		}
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

// ClearRunAllow 收回专用于续作尝试的临时授权。
func (m *ApprovalManager) ClearRunAllow(conversationID, runID string) {
	m.sessionMu.Lock()
	defer m.sessionMu.Unlock()
	for key := range m.sessionAllow[conversationID] {
		if key.RunID == runID {
			delete(m.sessionAllow[conversationID], key)
		}
	}
}

func (m *ApprovalManager) remember(conversationID string, key approvalAllowKey) {
	m.sessionMu.Lock()
	defer m.sessionMu.Unlock()
	if m.sessionAllow[conversationID] == nil {
		m.sessionAllow[conversationID] = make(map[approvalAllowKey]bool)
	}
	m.sessionAllow[conversationID][key] = true
}

// StricterPermissionMode 返回两个权限模式中更严格的一个。
func StricterPermissionMode(modes ...PermissionMode) PermissionMode {
	result := PermissionMode("")
	bestRank := -1
	for _, mode := range modes {
		rank := -1
		switch mode {
		case PermAuto:
			rank = 0
		case PermBalanced:
			rank = 1
		case PermStrict:
			rank = 2
		default:
			continue
		}
		if rank > bestRank {
			result = mode
			bestRank = rank
		}
	}
	return result
}

// NeedsApproval 判断工具调用在当前权限模式下是否需要审批。
func NeedsApproval(mode PermissionMode, risk RiskLevel) bool {
	switch mode {
	case PermAuto:
		return risk == RiskHigh
	case PermStrict:
		return risk != RiskLow
	default: // balanced
		return risk == RiskMedium || risk == RiskHigh
	}
}

func nowMs() int64 { return time.Now().UnixMilli() }
