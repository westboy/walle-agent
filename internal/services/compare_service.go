// Package services 是 walle 的 Wails Service 层：面向界面的用例编排，
// 业务逻辑在领域包，本层只做参数校验、事务编排与 DTO 转换。
package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
)

// MaxCompareModels 多模型对比单次并行的模型上限（设计文档 M5 D6：影子会话上限 4 路）。
const MaxCompareModels = 4

var errCompareEntryDisabled = errors.New("当前能力预设不允许多模型对比")

// 对比 DTO：前后端数据结构。
type (
	// CompareSlot 单模型对比槽位：影子会话标识、终态回答与用量摘要。
	// 开始时是 pending，终态取值 done / error / cancelled。
	CompareSlot struct {
		ModelRef           string `json:"modelRef"`
		ModelName          string `json:"modelName"` // 展示名（模型 ID 部分）
		ConversationID     string `json:"conversationId"`
		UserMessageID      string `json:"userMessageId"`
		AssistantMessageID string `json:"assistantMessageId"`
		RunID              string `json:"runId"`
		Status             string `json:"status"`
		Answer             string `json:"answer"` // 回答全文（text 片段聚合）
		DurationMs         int64  `json:"durationMs"`
		InputTokens        int    `json:"inputTokens"`
		OutputTokens       int    `json:"outputTokens"`
		Error              string `json:"error"`
	}
	// CompareStartDTO 先返回稳定的影子会话标识，使 UI 在执行前完成事件路由。
	CompareStartDTO struct {
		GroupID string        `json:"groupId"`
		Slots   []CompareSlot `json:"slots"`
	}
	// AdoptResult 接力结果：落入主会话的 assistant 消息与切换后的模型引用。
	AdoptResult struct {
		AssistantMessageID string `json:"assistantMessageId"`
		ModelRef           string `json:"modelRef"`
	}
)

type preparedComparison struct {
	ctx     context.Context
	cancel  context.CancelFunc
	prompt  string
	preset  *agent.Preset
	slots   []CompareSlot
	started bool
}

// CompareService 编排多模型对比、流式结果与接力。每组影子会话绑定同一条主会话提示词。
type CompareService struct {
	engine    *agent.Engine
	convRepo  *storage.ConversationRepo
	msgRepo   *storage.MessageRepo
	lifecycle *lifecycle.Manager
	mu        sync.Mutex
	groups    map[string]*preparedComparison
}

// NewCompareService 创建 CompareService。
func NewCompareService(engine *agent.Engine, convRepo *storage.ConversationRepo, msgRepo *storage.MessageRepo, managers ...*lifecycle.Manager) *CompareService {
	var manager *lifecycle.Manager
	if len(managers) > 0 {
		manager = managers[0]
	}
	return &CompareService{engine: engine, convRepo: convRepo, msgRepo: msgRepo, lifecycle: manager, groups: make(map[string]*preparedComparison)}
}

func (s *CompareService) begin(ctx context.Context) (*lifecycle.Operation, error) {
	if s.lifecycle == nil {
		return &lifecycle.Operation{Context: ctx, FinishContext: context.WithoutCancel(ctx)}, nil
	}
	return s.lifecycle.Begin(ctx)
}

// CompareModels 保留同步入口，桌面界面用分步入口接收流式状态。
func (s *CompareService) CompareModels(conversationID, prompt string, modelRefs []string) ([]CompareSlot, error) {
	ctx := context.Background()
	group, err := s.StartComparison(ctx, conversationID, prompt, modelRefs, "")
	if err != nil {
		return nil, err
	}
	return s.RunComparison(ctx, group.GroupID)
}

