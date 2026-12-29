package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
)

type progressScriptModel struct {
	turn   int
	finish <-chan struct{}
}

func (m *progressScriptModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *progressScriptModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	m.turn++
	return m.output(), nil
}

func (m *progressScriptModel) output() *schema.Message {
	switch m.turn {
	case 1:
		return &schema.Message{Role: schema.Assistant, Content: "先读取并尝试写入。", ReasoningContent: "first reasoning sentinel", ToolCalls: []schema.ToolCall{
			{ID: "upstream-read", Type: "function", Function: schema.FunctionCall{Name: "file_read", Arguments: `{"path":"existing.txt"}`}},
			{ID: "upstream-denied", Type: "function", Function: schema.FunctionCall{Name: "file_write", Arguments: `{"path":"denied.txt","content":"raw argument sentinel"}`}},
		}}
	case 2:
		return &schema.Message{Role: schema.Assistant, Content: "接着保存结果。", ReasoningContent: "second reasoning sentinel", ToolCalls: []schema.ToolCall{
			{ID: "upstream-allowed", Type: "function", Function: schema.FunctionCall{Name: "file_write", Arguments: `{"path":"allowed.txt","content":"accepted"}`}},
		}}
	default:
		return &schema.Message{Role: schema.Assistant, Content: "完成。", ReasoningContent: "final reasoning sentinel"}
	}
}

func (m *progressScriptModel) Stream(ctx context.Context, _ []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	m.turn++
	if m.finish != nil {
		reader, writer := schema.Pipe[*schema.Message](1)
		go func() {
			defer writer.Close()
			if writer.Send(schema.AssistantMessage("等待流恢复。", nil), nil) {
				return
			}
			select {
			case <-ctx.Done():
			case <-m.finish:
				writer.Send(schema.AssistantMessage("继续。", nil), nil)
			}
		}()
		return reader, nil
	}
	message := m.output()
	chunks := []*schema.Message{{Role: schema.Assistant, Content: message.Content, ReasoningContent: message.ReasoningContent}}
	for i, call := range message.ToolCalls {
		index := i
		first, rest := call, call.Function.Arguments[1:]
		first.Index = &index
		first.Function.Arguments = call.Function.Arguments[:1]
		chunks = append(chunks, &schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{first}})
		chunks = append(chunks, &schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{Index: &index, Function: schema.FunctionCall{Arguments: rest}}}})
	}
	return schema.StreamReaderFromArray(chunks), nil
}

type twoReadStreamModel struct{ turn int }

func (m *twoReadStreamModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *twoReadStreamModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return m.next(), nil
}

func (m *twoReadStreamModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return schema.StreamReaderFromArray([]*schema.Message{m.next()}), nil
}

func (m *twoReadStreamModel) next() *schema.Message {
	m.turn++
	switch m.turn {
	case 1:
		return &schema.Message{Role: schema.Assistant, Content: "先读取第一个文件。", ToolCalls: []schema.ToolCall{{
			ID: "read-one", Type: "function", Function: schema.FunctionCall{Name: "file_read", Arguments: `{"path":"existing.txt"}`},
		}}}
	case 2:
		return &schema.Message{Role: schema.Assistant, Content: "再读取第二个文件。", ToolCalls: []schema.ToolCall{{
			ID: "read-two", Type: "function", Function: schema.FunctionCall{Name: "file_read", Arguments: `{"path":"existing.txt"}`},
		}}}
	default:
		return schema.AssistantMessage("读取完成。", nil)
	}
}

func TestStreamingToolEventsUsePersistedCallIdentityAcrossModelOutputs(t *testing.T) {
	fixture := newProgressTestFixture(t, &twoReadStreamModel{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	channel, unsubscribe := fixture.bus.Subscribe("chat:event")
	defer unsubscribe()
	_, assistant, done, err := fixture.engine.Run(ctx, fixture.conversation.ID, "连续读取两个文件", MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}
	type emittedCall struct{ upstream, internal, name string }
	var emitted []emittedCall
	for {
		select {
		case value := <-channel:
			event := value.(events.StreamEvent)
			if event.MessageID != assistant.ID {
				continue
			}
			switch event.Type {
			case events.EventToolCall:
				payload := event.Payload.(map[string]any)
				upstream, _ := payload["toolCallId"].(string)
				internal, _ := payload["internalCallId"].(string)
				name, _ := payload["name"].(string)
				emitted = append(emitted, emittedCall{upstream: upstream, internal: internal, name: name})
			case events.EventError:
				t.Fatalf("unexpected run error: %+v", event.Payload)
			case events.EventDone:
				if outcome := <-done; outcome.Err != nil || outcome.Status != storage.StatusDone {
					t.Fatalf("run outcome = %+v", outcome)
				}
				snapshot, err := fixture.messages.GetMessageProgress(ctx, fixture.conversation.ID, assistant.RunID, assistant.ID)
				if err != nil {
					t.Fatal(err)
				}
				persisted := make(map[string]string)
				for _, part := range snapshot.Parts {
					for _, call := range part.Calls {
						persisted[call.ID] = call.Name
					}
				}
				if len(emitted) != 2 {
					t.Fatalf("tool events = %+v, want two model outputs", emitted)
				}
				for _, call := range emitted {
					if call.internal == "" || call.internal == call.upstream {
						t.Fatalf("tool event fell back to upstream identity: %+v", call)
					}
					if persisted[call.internal] != call.name {
						t.Fatalf("tool event identity %q not found in persisted calls %+v: %+v", call.internal, persisted, call)
					}
				}
				return
			}
		case <-ctx.Done():
			t.Fatalf("run timed out: %v", ctx.Err())
		}
	}
}

type progressTestFixture struct {
	db           *storage.DB
	engine       *Engine
	bus          *eventbus.Bus
	messages     *storage.MessageRepo
	trajectory   *storage.TrajectoryRepo
	conversation *storage.Conversation
	workspace    string
	invocations  *atomic.Int32
}

type countedProgressTool struct {
	tool.InvokableTool
	invocations *atomic.Int32
}

func (t countedProgressTool) InvokableRun(ctx context.Context, args string, opts ...tool.Option) (string, error) {
	t.invocations.Add(1)
	return t.InvokableTool.InvokableRun(ctx, args, opts...)
}

func newProgressTestFixture(t *testing.T, script model.ToolCallingChatModel) progressTestFixture {
	t.Helper()
	bus, db := newTestEnv(t)
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "existing.txt"), []byte("raw tool result sentinel"), 0o644); err != nil {
		t.Fatal(err)
	}
	read, err := builtin.NewFileRead(workspace)
	if err != nil {
		t.Fatal(err)
	}
	write, err := builtin.NewFileWrite(workspace)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	invocations := new(atomic.Int32)
	for _, entry := range []tools.Entry{
		{Name: "file_read", Tool: countedProgressTool{read, invocations}, Risk: tools.RiskLow, Effect: tools.EffectNone},
		{Name: "file_write", Tool: countedProgressTool{write, invocations}, Risk: tools.RiskHigh, Effect: tools.EffectReported},
	} {
		if err := registry.Register(entry); err != nil {
			t.Fatal(err)
		}
	}
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "执行过程"}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	messages := storage.NewMessageRepo(db)
	return progressTestFixture{
		db: db, bus: bus, messages: messages, trajectory: storage.NewTrajectoryRepo(db), conversation: conversation, workspace: workspace, invocations: invocations,
		engine: NewEngine(EngineDeps{
			Bus: bus, ConvRepo: conversations, MsgRepo: messages, RunRepo: storage.NewRunRepo(db, testTaskPolicy()),
			Workspace: workspace, ToolReg: registry, Approval: tools.NewApprovalManager(bus), EnableConversationProgress: true,
			ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return script, nil },
		}),
	}
}

