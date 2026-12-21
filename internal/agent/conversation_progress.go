package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"
	"github.com/google/uuid"
)

const (
	progressFlushBytes = 4 * 1024
	progressFlushDelay = 250 * time.Millisecond
)

type progressText struct {
	id      string
	modelID string
	// Displayed tracks only bytes received from the legacy stream. AfterModel can seal a complete
	// response before the subscriber finishes reading that stream. Those late deltas keep their offsets.
	displayed strings.Builder
	offset    int64
	committed int64
	full      string
	sealed    bool
	degraded  bool
}

type progressThinking struct {
	id        string
	displayed strings.Builder
	offset    int64
	sealed    bool
	degraded  bool
}

type requestedProgressCall struct {
	name    string
	batchID string
	id      string
	index   int
	valid   bool
	bound   bool
}

// conversationProgress is the single writer for projection ordering and the admission map during one Run.
type conversationProgress struct {
	adk.BaseChatModelAgentMiddleware
	mu               sync.Mutex
	repo             *storage.MessageRepo
	identities       *runIdentityRegistry
	owner            storage.ProgressOwner
	finish           context.Context
	notify           func(events.ConversationProgressChangedPayload)
	stop             context.CancelCauseFunc
	allowed          map[string]bool
	availability     *toolAvailability
	texts            map[string]*progressText
	active           *progressText
	final            *progressText
	timer            *time.Timer
	timerGen         uint64
	thinkings        map[string]*progressThinking
	activeThinking   *progressThinking
	thinkingTimer    *time.Timer
	thinkingGen      uint64
	calls            map[string]*requestedProgressCall
	batchSize        int
	err              error
	displayErr       error
	onDisplayFailure func(error)
	closed           bool
}

func newConversationProgress(repo *storage.MessageRepo, owner storage.ProgressOwner, finish context.Context, notify func(events.ConversationProgressChangedPayload), stop context.CancelCauseFunc) *conversationProgress {
	return newConversationProgressWithIdentities(repo, newRunIdentityRegistry(), owner, finish, notify, stop)
}

func newConversationProgressWithIdentities(repo *storage.MessageRepo, identities *runIdentityRegistry, owner storage.ProgressOwner, finish context.Context, notify func(events.ConversationProgressChangedPayload), stop context.CancelCauseFunc) *conversationProgress {
	if identities == nil {
		identities = newRunIdentityRegistry()
	}
	return &conversationProgress{repo: repo, identities: identities, owner: owner, finish: finish, notify: notify, stop: stop, texts: make(map[string]*progressText), thinkings: make(map[string]*progressThinking)}
}

func (p *conversationProgress) failure() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *conversationProgress) recordErrorLocked(err error) error {
	return p.recordFatalLocked(err, true)
}

func (p *conversationProgress) recordFatalLocked(err error, cancel bool) error {
	if p.err == nil {
		p.err = fmt.Errorf("%w: %w", tools.ErrConversationProgress, err)
		if cancel {
			p.stop(p.err)
		}
	}
	return p.err
}

func (p *conversationProgress) recordDisplayFailureLocked(err error) {
	if p.displayErr != nil {
		return
	}
	p.displayErr = err
	if p.onDisplayFailure != nil {
		p.onDisplayFailure(err)
	}
}

func structuralProgressError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrProgressConflict) {
		return true
	}
	_, typed := storage.ProgressConflictInfo(err)
	return typed
}

func (p *conversationProgress) announce(commit *storage.ProgressCommit, callID string) {
	if commit != nil && commit.Revision > 0 {
		p.notify(events.ConversationProgressChangedPayload{Revision: commit.Revision, PartID: commit.PartID, CallID: callID})
	}
}

func (p *conversationProgress) turn(modelID string) *progressText {
	text := p.texts[modelID]
	if text == nil {
		text = &progressText{id: uuid.NewString(), modelID: modelID}
		p.texts[modelID] = text
	}
	return text
}

func (p *conversationProgress) ensureThinkingTurnLocked(modelID string) (*progressThinking, error) {
	if turn := p.thinkings[modelID]; turn != nil {
		return turn, nil
	}
	if p.activeThinking != nil && !p.activeThinking.sealed {
		if err := p.flushThinkingLocked(p.activeThinking, true); err != nil {
			return nil, err
		}
	}
	turn := &progressThinking{id: uuid.NewString()}
	p.thinkings[modelID] = turn
	p.activeThinking = turn
	return turn, nil
}

