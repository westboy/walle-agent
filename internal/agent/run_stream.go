package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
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
	ctx          context.Context
	options      RunOptions
	progress     *conversationProgress
	identities   *runIdentityRegistry
	availability *toolAvailability
	flushBytes   int
	emit         func(events.EventType, any)
	emitDelta    func(string, schema.RoleType, string) error
	appendPart   func(*storage.MessagePart) error
	recordUsage  func(*schema.TokenUsage, string, string, textStreamTiming, schema.RoleType, error)
	currentModel func() (string, string)
	fail         func(string, string, error) RunResult
	cancelRun    func() RunResult
}

type toolCallFrag struct {
	id    string
	name  string
	args  strings.Builder
	start time.Time
}

type runStream struct {
	config          runStreamConfig
	allowed         map[string]bool
	fullText        strings.Builder
	buf             strings.Builder
	thinkBuf        strings.Builder
	tracker         *toolCallTracker
	toolFrags       map[string]*toolCallFrag
	toolFragOrder   []string
	fragKeyByIndex  map[int]string
	lastFragKey     string
	identities      *runIdentityRegistry
	segmentID       string
	outputID        string
	upstreamOutput  string
	attemptObserved bool
}

// runStreamAttempt 只描述一次 Eino 尝试的结果，不提交 Run 终态。
type runStreamAttempt struct {
	Status    string
	Code      string
	At        string
	Err       error
	Cancelled bool
	NoEffects bool
	Stack     []string
}

// toolBatchFailure 保留未完成批次的安全身份，供终态日志定位具体内置工具。
type toolBatchFailure struct {
	cause     error
	toolNames []string
	total     int
}

func (f *toolBatchFailure) Error() string { return fmt.Sprintf("%v: %v", errToolBatchFailed, f.cause) }
func (f *toolBatchFailure) Unwrap() []error {
	return []error{errToolBatchFailed, f.cause}
}
func (f *toolBatchFailure) UnfinishedToolNames() []string {
	return append([]string(nil), f.toolNames...)
}
func (f *toolBatchFailure) UnfinishedToolCount() int { return f.total }

func diagnosticToolNames(calls []unfinishedToolCall) []string {
	seen := make(map[string]bool)
	names := make([]string, 0, len(calls))
	for _, call := range calls {
		if !tools.IsFullAccessBuiltinName(call.Name) || seen[call.Name] {
			continue
		}
		seen[call.Name] = true
		names = append(names, call.Name)
	}
	sort.Strings(names)
	return names
}

func successfulRunStreamAttempt() runStreamAttempt {
	return runStreamAttempt{Status: storage.StatusDone}
}

// Eino 的未知工具反馈只交给模型，不会产生普通工具结果事件。
// 在兼容事件流中直接结束这次未执行的调用，不暴露原名、参数或等待虚假的结果。
func (s *runStream) announceTool(id, name, args string, start time.Time) {
	internalID := id
	if identity := s.identities.call(s.segmentID, s.upstreamOutput, id); identity != nil {
		internalID = identity.ID
	}
	if !s.allowed[name] {
		notice := unknownToolNotice
		if reason := s.config.availability.classify(name); reason != "" {
			notice = unavailableToolNotice(reason)
		}
		s.config.emit(events.EventToolCall, toolCallPayloadWithIdentity(id, internalID, "unknown_tool", "", "error"))
		s.config.emit(events.EventToolResult, toolResultPayloadWithIdentity(id, internalID, "unknown_tool", "", "error", notice, 0))
		return
	}
	s.config.emit(events.EventToolCall, toolCallPayloadWithIdentity(id, internalID, name, args, "running"))
	s.tracker.startedCall(internalID, id, name, start)
}

func newRunStream(config runStreamConfig) *runStream {
	if config.identities == nil {
		config.identities = newRunIdentityRegistry()
	}
	return &runStream{
		config: config, tracker: newToolCallTracker(), toolFrags: make(map[string]*toolCallFrag),
		fragKeyByIndex: make(map[int]string), identities: config.identities,
	}
}

// beginSegment 重置只属于当前段的流状态，保留整个 Run 的正文、计量和事件序号。
func (s *runStream) beginSegment(segmentID string) {
	s.segmentID = segmentID
	s.outputID = ""
	s.upstreamOutput = ""
	s.buf.Reset()
	s.thinkBuf.Reset()
	s.tracker = newToolCallTracker()
	s.toolFrags = make(map[string]*toolCallFrag)
	s.toolFragOrder = nil
	s.fragKeyByIndex = make(map[int]string)
	s.lastFragKey = ""
	s.attemptObserved = false
}

