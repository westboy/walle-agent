package agent

import (
	"testing"
	"time"
)

func TestToolCallTrackerUnfinished(t *testing.T) {
	tracker := newToolCallTracker()
	base := time.Unix(1000, 0)
	tracker.started("call-a", "web_fetch", base)
	tracker.started("call-b", "file_read", base)
	tracker.finishedCall("call-a")

	calls := tracker.unfinished(base.Add(1500 * time.Millisecond))
	if len(calls) != 1 {
		t.Fatalf("unfinished count = %d, want 1", len(calls))
	}
	if calls[0].ID != "call-b" || calls[0].Name != "file_read" || calls[0].DurationMs != 1500 {
		t.Fatalf("unexpected call: %+v", calls[0])
	}

	tracker.finishedCall("call-b")
	if rest := tracker.unfinished(base.Add(2 * time.Second)); len(rest) != 0 {
		t.Fatalf("all finished should return empty, got %+v", rest)
	}
}
