package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"unicode/utf8"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/google/uuid"
)

var errGoalTokenBudget = errors.New("剩余 token 预算不足，已停止发起模型调用")

type goalAttemptUsage struct {
	input  int
	output int
}

type goalTokenBudget struct {
	mu       sync.Mutex
	limit    int
	input    int
	output   int
	attempts map[string]goalAttemptUsage
}

func (b *goalTokenBudget) totals() (input, output int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.input, b.output
}

func (b *goalTokenBudget) record(attemptID string, usage *schema.TokenUsage, estimatedInput, estimatedOutput int) {
	input, output := estimatedInput, estimatedOutput
	if usage != nil {
		input = usage.PromptTokens
		output = usage.CompletionTokens
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.attempts == nil {
		b.attempts = make(map[string]goalAttemptUsage)
	}
	previous, exists := b.attempts[attemptID]
	if !exists {
		b.input += input
		b.output += output
	} else {
		b.input += input - previous.input
		b.output += output - previous.output
	}
	b.attempts[attemptID] = goalAttemptUsage{input: input, output: output}
}

// goalBudgetModel 在每次请求前留出估算输入的空间，并把剩余额度发给模型作为输出上限。
// Provider 有实际用量时以其为准，缺少用量时仍记入本地估算值。
type goalBudgetModel struct {
	model.ToolCallingChatModel
	budget          *goalTokenBudget
	toolSchemaRunes int
	contextWindow   int
}

func (m *goalBudgetModel) WithTools(info []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	bound, err := m.ToolCallingChatModel.WithTools(info)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(info)
	if err != nil {
		return nil, err
	}
	return &goalBudgetModel{
		ToolCallingChatModel: bound,
		budget:               m.budget,
		toolSchemaRunes:      utf8.RuneCount(encoded),
		contextWindow:        m.contextWindow,
	}, nil
}

func (m *goalBudgetModel) requestOptions(messages []*schema.Message, options []model.Option) (int, []model.Option, error) {
	common := model.GetCommonOptions(nil, options...)
	toolSchemaRunes := m.toolSchemaRunes
	if len(common.Tools) > 0 {
		encoded, err := json.Marshal(common.Tools)
		if err != nil {
			return 0, nil, err
		}
		toolSchemaRunes = utf8.RuneCount(encoded)
	}
	estimatedInput := estimateTokens(messages) + toolSchemaRunes + 4*len(messages)
	input, output := m.budget.totals()
	maxOutput := m.budget.limit - input - output - estimatedInput
	if maxOutput <= 0 {
		return 0, nil, errGoalTokenBudget
	}
	if m.contextWindow > 0 {
		maxOutput = min(maxOutput, m.contextWindow-estimatedInput)
		if maxOutput <= 0 {
			return 0, nil, errors.New("目标当前输入按估算已占满模型上下文窗口")
		}
	}
	if bound := common.MaxTokens; bound != nil && *bound > 0 {
		maxOutput = min(maxOutput, *bound)
	}
	requestOptions := append([]model.Option{}, options...)
	requestOptions = append(requestOptions, model.WithMaxTokens(maxOutput))
	return estimatedInput, requestOptions, nil
}

func (m *goalBudgetModel) Generate(ctx context.Context, messages []*schema.Message, options ...model.Option) (*schema.Message, error) {
	estimatedInput, options, err := m.requestOptions(messages, options)
	if err != nil {
		return nil, err
	}
	reply, err := m.ToolCallingChatModel.Generate(ctx, messages, options...)
	m.budget.record(uuid.NewString(), goalMessageUsage(reply), estimatedInput, goalOutputEstimate(reply))
	return reply, err
}

func (m *goalBudgetModel) Stream(ctx context.Context, messages []*schema.Message, options ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	estimatedInput, options, err := m.requestOptions(messages, options)
	if err != nil {
		return nil, err
	}
	attemptID := uuid.NewString()
	stream, err := m.ToolCallingChatModel.Stream(ctx, messages, options...)
	if err != nil {
		m.budget.record(attemptID, nil, estimatedInput, 0)
		return nil, err
	}
	reader, writer := schema.Pipe[*schema.Message](1)
	go func() {
		defer stream.Close()
		defer writer.Close()
		var usage *schema.TokenUsage
		output := 0
		defer func() { m.budget.record(attemptID, usage, estimatedInput, output) }()
		for {
			chunk, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				return
			}
			if reported := goalMessageUsage(chunk); reported != nil {
				usage = reported
			}
			output += goalOutputEstimate(chunk)
			if writer.Send(chunk, err) || err != nil {
				return
			}
		}
	}()
	return reader, nil
}

func goalMessageUsage(message *schema.Message) *schema.TokenUsage {
	if message == nil || message.ResponseMeta == nil {
		return nil
	}
	return message.ResponseMeta.Usage
}

func goalOutputEstimate(message *schema.Message) int {
	if message == nil {
		return 0
	}
	return estimateTokens([]*schema.Message{message}) + utf8.RuneCountInString(message.ReasoningContent)
}
