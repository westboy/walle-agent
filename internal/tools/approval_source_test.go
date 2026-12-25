package tools

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
)

func TestApprovalRejectsIncompleteSource(t *testing.T) {
	manager := NewApprovalManager(eventbus.New(8))
	for _, source := range []ApprovalSource{
		{ConversationID: "conv", ToolIdentity: "tool"},
		{RunID: "run", ToolIdentity: "tool"},
		{ConversationID: "conv", RunID: "run"},
	} {
		if _, err := manager.RequestWithSource(context.Background(), source, "tool", json.RawMessage(`{}`), RiskHigh); err == nil {
			t.Fatalf("incomplete source should be rejected: %+v", source)
		}
	}
}

func TestApprovalSourceAndRunCancellationIsolation(t *testing.T) {
	bus := eventbus.New(32)
	manager := NewApprovalManager(bus)
	eventCh, unsub := bus.Subscribe("chat:event")
	defer unsub()

	type result struct {
		decision ApprovalDecision
		err      error
	}
	resultA := make(chan result, 1)
	resultB := make(chan result, 1)
	sourceA := ApprovalSource{ProjectID: "project-a", ConversationID: "conv-a", RunID: "run-a", MessageID: "msg-a", Workspace: "/workspace/a", WorkspaceMode: "bound", ToolIdentity: "plugin:a", ToolVersion: "1", ToolRevision: 7}
	sourceB := ApprovalSource{ProjectID: "project-b", ConversationID: "conv-b", RunID: "run-b", MessageID: "msg-b", Workspace: "/workspace/b", WorkspaceMode: "bound", ToolIdentity: "plugin:b", ToolVersion: "2", ToolRevision: 9}
	go func() {
		decision, err := manager.RequestWithSource(context.Background(), sourceA, "danger_a", json.RawMessage(`{}`), RiskHigh)
		resultA <- result{decision: decision, err: err}
	}()
	go func() {
		decision, err := manager.RequestWithSource(context.Background(), sourceB, "danger_b", json.RawMessage(`{}`), RiskHigh)
		resultB <- result{decision: decision, err: err}
	}()

	requests := make(map[string]ApprovalRequest)
	deadline := time.After(2 * time.Second)
	for len(requests) < 2 {
		select {
		case value := <-eventCh:
			event := value.(events.StreamEvent)
			if event.Type != events.EventInterrupt {
				continue
			}
			request := event.Payload.(ApprovalRequest)
			requests[request.RunID] = request
		case <-deadline:
			t.Fatal("missing approval interrupt")
		}
	}
	if got := requests["run-a"]; got.ProjectID != sourceA.ProjectID || got.ConversationID != sourceA.ConversationID || got.Workspace != sourceA.Workspace || got.ToolIdentity != sourceA.ToolIdentity || got.ToolVersion != sourceA.ToolVersion || got.ToolRevision != sourceA.ToolRevision {
		t.Fatalf("approval source A = %+v", got)
	}
	if got := requests["run-b"]; got.ConversationID != sourceB.ConversationID || got.Workspace != sourceB.Workspace || got.ToolIdentity != sourceB.ToolIdentity {
		t.Fatalf("approval source B = %+v", got)
	}

	manager.DenyAllForRun("run-a")
	select {
	case got := <-resultA:
		if got.err != nil || got.decision.Allow {
			t.Fatalf("run A cancellation = %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("run A approval was not cancelled")
	}
	select {
	case got := <-resultB:
		t.Fatalf("run B must remain pending, got %+v", got)
	default:
	}
	if err := manager.Resolve(requests["run-b"].ToolCallID, ApprovalDecision{Allow: true}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-resultB:
		if got.err != nil || !got.decision.Allow {
			t.Fatalf("run B resolution = %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("run B approval did not resolve")
	}
}

func TestRememberedApprovalIsBoundToWorkspaceAndToolIdentity(t *testing.T) {
	bus := eventbus.New(32)
	manager := NewApprovalManager(bus)
	eventCh, unsub := bus.Subscribe("chat:event")
	defer unsub()
	source := ApprovalSource{ConversationID: "conv", RunID: "run-1", Workspace: "/workspace/a", WorkspaceMode: "bound", ToolIdentity: "plugin:a", ToolVersion: "1", ToolRevision: 1}
	resultCh := make(chan ApprovalDecision, 1)
	go func() {
		decision, _ := manager.RequestWithSource(context.Background(), source, "danger", json.RawMessage(`{}`), RiskHigh)
		resultCh <- decision
	}()
	select {
	case value := <-eventCh:
		request := value.(events.StreamEvent).Payload.(ApprovalRequest)
		if err := manager.Resolve(request.ToolCallID, ApprovalDecision{Allow: true, Remember: true}); err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing initial approval")
	}
	if decision := <-resultCh; !decision.Allow {
		t.Fatal("initial approval denied")
	}

	go func() {
		decision, _ := manager.RequestWithSource(context.Background(), source, "danger", json.RawMessage(`{}`), RiskHigh)
		resultCh <- decision
	}()
	select {
	case decision := <-resultCh:
		if !decision.Allow {
			t.Fatal("same source should use remembered approval")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("remembered approval did not resolve")
	}

	changed := source
	changed.Workspace = "/workspace/b"
	go func() {
		decision, _ := manager.RequestWithSource(context.Background(), changed, "danger", json.RawMessage(`{}`), RiskHigh)
		resultCh <- decision
	}()
	select {
	case value := <-eventCh:
		request := value.(events.StreamEvent).Payload.(ApprovalRequest)
		if request.Workspace != changed.Workspace {
			t.Fatalf("changed workspace approval = %+v", request)
		}
		if err := manager.Resolve(request.ToolCallID, ApprovalDecision{Allow: false}); err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("changed workspace must request a new approval")
	}
	if decision := <-resultCh; decision.Allow {
		t.Fatal("changed workspace must not inherit remembered approval")
	}
}

func TestDeclinedApprovalCannotBecomeRememberedGrant(t *testing.T) {
	bus := eventbus.New(8)
	manager := NewApprovalManager(bus)
	eventCh, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	type result struct {
		decision ApprovalDecision
		err      error
	}
	for _, runID := range []string{"run-1", "run-2"} {
		source := ApprovalSource{ConversationID: "conv", RunID: runID, Workspace: "/workspace", ToolIdentity: "file_write"}
		resultCh := make(chan result, 1)
		go func() {
			decision, err := manager.RequestWithSource(ctx, source, "file_write", json.RawMessage(`{}`), RiskHigh)
			resultCh <- result{decision: decision, err: err}
		}()
		select {
		case value := <-eventCh:
			event := value.(events.StreamEvent)
			if event.Type != events.EventInterrupt || event.RunID != runID {
				t.Fatalf("unexpected approval event: %+v", event)
			}
			request := event.Payload.(ApprovalRequest)
			if err := manager.Resolve(request.ToolCallID, ApprovalDecision{Remember: true}); err != nil {
				t.Fatal(err)
			}
		case got := <-resultCh:
			t.Fatalf("approval for %s resolved without asking: %+v", runID, got)
		case <-ctx.Done():
			t.Fatalf("approval for %s was not requested: %v", runID, ctx.Err())
		}
		if got := <-resultCh; got.err != nil || got.decision.Allow {
			t.Fatalf("approval for %s was not denied: %+v", runID, got)
		}
	}
}

func TestApprovalWaitProjectionSpansConcurrentRequests(t *testing.T) {
	bus := eventbus.New(8)
	manager := NewApprovalManager(bus)
	eventCh, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	transitions := make(chan bool, 4)
	rc := &RunContext{
		ConversationID: "conversation", RunID: "run",
		ApprovalWaiting: NewApprovalWaitState(context.Background(), func(_ context.Context, waiting bool) error {
			transitions <- waiting
			return nil
		}),
	}
	ctx, cancel := context.WithTimeout(WithRunContext(context.Background(), rc), 3*time.Second)
	defer cancel()
	cancelled, cancelFirst := context.WithCancel(ctx)
	defer cancelFirst()
	first, second := make(chan error, 1), make(chan error, 1)
	request := func(requestCtx context.Context, tool string, result chan<- error) {
		_, err := manager.Request(requestCtx, rc.ConversationID, rc.RunID, "message", tool, json.RawMessage(`{}`), RiskHigh)
		result <- err
	}
	go request(cancelled, "first", first)
	go request(ctx, "second", second)
	pending := make(map[string]string)
	for len(pending) < 2 {
		select {
		case value := <-eventCh:
			request := value.(events.StreamEvent).Payload.(ApprovalRequest)
			pending[request.ToolName] = request.ToolCallID
		case <-ctx.Done():
			t.Fatal("missing one of the two pending requests")
		}
	}
	select {
	case transition := <-transitions:
		if !transition {
			t.Fatal("first waiter did not persist a waiting state")
		}
	case <-ctx.Done():
		t.Fatal("first waiter did not publish a task transition")
	}
	cancelFirst()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("first approval did not cancel: %v", err)
	}
	select {
	case value := <-transitions:
		t.Fatalf("first resolution cleared the second wait: %v", value)
	default:
	}
	if err := manager.Resolve(pending["second"], ApprovalDecision{Allow: true}); err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	select {
	case value := <-transitions:
		if value {
			t.Fatal("last waiter did not restore running state")
		}
	default:
		t.Fatal("last resolution did not update the task")
	}
	if err := manager.Resolve(pending["second"], ApprovalDecision{Allow: true}); err == nil {
		t.Fatal("second resolution of the same request was accepted")
	}
}

func TestApprovalWaitPersistenceFailureDegradesAndStillApproves(t *testing.T) {
	bus := eventbus.New(8)
	manager := NewApprovalManager(bus)
	eventCh, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	waitingCalls := 0
	ctx := WithRunContext(context.Background(), &RunContext{
		ConversationID: "conversation", RunID: "run",
		ApprovalWaiting: NewApprovalWaitState(context.Background(), func(context.Context, bool) error {
			waitingCalls++
			return errors.New("database unavailable")
		}),
	})
	type requestResult struct {
		decision ApprovalDecision
		err      error
	}
	resultCh := make(chan requestResult, 1)
	go func() {
		decision, err := manager.Request(ctx, "conversation", "run", "message", "file_write", json.RawMessage(`{}`), RiskHigh)
		resultCh <- requestResult{decision: decision, err: err}
	}()
	// 展示态 SetApprovalWaiting 失败只降级（§5.7）：审批弹窗照常发出并注册，用户仍可批准。
	var toolCallID string
	select {
	case value := <-eventCh:
		event, ok := value.(events.StreamEvent)
		if !ok || event.Type != events.EventInterrupt {
			t.Fatalf("expected approval interrupt event, got %+v", value)
		}
		toolCallID = event.Payload.(ApprovalRequest).ToolCallID
	case <-time.After(2 * time.Second):
		t.Fatal("approval interrupt was not emitted after display wait failure")
	}
	if err := manager.Resolve(toolCallID, ApprovalDecision{Allow: true}); err != nil {
		t.Fatalf("resolve degraded approval: %v", err)
	}
	select {
	case result := <-resultCh:
		if result.err != nil || !result.decision.Allow {
			t.Fatalf("degraded approval result = %+v, %v", result.decision, result.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("degraded approval did not return after user decision")
	}
	if len(manager.pending) != 0 || waitingCalls != 2 {
		t.Fatalf("pending = %d, waiting calls = %d", len(manager.pending), waitingCalls)
	}
}
