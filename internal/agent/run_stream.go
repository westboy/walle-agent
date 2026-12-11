package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"
)

type runEventIterator interface {
	Next() (*adk.AgentEvent, bool)
}

type runStreamConfig struct {
	ctx                context.Context
	options            RunOptions
	progress           *conversationProgress
	flushBytes         int
	fullAccess         bool
	emit               func(events.EventType, any)
	emitDelta          func(string, schema.RoleType, string) error
	appendPart         func(*storage.MessagePart) error
	recordUsage        func(*schema.TokenUsage, string, string, textStreamTiming, schema.RoleType, error)
	currentModel       func() (string, string)
	fail               func(string, error) RunResult
	cancelRun          func() RunResult
	persistenceFailure func(error) RunResult
}

type toolCallFrag struct {
	id    string
	name  string
	args  strings.Builder
	start time.Time
}

type runStream struct {
	config         runStreamConfig
	fullText       strings.Builder
	buf            strings.Builder
	thinkBuf       strings.Builder
	tracker        *toolCallTracker
	toolFrags      map[string]*toolCallFrag
	toolFragOrder  []string
	fragKeyByIndex map[int]string
	lastFragKey    string
}

func newRunStream(config runStreamConfig) *runStream {
	return &runStream{
		config: config, tracker: newToolCallTracker(), toolFrags: make(map[string]*toolCallFrag),
		fragKeyByIndex: make(map[int]string),
	}
}

func (s *runStream) text() string {
	return s.fullText.String()
}

func (s *runStream) flush() error {
	if s.buf.Len() > 0 {
		content := s.buf.String()
		if s.config.progress == nil {
			if err := s.config.appendPart(&storage.MessagePart{Type: storage.PartText, Content: content}); err != nil {
				return fmt.Errorf("append assistant text: %w", err)
			}
		}
		s.buf.Reset()
		s.fullText.WriteString(content)
	}
	if s.thinkBuf.Len() > 0 {
		content := s.thinkBuf.String()
		if err := s.config.appendPart(&storage.MessagePart{Type: storage.PartThinking, Content: content}); err != nil {
			return fmt.Errorf("append assistant thinking: %w", err)
		}
		s.thinkBuf.Reset()
	}
	return nil
}

func (s *runStream) flushUnfinishedTools() {
	for _, call := range s.tracker.unfinished(time.Now()) {
		s.config.emit(events.EventToolResult, toolResultPayloadWithDuration(call.ID, call.Name, "", "error", "运行结束，但工具未返回结果", call.DurationMs))
		s.tracker.finishedCall(call.ID)
	}
}

// 流式工具调用分片累积：OpenAI 兼容流按 chunk 下发参数片段，片段不是合法 JSON，
// 直接 emit 会令整个事件序列化失败被 Wails 丢弃（前端工具卡片永不渲染）；
// 按 toolCallId 累积（无 id 的后续分片按 index 归位），流结束时补发参数完整的调用。
func (s *runStream) flushToolFrags() {
	for _, key := range s.toolFragOrder {
		frag := s.toolFrags[key]
		if frag.id == "" {
			continue
		}
		s.config.emit(events.EventToolCall, toolCallPayload(frag.id, frag.name, frag.args.String(), "running"))
		s.tracker.started(frag.id, frag.name, frag.start)
	}
	s.toolFrags = make(map[string]*toolCallFrag)
	s.toolFragOrder = nil
	s.fragKeyByIndex = map[int]string{}
	s.lastFragKey = ""
}

func (s *runStream) appendToolFrags(calls []schema.ToolCall) {
	for _, tc := range calls {
		idx := 0
		if tc.Index != nil {
			idx = *tc.Index
		}
		// 归位：有 id 用 id；无 id 的后续分片按 index 找同一调用（并行调用交错时靠 index）
		key := tc.ID
		if key == "" {
			if k, ok := s.fragKeyByIndex[idx]; ok {
				key = k
			} else {
				key = s.lastFragKey
			}
		} else {
			s.fragKeyByIndex[idx] = key
		}
		frag, ok := s.toolFrags[key]
		if !ok {
			frag = &toolCallFrag{id: tc.ID, name: tc.Function.Name, start: time.Now()}
			s.toolFrags[key] = frag
			s.toolFragOrder = append(s.toolFragOrder, key)
		}
		if frag.name == "" {
			frag.name = tc.Function.Name
		}
		frag.args.WriteString(tc.Function.Arguments)
		s.lastFragKey = key
	}
}

func (s *runStream) failWithFlush(code string, cause error) RunResult {
	if err := s.flush(); err != nil {
		s.flushUnfinishedTools()
		return s.config.fail("persistence_error", err)
	}
	s.flushUnfinishedTools()
	return s.config.fail(code, cause)
}