func (s *runStream) beginOutput(message *schema.Message) {
	adk.EnsureMessageID(message)
	s.upstreamOutput = adk.GetMessageID(message)
	s.outputID = s.identities.outputID(s.segmentID, s.upstreamOutput)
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
		s.config.emit(events.EventToolResult, toolResultPayloadWithIdentity(call.UpstreamID, call.ID, call.Name, "", "error", "运行结束，但工具未返回结果", call.DurationMs))
		s.tracker.finishedCall(call.ID)
	}
}

// 流式工具调用分片累积：OpenAI 兼容流按 chunk 下发参数片段，片段不是合法 JSON，
// 直接 emit 会令整个事件序列化失败被 Wails 丢弃（前端工具卡片永不渲染）；
// 按 toolCallId 累积（无 id 的后续分片按 index 归位），流结束时补发参数完整的调用。
func (s *runStream) flushToolFrags() {
	if len(s.toolFragOrder) == 0 {
		return
	}
	calls := make([]schema.ToolCall, 0, len(s.toolFragOrder))
	for _, key := range s.toolFragOrder {
		frag := s.toolFrags[key]
		if frag == nil {
			continue
		}
		calls = append(calls, schema.ToolCall{ID: frag.id, Type: "function", Function: schema.FunctionCall{Name: frag.name, Arguments: frag.args.String()}})
	}
	s.identities.registerCalls(s.segmentID, s.upstreamOutput, calls)
	for _, key := range s.toolFragOrder {
		frag := s.toolFrags[key]
		if frag == nil || frag.id == "" {
			continue
		}
		s.announceTool(frag.id, frag.name, frag.args.String(), frag.start)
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
		if tc.ID != "" {
			frag.id = tc.ID
		}
		if frag.name == "" {
			frag.name = tc.Function.Name
		}
		frag.args.WriteString(tc.Function.Arguments)
		s.lastFragKey = key
	}
}

func (s *runStream) failWithFlushAttempt(code, at string, cause error) runStreamAttempt {
	if err := s.flush(); err != nil {
		s.flushUnfinishedTools()
		return runStreamAttempt{Status: storage.StatusError, Code: "persistence_error", At: "message.flush", Err: err}
	}
	s.flushUnfinishedTools()
	return runStreamAttempt{Status: storage.StatusError, Code: code, At: at, Err: cause}
}

func (s *runStream) failWithFlush(code string, cause error) RunResult {
	attempt := s.failWithFlushAttempt(code, "progress.commit", cause)
	return s.config.fail(attempt.Code, attempt.At, attempt.Err)
}

func (s *runStream) consume(iter runEventIterator) RunResult {
	attempt := s.consumeAttempt(iter)
	if attempt.Cancelled {
		return s.config.cancelRun()
	}
	if attempt.Status != storage.StatusDone {
		return s.config.fail(attempt.Code, attempt.At, attempt.Err)
	}
	return RunResult{Status: storage.StatusDone}
}