type missingFileModel struct{ turn int }

func (m *missingFileModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *missingFileModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return m.next(), nil
}

func (m *missingFileModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return schema.StreamReaderFromArray([]*schema.Message{m.next()}), nil
}

func (m *missingFileModel) next() *schema.Message {
	m.turn++
	if m.turn == 1 {
		return schema.AssistantMessage("先读取指定文件。", []schema.ToolCall{{
			ID: "missing-read", Type: "function", Function: schema.FunctionCall{Name: "file_read", Arguments: `{"path":"missing.txt"}`},
		}})
	}
	return schema.AssistantMessage("已收到文件不存在的结果，继续按可用信息处理。", nil)
}

type generatedProgressModel struct{ called bool }

func (m *generatedProgressModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *generatedProgressModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	if m.called {
		return schema.AssistantMessage("读取结束。", nil), nil
	}
	m.called = true
	return schema.AssistantMessage("先读文件。", []schema.ToolCall{{ID: "generated-read", Type: "function", Function: schema.FunctionCall{
		Name: "file_read", Arguments: `{"path":"existing.txt"}`,
	}}}), nil
}

func (m *generatedProgressModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("expected Generate in the nonstreaming Runner")
}

type largeTextProgressModel struct {
	calls int
	text  string
}

func (m *largeTextProgressModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *largeTextProgressModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	m.calls++
	return schema.AssistantMessage(m.text, nil), nil
}

func (m *largeTextProgressModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	m.calls++
	return schema.StreamReaderFromArray([]*schema.Message{schema.AssistantMessage(m.text, nil)}), nil
}

func TestConversationProgressSeparatesReusedUpstreamMessageIDsAcrossSegments(t *testing.T) {
	fixture := newProgressTestFixture(t, &progressScriptModel{})
	ctx, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	prepared, err := fixture.engine.runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: fixture.conversation.ID, Content: "分段正文", ProgressVersion: storage.ProgressVersionOrdered,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: fixture.conversation.ID, RunID: prepared.Run.ID, MessageID: prepared.AssistantMessage.ID}
	progress := newConversationProgressWithIdentities(fixture.messages, newRunIdentityRegistry(), owner, ctx, func(events.ConversationProgressChangedPayload) {}, stop)
	first := schema.AssistantMessage("第一段。", nil)
	adk.EnsureMessageID(first)
	second := schema.AssistantMessage("第二段。", nil)
	second.Extra = first.Extra
	adk.EnsureMessageID(second)
	if adk.GetMessageID(first) != adk.GetMessageID(second) {
		t.Fatal("fixture did not reuse the upstream message ID")
	}
	if err := progress.completeAssistant(withRunSegment(ctx, "segment-1"), first); err != nil {
		t.Fatal(err)
	}
	if err := progress.commitSegment(); err != nil {
		t.Fatal(err)
	}
	if err := progress.completeAssistant(withRunSegment(ctx, "segment-2"), second); err != nil {
		t.Fatal(err)
	}
	if err := fixture.engine.runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: owner.RunID, ConversationID: owner.ConversationID, AssistantMessageID: owner.MessageID,
		MessageStatus: storage.StatusDone, ProgressTail: progress.terminalTail(),
	}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := fixture.messages.GetMessageProgress(ctx, fixture.conversation.ID, prepared.Run.ID, prepared.AssistantMessage.ID)
	if err != nil {
		t.Fatal(err)
	}
	var textIDs []string
	for _, part := range snapshot.Parts {
		if part.Kind == storage.ProgressPartText {
			textIDs = append(textIDs, part.ID)
		}
	}
	if len(textIDs) != 2 || textIDs[0] == textIDs[1] {
		t.Fatalf("reused upstream message ID collapsed text parts: %v", textIDs)
	}
}

func TestConversationProgressUsesSameBoundaryForNonStreamingADK(t *testing.T) {
	fixture := newProgressTestFixture(t, &progressScriptModel{})
	ctx, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	prepared, err := fixture.engine.runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: fixture.conversation.ID, Content: "读取文件", ProgressVersion: storage.ProgressVersionOrdered,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: fixture.conversation.ID, RunID: prepared.Run.ID, MessageID: prepared.AssistantMessage.ID}
	progress := newConversationProgress(fixture.messages, owner, ctx, func(events.ConversationProgressChangedPayload) {}, stop)
	progress.allowed = map[string]bool{"file_read": true}
	guarded, err := fixture.engine.toolReg.WrapWhitelist([]string{"file_read"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	chatAgent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name: "test", Description: "ordered message test", Model: &generatedProgressModel{},
		ToolsConfig: adk.ToolsConfig{ToolsNodeConfig: compose.ToolsNodeConfig{Tools: guarded}},
		Handlers:    []adk.ChatModelAgentMiddleware{progress},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx = tools.WithRunContext(ctx, &tools.RunContext{
		ConversationID: owner.ConversationID, RunID: owner.RunID, MessageID: owner.MessageID, Workspace: fixture.workspace, Progress: progress,
	})
	runner := adk.NewRunner(ctx, adk.RunnerConfig{Agent: chatAgent, EnableStreaming: false})
	iterator := runner.Run(ctx, []*schema.Message{schema.UserMessage("读取文件")})
	for event, ok := iterator.Next(); ok; event, ok = iterator.Next() {
		if event.Err != nil {
			t.Fatal(event.Err)
		}
	}
	if err := fixture.engine.runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: owner.RunID, ConversationID: owner.ConversationID, AssistantMessageID: owner.MessageID,
		MessageStatus: storage.StatusDone, ProgressTail: progress.terminalTail(),
	}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := fixture.messages.GetMessageProgress(ctx, owner.ConversationID, owner.RunID, owner.MessageID)
	if err != nil || len(snapshot.Parts) != 3 || snapshot.Parts[0].Text != "先读文件。" || snapshot.Parts[1].Kind != storage.ProgressPartToolBatch || len(snapshot.Parts[1].Calls) != 1 || snapshot.Parts[1].Calls[0].State != storage.ProgressCallSucceeded || snapshot.Parts[2].Text != "读取结束。" {
		t.Fatalf("nonstreaming model order = %+v, %v", snapshot, err)
	}
}