func (s *runStream) consume(iter runEventIterator) RunResult {
	cancelled := false
	for {
		ev, ok := iter.Next()
		if s.config.progress != nil {
			if err := s.config.progress.failure(); err != nil {
				return s.failWithFlush("conversation_progress", err)
			}
		}
		if !ok {
			break
		}

		if ev.Err != nil {
			if err := s.flush(); err != nil {
				s.flushUnfinishedTools()
				return s.config.fail("persistence_error", err)
			}
			if s.config.ctx.Err() != nil || errors.Is(ev.Err, context.Canceled) {
				cancelled = true
				break
			}
			if !s.config.fullAccess {
				notice := ev.Err.Error()
				if errors.Is(ev.Err, tools.ErrConversationProgress) {
					notice = tools.ErrConversationProgress.Error()
				}
				if stopReason, _ := classifyTaskFailure("run_error", ev.Err, taskBudgetDeadlineActive(s.config.options, s.config.ctx)); stopReason == storage.RunStopIterationLimit {
					notice = iterationLimitMessage
				}
				if err := s.config.appendPart(&storage.MessagePart{Type: storage.PartError, Content: notice}); err != nil {
					return s.config.persistenceFailure(err)
				}
			}
			s.flushUnfinishedTools()
			return s.config.fail("run_error", ev.Err)
		}

		if ev.Output == nil || ev.Output.MessageOutput == nil {
			continue
		}
		mo := ev.Output.MessageOutput

		if mo.IsStreaming {
			if mo.MessageStream != nil {
				var usage *schema.TokenUsage
				var streamErr error
				var timing textStreamTiming
				var modelOutputID string
				for {
					chunk, recvErr := mo.MessageStream.Recv()
					if recvErr != nil {
						if !errors.Is(recvErr, io.EOF) {
							streamErr = recvErr
						}
						break
					}
					if chunk == nil {
						continue
					}
					if modelOutputID == "" {
						modelOutputID = adk.GetMessageID(chunk)
					}
					timing.observe(chunk, time.Now())
					if chunk.ReasoningContent != "" {
						s.thinkBuf.WriteString(chunk.ReasoningContent)
						if s.config.progress != nil {
							if err := s.config.progress.thinking(modelOutputID, chunk.ReasoningContent); err != nil {
								streamErr = err
								break
							}
						}
						s.config.emit(events.EventThinking, map[string]any{"text": chunk.ReasoningContent})
					}
					if chunk.Content != "" {
						if s.config.progress == nil || mo.Role == schema.Assistant {
							s.buf.WriteString(chunk.Content)
						}
						if err := s.config.emitDelta(modelOutputID, mo.Role, chunk.Content); err != nil {
							streamErr = err
							break
						}
						if s.buf.Len() >= s.config.flushBytes {
							if err := s.flush(); err != nil {
								mo.MessageStream.Close()
								s.flushUnfinishedTools()
								return s.config.fail("persistence_error", err)
							}
						}
					}
					s.appendToolFrags(chunk.ToolCalls)
					if rm := chunk.ResponseMeta; rm != nil && rm.Usage != nil {
						usage = rm.Usage
					}
				}
				mo.MessageStream.Close()
				if usage != nil {
					providerID, modelID := s.config.currentModel()
					s.config.recordUsage(usage, providerID, modelID, timing, mo.Role, streamErr)
				}
				// 模型流结束：补发累积完整的工具调用（此时参数才是合法 JSON）
				s.flushToolFrags()
				if streamErr != nil {
					if err := s.flush(); err != nil {
						s.flushUnfinishedTools()
						return s.config.fail("persistence_error", err)
					}
					s.flushUnfinishedTools()
					if s.config.progress != nil {
						if err := s.config.progress.failure(); err != nil {
							return s.config.fail("conversation_progress", err)
						}
					}
					if errors.Is(streamErr, tools.ErrConversationProgress) {
						return s.config.fail("conversation_progress", streamErr)
					}
					return s.config.fail("run_error", streamErr)
				}
			}
			continue
		}

		// 非流式：整条消息
		msg := mo.Message
		if msg == nil {
			continue
		}
		switch mo.Role {
		case schema.Assistant:
			for _, tc := range msg.ToolCalls {
				s.config.emit(events.EventToolCall, toolCallPayload(tc.ID, tc.Function.Name, tc.Function.Arguments, "running"))
				s.tracker.started(tc.ID, tc.Function.Name, time.Now())
			}
			if msg.Content != "" {
				s.buf.WriteString(msg.Content)
				if err := s.config.emitDelta(adk.GetMessageID(msg), mo.Role, msg.Content); err != nil {
					return s.failWithFlush("conversation_progress", err)
				}
			}
			if rm := msg.ResponseMeta; rm != nil && rm.Usage != nil {
				providerID, modelID := s.config.currentModel()
				s.config.recordUsage(rm.Usage, providerID, modelID, textStreamTiming{}, mo.Role, nil)
			}
		case schema.Tool:
			status := "done"
			var durationMs int64
			if start, ok := s.tracker.start[msg.ToolCallID]; ok {
				durationMs = time.Since(start).Milliseconds()
			}
			s.tracker.finishedCall(msg.ToolCallID)
			s.config.emit(events.EventToolResult, toolResultPayloadWithDuration(msg.ToolCallID, mo.ToolName, msg.Content, status, "", durationMs))
		}
	}

	if err := s.flush(); err != nil {
		s.flushUnfinishedTools()
		return s.config.fail("persistence_error", err)
	}
	if cancelled || s.config.ctx.Err() != nil {
		s.flushUnfinishedTools()
		return s.config.cancelRun()
	}
	s.flushUnfinishedTools()
	return RunResult{Status: storage.StatusDone}
}
