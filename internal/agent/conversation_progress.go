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
	// noTerminalTail 标记数据库位置与内存 committed 已发生确定性冲突（ErrProgressConflict/ErrNotFound）。
	// 这类尾片若送入 RunRepo.Finish 的 ProgressTail 会确定性回滚整个 Run 终态，故跳过补写、仅保留正文于消息正文链路。
	noTerminalTail bool
}

type progressThinking struct {
	id                  string
	displayed           strings.Builder
	full                strings.Builder
	offset              int64
	sealed              bool
	degraded            bool
	boundaryReplayTried bool
	fallbackTried       bool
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
	// 展示进度永不产生终止 Run 的致命错误（§5.8）；保留方法兼容既有调用点。
	return nil
}

func (p *conversationProgress) recordErrorLocked(err error) error {
	p.recordDisplayFailureLocked(err)
	return nil
}

func (p *conversationProgress) recordFatalLocked(err error, _ bool) error {
	p.recordDisplayFailureLocked(err)
	return nil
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
	if p.notify != nil && commit != nil && commit.Revision > 0 {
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
		_ = p.completeThinkingTurnLocked(p.activeThinking, p.activeThinking.full.String())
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
		if p.closed || gen != p.thinkingGen {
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
	if p.closed {
		return nil
	}
	if modelID == "" {
		return p.recordDisplayFailureLockedRetNil(errors.New("missing assistant model output identity"))
	}
	turn, _ := p.ensureThinkingTurnLocked(modelID)
	if !utf8.ValidString(text) {
		// 非 UTF-8 增量只跳过持久化，不中断模型输出；仍记录到内存视图以便终态参考。
		turn.degraded = true
		p.recordDisplayFailureLocked(errors.New("invalid assistant thinking encoding"))
		text = strings.ToValidUTF8(text, "")
	}
	if turn.sealed {
		return nil
	}
	turn.displayed.WriteString(text)
	turn.full.WriteString(text)
	if turn.degraded {
		return nil
	}
	if int64(turn.full.Len())-turn.offset >= progressFlushBytes {
		return p.flushThinkingLocked(turn, false)
	}
	p.scheduleThinkingLocked()
	return nil
}

func (p *conversationProgress) recordDisplayFailureLockedRetNil(err error) error {
	p.recordDisplayFailureLocked(err)
	return nil
}

func (p *conversationProgress) flushThinkingLocked(turn *progressThinking, seal bool) error {
	p.stopThinkingTimerLocked()
	if turn.sealed || turn.degraded {
		return nil
	}
	text := turn.full.String()
	if int64(len(text)) == turn.offset && !seal {
		return nil
	}
	commit, err := p.repo.AppendProgressThinking(p.finish, p.owner, storage.ProgressThinkingInput{
		PartID: turn.id, Text: text[turn.offset:], Offset: turn.offset, Seal: seal,
	})
	if err != nil {
		// 思考展示写失败（含冲突、超时、取消）一律降级：不停止本轮、不取消 modelCtx。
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
	return p.completeThinkingTurnLocked(turn, full)
}

func (p *conversationProgress) completeThinkingTurnLocked(turn *progressThinking, full string) error {
	if turn == nil || turn.sealed {
		return nil
	}
	if full != "" {
		streamed := turn.displayed.String()
		switch {
		case strings.HasPrefix(full, streamed):
			turn.displayed.Reset()
			turn.displayed.WriteString(full)
			turn.full.Reset()
			turn.full.WriteString(full)
		default:
			// Providers may normalize or omit reasoning in the final aggregated message.
			// Keep the streamed text the user already saw instead of failing the whole run.
			turn.degraded = true
			p.recordDisplayFailureLocked(errors.New("inconsistent assistant thinking output"))
		}
	}
	if turn.full.Len() == 0 {
		return nil
	}
	if !turn.degraded {
		_ = p.flushThinkingLocked(turn, true)
		if turn.sealed {
			return nil
		}
	}
	if !turn.boundaryReplayTried {
		turn.boundaryReplayTried = true
		text := turn.full.String()
		commit, err := p.repo.AppendProgressThinking(p.finish, p.owner, storage.ProgressThinkingInput{
			PartID: turn.id, Offset: 0, Text: text, Seal: true,
		})
		if err == nil {
			turn.offset = int64(len(text))
			turn.sealed = true
			turn.degraded = false
			p.announce(commit, "")
			return nil
		}
		turn.degraded = true
		p.recordDisplayFailureLocked(err)
	}
	if !turn.fallbackTried {
		turn.fallbackTried = true
		commit, err := p.repo.AppendThinkingFallback(p.finish, p.owner, turn.id, turn.full.String())
		if err == nil {
			p.announce(commit, "")
		} else {
			p.recordDisplayFailureLocked(err)
		}
	}
	return nil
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
		if p.closed || gen != p.timerGen {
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
	if modelID == "" {
		// 缺少模型输出标识仅降级展示，仍把正文实时推给前端且返回 nil 错误，不打断模型流。
		p.recordDisplayFailureLocked(errors.New("missing assistant model output identity"))
		return events.DeltaPayload{Text: text}, nil
	}
	turn := p.turn(modelID)
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "")
		turn.degraded = true
		p.recordDisplayFailureLocked(errors.New("invalid assistant text encoding"))
	}
	payload := events.DeltaPayload{Text: text, SegmentID: turn.id, Offset: int(turn.offset)}
	turn.offset += int64(len(text))
	if turn.sealed {
		return payload, nil
	}
	_ = p.switchTextLocked(turn)
	turn.displayed.WriteString(text)
	if turn.degraded {
		return payload, nil
	}
	if int64(turn.displayed.Len())-turn.committed >= progressFlushBytes {
		_ = p.flushLocked(turn, turn.displayed.String(), false)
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
		// 任何展示正文持久化失败（含 seal 阶段、偏移冲突、存储未找到）都只降级；保留未提交尾部长度供终态兜底。
		turn.degraded = true
		p.noteProgressTailSafetyLocked(turn, err)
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
	if err := ctx.Err(); err != nil {
		// 仅外层真实取消直接交回 ADK 收尾；不由展示层制造取消。
		return err
	}
	if message == nil {
		return nil
	}
	adk.EnsureMessageID(message)
	segmentID := runSegmentFromContext(ctx)
	upstreamModelID := adk.GetMessageID(message)
	modelID := p.identities.outputID(segmentID, upstreamModelID)
	turn := p.turn(modelID)
	if turn.sealed {
		// 同一段重复封闭只保留已有终态字段，不报错也不重复登记批次。
		return nil
	}
	if !utf8.ValidString(message.Content) || !strings.HasPrefix(message.Content, turn.displayed.String()) {
		// 流式增量与聚合结果不一致时，以聚合后的完整正文为准并标记展示降级，绝不阻断工具执行。
		turn.degraded = true
		p.recordDisplayFailureLocked(errors.New("inconsistent assistant model output"))
	}
	_ = p.switchTextLocked(turn)
	_ = p.completeThinkingLocked(modelID, message.ReasoningContent)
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
		validArgs := json.Valid([]byte(tool.Function.Arguments))
		valid := uniqueID && allowed && validArgs
		safeName := progressToolLabel(name, allowed)
		call := &requestedProgressCall{name: name, batchID: batch.BatchID, id: identity.ID, valid: valid}
		if uniqueID {
			call.index = i + 1
		}
		entry := storage.ProgressCallInput{ID: identity.ID, UpstreamID: tool.ID, Name: safeName}
		switch {
		case !uniqueID || allowed && !validArgs:
			entry.State, entry.Reason = storage.ProgressCallNotExecuted, storage.ProgressReasonInvalidRequest
		case !allowed && p.availability != nil && p.availability.classify(name) != "":
			entry.State, entry.Reason = storage.ProgressCallNotExecuted, storage.ProgressReasonUnavailable
		case !allowed:
			entry.State, entry.Reason = storage.ProgressCallNotExecuted, storage.ProgressReasonInvalidRequest
		}
		if uniqueID {
			calls[tool.ID] = call
		}
		input.Calls = append(input.Calls, entry)
	}
	commit, err := p.repo.RegisterProgressBatch(p.finish, p.owner, input)
	if err != nil {
		// 批次展示落库失败只降级展示；保留 p.final/turn.full 供 terminalTail 在终态事务补写完整正文，
		// 同时内存批次/调用映射照常交给 BindCall，工具执行绝不受阻（§5.8）。
		p.noteProgressTailSafetyLocked(turn, err)
		p.recordDisplayFailureLocked(err)
	} else {
		turn.committed = int64(len(message.Content))
		turn.full = ""
		p.final = nil
		p.announce(commit, "")
	}
	p.calls = calls
	p.batchSize = len(message.ToolCalls)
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
	if turn == nil || turn.noTerminalTail || len(text) == 0 || !utf8.ValidString(text) {
		return nil
	}
	return &storage.ProgressTextInput{PartID: turn.id, Offset: turn.committed, Text: text[turn.committed:], Seal: true}
}

// noteProgressTailSafetyLocked 标记冲突型展示写入错误，防止终态事务携带确定性失败的 ProgressTail 而反复回滚。
func (p *conversationProgress) noteProgressTailSafetyLocked(turn *progressText, err error) {
	if turn == nil {
		return
	}
	if errors.Is(err, storage.ErrProgressConflict) || errors.Is(err, storage.ErrNotFound) {
		turn.noTerminalTail = true
	}
}

func (p *conversationProgress) terminalTail() *storage.ProgressTextInput {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.stopTimerLocked()
	p.stopThinkingTimerLocked()
	for _, turn := range p.thinkings {
		if turn != nil && !turn.sealed {
			_ = p.completeThinkingTurnLocked(turn, turn.full.String())
		}
	}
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
	if tail != nil && !turn.noTerminalTail {
		commit, err := p.repo.AppendProgressText(p.finish, p.owner, *tail)
		if err != nil {
			// 段尾正文展示提交失败只降级，不阻断段间安全推进（§5.8、§5.7 段级重入规则）。
			turn.degraded = true
			p.noteProgressTailSafetyLocked(turn, err)
			p.recordDisplayFailureLocked(err)
		} else {
			turn.committed = int64(len(text))
			turn.sealed = true
			turn.degraded = false
			p.announce(commit, "")
		}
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
	call := p.calls[upstreamID]
	if call == nil || call.name != toolName || call.bound || p.closed {
		// 仅用于区分“模型参数 JSON 非法”与“批次归属未核实”：均不执行当前单次调用，但由守卫交回模型而不杀批次。
		return tools.ProgressCallIdentity{}, tools.ErrProgressCallUnavailable
	}
	if !call.valid {
		return tools.ProgressCallIdentity{}, fmt.Errorf("%w: 参数 JSON 无效或工具不在本轮白名单", tools.ErrToolInput)
	}
	call.bound = true
	return tools.ProgressCallIdentity{BatchID: call.batchID, CallID: call.id}, nil
}

func (p *conversationProgress) UpdateCall(input storage.ProgressCallUpdate) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	commit, err := p.repo.UpdateProgressCall(p.finish, p.owner, input)
	if err != nil {
		// 展示回执写失败（含进度冲突、终态后迟到回写）一律降级返回 nil，不冒充业务执行失败或取消原因。
		p.recordDisplayFailureLocked(err)
		return nil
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