func TestReadOnlyToolErrorDoesNotAbortRun(t *testing.T) {
	fixture := newProgressTestFixture(t, &missingFileModel{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, assistant, done, err := fixture.engine.Run(ctx, fixture.conversation.ID, "读取缺失文件", MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case outcome := <-done:
		if outcome.Err != nil || outcome.Status != storage.StatusDone {
			t.Fatalf("read-only tool error aborted the run: %+v", outcome)
		}
	case <-ctx.Done():
		t.Fatal("run did not finish after the read-only tool error")
	}
	snapshot, err := fixture.messages.GetMessageProgress(ctx, fixture.conversation.ID, assistant.RunID, assistant.ID)
	if err != nil || !snapshot.Finalized {
		t.Fatalf("final progress = %+v, %v", snapshot, err)
	}
	var failedCall, finalText bool
	for _, part := range snapshot.Parts {
		if part.Kind == storage.ProgressPartToolBatch {
			for _, call := range part.Calls {
				if call.Name == "file_read" && call.State == storage.ProgressCallFailed {
					failedCall = true
				}
			}
		}
		if part.Kind == storage.ProgressPartText && strings.Contains(part.Text, "继续按可用信息处理") {
			finalText = true
		}
	}
	if !failedCall || !finalText {
		t.Fatalf("progress lost the failed call or final model response: %+v", snapshot.Parts)
	}
}

func TestConversationProgressBatchPersistenceFailureDegradesAndContinues(t *testing.T) {
	fixture := newProgressTestFixture(t, &progressScriptModel{})
	if _, err := fixture.db.SQL.Exec(`CREATE TRIGGER reject_progress_batch BEFORE INSERT ON message_progress_calls
		BEGIN SELECT RAISE(ABORT, 'isolated progress batch failpoint'); END`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	eventsCh, unsubscribe := fixture.bus.Subscribe("chat:event")
	defer unsubscribe()
	_, assistant, done, err := fixture.engine.Run(ctx, fixture.conversation.ID, "核查文件", MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: fixture.conversation.ID, RunID: assistant.RunID, MessageID: assistant.ID}
	sawToolResult, sawDelta := false, false
	for {
		select {
		case value := <-eventsCh:
			event := value.(events.StreamEvent)
			switch event.Type {
			case events.EventDelta:
				sawDelta = true
			case events.EventInterrupt:
				request := event.Payload.(tools.ApprovalRequest)
				if err := fixture.engine.Approval().Resolve(request.ToolCallID, tools.ApprovalDecision{Allow: false}); err != nil {
					t.Fatal(err)
				}
			case events.EventToolResult:
				sawToolResult = true
			case events.EventError:
				t.Fatalf("display batch failure must not fail the run: %+v", event.Payload)
			case events.EventDone:
				outcome := <-done
				if outcome.Err != nil || outcome.Status != storage.StatusDone {
					t.Fatalf("run outcome after display degradation = %+v", outcome)
				}
				if !sawToolResult || !sawDelta || fixture.invocations.Load() != 1 {
					t.Fatalf("degraded display blocked execution or delta: toolResult=%v delta=%v calls=%d", sawToolResult, sawDelta, fixture.invocations.Load())
				}
				for _, name := range []string{"denied.txt", "allowed.txt"} {
					if _, err := os.Stat(filepath.Join(fixture.workspace, name)); !os.IsNotExist(err) {
						t.Fatalf("rejected write touched workspace (%s): %v", name, err)
					}
				}
				snapshot, err := fixture.messages.GetMessageProgress(context.Background(), owner.ConversationID, owner.RunID, owner.MessageID)
				if err != nil || !snapshot.Finalized {
					t.Fatalf("final progress snapshot = %+v, %v", snapshot, err)
				}
				var text strings.Builder
				for _, part := range snapshot.Parts {
					text.WriteString(part.Text)
				}
				if !strings.Contains(text.String(), "完成。") {
					t.Fatalf("terminal tail lost final reply text: %+v", snapshot.Parts)
				}
				return
			}
		case <-ctx.Done():
			t.Fatalf("run did not finish after batch display degradation: %v", ctx.Err())
		}
	}
}

func TestConversationProgressOrdersVisibleTextAndApprovedToolsWithoutDiagnostics(t *testing.T) {
	fixture := newProgressTestFixture(t, &progressScriptModel{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	channel, unsubscribe := fixture.bus.Subscribe("chat:event")
	defer unsubscribe()
	_, assistant, done, err := fixture.engine.Run(ctx, fixture.conversation.ID, "核查并保存结果", MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: fixture.conversation.ID, RunID: assistant.RunID, MessageID: assistant.ID}
	var finalRevision int64
	seenApprovals := make(map[string]bool)
	for {
		select {
		case value := <-channel:
			event := value.(events.StreamEvent)
			switch event.Type {
			case events.EventDelta:
				if event.Payload.(events.DeltaPayload).SegmentID == "" {
					t.Fatal("ordered reply's live body is missing a segment identity")
				}
			case events.EventConversationProgressChanged:
				finalRevision = max(finalRevision, event.Payload.(events.ConversationProgressChangedPayload).Revision)
			case events.EventInterrupt:
				request := event.Payload.(tools.ApprovalRequest)
				if request.ProgressBatchID == "" || request.ProgressCallID == "" || request.ToolCallID == request.ProgressCallID {
					t.Fatalf("approval is not linked to its persisted call: %+v", request)
				}
				snapshot, err := fixture.messages.GetMessageProgress(ctx, owner.ConversationID, owner.RunID, owner.MessageID)
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, part := range snapshot.Parts {
					for _, call := range part.Calls {
						if call.ID == request.ProgressCallID && call.BatchID == request.ProgressBatchID && call.State == storage.ProgressCallWaitingApproval && !call.Started {
							found = true
						}
					}
				}
				if !found {
					t.Fatalf("interrupt arrived before durable projection: %+v", snapshot)
				}
				allow := len(seenApprovals) != 0
				name := "denied.txt"
				if allow {
					name = "allowed.txt"
				}
				if _, err := os.Stat(filepath.Join(fixture.workspace, name)); !os.IsNotExist(err) {
					t.Fatalf("write happened before approval: %v", err)
				}
				seenApprovals[request.ProgressCallID] = true
				if err := fixture.engine.Approval().Resolve(request.ToolCallID, tools.ApprovalDecision{Allow: allow}); err != nil {
					t.Fatal(err)
				}
			case events.EventDone:
				if outcome := <-done; outcome.Err != nil {
					t.Fatal(outcome.Err)
				}
				assertDurableProgress(t, fixture, owner, finalRevision)
				return
			case events.EventError:
				t.Fatalf("unexpected run error: %+v", event.Payload)
			}
		case <-ctx.Done():
			t.Fatalf("run timed out: %v", ctx.Err())
		}
	}
}

func assertDurableProgress(t *testing.T, fixture progressTestFixture, owner storage.ProgressOwner, revision int64) {
	t.Helper()
	ctx := context.Background()
	snapshot, err := fixture.messages.GetMessageProgress(ctx, owner.ConversationID, owner.RunID, owner.MessageID)
	if err != nil || len(snapshot.Parts) != 8 || !snapshot.Finalized || snapshot.Revision != revision {
		t.Fatalf("unexpected persisted progress: %+v, %v; latest event revision %d", snapshot, err, revision)
	}
	texts := []string{"先读取并尝试写入。", "接着保存结果。", "完成。"}
	thinking := []string{"first reasoning sentinel", "second reasoning sentinel", "final reasoning sentinel"}
	for i, text := range texts {
		thinkingPart := snapshot.Parts[i*3]
		textPart := snapshot.Parts[i*3+1]
		if !thinkingPart.IsThinking || thinkingPart.Thinking != thinking[i] || !thinkingPart.Sealed {
			t.Fatalf("thinking part %d: %+v", i, thinkingPart)
		}
		if textPart.Kind != storage.ProgressPartText || textPart.IsThinking || textPart.Text != text || !textPart.Sealed || textPart.CommittedLength != int64(len(text)) {
			t.Fatalf("text part %d: %+v", i, textPart)
		}
	}
	first, second := snapshot.Parts[2], snapshot.Parts[5]
	if first.Kind != storage.ProgressPartToolBatch || second.Kind != storage.ProgressPartToolBatch || len(first.Calls) != 2 || len(second.Calls) != 1 {
		t.Fatalf("incorrect tool grouping: %+v, %+v", first, second)
	}
	read, denied, allowed := first.Calls[0], first.Calls[1], second.Calls[0]
	if read.UpstreamID != "upstream-read" || !read.Started || read.State != storage.ProgressCallSucceeded || denied.UpstreamID != "upstream-denied" || denied.Started || denied.State != storage.ProgressCallNotExecuted || denied.Reason != "denied" || allowed.UpstreamID != "upstream-allowed" || !allowed.Started || allowed.State != storage.ProgressCallSucceeded {
		t.Fatalf("unexpected guard receipts: %+v, %+v, %+v", read, denied, allowed)
	}
	data, err := json.Marshal(snapshot)
	if err != nil || strings.Contains(string(data), "raw argument sentinel") || strings.Contains(string(data), "denied.txt") {
		t.Fatalf("unsafe progress snapshot: %s, %v", data, err)
	}
	if got, err := os.ReadFile(filepath.Join(fixture.workspace, "allowed.txt")); err != nil || string(got) != "accepted" {
		t.Fatalf("approved tool did not execute: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(fixture.workspace, "denied.txt")); !os.IsNotExist(err) {
		t.Fatalf("denied write happened: %v", err)
	}
	if records, err := fixture.trajectory.ListByRun(ctx, owner.RunID); err != nil || len(records) != 0 {
		t.Fatalf("fixture unexpectedly recorded diagnostics: %v, %v", records, err)
	}
	var rawThinking int
	if err := fixture.db.SQL.QueryRow(`SELECT COUNT(*) FROM message_parts WHERE message_id=? AND type='thinking' AND progress_part_id IS NULL`, owner.MessageID).Scan(&rawThinking); err != nil || rawThinking != 0 {
		t.Fatalf("ordered thinking wrote a raw duplicate: count=%d err=%v", rawThinking, err)
	}
}

func TestConversationProgressFlushesThinkingBeforeText(t *testing.T) {
	fixture := newProgressTestFixture(t, &progressScriptModel{})
	ctx, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	prepared, err := fixture.engine.runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: fixture.conversation.ID, Content: "思考与正文", ProgressVersion: storage.ProgressVersionOrdered,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: fixture.conversation.ID, RunID: prepared.Run.ID, MessageID: prepared.AssistantMessage.ID}
	progress := newConversationProgress(fixture.messages, owner, ctx, func(events.ConversationProgressChangedPayload) {}, stop)
	initialReasoning := strings.Repeat("r", progressFlushBytes)
	message := &schema.Message{
		Role: schema.Assistant, Content: strings.Repeat("x", progressFlushBytes), ReasoningContent: initialReasoning + "pending reasoning",
	}
	adk.EnsureMessageID(message)
	segmentID := "segment-1"
	modelID := progress.identities.outputID(segmentID, adk.GetMessageID(message))
	if err := progress.thinking(modelID, initialReasoning); err != nil {
		t.Fatal(err)
	}
	if err := progress.thinking(modelID, "pending reasoning"); err != nil {
		t.Fatal(err)
	}
	if _, err := progress.delta(modelID, message.Content); err != nil {
		t.Fatal(err)
	}
	if err := progress.completeAssistant(withRunSegment(ctx, segmentID), message); err != nil {
		t.Fatalf("text commit must preserve pending thinking: %v", err)
	}
	if err := fixture.engine.runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: owner.RunID, ConversationID: owner.ConversationID, AssistantMessageID: owner.MessageID,
		MessageStatus: storage.StatusDone, ProgressTail: progress.terminalTail(),
	}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := fixture.messages.GetMessageProgress(ctx, owner.ConversationID, owner.RunID, owner.MessageID)
	if err != nil || !snapshot.Finalized || len(snapshot.Parts) != 2 {
		t.Fatalf("final progress = %+v, %v", snapshot, err)
	}
	if snapshot.Parts[0].Thinking != message.ReasoningContent || snapshot.Parts[1].Text != message.Content {
		t.Fatalf("thinking and text order = %+v", snapshot.Parts)
	}
}

func TestConversationProgressThinkingMismatchKeepsStreamedText(t *testing.T) {
	fixture := newProgressTestFixture(t, &progressScriptModel{})
	ctx, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	prepared, err := fixture.engine.runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: fixture.conversation.ID, Content: "思考容错", ProgressVersion: storage.ProgressVersionOrdered,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: fixture.conversation.ID, RunID: prepared.Run.ID, MessageID: prepared.AssistantMessage.ID}
	progress := newConversationProgress(fixture.messages, owner, ctx, func(events.ConversationProgressChangedPayload) {}, stop)
	if err := progress.thinking("model-output", "streamed reasoning"); err != nil {
		t.Fatal(err)
	}
	if err := progress.completeThinkingLocked("model-output", "normalized final reasoning"); err != nil {
		t.Fatalf("thinking mismatch must not fail the run: %v", err)
	}
	snapshot, err := fixture.messages.GetMessageProgress(ctx, owner.ConversationID, owner.RunID, owner.MessageID)
	if err != nil || len(snapshot.Parts) != 1 || snapshot.Parts[0].Thinking != "streamed reasoning" {
		t.Fatalf("streamed thinking was not preserved: %+v, %v", snapshot, err)
	}
}

func TestConversationProgressSealsPreviousThinkingBeforeLateFinalization(t *testing.T) {
	fixture := newProgressTestFixture(t, &progressScriptModel{})
	ctx, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	prepared, err := fixture.engine.runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: fixture.conversation.ID, Content: "思考切换", ProgressVersion: storage.ProgressVersionOrdered,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: fixture.conversation.ID, RunID: prepared.Run.ID, MessageID: prepared.AssistantMessage.ID}
	progress := newConversationProgress(fixture.messages, owner, ctx, func(events.ConversationProgressChangedPayload) {}, stop)
	if err := progress.thinking("model-1", "first reasoning"); err != nil {
		t.Fatal(err)
	}
	if err := progress.thinking("model-2", "second reasoning"); err != nil {
		t.Fatal(err)
	}
	if err := progress.completeThinkingLocked("model-1", "first reasoning late"); err != nil {
		t.Fatalf("late previous thinking finalization failed: %v", err)
	}
	if err := progress.thinking("model-1", "late delta"); err != nil {
		t.Fatalf("late previous thinking delta failed: %v", err)
	}
	if err := progress.completeThinkingLocked("model-2", "second reasoning"); err != nil {
		t.Fatal(err)
	}
	if err := fixture.engine.runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: owner.RunID, ConversationID: owner.ConversationID, AssistantMessageID: owner.MessageID,
		MessageStatus: storage.StatusDone, ProgressTail: progress.terminalTail(),
	}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := fixture.messages.GetMessageProgress(ctx, owner.ConversationID, owner.RunID, owner.MessageID)
	if err != nil || len(snapshot.Parts) != 2 || snapshot.Parts[0].Thinking != "first reasoning" || snapshot.Parts[1].Thinking != "second reasoning" {
		t.Fatalf("thinking snapshot = %+v, %v", snapshot, err)
	}
}

func TestConversationProgressFlushesWhileProviderStreamIsBlocked(t *testing.T) {
	release := make(chan struct{})
	fixture := newProgressTestFixture(t, &progressScriptModel{finish: release})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	channel, unsubscribe := fixture.bus.Subscribe("chat:event")
	defer unsubscribe()
	_, assistant, done, err := fixture.engine.Run(ctx, fixture.conversation.ID, "等待后给出说明", MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: fixture.conversation.ID, RunID: assistant.RunID, MessageID: assistant.ID}
	for {
		select {
		case value := <-channel:
			event := value.(events.StreamEvent)
			if event.Type != events.EventConversationProgressChanged {
				continue
			}
			snapshot, err := fixture.messages.GetMessageProgress(ctx, owner.ConversationID, owner.RunID, owner.MessageID)
			if err != nil || snapshot.Finalized || len(snapshot.Parts) != 1 || snapshot.Parts[0].Text != "等待流恢复。" {
				t.Fatalf("pending stream prefix did not commit: %+v, %v", snapshot, err)
			}
			partID := snapshot.Parts[0].ID
			close(release)
			select {
			case outcome := <-done:
				if outcome.Err != nil {
					t.Fatal(outcome.Err)
				}
			case <-ctx.Done():
				t.Fatal("stream did not finish after being released")
			}
			final, err := fixture.messages.GetMessageProgress(ctx, owner.ConversationID, owner.RunID, owner.MessageID)
			if err != nil || !final.Finalized || len(final.Parts) != 1 || final.Parts[0].ID != partID || final.Parts[0].Text != "等待流恢复。继续。" {
				t.Fatalf("terminal tail is not in the same segment: %+v, %v", final, err)
			}
			return
		case outcome := <-done:
			t.Fatalf("run ended while its stream was held: %v", outcome.Err)
		case <-ctx.Done():
			t.Fatal(fmt.Errorf("no periodic commit arrived for a blocked stream: %w", ctx.Err()))
		}
	}
}

func TestConversationProgressDegradesLiveTextAndRetriesBoundary(t *testing.T) {
	fixture := newProgressTestFixture(t, &progressScriptModel{})
	ctx, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	prepared, err := fixture.engine.runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: fixture.conversation.ID, Content: "实时正文降级", ProgressVersion: storage.ProgressVersionOrdered,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: fixture.conversation.ID, RunID: prepared.Run.ID, MessageID: prepared.AssistantMessage.ID}
	progress := newConversationProgress(fixture.messages, owner, ctx, func(events.ConversationProgressChangedPayload) {}, stop)
	displayFailures := 0
	progress.onDisplayFailure = func(error) { displayFailures++ }
	if _, err := fixture.db.SQL.Exec(`CREATE TRIGGER reject_live_text BEFORE INSERT ON message_progress_parts WHEN NEW.kind = 'text'
		BEGIN SELECT RAISE(ABORT, 'injected live text failure'); END`); err != nil {
		t.Fatal(err)
	}
	turn := progress.turn("model-output")
	if err := progress.flushLocked(turn, "hello", false); err != nil {
		t.Fatalf("live text failure aborted execution: %v", err)
	}
	if !turn.degraded || progress.failure() != nil || displayFailures != 1 {
		t.Fatalf("live text policy = degraded %v, fatal %v, warnings %d", turn.degraded, progress.failure(), displayFailures)
	}
	if err := progress.flushLocked(turn, "hello again", false); err != nil || displayFailures != 1 {
		t.Fatalf("degraded text kept retrying or failed: %v, warnings %d", err, displayFailures)
	}
	if _, err := fixture.db.SQL.Exec(`DROP TRIGGER reject_live_text`); err != nil {
		t.Fatal(err)
	}
	if err := progress.flushLocked(turn, "hello again", true); err != nil {
		t.Fatalf("boundary retry failed: %v", err)
	}
	if turn.degraded || turn.committed != int64(len("hello again")) {
		t.Fatalf("boundary retry state = %+v", turn)
	}
	if err := fixture.engine.runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: owner.RunID, ConversationID: owner.ConversationID, AssistantMessageID: owner.MessageID, MessageStatus: storage.StatusDone,
	}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := fixture.messages.GetMessageProgress(ctx, owner.ConversationID, owner.RunID, owner.MessageID)
	if err != nil || !snapshot.Finalized || len(snapshot.Parts) != 1 || snapshot.Parts[0].Text != "hello again" {
		t.Fatalf("retried text snapshot = %+v, %v", snapshot, err)
	}
}