// StartComparison 快照本次预设并准备影子会话，允许前端先订阅再执行。
func (s *CompareService) StartComparison(ctx context.Context, conversationID, prompt string, modelRefs []string, presetID string) (*CompareStartDTO, error) {
	op, err := s.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer op.Done()
	ctx = op.Context
	if strings.TrimSpace(prompt) == "" {
		return nil, errEmptyContent
	}
	if len(modelRefs) == 0 {
		return nil, fmt.Errorf("对比至少需要 1 个模型")
	}
	if len(modelRefs) > MaxCompareModels {
		return nil, fmt.Errorf("对比最多支持 %d 个模型，收到 %d 个", MaxCompareModels, len(modelRefs))
	}
	slots := make([]CompareSlot, len(modelRefs))
	seen := make(map[string]bool, len(modelRefs))
	for i, ref := range modelRefs {
		_, modelName, err := agent.ParseModelRef(ref)
		if err != nil {
			return nil, fmt.Errorf("无效的模型引用 %q: %w", ref, err)
		}
		if seen[ref] {
			return nil, fmt.Errorf("模型引用重复: %q", ref)
		}
		seen[ref] = true
		slots[i] = CompareSlot{ModelRef: ref, ModelName: modelName, Status: "pending"}
	}

	conv, err := s.convRepo.Get(ctx, conversationID)
	if err != nil {
		return nil, fmt.Errorf("找不到主对话: %w", err)
	}
	preset, err := s.engine.ResolvePreset(ctx, presetID, conv.PresetID)
	if err != nil {
		return nil, err
	}
	if !preset.AllowsEntry(agent.PresetEntryCompare) {
		return nil, errCompareEntryDisabled
	}

	// 保留选中预设的回答风格与规划语义，收紧工具白名单以免并行比较产生副作用。
	restricted := *preset
	restricted.Tools = nil
	restricted.SystemPrompt += "\n本轮仅比较各模型的文字回答。请根据给出的信息回答，工具不可用。"

	shadows := make([]storage.Conversation, len(slots))
	for i, slot := range slots {
		shadows[i] = storage.Conversation{
			Title:         "[对比] " + slot.ModelName,
			ModelID:       slot.ModelRef,
			SystemPrompt:  conv.SystemPrompt,
			PresetID:      preset.ID,
			ProjectID:     conv.ProjectID,
			WorkspacePath: conv.WorkspacePath,
			WorkspaceMode: conv.WorkspaceMode,
			Archived:      true,
		}
	}
	userMsg := &storage.Message{ConversationID: conversationID, Role: storage.RoleUser, Status: storage.StatusDone}
	if err := s.convRepo.CreateComparison(ctx, userMsg, prompt, shadows); err != nil {
		return nil, fmt.Errorf("准备模型对比: %w", err)
	}
	for i := range slots {
		slots[i].ConversationID = shadows[i].ID
	}

	runCtx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.groups[userMsg.ID] = &preparedComparison{ctx: runCtx, cancel: cancel, prompt: prompt, preset: &restricted, slots: slots}
	s.mu.Unlock()
	return &CompareStartDTO{GroupID: userMsg.ID, Slots: slots}, nil
}

// RunComparison 执行已准备的模型组，终态汇总修正断线或漏收事件后的显示。
func (s *CompareService) RunComparison(ctx context.Context, groupID string) ([]CompareSlot, error) {
	op, err := s.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer op.Done()
	s.mu.Lock()
	group, ok := s.groups[groupID]
	if !ok || group.started {
		s.mu.Unlock()
		return nil, fmt.Errorf("对比已结束或正在运行")
	}
	group.started = true
	s.mu.Unlock()

	stopOperation := context.AfterFunc(op.Context, group.cancel)
	defer stopOperation()
	stopCaller := context.AfterFunc(ctx, group.cancel)
	defer stopCaller()
	if op.Context.Err() != nil || ctx.Err() != nil {
		group.cancel()
	}
	defer func() {
		group.cancel()
		s.mu.Lock()
		delete(s.groups, groupID)
		s.mu.Unlock()
	}()

	results := make([]CompareSlot, len(group.slots))
	var wg sync.WaitGroup
	for i, slot := range group.slots {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = s.runSlot(group.ctx, slot, group.prompt, group.preset)
		}()
	}
	wg.Wait()
	return results, nil
}

// CancelComparison 停止模型组，包括尚未执行或仍在创建 Run 的槽位。
func (s *CompareService) CancelComparison(groupID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if group := s.groups[groupID]; group != nil {
		group.cancel()
		if !group.started {
			delete(s.groups, groupID)
		}
	}
}

