package tools

import (
	"context"
	"encoding/json"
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