func TestConversationProgressDegradesThinkingWithoutLosingText(t *testing.T) {
	fixture := newProgressTestFixture(t, &progressScriptModel{})
	ctx, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	prepared, err := fixture.engine.runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: fixture.conversation.ID, Content: "思考展示降级", ProgressVersion: storage.ProgressVersionOrdered,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: fixture.conversation.ID, RunID: prepared.Run.ID, MessageID: prepared.AssistantMessage.ID}
	progress := newConversationProgress(fixture.messages, owner, ctx, func(events.ConversationProgressChangedPayload) {}, stop)
	if _, err := fixture.db.SQL.Exec(`CREATE TRIGGER reject_thinking_text BEFORE INSERT ON message_parts WHEN NEW.type = 'thinking'
		BEGIN SELECT RAISE(ABORT, 'injected thinking failure'); END`); err != nil {
		t.Fatal(err)
	}
	message := schema.AssistantMessage("正文继续。", nil)
	adk.EnsureMessageID(message)
	segmentID := "segment-thinking"
	modelID := progress.identities.outputID(segmentID, adk.GetMessageID(message))
	if err := progress.thinking(modelID, strings.Repeat("r", progressFlushBytes)); err != nil {
		t.Fatalf("thinking display failure aborted execution: %v", err)
	}
	if _, err := progress.delta(modelID, message.Content); err != nil {
		t.Fatal(err)
	}
	if err := progress.completeAssistant(withRunSegment(ctx, segmentID), message); err != nil {
		t.Fatalf("degraded thinking blocked assistant completion: %v", err)
	}
	if err := fixture.engine.runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: owner.RunID, ConversationID: owner.ConversationID, AssistantMessageID: owner.MessageID,
		MessageStatus: storage.StatusDone, ProgressTail: progress.terminalTail(),
	}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := fixture.messages.GetMessageProgress(ctx, owner.ConversationID, owner.RunID, owner.MessageID)
	if err != nil || !snapshot.Finalized || len(snapshot.Parts) != 2 {
		t.Fatalf("thinking fallback snapshot = %+v, %v", snapshot, err)
	}
	var text, thinking string
	var thinkingSealed bool
	for _, part := range snapshot.Parts {
		if part.IsThinking {
			thinking, thinkingSealed = part.Thinking, part.Sealed
		} else {
			text += part.Text
		}
	}
	expectedThinking := strings.Repeat("r", progressFlushBytes)
	if text != message.Content || thinking != expectedThinking || thinkingSealed {
		t.Fatalf("thinking fallback lost content or falsified seal: text=%q thinking=%q sealed=%v snapshot=%+v", text, thinking, thinkingSealed, snapshot)
	}
}

