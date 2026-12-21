package tools

import (
	"context"
	"errors"
	"testing"
	"time"

	"walle-agent/internal/storage"
)

type recordingProgressObserver struct {
	updates   []storage.ProgressCallUpdate
	bindErr   error
	updateErr error
	failState string
}

func (o *recordingProgressObserver) BindCall(string, string) (ProgressCallIdentity, error) {
	if o.bindErr != nil {
		return ProgressCallIdentity{}, o.bindErr
	}
	return ProgressCallIdentity{BatchID: "batch", CallID: "call"}, nil
}

func (o *recordingProgressObserver) UpdateCall(update storage.ProgressCallUpdate) error {
	o.updates = append(o.updates, update)
	if o.updateErr != nil && (o.failState == "" || o.failState == update.State) {
		return o.updateErr
	}
	return nil
}

func TestWithoutToolCallProgressSkipsParentDisplayIdentity(t *testing.T) {
	observer := &recordingProgressObserver{bindErr: errors.New("inner tool must not bind parent display")}
	rc := &RunContext{Progress: observer}
	ctx := WithRunContext(context.Background(), rc)
	ctx = WithoutToolCallProgress(ctx)
	_, progress, err := attachToolCallProgress(ctx, rc, Entry{Name: "file_read"})
	if err != nil || progress != nil || progressCallFrom(ctx) != nil || len(observer.updates) != 0 {
		t.Fatalf("inner tool borrowed parent progress: progress=%+v err=%v updates=%+v", progress, err, observer.updates)
	}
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

func TestToolCallProgressClassifiesPrestartFailureAndRejection(t *testing.T) {
	tests := []struct {
		name       string
		status     storage.TaskOperationStatus
		notStarted bool
		wantReason string
	}{
		{name: "prestart failure", status: storage.TaskOperationFailed, notStarted: true, wantReason: "not_started"},
		{name: "write rejection", status: storage.TaskOperationStatus("rejected"), wantReason: "rejected"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			observer := &recordingProgressObserver{}
			progress := &toolCallProgress{
				observer: observer,
				identity: ProgressCallIdentity{BatchID: "batch", CallID: "call"},
				start:    time.Now().Add(-time.Millisecond),
			}
			progress.recordReceipt(tt.status, "operation")
			progress.recordNotStarted(tt.notStarted)
			if err := progress.finish(context.Background(), EffectReported, nil); err != nil {
				t.Fatal(err)
			}
			if len(observer.updates) != 1 {
				t.Fatalf("updates = %+v", observer.updates)
			}
			update := observer.updates[0]
			if update.State != storage.ProgressCallNotExecuted || update.Reason != tt.wantReason || update.DurationMS != nil {
				t.Fatalf("update = %+v, want not executed with reason %s and no duration", update, tt.wantReason)
			}
		})
	}
}

func TestToolCallProgressKeepsBusinessFailureAsFailure(t *testing.T) {
	observer := &recordingProgressObserver{}
	progress := &toolCallProgress{
		observer: observer,
		identity: ProgressCallIdentity{BatchID: "batch", CallID: "call"},
		start:    time.Now().Add(-time.Millisecond),
	}
	progress.recordReceipt(storage.TaskOperationFailed, "operation")
	progress.recordNotStarted(false)
	if err := progress.finish(context.Background(), EffectReported, nil); err != nil {
		t.Fatal(err)
	}
	if len(observer.updates) != 1 {
		t.Fatalf("updates = %+v", observer.updates)
	}
	update := observer.updates[0]
	if update.State != storage.ProgressCallFailed || update.Reason != "failed" || update.DurationMS == nil || *update.DurationMS <= 0 {
		t.Fatalf("business failure update = %+v", update)
	}
}
