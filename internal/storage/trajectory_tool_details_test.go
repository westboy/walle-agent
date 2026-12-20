package storage

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestToolDetailsReturnsLatestEventsForExactRunAndCalls(t *testing.T) {
	ctx := context.Background()
	repo := NewTrajectoryRepo(newTestDB(t))
	appendEvent := func(runID, kind string, seq int64, payload any) {
		t.Helper()
		var raw json.RawMessage
		switch value := payload.(type) {
		case json.RawMessage:
			raw = value
		default:
			b, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			raw = b
		}
		if err := repo.Append(ctx, &RunEvent{RunID: runID, Type: kind, Seq: seq, Payload: raw}); err != nil {
			t.Fatal(err)
		}
	}
	appendEvent("same-run", "tool_call", 1, map[string]any{"toolCallId": "one", "input": map[string]any{"original": true}})
	appendEvent("same-run", "tool_call", 2, map[string]any{"toolCallId": "one", "input": map[string]any{"updated": true}})
	appendEvent("same-run", "tool_result", 3, map[string]any{"toolCallId": "one", "output": strings.Repeat("测", 4200)})
	appendEvent("same-run", "tool_result", 4, map[string]any{"toolCallId": "outside-batch", "output": "unrelated"})
	appendEvent("different-run", "tool_result", 5, map[string]any{"toolCallId": "one", "output": "out of scope"})
	appendEvent("same-run", "thinking", 6, map[string]any{"toolCallId": "one", "output": "not a tool result"})
	appendEvent("same-run", "tool_call", 7, json.RawMessage(`{}`))

	records, err := repo.ListToolDetails(ctx, "same-run", []string{"one"})
	if err != nil || len(records) != 2 {
		t.Fatalf("scoped details = %+v, err = %v", records, err)
	}
	for _, record := range records {
		if record.CallID != "one" {
			t.Fatalf("unexpected call %q", record.CallID)
		}
		if record.Type == "tool_call" && record.Input != `{"updated":true}` {
			t.Fatalf("tool input = %q", record.Input)
		}
		if record.Type == "tool_result" && record.Output != strings.Repeat("测", 4096) {
			t.Fatalf("unexpected output length %d", len([]rune(record.Output)))
		}
	}
}

func TestToolDetailsSeparatesReusedUpstreamIDsByInternalIdentity(t *testing.T) {
	ctx := context.Background()
	repo := NewTrajectoryRepo(newTestDB(t))
	appendEvent := func(seq int64, kind string, payload map[string]any) {
		t.Helper()
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.Append(ctx, &RunEvent{RunID: "run", Type: kind, Seq: seq, Payload: raw}); err != nil {
			t.Fatal(err)
		}
	}
	appendEvent(1, "tool_result", map[string]any{"toolCallId": "same", "internalCallId": "internal-a", "output": "first"})
	appendEvent(2, "tool_result", map[string]any{"toolCallId": "same", "internalCallId": "internal-b", "output": "second"})
	records, err := repo.ListToolDetails(ctx, "run", []string{"internal-a", "internal-b"})
	if err != nil || len(records) != 2 {
		t.Fatalf("details = %+v, %v", records, err)
	}
	outputs := make(map[string]string)
	for _, record := range records {
		outputs[record.CallID] = record.Output
	}
	if outputs["internal-a"] != "first" || outputs["internal-b"] != "second" {
		t.Fatalf("internal identities collapsed: %v", outputs)
	}
}