func TestConversationProgressTerminalTailPersistsThinkingFallback(t *testing.T) {
	fixture := newProgressTestFixture(t, &progressScriptModel{})
	ctx, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	prepared, err := fixture.engine.runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: fixture.conversation.ID, Content: "异常终止思考兜底", ProgressVersion: storage.ProgressVersionOrdered,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: fixture.conversation.ID, RunID: prepared.Run.ID, MessageID: prepared.AssistantMessage.ID}
	progress := newConversationProgress(fixture.messages, owner, ctx, func(events.ConversationProgressChangedPayload) {}, stop)
	if _, err := fixture.db.SQL.Exec(`CREATE TRIGGER reject_terminal_thinking BEFORE INSERT ON message_parts
		WHEN NEW.type='thinking' BEGIN SELECT RAISE(ABORT,'injected terminal thinking failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := progress.thinking("model-output", "terminal reasoning"); err != nil {
		t.Fatal(err)
	}
	tail := progress.terminalTail()
	if tail != nil {
		t.Fatalf("unexpected text tail: %+v", tail)
	}
	if err := fixture.engine.runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: owner.RunID, ConversationID: owner.ConversationID, AssistantMessageID: owner.MessageID,
		MessageStatus: storage.StatusError, FailureCode: string(storage.RunFailureInternal), StopReason: storage.RunStopTemporaryFailure,
	}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := fixture.messages.GetMessageProgress(ctx, owner.ConversationID, owner.RunID, owner.MessageID)
	if err != nil || !snapshot.Finalized || len(snapshot.Parts) != 1 {
		t.Fatalf("terminal thinking snapshot = %+v, %v", snapshot, err)
	}
	part := snapshot.Parts[0]
	if !part.IsThinking || part.Thinking != "terminal reasoning" || part.Sealed {
		t.Fatalf("terminal thinking fallback = %+v", part)
	}
	parts, err := fixture.messages.ListParts(ctx, owner.MessageID)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range parts {
		if item.Type == storage.PartThinkingFallback {
			t.Fatalf("internal thinking fallback leaked through ListParts: %+v", item)
		}
	}
}

func TestConversationProgressThinkingBoundaryReplayRepairsPartialWrite(t *testing.T) {
	fixture := newProgressTestFixture(t, &progressScriptModel{})
	ctx, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	prepared, err := fixture.engine.runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: fixture.conversation.ID, Content: "思考边界重放", ProgressVersion: storage.ProgressVersionOrdered,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: fixture.conversation.ID, RunID: prepared.Run.ID, MessageID: prepared.AssistantMessage.ID}
	progress := newConversationProgress(fixture.messages, owner, ctx, func(events.ConversationProgressChangedPayload) {}, stop)
	if err := progress.thinking("model-output", "hello"); err != nil {
		t.Fatal(err)
	}
	if err := progress.flushThinkingLocked(progress.thinkings["model-output"], false); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.db.SQL.Exec(`CREATE TRIGGER reject_thinking_suffix BEFORE INSERT ON message_parts
		WHEN NEW.type='thinking' AND NEW.content=' world'
		BEGIN SELECT RAISE(ABORT,'injected transient thinking suffix failure'); END`); err != nil {
		t.Fatal(err)
	}
	progress.onDisplayFailure = func(error) {
		_, _ = fixture.db.SQL.Exec(`DROP TRIGGER reject_thinking_suffix`)
	}
	if err := progress.thinking("model-output", " world"); err != nil {
		t.Fatal(err)
	}
	if err := progress.completeThinkingLocked("model-output", "hello world"); err != nil {
		t.Fatal(err)
	}
	if err := fixture.engine.runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: owner.RunID, ConversationID: owner.ConversationID, AssistantMessageID: owner.MessageID, MessageStatus: storage.StatusDone,
	}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := fixture.messages.GetMessageProgress(ctx, owner.ConversationID, owner.RunID, owner.MessageID)
	if err != nil || !snapshot.Finalized || len(snapshot.Parts) != 1 || snapshot.Parts[0].Thinking != "hello world" || !snapshot.Parts[0].Sealed {
		t.Fatalf("boundary replay did not repair partial thinking: %+v, %v", snapshot, err)
	}
}

func TestConversationProgressDelayedConflictDegradesWithoutCancelling(t *testing.T) {
	fixture := newProgressTestFixture(t, &progressScriptModel{})
	ctx, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	prepared, err := fixture.engine.runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: fixture.conversation.ID, Content: "延迟展示冲突", ProgressVersion: storage.ProgressVersionOrdered,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: fixture.conversation.ID, RunID: prepared.Run.ID, MessageID: prepared.AssistantMessage.ID}
	progress := newConversationProgress(fixture.messages, owner, ctx, func(events.ConversationProgressChangedPayload) {}, stop)
	if _, err := fixture.messages.RegisterProgressBatch(ctx, owner, storage.RegisterProgressBatchInput{BatchID: "conflict-batch",
		Calls: []storage.ProgressCallInput{{ID: "conflict-call", Name: "file_write"}}}); err != nil {
		t.Fatal(err)
	}
	work := storage.NewWorkItemRepo(fixture.db, testTaskPolicy())
	operation, err := work.BeginOperation(ctx, storage.TaskOperationInput{ConversationID: owner.ConversationID, RunID: owner.RunID,
		OperationKey: "delayed-display-conflict", ToolName: "file_write", ToolIdentity: "builtin:file_write"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.messages.UpdateProgressCall(ctx, owner, storage.ProgressCallUpdate{BatchID: "conflict-batch",
		CallID: "conflict-call", State: storage.ProgressCallRunning, OperationID: operation.ID}); err != nil {
		t.Fatal(err)
	}
	if err := work.FinishOperation(ctx, storage.FinishTaskOperationInput{ConversationID: owner.ConversationID, RunID: owner.RunID,
		OperationID: operation.ID, AttemptID: operation.AttemptID, Status: storage.TaskOperationSucceeded, Evidence: "业务已完成"}); err != nil {
		t.Fatal(err)
	}
	err = progress.UpdateCall(storage.ProgressCallUpdate{BatchID: "conflict-batch", CallID: "conflict-call",
		State: storage.ProgressCallNotExecuted, Reason: storage.ProgressReasonNotStarted, OperationID: operation.ID})
	if err != nil {
		t.Fatalf("delayed structural conflict must degrade instead of failing execution: %v", err)
	}
	if cause := context.Cause(ctx); cause != nil {
		t.Fatalf("delayed conflict cancelled the context: %v", cause)
	}
	if fatal := progress.failure(); fatal != nil || progress.displayErr == nil {
		t.Fatalf("display failure must stay degraded in memory, fatal=%v displayErr=%v", fatal, progress.displayErr)
	}
}

func TestConversationProgressConflictDegradesAndAllowsLaterReconciliation(t *testing.T) {
	fixture := newProgressTestFixture(t, &progressScriptModel{})
	finishCtx := t.Context()
	runCtx, stop := context.WithCancelCause(finishCtx)
	defer stop(nil)
	prepared, err := fixture.engine.runRepo.Prepare(runCtx, storage.PrepareRunInput{
		ConversationID: fixture.conversation.ID, Content: "终态展示对账", ProgressVersion: storage.ProgressVersionOrdered,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: fixture.conversation.ID, RunID: prepared.Run.ID, MessageID: prepared.AssistantMessage.ID}
	progress := newConversationProgress(fixture.messages, owner, finishCtx, func(events.ConversationProgressChangedPayload) {}, stop)
	if _, err := fixture.messages.RegisterProgressBatch(finishCtx, owner, storage.RegisterProgressBatchInput{BatchID: "reconcile-batch",
		Calls: []storage.ProgressCallInput{{ID: "reconcile-call", Name: "file_write"}}}); err != nil {
		t.Fatal(err)
	}
	work := storage.NewWorkItemRepo(fixture.db, testTaskPolicy())
	operation, err := work.BeginOperation(finishCtx, storage.TaskOperationInput{ConversationID: owner.ConversationID, RunID: owner.RunID,
		OperationKey: "terminal-display-reconcile", ToolName: "file_write", ToolIdentity: "builtin:file_write"})
	if err != nil {
		t.Fatal(err)
	}
	if err := work.FinishOperation(finishCtx, storage.FinishTaskOperationInput{ConversationID: owner.ConversationID, RunID: owner.RunID,
		OperationID: operation.ID, AttemptID: operation.AttemptID, Status: storage.TaskOperationFailed, NotStarted: true, Evidence: "未启动"}); err != nil {
		t.Fatal(err)
	}
	if err := progress.UpdateCall(storage.ProgressCallUpdate{BatchID: "reconcile-batch", CallID: "reconcile-call",
		State: storage.ProgressCallSucceeded}); err != nil {
		t.Fatalf("conflicting display transition must degrade non-fatally: %v", err)
	}
	if cause := context.Cause(runCtx); cause != nil {
		t.Fatalf("delayed conflict cancelled execution before reconciliation: %v", cause)
	}
	if err := progress.UpdateCall(storage.ProgressCallUpdate{BatchID: "reconcile-batch", CallID: "reconcile-call",
		State: storage.ProgressCallNotExecuted, Reason: storage.ProgressReasonNotStarted, OperationID: operation.ID}); err != nil {
		t.Fatalf("trusted terminal reconciliation = %v", err)
	}
	snapshot, err := fixture.messages.GetMessageProgress(finishCtx, owner.ConversationID, owner.RunID, owner.MessageID)
	if err != nil {
		t.Fatal(err)
	}
	call := snapshot.Parts[0].Calls[0]
	if call.State != storage.ProgressCallNotExecuted || call.Reason != storage.ProgressReasonNotStarted || call.OperationID != operation.ID {
		t.Fatalf("reconciled call = %+v", call)
	}
	if fatal := progress.failure(); fatal != nil || progress.displayErr == nil {
		t.Fatalf("display conflict must remain non-fatal while keeping diagnostic record, fatal=%v displayErr=%v", fatal, progress.displayErr)
	}
}

func TestRunStreamDoesNotAbortOnDegradedProgress(t *testing.T) {
	fixture := newProgressTestFixture(t, &progressScriptModel{})
	ctx, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	prepared, err := fixture.engine.runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: fixture.conversation.ID, Content: "流式展示降级", ProgressVersion: storage.ProgressVersionOrdered,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: fixture.conversation.ID, RunID: prepared.Run.ID, MessageID: prepared.AssistantMessage.ID}
	progress := newConversationProgress(fixture.messages, owner, ctx, func(events.ConversationProgressChangedPayload) {}, stop)
	if _, err := fixture.db.SQL.Exec(`CREATE TRIGGER reject_stream_live_text BEFORE INSERT ON message_progress_parts WHEN NEW.kind = 'text'
		BEGIN SELECT RAISE(ABORT, 'injected stream display failure'); END`); err != nil {
		t.Fatal(err)
	}
	message := schema.AssistantMessage("继续输出。", nil)
	adk.EnsureMessageID(message)
	segmentID := "segment-stream-degraded"
	modelID := progress.identities.outputID(segmentID, adk.GetMessageID(message))
	turn := progress.turn(modelID)
	turn.displayed.WriteString("已展示")
	if err := progress.flushLocked(turn, turn.displayed.String(), false); err != nil {
		t.Fatal(err)
	}
	if !turn.degraded || progress.failure() != nil {
		t.Fatalf("stream setup did not degrade display: turn=%+v fatal=%v", turn, progress.failure())
	}
	if _, err := fixture.db.SQL.Exec(`DROP TRIGGER reject_stream_live_text`); err != nil {
		t.Fatal(err)
	}
	stream := newRunStream(runStreamConfig{
		ctx: ctx, progress: progress, identities: progress.identities,
		emit: func(events.EventType, any) {},
		emitDelta: func(id string, _ schema.RoleType, text string) error {
			if id != modelID {
				t.Fatalf("stream output identity = %q, want %q", id, modelID)
			}
			_, err := progress.delta(id, text)
			return err
		},
		appendPart: func(*storage.MessagePart) error { return nil },
		fail: func(code, at string, err error) RunResult {
			t.Fatalf("degraded display reached terminal failure: %s %s %v", code, at, err)
			return RunResult{}
		},
		cancelRun: func() RunResult {
			t.Fatal("degraded display cancelled the run")
			return RunResult{}
		},
	})
	stream.beginSegment(segmentID)
	attempt := stream.consumeAttempt(&singleErrorEventIterator{event: &adk.AgentEvent{Output: &adk.AgentOutput{
		MessageOutput: &adk.MessageVariant{Message: message, Role: schema.Assistant},
	}}})
	if attempt.Status != storage.StatusDone || attempt.Err != nil || progress.failure() != nil {
		t.Fatalf("degraded display interrupted stream: attempt=%+v fatal=%v", attempt, progress.failure())
	}
	if !turn.degraded || turn.displayed.String() != "已展示继续输出。" || turn.committed != 0 {
		t.Fatalf("degraded stream state = %+v", turn)
	}
}

func TestConversationProgressSegmentCommitFailureDegradesWithoutCancelling(t *testing.T) {
	fixture := newProgressTestFixture(t, &progressScriptModel{})
	ctx, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	prepared, err := fixture.engine.runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: fixture.conversation.ID, Content: "段边界失败", ProgressVersion: storage.ProgressVersionOrdered,
	})
	if err != nil {
		t.Fatal(err)
	}
	owner := storage.ProgressOwner{ConversationID: fixture.conversation.ID, RunID: prepared.Run.ID, MessageID: prepared.AssistantMessage.ID}
	progress := newConversationProgress(fixture.messages, owner, ctx, func(events.ConversationProgressChangedPayload) {}, stop)
	if _, err := fixture.db.SQL.Exec(`CREATE TRIGGER reject_segment_text BEFORE INSERT ON message_progress_parts WHEN NEW.kind = 'text'
		BEGIN SELECT RAISE(ABORT, 'injected segment failure'); END`); err != nil {
		t.Fatal(err)
	}
	message := schema.AssistantMessage("段尾。", nil)
	adk.EnsureMessageID(message)
	segmentID := "segment-boundary"
	ctx = withRunSegment(ctx, segmentID)
	modelID := progress.identities.outputID(segmentID, adk.GetMessageID(message))
	if _, err := progress.delta(modelID, message.Content); err != nil {
		t.Fatal(err)
	}
	if err := progress.completeAssistant(ctx, message); err != nil {
		t.Fatal(err)
	}
	if err := progress.commitSegment(); err != nil {
		t.Fatalf("segment commit display failure must degrade: %v", err)
	}
	if cause := context.Cause(ctx); cause != nil {
		t.Fatalf("segment failure must not cancel execution: %v", cause)
	}
	if progress.failure() != nil || progress.displayErr == nil {
		t.Fatalf("segment failure diagnostic state = fatal:%v displayErr:%v", progress.failure(), progress.displayErr)
	}
}

func TestConversationProgressTerminalFailureRetriesWithoutRerunningModel(t *testing.T) {
	var textBuilder strings.Builder
	for index := 0; textBuilder.Len() < progressFlushBytes+128; index++ {
		fmt.Fprintf(&textBuilder, "terminal-tail-%08d ", index)
	}
	text := textBuilder.String()
	model := &largeTextProgressModel{text: text}
	fixture := newProgressTestFixture(t, model)
	if _, err := fixture.db.SQL.Exec(`CREATE TRIGGER reject_terminal_text BEFORE INSERT ON message_progress_parts WHEN NEW.kind = 'text'
		BEGIN SELECT RAISE(ABORT, 'injected terminal text failure'); END`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, assistant, done, err := fixture.engine.Run(ctx, fixture.conversation.ID, "终态重试", MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case outcome := <-done:
		if outcome.Status != storage.StatusError || outcome.FailureCode != storage.RunFailureTerminalPersistence {
			t.Fatalf("terminal outcome = %+v", outcome)
		}
	case <-ctx.Done():
		t.Fatal("run did not reach terminal persistence failure")
	}
	if model.calls != 1 || fixture.invocations.Load() != 0 {
		t.Fatalf("terminal retry reran execution: model %d, tools %d", model.calls, fixture.invocations.Load())
	}
	finalization, err := fixture.engine.runRepo.GetFinalization(ctx, fixture.conversation.ID, assistant.RunID)
	if err != nil || finalization.Input.ProgressTail == nil || finalization.Input.ProgressTail.Text != text {
		t.Fatalf("durable terminal tail = %+v, %v", finalization, err)
	}
	if _, err := fixture.db.SQL.Exec(`DROP TRIGGER reject_terminal_text`); err != nil {
		t.Fatal(err)
	}
	retried, err := fixture.engine.runRepo.RetryFinalization(ctx, fixture.conversation.ID, assistant.RunID, nil)
	if err != nil || !retried {
		t.Fatalf("terminal retry = %v, %v", retried, err)
	}
	snapshot, err := fixture.messages.GetMessageProgress(ctx, fixture.conversation.ID, assistant.RunID, assistant.ID)
	if err != nil || !snapshot.Finalized || len(snapshot.Parts) != 1 || snapshot.Parts[0].Text != text {
		t.Fatalf("retried terminal snapshot = %+v, %v", snapshot, err)
	}
	if _, err := fixture.engine.runRepo.GetFinalization(ctx, fixture.conversation.ID, assistant.RunID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("completed retry retained intent: %v", err)
	}
	if model.calls != 1 {
		t.Fatalf("terminal synchronization reran model %d times", model.calls)
	}
}