func (s *runStream) consumeAttempt(iter runEventIterator) (attempt runStreamAttempt) {
	defer func() {
		if attempt.Status == storage.StatusError && len(attempt.Stack) == 0 {
			attempt.Stack = observationStack()
		}
	}()
	cancelled := false
	for {
		ev, ok := iter.Next()
		if s.config.progress != nil {
			if err := s.config.progress.failure(); err != nil {
				return s.failWithFlushAttempt("conversation_progress", "progress.commit", err)
			}
		}
		if !ok {
			break
		}

		if ev.Err != nil {
			if err := s.flush(); err != nil {
				s.flushUnfinishedTools()
				return runStreamAttempt{Status: storage.StatusError, Code: "persistence_error", At: "message.flush", Err: err}
			}
			if s.config.ctx.Err() != nil || errors.Is(ev.Err, context.Canceled) {
				cancelled = true
				break
			}
			unfinishedTools := s.tracker.unfinished(time.Now())
			toolBatchFailed := len(unfinishedTools) > 0
			s.flushUnfinishedTools()
			code, cause := "run_error", ev.Err
			if toolBatchFailed {
				code = "tool_batch_error"
				cause = &toolBatchFailure{cause: ev.Err, toolNames: diagnosticToolNames(unfinishedTools), total: len(unfinishedTools)}
			}
			return runStreamAttempt{Status: storage.StatusError, Code: code, At: "adk.event", Err: cause, NoEffects: !s.attemptObserved && !toolBatchFailed}
		}

		if ev.Output == nil || ev.Output.MessageOutput == nil {
			continue
		}
		mo := ev.Output.MessageOutput

		if mo.IsStreaming {
			if mo.MessageStream != nil {
				var usage *schema.TokenUsage
				var streamErr error
				observedAt := "model.stream.recv"
				var timing textStreamTiming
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
					s.attemptObserved = true
					if s.upstreamOutput == "" {
						s.beginOutput(chunk)
					}
					timing.observe(chunk, time.Now())
					if chunk.ReasoningContent != "" {
						s.thinkBuf.WriteString(chunk.ReasoningContent)
						if s.config.progress != nil {
							if err := s.config.progress.thinking(s.outputID, chunk.ReasoningContent); err != nil {
								streamErr = err
								observedAt = "progress.commit"
								break
							}
						}
						s.config.emit(events.EventThinking, map[string]any{"text": chunk.ReasoningContent})
					}
					if chunk.Content != "" {
						if s.config.progress == nil || mo.Role == schema.Assistant {
							s.buf.WriteString(chunk.Content)
						}
						if err := s.config.emitDelta(s.outputID, mo.Role, chunk.Content); err != nil {
							streamErr = err
							observedAt = "progress.commit"
							break
						}
						if s.buf.Len() >= s.config.flushBytes {
							if err := s.flush(); err != nil {
								mo.MessageStream.Close()
								s.flushUnfinishedTools()
								return runStreamAttempt{Status: storage.StatusError, Code: "persistence_error", At: "message.flush", Err: err}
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
				s.flushToolFrags()
				if streamErr != nil {
					if err := s.flush(); err != nil {
						s.flushUnfinishedTools()
						return runStreamAttempt{Status: storage.StatusError, Code: "persistence_error", At: "message.flush", Err: err}
					}
					s.flushUnfinishedTools()
					if s.config.progress != nil {
						if err := s.config.progress.failure(); err != nil {
							return runStreamAttempt{Status: storage.StatusError, Code: "conversation_progress", At: "progress.commit", Err: err}
						}
					}
					if errors.Is(streamErr, tools.ErrConversationProgress) {
						return runStreamAttempt{Status: storage.StatusError, Code: "conversation_progress", At: "progress.commit", Err: streamErr}
					}
					return runStreamAttempt{Status: storage.StatusError, Code: "run_error", At: observedAt, Err: streamErr, NoEffects: !s.attemptObserved}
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
			s.attemptObserved = true
			s.beginOutput(msg)
			if len(msg.ToolCalls) > 0 {
				s.identities.registerCalls(s.segmentID, s.upstreamOutput, msg.ToolCalls)
			}
			for _, tc := range msg.ToolCalls {
				s.announceTool(tc.ID, tc.Function.Name, tc.Function.Arguments, time.Now())
			}
			if msg.Content != "" {
				s.buf.WriteString(msg.Content)
				if err := s.config.emitDelta(s.outputID, mo.Role, msg.Content); err != nil {
					return s.failWithFlushAttempt("conversation_progress", "progress.commit", err)
				}
			}
			if rm := msg.ResponseMeta; rm != nil && rm.Usage != nil {
				providerID, modelID := s.config.currentModel()
				s.config.recordUsage(rm.Usage, providerID, modelID, textStreamTiming{}, mo.Role, nil)
			}
		case schema.Tool:
			s.attemptObserved = true
			name := mo.ToolName
			internalID := msg.ToolCallID
			if identity := s.identities.call(s.segmentID, s.upstreamOutput, msg.ToolCallID); identity != nil {
				internalID = identity.ID
			}
			if name == "" {
				name = s.tracker.names[internalID]
			}
			if !s.allowed[name] {
				continue
			}
			var durationMs int64
			if start, ok := s.tracker.start[internalID]; ok {
				durationMs = time.Since(start).Milliseconds()
			}
			s.tracker.finishedCall(internalID)
			s.config.emit(events.EventToolResult, toolResultPayloadWithIdentity(msg.ToolCallID, internalID, name, msg.Content, "done", "", durationMs))
		}
	}

	if err := s.flush(); err != nil {
		s.flushUnfinishedTools()
		return runStreamAttempt{Status: storage.StatusError, Code: "persistence_error", At: "message.flush", Err: err}
	}
	if cancelled || s.config.ctx.Err() != nil {
		s.flushUnfinishedTools()
		return runStreamAttempt{Status: storage.StatusCancelled, Cancelled: true, Err: s.config.ctx.Err()}
	}
	s.flushUnfinishedTools()
	return successfulRunStreamAttempt()
}
