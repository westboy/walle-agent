package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type segmentScriptModel struct {
	mu     sync.Mutex
	turn   int
	inputs [][]*schema.Message
	script func(int) (*schema.Message, error)
}

func (m *segmentScriptModel) Generate(_ context.Context, input []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.turn++
	m.inputs = append(m.inputs, cloneRunMessages(input))
	return m.script(m.turn)
}

func (m *segmentScriptModel) Stream(ctx context.Context, input []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	message, err := m.Generate(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{message}), nil
}

func (m *segmentScriptModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *segmentScriptModel) calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.turn
}

func TestSingleRunSegmentsShareRunnerAndFinalizeOnce(t *testing.T) {
	modelScript := &segmentScriptModel{script: func(turn int) (*schema.Message, error) {
		switch turn {
		case 1:
			return autoTaskToolCall("reused-upstream", "file_read", `{"path":"existing.txt"}`), nil
		case 2:
			return schema.AssistantMessage("第一阶段完成。", nil), nil
		case 3:
			return autoTaskToolCall("reused-upstream", "file_read", `{"path":"existing.txt"}`), nil
		default:
			return schema.AssistantMessage("第二阶段完成。", nil), nil
		}
	}}
	fixture := newProgressTestFixture(t, modelScript)
	preset := &Preset{ID: "segment-test", SystemPrompt: "SEGMENT_SYSTEM_MARKER", Tools: []string{"file_read"}, PermissionMode: tools.PermAuto}
	segments := 0
	controller := &runSegmentController{MaxSegments: 2, ShouldContinue: func(_ context.Context, input segmentDecisionInput) (bool, error) {
		segments++
		if input.Segment != 1 || len(input.Snapshot) == 0 {
			t.Fatalf("unexpected segment decision: %+v", input)
		}
		return true, nil
	}}
	channel, unsubscribe := fixture.bus.Subscribe("chat:event")
	defer unsubscribe()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, assistant, done, err := fixture.engine.RunWithPresetAndOptions(ctx, fixture.conversation.ID, "分段执行", "p::m", preset, RunOptions{segmentController: controller, maxIterations: 10})
	if err != nil {
		t.Fatal(err)
	}
	terminalEvents := 0
	resultReceived := false
	resultChannel := done
	for terminalEvents == 0 || !resultReceived {
		select {
		case value := <-channel:
			event := value.(events.StreamEvent)
			if event.MessageID != assistant.ID {
				continue
			}
			if event.Type == events.EventDone || event.Type == events.EventError {
				terminalEvents++
			}
		case result := <-resultChannel:
			resultReceived = true
			resultChannel = nil
			if result.Status != storage.StatusDone || result.Err != nil {
				t.Fatalf("result = %+v", result)
			}
		case <-ctx.Done():
			t.Fatal("segmented run did not finish")
		}
	}
	if terminalEvents != 1 || segments != 1 || modelScript.calls() != 4 || fixture.invocations.Load() != 2 {
		t.Fatalf("terminal=%d segments=%d models=%d tools=%d", terminalEvents, segments, modelScript.calls(), fixture.invocations.Load())
	}
	runs, err := fixture.engine.runRepo.ListByConversation(ctx, fixture.conversation.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != assistant.RunID {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	snapshot, err := fixture.messages.GetMessageProgress(ctx, fixture.conversation.ID, assistant.RunID, assistant.ID)
	if err != nil || !snapshot.Finalized {
		t.Fatalf("progress = %+v, err = %v", snapshot, err)
	}
	var batchIDs []string
	var callIDs []string
	var upstreamIDs []string
	for _, part := range snapshot.Parts {
		if part.Kind != storage.ProgressPartToolBatch {
			continue
		}
		batchIDs = append(batchIDs, part.ID)
		for _, call := range part.Calls {
			callIDs = append(callIDs, call.ID)
			upstreamIDs = append(upstreamIDs, call.UpstreamID)
		}
	}
	if len(batchIDs) != 2 || batchIDs[0] == batchIDs[1] || len(callIDs) != 2 || callIDs[0] == callIDs[1] || upstreamIDs[0] != "reused-upstream" || upstreamIDs[1] != upstreamIDs[0] {
		t.Fatalf("cross-segment identities collapsed: batches=%v calls=%v upstream=%v", batchIDs, callIDs, upstreamIDs)
	}
	modelScript.mu.Lock()
	secondSegmentInput := modelScript.inputs[2]
	modelScript.mu.Unlock()
	systemMarkers := 0
	continued := false
	for _, message := range secondSegmentInput {
		systemMarkers += strings.Count(message.Content, "SEGMENT_SYSTEM_MARKER")
		continued = continued || strings.Contains(message.Content, segmentContinuationPrompt)
	}
	if systemMarkers != 1 || !continued {
		t.Fatalf("second segment input duplicated instruction or lost continuation: markers=%d continued=%v", systemMarkers, continued)
	}
}

func TestSingleRunSegmentBoundaryCommitsProgressBeforeContinuation(t *testing.T) {
	modelScript := &segmentScriptModel{script: func(turn int) (*schema.Message, error) {
		if turn == 1 {
			return schema.AssistantMessage("第一段。", nil), nil
		}
		return schema.AssistantMessage("第二段。", nil), nil
	}}
	fixture := newProgressTestFixture(t, modelScript)
	if _, err := fixture.db.SQL.Exec(`CREATE TRIGGER reject_segment_live_text BEFORE INSERT ON message_progress_parts WHEN NEW.kind = 'text'
		BEGIN SELECT RAISE(ABORT, 'injected live text failure'); END`); err != nil {
		t.Fatal(err)
	}
	preset := &Preset{ID: "segment-progress", SystemPrompt: "SEGMENT_PROGRESS", Tools: []string{}, PermissionMode: tools.PermAuto}
	controller := &runSegmentController{MaxSegments: 2, ShouldContinue: func(context.Context, segmentDecisionInput) (bool, error) {
		if _, err := fixture.db.SQL.Exec(`DROP TRIGGER reject_segment_live_text`); err != nil {
			return false, err
		}
		return true, nil
	}}
	_, assistant, done, err := fixture.engine.RunWithPresetAndOptions(t.Context(), fixture.conversation.ID, "分段进度", "p::m", preset, RunOptions{segmentController: controller, maxIterations: 10})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusDone || result.Err != nil || modelScript.calls() != 2 {
		t.Fatalf("segmented progress result = %+v, model calls = %d", result, modelScript.calls())
	}
	snapshot, err := fixture.messages.GetMessageProgress(t.Context(), fixture.conversation.ID, assistant.RunID, assistant.ID)
	if err != nil || !snapshot.Finalized {
		t.Fatalf("progress = %+v, err = %v", snapshot, err)
	}
	var texts []string
	for _, part := range snapshot.Parts {
		if part.Kind == storage.ProgressPartText {
			if !part.Sealed {
				t.Fatalf("segment text was not sealed: %+v", part)
			}
			texts = append(texts, part.Text)
		}
	}
	if len(texts) != 2 || texts[0] != "第一段。" || texts[1] != "第二段。" {
		t.Fatalf("segment boundary lost or merged text: %v", texts)
	}
}

func TestSingleRunSharesIterationLimitAcrossSegments(t *testing.T) {
	modelScript := &segmentScriptModel{script: func(int) (*schema.Message, error) {
		return schema.AssistantMessage("阶段答复", nil), nil
	}}
	fixture := newProgressTestFixture(t, modelScript)
	preset := &Preset{ID: "iteration-test", SystemPrompt: "ITERATION", Tools: []string{}, PermissionMode: tools.PermAuto}
	controller := &runSegmentController{MaxSegments: 5, ShouldContinue: func(context.Context, segmentDecisionInput) (bool, error) {
		return true, nil
	}}
	_, assistant, done, err := fixture.engine.RunWithPresetAndOptions(t.Context(), fixture.conversation.ID, "持续分段", "p::m", preset, RunOptions{segmentController: controller, maxIterations: 2})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusError || result.FailureCode != storage.RunFailureIterationLimit || !errors.Is(result.Err, adk.ErrExceedMaxIterations) {
		t.Fatalf("result = %+v", result)
	}
	if modelScript.calls() != 2 {
		t.Fatalf("model calls = %d, want shared limit 2", modelScript.calls())
	}
	runs, err := fixture.engine.runRepo.ListByConversation(t.Context(), fixture.conversation.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != assistant.RunID || runs[0].Status != storage.RunFailed {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
}

func TestRunIterationGuardIsolatesRetryMetadataPerGeneration(t *testing.T) {
	parent := provider.WithRetryMetadata(t.Context(), provider.NewRetryMetadata())
	guard := &runIterationGuard{max: 3}
	firstCtx, _, err := guard.BeforeModelRewriteState(parent, &adk.ChatModelAgentState{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	secondCtx, _, err := guard.BeforeModelRewriteState(parent, &adk.ChatModelAgentState{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	first := provider.RetryMetadataFromContext(firstCtx)
	second := provider.RetryMetadataFromContext(secondCtx)
	if first == nil || second == nil || first == second || first == provider.RetryMetadataFromContext(parent) || second == provider.RetryMetadataFromContext(parent) {
		t.Fatal("retry metadata leaked across logical generations")
	}
}

func TestRunIdentityRegistrySeparatesReusedUpstreamIDs(t *testing.T) {
	registry := newRunIdentityRegistry()
	calls := []schema.ToolCall{{ID: "same"}, {ID: "same"}, {ID: "unique"}}
	first := registry.registerCalls("segment-1", "output-1", calls)
	second := registry.registerCalls("segment-2", "output-1", calls)
	if first == nil || second == nil || first.BatchID == second.BatchID || len(first.Ordered) != 3 || len(second.Ordered) != 3 {
		t.Fatalf("identity batches = %+v / %+v", first, second)
	}
	if first.Ordered[0].Valid || first.Ordered[1].Valid || !first.Ordered[2].Valid {
		t.Fatalf("duplicate validation = %+v", first.Ordered)
	}
	if first.Ordered[0].ID == first.Ordered[1].ID || first.Ordered[0].ID == second.Ordered[0].ID {
		t.Fatal("reused upstream IDs collapsed internal identities")
	}
	if again := registry.registerCalls("segment-1", "output-1", calls); again != first {
		t.Fatal("identity registration is not idempotent")
	}
}

func TestTaskSegmentProgressTrackerUsesDurableChanges(t *testing.T) {
	tracker := &taskSegmentProgressTracker{}
	empty := taskSegmentFacts{}
	one := taskSegmentFacts{Items: map[string]string{"item-1": storage.WorkItemPending}}
	if !tracker.advanced(empty, one) {
		t.Fatal("first checklist creation was not progress")
	}
	two := taskSegmentFacts{Items: map[string]string{"item-1": storage.WorkItemPending, "item-2": storage.WorkItemPending}}
	if tracker.advanced(one, two) {
		t.Fatal("adding more pending items was counted as progress")
	}
	inProgress := taskSegmentFacts{Items: map[string]string{"item-1": storage.WorkItemInProgress, "item-2": storage.WorkItemPending}}
	if !tracker.advanced(two, inProgress) || tracker.advanced(inProgress, inProgress) {
		t.Fatal("item transition progress is incorrect")
	}
	accepted := taskSegmentFacts{Items: inProgress.Items, Operations: map[string]taskOperationSegmentFact{
		"op-1": {Status: storage.TaskOperationFailed, AcceptedFailure: true},
	}}
	if !tracker.advanced(inProgress, accepted) || tracker.advanced(accepted, accepted) {
		t.Fatal("accepted failure progress is incorrect")
	}
	if tracker.advanced(empty, one) {
		t.Fatal("delete and rebuild reset the first-checklist qualification")
	}
}

func TestToolLoopGuardPreservesCountAcrossStageAnswer(t *testing.T) {
	guard := &toolLoopGuard{}
	batch := func(id string) *adk.ChatModelAgentState {
		return &adk.ChatModelAgentState{Messages: []*schema.Message{
			autoTaskToolCall(id, "file_read", `{"path":"log"}`), schema.ToolMessage("same", id),
		}}
	}
	for i := 0; i < 2; i++ {
		if _, _, err := guard.BeforeModelRewriteState(t.Context(), batch(fmt.Sprint(i)), nil); err != nil {
			t.Fatal(err)
		}
		if _, _, err := guard.BeforeModelRewriteState(t.Context(), &adk.ChatModelAgentState{Messages: []*schema.Message{schema.AssistantMessage("阶段答复", nil)}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := guard.BeforeModelRewriteState(t.Context(), batch("third"), nil); err != nil {
		t.Fatalf("third repeat after stage answer: %v", err)
	}
	if _, _, err := guard.BeforeModelRewriteState(t.Context(), batch("fourth"), nil); !errors.Is(err, errNoProgress) {
		t.Fatalf("stage answer reset duplicate protection: %v", err)
	}
}

func TestDesktopSegmentDoesNotReplayCompletedToolBeforeFailedGeneration(t *testing.T) {
	modelScript := &segmentScriptModel{script: func(turn int) (*schema.Message, error) {
		if turn == 1 {
			return autoTaskToolCall("read-once", "file_read", `{"path":"existing.txt"}`), nil
		}
		return nil, errors.New("HTTP 503 Service Unavailable")
	}}
	fixture := newProgressTestFixture(t, modelScript)
	fixture.engine.retrySleep = func(context.Context, time.Duration) error {
		t.Fatal("segment with a completed tool must not be replayed")
		return nil
	}
	disableModelRetryBackoff(fixture.engine)
	preset := &Preset{ID: "no-replay", SystemPrompt: "NO_REPLAY", Tools: []string{"file_read"}, PermissionMode: tools.PermAuto}
	_, _, done, err := fixture.engine.RunWithPresetAndOptions(t.Context(), fixture.conversation.ID, "执行一次读取", "p::m", preset, RunOptions{
		origin: originDesktop, maxIterations: 5,
		segmentController: &runSegmentController{MaxSegments: 1, RetryFirstGeneration: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusError || result.FailureCode != storage.RunFailureProviderServer {
		t.Fatalf("result = %+v", result)
	}
	wantCalls := modelMaxRetries + 2
	if modelScript.calls() != wantCalls || fixture.invocations.Load() != 1 {
		t.Fatalf("model calls = %d, tool invocations = %d; want %d calls and one tool invocation", modelScript.calls(), fixture.invocations.Load(), wantCalls)
	}
}

func TestFailoverCursorResetsForNewSegment(t *testing.T) {
	engine := &Engine{modelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) {
		return &failoverTestModel{name: providerID + "::" + modelID}, nil
	}}
	config, reset := engine.buildFailoverConfigWithReset(FailoverSettings{Enabled: true, Chain: []string{"p1::m1", "p2::m2", "p3::m3"}}, "p1::m1", nil)
	if config == nil {
		t.Fatal("missing failover config")
	}
	context := &adk.FailoverContext[*schema.Message]{FailoverAttempt: 1, LastErr: errFakeModel429}
	first, _, err := config.GetFailoverModel(t.Context(), context)
	if err != nil || first.(*failoverTestModel).name != "p2::m2" {
		t.Fatalf("first failover = %+v, %v", first, err)
	}
	if _, _, err := config.GetFailoverModel(t.Context(), context); err != nil {
		t.Fatal(err)
	}
	if _, _, err := config.GetFailoverModel(t.Context(), context); err == nil {
		t.Fatal("expected exhausted cursor")
	}
	reset()
	again, _, err := config.GetFailoverModel(t.Context(), context)
	if err != nil || again.(*failoverTestModel).name != "p2::m2" {
		t.Fatalf("reset failover = %+v, %v", again, err)
	}
}
