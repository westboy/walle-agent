package events

import (
	"encoding/json"
	"testing"
)

// TestRunFileChangedPayloadContainsOnlyDisplaySummary 锁定事件只允许安全摘要字段。
func TestRunFileChangedPayloadContainsOnlyDisplaySummary(t *testing.T) {
	payload := RunFileChangedPayload{
		Path: "src/a.go", Source: "file_write", State: "modified", Added: 2, Removed: 1,
		Recorded: true, BatchID: "batch-1", CallID: "call-1",
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"path", "source", "state", "added", "removed", "recorded", "batchId", "callId"} {
		if _, ok := fields[key]; !ok {
			t.Fatalf("missing field %q in %s", key, data)
		}
	}
	if len(fields) != 8 {
		t.Fatalf("unexpected event fields: %s", data)
	}
}
