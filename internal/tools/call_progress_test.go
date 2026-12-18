package tools

import (
	"context"
	"errors"
	"testing"

	"walle-agent/internal/storage"
)

type recordingProgressObserver struct {
	updates []storage.ProgressCallUpdate
}

func (o *recordingProgressObserver) BindCall(string, string) (ProgressCallIdentity, error) {
	return ProgressCallIdentity{BatchID: "batch", CallID: "call"}, nil
}

func (o *recordingProgressObserver) UpdateCall(update storage.ProgressCallUpdate) error {
	o.updates = append(o.updates, update)
	return nil
}

func TestToolCallProgressEvidenceFailureIsRunFailure(t *testing.T) {
	for _, cause := range []error{ErrOperationEvidence, ErrConversationProgress} {
		observer := &recordingProgressObserver{}
		progress := &toolCallProgress{observer: observer, identity: ProgressCallIdentity{BatchID: "batch", CallID: "call"}}
		if err := progress.finish(context.Background(), EffectReported, cause); err != nil {
			t.Fatal(err)
		}
		if len(observer.updates) != 1 {
			t.Fatalf("updates = %+v", observer.updates)
		}
		update := observer.updates[0]
		if update.State != storage.ProgressCallNotExecuted || update.Reason != storage.ProgressReasonRunFailed {
			t.Fatalf("evidence failure update = %+v", update)
		}
	}
}

func TestToolCallProgressKeepsRealUnavailabilityDistinct(t *testing.T) {
	observer := &recordingProgressObserver{}
	progress := &toolCallProgress{observer: observer, identity: ProgressCallIdentity{BatchID: "batch", CallID: "call"}}
	progress.block(storage.ProgressReasonUnavailable)
	if err := progress.finish(context.Background(), EffectReported, errors.New("blocked")); err != nil {
		t.Fatal(err)
	}
	if len(observer.updates) != 1 || observer.updates[0].Reason != storage.ProgressReasonUnavailable {
		t.Fatalf("real unavailability was rewritten: %+v", observer.updates)
	}
}