func (p *conversationProgress) stopThinkingTimerLocked() {
	p.thinkingGen++
	if p.thinkingTimer != nil {
		p.thinkingTimer.Stop()
		p.thinkingTimer = nil
	}
}

func (p *conversationProgress) scheduleThinkingLocked() {
	if p.thinkingTimer != nil {
		return
	}
	gen := p.thinkingGen
	p.thinkingTimer = time.AfterFunc(progressFlushDelay, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.closed || p.err != nil || gen != p.thinkingGen {
			return
		}
		p.thinkingTimer = nil
		for _, turn := range p.thinkings {
			if !turn.sealed {
				_ = p.flushThinkingLocked(turn, false)
			}
		}
	})
}

func (p *conversationProgress) thinking(modelID, text string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	if modelID == "" {
		return p.recordErrorLocked(errors.New("missing assistant model output identity"))
	}
	if !utf8.ValidString(text) {
		return p.recordErrorLocked(errors.New("invalid assistant thinking encoding"))
	}
	turn, err := p.ensureThinkingTurnLocked(modelID)
	if err != nil {
		return err
	}
	if turn.sealed {
		return nil
	}
	turn.displayed.WriteString(text)
	if turn.degraded {
		return nil
	}
	if int64(turn.displayed.Len())-turn.offset >= progressFlushBytes {
		return p.flushThinkingLocked(turn, false)
	}
	p.scheduleThinkingLocked()
	return nil
}

func (p *conversationProgress) flushThinkingLocked(turn *progressThinking, seal bool) error {
	p.stopThinkingTimerLocked()
	if turn.sealed || turn.degraded {
		return nil
	}
	text := turn.displayed.String()
	if int64(len(text)) == turn.offset && !seal {
		return nil
	}
	commit, err := p.repo.AppendProgressThinking(p.finish, p.owner, storage.ProgressThinkingInput{
		PartID: turn.id, Text: text[turn.offset:], Offset: turn.offset, Seal: seal,
	})
	if err != nil {
		if structuralProgressError(err) {
			return p.recordErrorLocked(err)
		}
		turn.degraded = true
		p.recordDisplayFailureLocked(err)
		return nil
	}
	turn.offset = int64(len(text))
	turn.sealed = seal
	p.announce(commit, "")
	return nil
}

func (p *conversationProgress) completeThinkingLocked(modelID, full string) error {
	turn := p.thinkings[modelID]
	if turn != nil && turn.sealed {
		return nil
	}
	if turn == nil {
		if full == "" {
			return nil
		}
		var err error
		turn, err = p.ensureThinkingTurnLocked(modelID)
		if err != nil {
			return err
		}
	}
	if full != "" && strings.HasPrefix(full, turn.displayed.String()) {
		turn.displayed.Reset()
		turn.displayed.WriteString(full)
	}
	// Providers may normalize or omit reasoning in the final aggregated message.
	// Keep the streamed text the user already saw instead of failing the whole run.
	return p.flushThinkingLocked(turn, true)
}

func (p *conversationProgress) stopTimerLocked() {
	p.timerGen++
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
}

func (p *conversationProgress) scheduleLocked() {
	if p.timer != nil {
		return
	}
	gen := p.timerGen
	p.timer = time.AfterFunc(progressFlushDelay, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.closed || p.err != nil || gen != p.timerGen {
			return
		}
		p.timer = nil
		if p.active != nil {
			_ = p.flushLocked(p.active, p.active.displayed.String(), false)
		}
	})
}

func (p *conversationProgress) delta(modelID, text string) (events.DeltaPayload, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return events.DeltaPayload{}, p.err
	}
	if modelID == "" {
		return events.DeltaPayload{}, p.recordErrorLocked(errors.New("missing assistant model output identity"))
	}
	if !utf8.ValidString(text) {
		return events.DeltaPayload{}, p.recordErrorLocked(errors.New("invalid assistant text encoding"))
	}
	turn := p.turn(modelID)
	payload := events.DeltaPayload{Text: text, SegmentID: turn.id, Offset: int(turn.offset)}
	turn.offset += int64(len(text))
	if turn.sealed {
		return payload, nil
	}
	if err := p.switchTextLocked(turn); err != nil {
		return events.DeltaPayload{}, err
	}
	turn.displayed.WriteString(text)
	if turn.degraded {
		return payload, nil
	}
	if int64(turn.displayed.Len())-turn.committed >= progressFlushBytes {
		if err := p.flushLocked(turn, turn.displayed.String(), false); err != nil {
			return events.DeltaPayload{}, err
		}
	} else {
		p.scheduleLocked()
	}
	return payload, nil
}

