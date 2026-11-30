// Package services 是 walle 的 Wails Service 层：面向界面的用例编排，
// 业务逻辑在领域包，本层只做参数校验、事务编排与 DTO 转换。
package services

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/storage"

	"github.com/google/uuid"
)

// MaxCompareModels 对比模式单次并行的模型上限（设计文档 M5 D6：影子会话上限 4 路）。
const MaxCompareModels = 4

// 对比 DTO：前后端数据结构。
type (
	// CompareSlot 单模型对比槽位：影子会话标识、终态回答与用量摘要。
	// Status 取值 done / error / cancelled（与消息状态一致）；error 时 Error 带原因。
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
	// AdoptResult 接力结果：落入主会话的 assistant 消息与切换后的模型引用。
	AdoptResult struct {
		AssistantMessageID string `json:"assistantMessageId"`
		ModelRef           string `json:"modelRef"`
	}
)

// CompareService 多模型对比 API（M5 T4）：把一条提示词 fan-out 到 N 个影子会话
// 并行执行（复用 engine.Run，引擎零改动，设计文档 M5 D6），全部结束后汇总各模型
// 的回答/耗时/token/错误；再把选定回答接力回主会话。
// 只做编排，执行在 agent.Engine，持久化在 storage repo。
type CompareService struct {
	engine   *agent.Engine
	convRepo *storage.ConversationRepo
	msgRepo  *storage.MessageRepo
}

// NewCompareService 创建 CompareService。
func NewCompareService(engine *agent.Engine, convRepo *storage.ConversationRepo, msgRepo *storage.MessageRepo) *CompareService {
	return &CompareService{engine: engine, convRepo: convRepo, msgRepo: msgRepo}
}

// CompareModels 多模型对比：主会话先落 user 消息，随后为每个模型创建一个隐藏
// 影子会话（archived=1、同 compare_group_id、标题"[对比] 模型名"、继承主会话预设
// 与系统提示）并行执行一轮，阻塞至全部结束后按入参顺序返回槽位汇总。
// 单模型失败只影响自身槽位（Status=error + Error），不影响其余槽位。
func (s *CompareService) CompareModels(conversationID, prompt string, modelRefs []string) ([]CompareSlot, error) {
	if strings.TrimSpace(prompt) == "" {
		return nil, errEmptyContent
	}
	if len(modelRefs) == 0 {
		return nil, fmt.Errorf("对比至少需要 1 个模型")
	}
	if len(modelRefs) > MaxCompareModels {
		return nil, fmt.Errorf("对比最多支持 %d 个模型，收到 %d 个", MaxCompareModels, len(modelRefs))
	}
	seen := make(map[string]bool, len(modelRefs))
	for _, ref := range modelRefs {
		if _, _, err := agent.ParseModelRef(ref); err != nil {
			return nil, fmt.Errorf("无效的模型引用 %q: %w", ref, err)
		}
		if seen[ref] {
			return nil, fmt.Errorf("模型引用重复: %q", ref)
		}
		seen[ref] = true
	}

	ctx := context.Background()
	conv, err := s.convRepo.Get(ctx, conversationID)
	if err != nil {
		return nil, fmt.Errorf("conversation not found: %w", err)
	}

	// 主会话落 user 消息；各模型的回答经 AdoptComparison 接力落库
	userMsg := &storage.Message{ConversationID: conversationID, Role: storage.RoleUser, Status: storage.StatusDone}
	if err := s.msgRepo.Create(ctx, userMsg); err != nil {
		return nil, fmt.Errorf("write compare prompt: %w", err)
	}
	if err := s.msgRepo.AppendPart(ctx, &storage.MessagePart{MessageID: userMsg.ID, Type: storage.PartText, Content: prompt}); err != nil {
		return nil, fmt.Errorf("write compare prompt part: %w", err)
	}

	groupID := uuid.NewString()
	slots := make([]CompareSlot, len(modelRefs))
	var wg sync.WaitGroup
	for i, ref := range modelRefs {
		wg.Add(1)
		go func(i int, ref string) {
			defer wg.Done()
			slots[i] = s.runSlot(ctx, conv, groupID, prompt, ref)
		}(i, ref)
	}
	wg.Wait()
	return slots, nil
}

