package agent

import (
	"context"
	"errors"
	"io"
	"math"
	"sync"

	"walle-agent/internal/provider"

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

// goalBudgetModel 始终统计执行与验收用量，只有显式设置累计上限时才扣减可用额度。
// Provider 有实际用量时以其为准，缺少用量时仍记入本地估算值。
type goalBudgetModel struct {
	model.ToolCallingChatModel
	budget     *goalTokenBudget
	toolTokens int
	limits     modelLimits
}

func (m *goalBudgetModel) WithTools(info []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	bound, err := m.ToolCallingChatModel.WithTools(info)
	if err != nil {
		return nil, err
	}
	copy := *m
	copy.ToolCallingChatModel = bound
	copy.toolTokens, err = toolTokens(info)
	if err != nil {
		return nil, err
	}
	return &copy, nil
}

// 窗口是本次请求的容量，累计预算涵盖执行、压缩与验收。两者分别决定允许的输出。
func (m *goalBudgetModel) requestOptions(messages []*schema.Message, options []model.Option) (int, []model.Option, error) {
	common := model.GetCommonOptions(nil, options...)
	tools := m.toolTokens
	if len(common.Tools) > 0 {
		var err error
		tools, err = toolTokens(common.Tools)
		if err != nil {
			return 0, nil, err
		}
	}
	estimated := estimateTokens(messages) + tools
	if !m.limits.fits(estimated) {
		return 0, nil, errContextWindow
	}
	maxOutput := math.MaxInt
	if m.budget.limit > 0 {
		input, output := m.budget.totals()
		maxOutput = m.budget.limit - input - output - estimated
		if maxOutput <= 0 {
			return 0, nil, errGoalTokenBudget
		}
	}
	if m.limits.window > 0 {
		maxOutput = min(maxOutput, m.limits.window-estimated)
	}
	if m.limits.output > 0 {
		maxOutput = min(maxOutput, m.limits.output)
	}
	if maxOutput == math.MaxInt || (common.MaxTokens != nil && *common.MaxTokens > 0 && *common.MaxTokens <= maxOutput) {
		return estimated, options, nil
	}
	return estimated, append(options[:len(options):len(options)], model.WithMaxTokens(maxOutput)), nil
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
	return provider.EstimateTextTokens(message.Content) + provider.EstimateTextTokens(message.ReasoningContent) + toolCallTokens(message.ToolCalls)
}