func (p *conversationProgress) switchTextLocked(turn *progressText) error {
	if p.active == turn {
		return nil
	}
	if p.active != nil && !p.active.sealed {
		// An abandoned model attempt may have visible text even though it never produced a tool batch.
		if err := p.flushLocked(p.active, p.active.displayed.String(), true); err != nil {
			return err
		}
		p.active.sealed = true
	}
	p.active = turn
	return nil
}

func (p *conversationProgress) flushLocked(turn *progressText, text string, seal bool) error {
	p.stopTimerLocked()
	if turn.degraded && !seal {
		return nil
	}
	if len(text) == 0 || int64(len(text)) == turn.committed && !seal {
		return nil
	}
	if thinking := p.thinkings[turn.modelID]; thinking != nil && !thinking.sealed {
		if err := p.flushThinkingLocked(thinking, false); err != nil {
			return err
		}
	}
	commit, err := p.repo.AppendProgressText(p.finish, p.owner, storage.ProgressTextInput{
		PartID: turn.id, Text: text[turn.committed:], Offset: turn.committed, Seal: seal,
	})
	if err != nil {
		if seal || structuralProgressError(err) {
			return p.recordErrorLocked(err)
		}
		turn.degraded = true
		p.recordDisplayFailureLocked(err)
		return nil
	}
	turn.degraded = false
	turn.committed = int64(len(text))
	p.announce(commit, "")
	return nil
}

func (p *conversationProgress) AfterModelRewriteState(ctx context.Context, state *adk.ChatModelAgentState, _ *adk.ModelContext) (context.Context, *adk.ChatModelAgentState, error) {
	if len(state.Messages) == 0 {
		return ctx, state, nil
	}
	message := state.Messages[len(state.Messages)-1]
	if message == nil || message.Role != schema.Assistant {
		return ctx, state, nil
	}
	return ctx, state, p.completeAssistant(ctx, message)
}

// completeAssistant runs after the ADK has joined the output and before it hands the batch to ToolsNode.
func (p *conversationProgress) completeAssistant(ctx context.Context, message *schema.Message) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	adk.EnsureMessageID(message)
	segmentID := runSegmentFromContext(ctx)
	upstreamModelID := adk.GetMessageID(message)
	modelID := p.identities.outputID(segmentID, upstreamModelID)
	turn := p.turn(modelID)
	if turn.sealed || !utf8.ValidString(message.Content) || !strings.HasPrefix(message.Content, turn.displayed.String()) {
		return p.recordErrorLocked(errors.New("inconsistent assistant model output"))
	}
	if err := p.switchTextLocked(turn); err != nil {
		return err
	}
	if err := p.completeThinkingLocked(modelID, message.ReasoningContent); err != nil {
		return err
	}
	p.stopTimerLocked()
	turn.sealed = true
	turn.full = message.Content
	turn.displayed.Reset()
	p.active = nil
	p.final = turn
	if len(message.ToolCalls) == 0 {
		return nil
	}
	batch := p.identities.registerCalls(segmentID, upstreamModelID, message.ToolCalls)
	input := storage.RegisterProgressBatchInput{BatchID: batch.BatchID, TextTail: pendingProgressTail(turn, message.Content)}
	calls := make(map[string]*requestedProgressCall, len(message.ToolCalls))
	for i, tool := range message.ToolCalls {
		identity := batch.Ordered[i]
		name := tool.Function.Name
		uniqueID := identity.Valid
		allowed := p.allowed[name]
		valid := uniqueID && allowed && json.Valid([]byte(tool.Function.Arguments))
		safeName := progressToolLabel(name, allowed)
		call := &requestedProgressCall{name: name, batchID: batch.BatchID, id: identity.ID, valid: valid}
		if uniqueID {
			call.index = i + 1
		}
		entry := storage.ProgressCallInput{ID: identity.ID, UpstreamID: tool.ID, Name: safeName}
		if !uniqueID || allowed && !json.Valid([]byte(tool.Function.Arguments)) {
			entry.State, entry.Reason = storage.ProgressCallNotExecuted, storage.ProgressReasonInvalidRequest
		} else if !allowed && p.availability.classify(name) != "" {
			entry.State, entry.Reason = storage.ProgressCallNotExecuted, storage.ProgressReasonUnavailable
		} else if !allowed {
			entry.State, entry.Reason = storage.ProgressCallNotExecuted, storage.ProgressReasonInvalidRequest
		}
		if uniqueID {
			calls[tool.ID] = call
		}
		input.Calls = append(input.Calls, entry)
	}
	commit, err := p.repo.RegisterProgressBatch(p.finish, p.owner, input)
	if err != nil {
		return p.recordErrorLocked(err)
	}
	turn.committed = int64(len(message.Content))
	turn.full = ""
	p.final = nil
	p.calls = calls
	p.batchSize = len(message.ToolCalls)
	p.announce(commit, "")
	return nil
}

