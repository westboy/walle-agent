package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"
)

type singleErrorEventIterator struct {
	event *adk.AgentEvent
	done  bool
}

func (i *singleErrorEventIterator) Next() (*adk.AgentEvent, bool) {
	if i.done {
		return nil, false
	}
	i.done = true
	return i.event, true
}

func TestRunStreamClassifiesFailureWithUnfinishedToolBatch(t *testing.T) {
	for _, tc := range []struct {
		name       string
		unfinished bool
		wantCode   string
		wantBatch  bool
	}{
		{name: "tool batch", unfinished: true, wantCode: "tool_batch_error", wantBatch: true},
		{name: "model event", wantCode: "run_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cause := errors.New("private compose cause")
			var gotCode string
			var gotErr error
			stream := newRunStream(runStreamConfig{
				ctx:        context.Background(),
				emit:       func(events.EventType, any) {},
				emitDelta:  func(string, schema.RoleType, string) error { return nil },
				appendPart: func(*storage.MessagePart) error { return nil },
				fail: func(code, _ string, err error) RunResult {
					gotCode, gotErr = code, err
					return RunResult{Status: storage.StatusError, Err: err}
				},
				cancelRun: func() RunResult { return RunResult{Status: storage.StatusCancelled} },
			})
			if tc.unfinished {
				stream.tracker.started("call-1", "shell_exec", time.Now())
			}
			result := stream.consume(&singleErrorEventIterator{event: &adk.AgentEvent{Err: cause}})
			if result.Status != storage.StatusError || gotCode != tc.wantCode || !errors.Is(gotErr, cause) {
				t.Fatalf("result=%+v code=%q err=%v", result, gotCode, gotErr)
			}
			if errors.Is(gotErr, errToolBatchFailed) != tc.wantBatch {
				t.Fatalf("tool batch marker = %v, want %v", errors.Is(gotErr, errToolBatchFailed), tc.wantBatch)
			}
			var batch interface {
				UnfinishedToolNames() []string
				UnfinishedToolCount() int
			}
			if tc.wantBatch {
				if !errors.As(gotErr, &batch) || batch.UnfinishedToolCount() != 1 || len(batch.UnfinishedToolNames()) != 1 || batch.UnfinishedToolNames()[0] != "shell_exec" {
					t.Fatalf("tool batch diagnostics = %v", gotErr)
				}
			}
		})
	}
}

func TestRunStreamAttemptDoesNotFinalize(t *testing.T) {
	cause := errors.New("attempt failure")
	failCalls, cancelCalls := 0, 0
	stream := newRunStream(runStreamConfig{
		ctx:        context.Background(),
		emit:       func(events.EventType, any) {},
		emitDelta:  func(string, schema.RoleType, string) error { return nil },
		appendPart: func(*storage.MessagePart) error { return nil },
		fail: func(string, string, error) RunResult {
			failCalls++
			return RunResult{Status: storage.StatusError}
		},
		cancelRun: func() RunResult {
			cancelCalls++
			return RunResult{Status: storage.StatusCancelled}
		},
	})
	attempt := stream.consumeAttempt(&singleErrorEventIterator{event: &adk.AgentEvent{Err: cause}})
	if attempt.Status != storage.StatusError || !errors.Is(attempt.Err, cause) || failCalls != 0 || cancelCalls != 0 {
		t.Fatalf("attempt=%+v fail=%d cancel=%d", attempt, failCalls, cancelCalls)
	}
}