func (s *CompareService) runSlot(ctx context.Context, slot CompareSlot, prompt string, preset *agent.Preset) CompareSlot {
	start := time.Now()
	options := agent.RunOptions{PinModel: true, OmitLocalContext: true, Source: storage.RunSourceCompare}
	userMsg, assistantMsg, done, err := s.engine.RunWithPresetAndOptions(ctx, slot.ConversationID, prompt, slot.ModelRef, preset, options)
	if err != nil {
		slot.Status = storage.StatusError
		slot.Error = compareStartErrorMessage(err)
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			slot.Status = storage.StatusCancelled
			slot.Error = ""
		}
		slot.DurationMs = time.Since(start).Milliseconds()
		return slot
	}
	slot.UserMessageID = userMsg.ID
	slot.AssistantMessageID = assistantMsg.ID
	slot.RunID = assistantMsg.RunID

	result := <-done
	slot.DurationMs = time.Since(start).Milliseconds()
	slot.Status = result.Status
	slot.InputTokens = result.InputTokens
	slot.OutputTokens = result.OutputTokens
	if result.Err != nil {
		// 模型名已由对比列头部展示，这里只放脱敏中文原因，不拼内部 ModelRef（providerID::modelID）或原始英文错误。
		if publicErr := result.PublicError(); publicErr != nil && strings.TrimSpace(publicErr.Error()) != "" {
			slot.Error = publicErr.Error()
		} else {
			slot.Error = "该模型调用失败，请查看对应会话记录。"
		}
	}
	if result.Status == storage.StatusDone {
		slot.Answer = result.Text
	}
	return slot
}

// compareStartErrorMessage 把对比槽启动失败收敛为安全的分类文案，禁止直出原始路径、密钥或内部 ModelRef。
func compareStartErrorMessage(err error) string {
	var typed *provider.ClassifiedError
	if errors.As(provider.ClassifyError(err), &typed) && typed != nil && typed.Code != provider.ErrorInternal && strings.TrimSpace(typed.Message) != "" {
		return typed.Message
	}
	return "模型调用未能启动，请检查模型配置或稍后重试。"
}

// AdoptComparison 接力：把影子会话中选中的回答落入主会话（assistant 消息 + 原文），
// 并把主会话绑定模型切换为选中模型（设计文档 M5 D6）；影子会话保留为归档记录供审计。
func (s *CompareService) AdoptComparison(conversationID, shadowConversationID string) (*AdoptResult, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	ctx := op.Context
	if _, err := s.convRepo.Get(ctx, conversationID); err != nil {
		return nil, fmt.Errorf("conversation not found: %w", err)
	}
	shadow, err := s.convRepo.Get(ctx, shadowConversationID)
	if err != nil {
		return nil, fmt.Errorf("shadow conversation not found: %w", err)
	}
	if !shadow.Archived || shadow.CompareGroupID == "" {
		return nil, fmt.Errorf("对话 %s 不是对比影子对话", shadowConversationID)
	}
	prompt, err := s.msgRepo.Get(ctx, shadow.CompareGroupID)
	if errors.Is(err, storage.ErrNotFound) || (err == nil && (prompt.ConversationID != conversationID || prompt.Role != storage.RoleUser)) {
		return nil, fmt.Errorf("选中的对比回答不属于该对话")
	}
	if err != nil {
		return nil, fmt.Errorf("核对对比对话归属: %w", err)
	}

	answer, runID, err := s.lastAssistantAnswer(ctx, shadowConversationID)
	if err != nil {
		return nil, fmt.Errorf("读取对比回答: %w", err)
	}
	if answer == "" {
		return nil, fmt.Errorf("选中的对比对话没有可用回答")
	}

	msg := &storage.Message{ConversationID: conversationID, ParentID: &prompt.ID, Role: storage.RoleAssistant, Status: storage.StatusDone, RunID: runID}
	if err := s.convRepo.AdoptComparisonAnswer(ctx, msg, answer, shadow.ModelID); err != nil {
		if errors.Is(err, storage.ErrComparisonAlreadyAdopted) {
			return nil, fmt.Errorf("这一组对比已选用其他回答: %w", err)
		}
		return nil, fmt.Errorf("接力对比回答: %w", err)
	}
	return &AdoptResult{AssistantMessageID: msg.ID, ModelRef: shadow.ModelID}, nil
}

// lastAssistantAnswer 取会话最后一条已完成助手消息的文本与 RunID，读取失败显式返回。
func (s *CompareService) lastAssistantAnswer(ctx context.Context, conversationID string) (string, string, error) {
	history, err := s.msgRepo.ListByConversation(ctx, conversationID)
	if err != nil {
		return "", "", fmt.Errorf("读取对比历史: %w", err)
	}
	for i := len(history) - 1; i >= 0; i-- {
		msg := history[i]
		if msg.Message.Role != storage.RoleAssistant || msg.Message.Status != storage.StatusDone {
			continue
		}
		var sb strings.Builder
		for _, p := range msg.Parts {
			if p.Type == storage.PartText {
				sb.WriteString(p.Content)
			}
		}
		if sb.Len() > 0 {
			return sb.String(), msg.Message.RunID, nil
		}
	}
	return "", "", nil
}