// 只读取已登记的批次位置，缺失或重复的上游 ID 不能用于推断序号。
func (p *conversationProgress) callPosition(id string) (int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if call := p.calls[id]; call != nil {
		return call.index, p.batchSize
	}
	return 0, 0
}

func progressToolLabel(name string, allowed bool) string {
	if !allowed {
		return "unknown_tool"
	}
	switch name {
	case "file_read", "dir_list", "grep", "file_write", "shell_exec", "web_fetch",
		"TaskCreate", "TaskList", "TaskGet", "TaskUpdate", "TaskComplete", "task", "task_batch", "run_program",
		"load_skill", "recall_memory", "save_memory", "knowledge_search", "save_artifact",
		"create_tool", "test_tool", "register_tool", "worktree_review", "worktree_merge", "worktree_discard":
		return name
	default:
		if strings.HasPrefix(name, "mcp__") {
			return "mcp"
		}
		return "extension_tool"
	}
}

func pendingProgressTail(turn *progressText, text string) *storage.ProgressTextInput {
	if turn == nil || len(text) == 0 || !utf8.ValidString(text) {
		return nil
	}
	return &storage.ProgressTextInput{PartID: turn.id, Offset: turn.committed, Text: text[turn.committed:], Seal: true}
}

func (p *conversationProgress) terminalTail() *storage.ProgressTextInput {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.stopTimerLocked()
	p.stopThinkingTimerLocked()
	if p.final != nil {
		return pendingProgressTail(p.final, p.final.full)
	}
	if p.active != nil {
		return pendingProgressTail(p.active, p.active.displayed.String())
	}
	return nil
}

// commitSegment 提交当前段最后一段可见正文，但保留进度对象供下一段继续写入。
// 它不封闭消息、不发布终态，也不改变 Run 或任务的执行状态。
func (p *conversationProgress) commitSegment() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.stopTimerLocked()
	p.stopThinkingTimerLocked()
	var tail *storage.ProgressTextInput
	var turn *progressText
	var text string
	if p.final != nil {
		turn, text = p.final, p.final.full
		tail = pendingProgressTail(turn, text)
	} else if p.active != nil {
		turn, text = p.active, p.active.displayed.String()
		tail = pendingProgressTail(turn, text)
	}
	if tail != nil {
		commit, err := p.repo.AppendProgressText(p.finish, p.owner, *tail)
		if err != nil {
			return p.recordErrorLocked(err)
		}
		turn.committed = int64(len(text))
		turn.sealed = true
		turn.degraded = false
		p.announce(commit, "")
	}
	p.final = nil
	p.active = nil
	p.calls = nil
	p.batchSize = 0
	return nil
}

func (p *conversationProgress) BindCall(upstreamID, toolName string) (tools.ProgressCallIdentity, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return tools.ProgressCallIdentity{}, p.err
	}
	call := p.calls[upstreamID]
	if call == nil || call.name != toolName || call.bound || !call.valid || p.closed {
		return tools.ProgressCallIdentity{}, tools.ErrProgressCallUnavailable
	}
	call.bound = true
	return tools.ProgressCallIdentity{BatchID: call.batchID, CallID: call.id}, nil
}

func (p *conversationProgress) UpdateCall(input storage.ProgressCallUpdate) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return tools.ErrProgressCallUnavailable
	}
	if p.err != nil && !delayedProgressCallState(input.State) {
		return p.err
	}
	commit, err := p.repo.UpdateProgressCall(p.finish, p.owner, input)
	if err != nil {
		if p.err != nil {
			return p.err
		}
		if delayedProgressCallState(input.State) {
			if structuralProgressError(err) {
				return p.recordFatalLocked(err, false)
			}
			p.recordDisplayFailureLocked(err)
			return fmt.Errorf("%w: %w", tools.ErrProgressDisplay, err)
		}
		return p.recordErrorLocked(err)
	}
	p.announce(commit, input.CallID)
	return nil
}

func delayedProgressCallState(state string) bool {
	switch state {
	case storage.ProgressCallNotExecuted, storage.ProgressCallSucceeded, storage.ProgressCallFailed,
		storage.ProgressCallStopped, storage.ProgressCallUnknown:
		return true
	default:
		return false
	}
}
