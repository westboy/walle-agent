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
		name           string
		unfinished     bool
		wantCode       string
		wantBatchNames bool
	}{
		{name: "tool batch", unfinished: true, wantCode: "run_error", wantBatchNames: true},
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
			// 分类链只暴露根因：未完成工具批次绝不洗成 tool_batch_failed / operation_evidence。
			if errors.Is(gotErr, errToolBatchFailed) {
				t.Fatalf("tool batch marker must not be exposed in classification chain: %v", gotErr)
			}
			if _, failureCode := classifyTaskFailure(gotCode, gotErr, false); failureCode != storage.RunFailureInternal {
				t.Fatalf("unfinished batch misclassified: %s", failureCode)
			}
			var batch interface {
				UnfinishedToolNames() []string
				UnfinishedToolCount() int
			}
			if tc.wantBatchNames {
				if !errors.As(gotErr, &batch) || batch.UnfinishedToolCount() != 1 || len(batch.UnfinishedToolNames()) != 1 || batch.UnfinishedToolNames()[0] != "shell_exec" {
					t.Fatalf("tool batch diagnostics = %v", gotErr)
				}
			} else if errors.As(gotErr, &batch) {
				t.Fatalf("unexpected tool batch diagnostics: %v", gotErr)
			}
		})
	}
}

func TestRunStreamFinishesToolResultAfterOutputIdentityDrift(t *testing.T) {
	var emitted []map[string]any
	stream := newRunStream(runStreamConfig{
		ctx:        context.Background(),
		emit:       func(_ events.EventType, payload any) { emitted = append(emitted, payload.(map[string]any)) },
		emitDelta:  func(string, schema.RoleType, string) error { return nil },
		appendPart: func(*storage.MessagePart) error { return nil },
		fail:       func(string, string, error) RunResult { return RunResult{Status: storage.StatusError} },
		cancelRun:  func() RunResult { return RunResult{Status: storage.StatusCancelled} },
	})
	stream.beginSegment("segment-1")
	stream.allowed = map[string]bool{"shell_exec": true}
	call := schema.ToolCall{ID: "call-timeout", Type: "function", Function: schema.FunctionCall{Name: "shell_exec", Arguments: `{}`}}
	stream.identities.registerCalls(stream.segmentID, "output-a", []schema.ToolCall{call})
	stream.upstreamOutput = "output-a"
	stream.announceTool(call.ID, call.Function.Name, call.Function.Arguments, time.Now())
	stream.upstreamOutput = "output-b"

	result := stream.consume(&staticAgentEventIterator{event: &adk.AgentEvent{Output: &adk.AgentOutput{
		MessageOutput: &adk.MessageVariant{Role: schema.Tool, Message: &schema.Message{
			Role: schema.Tool, ToolCallID: call.ID, Content: "命令执行超时",
		}},
	}}})
	if result.Status != storage.StatusDone {
		t.Fatalf("run result = %+v", result)
	}
	if len(emitted) != 2 || emitted[1]["status"] != "done" || emitted[1]["output"] != "命令执行超时" {
		t.Fatalf("tool events = %+v", emitted)
	}
	if unfinished := stream.tracker.unfinished(time.Now()); len(unfinished) != 0 {
		t.Fatalf("real tool result was reported unfinished: %+v", unfinished)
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