// runSlot 执行单个模型槽位：建影子会话 → engine.Run → 等待终态并汇总。
func (s *CompareService) runSlot(ctx context.Context, main *storage.Conversation, groupID, prompt, modelRef string) CompareSlot {
	_, modelID, err := agent.ParseModelRef(modelRef)
	if err != nil {
		return CompareSlot{ModelRef: modelRef, Status: storage.StatusError, Error: err.Error()}
	}
	slot := CompareSlot{ModelRef: modelRef, ModelName: modelID}

	shadow := &storage.Conversation{
		Title:          "[对比] " + modelID,
		ModelID:        modelRef,
		SystemPrompt:   main.SystemPrompt, // 同提示词对比，保证公平
		PresetID:       main.PresetID,
		Archived:       true, // 影子会话：List 过滤不出现在会话列表
		CompareGroupID: groupID,
	}
	if err := s.convRepo.Create(ctx, shadow); err != nil {
		slot.Status = storage.StatusError
		slot.Error = fmt.Errorf("创建影子会话失败: %w", err).Error()
		return slot
	}
	slot.ConversationID = shadow.ID

	start := time.Now()
	userMsg, assistantMsg, done, err := s.engine.Run(ctx, shadow.ID, prompt, modelRef, "")
	if err != nil {
		slot.Status = storage.StatusError
		slot.Error = err.Error()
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
		slot.Error = result.Err.Error()
	}
	if result.Status == storage.StatusDone {
		slot.Answer = s.lastAssistantText(ctx, shadow.ID)
	}
	return slot
}

// AdoptComparison 接力：把影子会话中选中的回答落入主会话（assistant 消息 + 原文），
// 并把主会话绑定模型切换为选中模型（设计文档 M5 D6）；影子会话保留为归档记录供审计。
func (s *CompareService) AdoptComparison(conversationID, shadowConversationID string) (*AdoptResult, error) {
	ctx := context.Background()
	if _, err := s.convRepo.Get(ctx, conversationID); err != nil {
		return nil, fmt.Errorf("conversation not found: %w", err)
	}
	shadow, err := s.convRepo.Get(ctx, shadowConversationID)
	if err != nil {
		return nil, fmt.Errorf("shadow conversation not found: %w", err)
	}
	if !shadow.Archived || shadow.CompareGroupID == "" {
		return nil, fmt.Errorf("会话 %s 不是对比影子会话", shadowConversationID)
	}

	answer, runID := s.lastAssistantAnswer(ctx, shadowConversationID)
	if answer == "" {
		return nil, fmt.Errorf("选中的对比会话没有可用回答")
	}

	msg := &storage.Message{ConversationID: conversationID, Role: storage.RoleAssistant, Status: storage.StatusDone, RunID: runID}
	if err := s.msgRepo.Create(ctx, msg); err != nil {
		return nil, fmt.Errorf("write adopted answer: %w", err)
	}
	if err := s.msgRepo.AppendPart(ctx, &storage.MessagePart{MessageID: msg.ID, Type: storage.PartText, Content: answer}); err != nil {
		return nil, fmt.Errorf("write adopted answer part: %w", err)
	}
	if err := s.convRepo.SetModel(ctx, conversationID, shadow.ModelID); err != nil {
		return nil, fmt.Errorf("switch conversation model: %w", err)
	}
	return &AdoptResult{AssistantMessageID: msg.ID, ModelRef: shadow.ModelID}, nil
}

// lastAssistantText 取会话最后一条助手消息的文本（对比回答汇总用）。
func (s *CompareService) lastAssistantText(ctx context.Context, conversationID string) string {
	text, _ := s.lastAssistantAnswer(ctx, conversationID)
	return text
}

// lastAssistantAnswer 取会话最后一条已完成助手消息的文本与 RunID。
func (s *CompareService) lastAssistantAnswer(ctx context.Context, conversationID string) (string, string) {
	history, err := s.msgRepo.ListByConversation(ctx, conversationID)
	if err != nil {
		return "", ""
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
			return sb.String(), msg.Message.RunID
		}
	}
	return "", ""
}
