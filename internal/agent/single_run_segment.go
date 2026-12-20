package agent

import (
	"context"
	"errors"
	"maps"
	"sync"
	"time"

	"walle-agent/internal/provider"
	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"
)

const segmentContinuationPrompt = "继续完成当前会话任务中尚未完成且可执行的工作。先核对已提交的工具结果和任务事实，不要重复已完成的操作。"

const maxSegmentRetries = 3

func segmentRetryBackoff(retry int, jitter func(time.Duration) time.Duration) time.Duration {
	if retry < 1 {
		retry = 1
	}
	if retry > maxSegmentRetries {
		retry = maxSegmentRetries
	}
	delay := time.Duration(1<<(retry-1)) * 2 * time.Second
	if jitter != nil {
		return jitter(delay)
	}
	return addRetryJitter(delay)
}

func waitForRetry(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func retryableSegmentFailure(err error) bool {
	classified := provider.ClassifyError(err)
	var typed *provider.ClassifiedError
	if !errors.As(classified, &typed) {
		return false
	}
	switch typed.Code {
	case provider.ErrorTimeout, provider.ErrorNetwork, provider.ErrorServer:
		return true
	default:
		return false
	}
}

// runSegmentController 是单 Run 多段能力的测试/内部装配入口。生产入口在 Task 4 前保持 nil。
type runSegmentController struct {
	MaxSegments          int
	RetryFirstGeneration bool
	ShouldContinue       func(context.Context, segmentDecisionInput) (bool, error)
}

type segmentDecisionInput struct {
	Segment        int
	RunID          string
	ConversationID string
	Before         *storage.TaskResumeFacts
	After          *storage.TaskResumeFacts
	Snapshot       []*schema.Message
}

// segmentSnapshotMiddleware 只在 Eino 正常结束时取得完整状态，供同一 Run 的下一段使用。
type segmentSnapshotMiddleware struct {
	adk.BaseChatModelAgentMiddleware
	mu       sync.Mutex
	snapshot []*schema.Message
}

func (m *segmentSnapshotMiddleware) AfterAgent(ctx context.Context, state *adk.ChatModelAgentState) (context.Context, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snapshot = cloneRunMessages(state.Messages)
	return ctx, nil
}

func (m *segmentSnapshotMiddleware) take() []*schema.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	snapshot := m.snapshot
	m.snapshot = nil
	return snapshot
}

func (m *segmentSnapshotMiddleware) peek() []*schema.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneRunMessages(m.snapshot)
}

// runIterationGuard 让同一 Run 的所有段共享逻辑生成额度，避免重建 Runner 后重置上限。
type runIterationGuard struct {
	adk.BaseChatModelAgentMiddleware
	max  int
	used int
}

func (g *runIterationGuard) BeforeModelRewriteState(ctx context.Context, state *adk.ChatModelAgentState, _ *adk.ModelContext) (context.Context, *adk.ChatModelAgentState, error) {
	if g.max > 0 && g.used >= g.max {
		return ctx, state, adk.ErrExceedMaxIterations
	}
	ctx = provider.WithRetryMetadata(ctx, provider.NewRetryMetadata())
	g.used++
	return ctx, state, nil
}

func (e *Engine) taskFactsForSegment(ctx context.Context, conversationID, runID string) (*storage.TaskResumeFacts, error) {
	if e.workTasks == nil {
		return nil, nil
	}
	facts, err := e.workTasks.ResumeFacts(ctx, conversationID, runID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil
	}
	return facts, err
}

func continuationMessages(snapshot []*schema.Message, instruction string, facts *storage.TaskResumeFacts) []*schema.Message {
	messages := cloneRunMessages(snapshot)
	if len(messages) > 0 && messages[0] != nil && messages[0].Role == schema.System && messages[0].Content == instruction {
		messages = messages[1:]
	}
	prompt := segmentContinuationPrompt
	if facts != nil && facts.Task != nil {
		resumeText, _ := taskResumeText(facts, nil)
		prompt += "\n\n" + resumeText
	}
	return append(messages, schema.UserMessage(prompt))
}

func cloneRunMessages(messages []*schema.Message) []*schema.Message {
	if messages == nil {
		return nil
	}
	cloned := make([]*schema.Message, len(messages))
	for i, message := range messages {
		if message == nil {
			continue
		}
		copyMessage := *message
		copyMessage.Extra = maps.Clone(message.Extra)
		copyMessage.ToolCalls = append([]schema.ToolCall(nil), message.ToolCalls...)
		for j := range copyMessage.ToolCalls {
			call := &copyMessage.ToolCalls[j]
			call.Extra = maps.Clone(call.Extra)
			if call.Index != nil {
				index := *call.Index
				call.Index = &index
			}
		}
		copyMessage.MultiContent = append([]schema.ChatMessagePart(nil), message.MultiContent...)
		copyMessage.UserInputMultiContent = append([]schema.MessageInputPart(nil), message.UserInputMultiContent...)
		copyMessage.AssistantGenMultiContent = append([]schema.MessageOutputPart(nil), message.AssistantGenMultiContent...)
		if message.ResponseMeta != nil {
			responseMeta := *message.ResponseMeta
			if message.ResponseMeta.Usage != nil {
				usage := *message.ResponseMeta.Usage
				responseMeta.Usage = &usage
			}
			copyMessage.ResponseMeta = &responseMeta
		}
		cloned[i] = &copyMessage
	}
	return cloned
}
