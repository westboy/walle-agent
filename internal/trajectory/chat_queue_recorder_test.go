package trajectory

import (
	"testing"

	"walle-agent/internal/events"
)

func TestChatQueueEventExcludedFromDiagnostics(t *testing.T) {
	if shouldRecordDiagnosticEvent(events.EventChatQueueChanged) {
		t.Fatal("chat_queue_changed is a business refresh notification and must not enter diagnostic trajectory")
	}
}
