package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// 首轮请求一批工具，下一轮记录 ADK 实际交给模型的工具回执。
type mixedBatchModel struct {
	calls   []schema.ToolCall
	turns   int
	results map[string]string
}

func (m *mixedBatchModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *mixedBatchModel) Generate(_ context.Context, in []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.turns++
	if m.turns == 1 {
		return schema.AssistantMessage("", m.calls), nil
	}
	m.results = make(map[string]string)
	for _, msg := range in {
		if msg.Role == schema.Tool {
			m.results[msg.ToolCallID] = msg.Content
		}
	}
	return schema.AssistantMessage("已处理工具回执", nil), nil
}

func (m *mixedBatchModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func mixedCall(id, name, args string) schema.ToolCall {
	return schema.ToolCall{ID: id, Type: "function", Function: schema.FunctionCall{Name: name, Arguments: args}}
}

func TestUnknownToolKeepsOtherReadsAndReturnsSafeFeedback(t *testing.T) {
	m := &mixedBatchModel{}
	for i := range 4 {
		m.calls = append(m.calls, mixedCall(fmt.Sprintf("read-%d", i), "file_read", `{"path":"existing.txt"}`))
	}
	m.calls = append(m.calls, mixedCall("missing", "private-tool-name", `{"input":"private-argument"}`))
	f := newProgressTestFixture(t, m)
	core, logs := observer.New(zap.WarnLevel)
	f.engine.logger = zap.New(core)
	ch, unsub := f.bus.Subscribe("chat:event")
	defer unsub()
	_, reply, done, err := f.engine.Run(t.Context(), f.conversation.ID, "检查工具调用", "p::m", "standard")
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Err != nil || result.Status != storage.StatusDone || result.StopReason != "" || m.turns != 2 || f.invocations.Load() != 4 {
		t.Fatalf("status=%s err=%v stop=%s turns=%d reads=%d", result.Status, result.Err, result.StopReason, m.turns, f.invocations.Load())
	}
	if len(m.results) != 5 || !strings.Contains(m.results["missing"], "未执行") || strings.Contains(m.results["missing"], "private-") {
		t.Fatal("missing or unsafe unknown tool feedback")
	}
	progress, err := f.messages.GetMessageProgress(t.Context(), f.conversation.ID, reply.RunID, reply.ID)
	if err != nil || !progress.Finalized || len(progress.Parts) < 1 || len(progress.Parts[0].Calls) != 5 {
		t.Fatalf("progress: %+v %v", progress, err)
	}
	for _, call := range progress.Parts[0].Calls[:4] {
		if !call.Started || call.State != storage.ProgressCallSucceeded {
			t.Fatal(call)
		}
	}
	missing := progress.Parts[0].Calls[4]
	if missing.Started || missing.Name != "unknown_tool" || missing.State != storage.ProgressCallNotExecuted || missing.Reason != storage.ProgressReasonInvalidRequest || missing.OperationID != "" {
		t.Fatal(missing)
	}
	warnings := logs.FilterMessage("tool.unknown").All()
	if len(warnings) != 1 || warnings[0].Level != zap.WarnLevel || strings.Contains(fmt.Sprint(logs.All()), "private-") {
		t.Fatal("expected one safe warning", logs.Len())
	}
	fields := warnings[0].ContextMap()
	if fields["run_id"] != reply.RunID || fields["batch_size"] != int64(5) || fields["tool_index"] != int64(5) || fields["action"] != "return_to_model" {
		t.Fatal(fields)
	}
	var announced, reported int
	for len(ch) > 0 {
		ev := (<-ch).(events.StreamEvent)
		if ev.Type != events.EventToolCall && ev.Type != events.EventToolResult {
			continue
		}
		p := ev.Payload.(map[string]any)
		if p["toolCallId"] != "missing" {
			continue
		}
		raw, _ := json.Marshal(p)
		if strings.Contains(string(raw), "private-") || p["name"] != "unknown_tool" {
			t.Fatal("unsafe event", ev.Type)
		}
		if ev.Type == events.EventToolCall {
			announced++
		} else {
			reported++
			if p["status"] != "error" || !strings.Contains(fmt.Sprint(p["error"]), "未执行") {
				t.Fatal(p)
			}
		}
	}
	if announced != 1 || reported != 1 {
		t.Fatalf("call=%d result=%d", announced, reported)
	}
}

func TestMixedUnknownToolDoesNotBypassWriteApproval(t *testing.T) {
	for _, decision := range []string{"allow", "deny", "cancel"} {
		t.Run(decision, func(t *testing.T) {
			m := &mixedBatchModel{calls: []schema.ToolCall{
				mixedCall("unknown", "not_registered", `{}`),
				mixedCall("write", "file_write", `{"path":"target.txt","content":"confirmed"}`),
			}}
			f := newProgressTestFixture(t, m)
			ch, unsub := f.bus.Subscribe("chat:event")
			defer unsub()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			_, reply, done, err := f.engine.Run(ctx, f.conversation.ID, "写入文件", "p::m", "standard")
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(f.workspace, "target.txt")
			var approvals int
			for {
				select {
				case value := <-ch:
					ev := value.(events.StreamEvent)
					if ev.Type != events.EventInterrupt {
						continue
					}
					request := ev.Payload.(tools.ApprovalRequest)
					approvals++
					if request.ToolName != "file_write" || request.RunID != reply.RunID || request.ProgressCallID == "" || approvals != 1 {
						t.Fatal("unexpected approval", request.ToolCallID)
					}
					if _, err := os.Stat(path); !os.IsNotExist(err) {
						t.Fatal("write before approval")
					}
					if decision == "cancel" {
						f.engine.Cancel(reply.RunID)
					} else if err := f.engine.Approval().Resolve(request.ToolCallID, tools.ApprovalDecision{Allow: decision == "allow"}); err != nil {
						t.Fatal(err)
					}
				case result := <-done:
					want := storage.StatusDone
					if decision == "cancel" {
						want = storage.StatusCancelled
					}
					if approvals != 1 || result.Status != want {
						t.Fatalf("approvals=%d status=%s err=%v", approvals, result.Status, result.Err)
					}
					if decision == "cancel" && m.turns != 1 {
						t.Fatal("cancelled batch started another model turn")
					}
					body, err := os.ReadFile(path)
					if decision == "allow" {
						if err != nil || string(body) != "confirmed" || f.invocations.Load() != 1 {
							t.Fatal("expected one approved write", err)
						}
					} else if !os.IsNotExist(err) || f.invocations.Load() != 0 {
						t.Fatal("unapproved write")
					}
					return
				case <-ctx.Done():
					t.Fatal("timed out")
				}
			}
		})
	}
}

func TestUnknownToolDoesNotFallBackToRegisteredButExcludedTool(t *testing.T) {
	for _, ordered := range []bool{true, false} {
		t.Run(fmt.Sprintf("ordered=%t", ordered), func(t *testing.T) {
			m := &mixedBatchModel{calls: []schema.ToolCall{
				mixedCall("excluded", "file_write", `{"path":"excluded.txt","content":"unsafe"}`),
				mixedCall("read", "file_read", `{"path":"existing.txt"}`),
			}}
			f := newProgressTestFixture(t, m)
			f.engine.conversationProgress = ordered
			preset := &Preset{ID: "read-only", Tools: []string{"file_read"}, PermissionMode: tools.PermAuto, MaxIterations: 3}
			_, reply, done, err := f.engine.RunWithPresetAndOptions(t.Context(), f.conversation.ID, "只读", "p::m", preset, RunOptions{})
			if err != nil {
				t.Fatal(err)
			}
			result := waitAutoTaskResult(t, done)
			if result.Err != nil || result.StopReason != storage.RunStopCapabilityUnavailable || f.invocations.Load() != 1 || m.results["excluded"] != capabilityUnavailableNotice || !strings.Contains(m.results["read"], "raw tool result sentinel") {
				t.Fatalf("result=%+v invocations=%d", result, f.invocations.Load())
			}
			if _, err := os.Stat(filepath.Join(f.workspace, "excluded.txt")); !os.IsNotExist(err) {
				t.Fatal("excluded tool was invoked")
			}
			if ordered {
				progress, err := f.messages.GetMessageProgress(t.Context(), f.conversation.ID, reply.RunID, reply.ID)
				if err != nil || len(progress.Parts) == 0 {
					t.Fatalf("progress=%+v err=%v", progress, err)
				}
				var found bool
				for _, part := range progress.Parts {
					for _, call := range part.Calls {
						if call.UpstreamID == "excluded" {
							found = true
							if call.State != storage.ProgressCallNotExecuted || call.Reason != storage.ProgressReasonUnavailable || call.Started {
								t.Fatalf("excluded call = %+v", call)
							}
						}
					}
				}
				if !found {
					t.Fatal("excluded call missing from progress")
				}
			}
		})
	}
}

func TestUnknownToolDoesNotAuthorizeDuplicateCallID(t *testing.T) {
	m := &mixedBatchModel{calls: []schema.ToolCall{
		mixedCall("reused", "not_registered", `{}`),
		mixedCall("reused", "file_write", `{"path":"duplicate.txt","content":"unsafe"}`),
	}}
	f := newProgressTestFixture(t, m)
	preset := &Preset{ID: "duplicate", Tools: []string{"file_write"}, PermissionMode: tools.PermAuto, MaxIterations: 3}
	_, reply, done, err := f.engine.RunWithPresetAndOptions(t.Context(), f.conversation.ID, "重复调用", "p::m", preset, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_ = waitAutoTaskResult(t, done)
	if f.invocations.Load() != 0 {
		t.Fatal("ambiguous call ID was dispatched")
	}
	progress, err := f.messages.GetMessageProgress(t.Context(), f.conversation.ID, reply.RunID, reply.ID)
	if err != nil || !progress.Finalized || len(progress.Parts) == 0 || len(progress.Parts[0].Calls) != 2 {
		t.Fatalf("invalid progress %v %v", progress, err)
	}
	for _, call := range progress.Parts[0].Calls {
		if call.State != storage.ProgressCallNotExecuted || call.Started || call.OperationID != "" {
			t.Fatal(call)
		}
	}
}

func TestUnknownToolRespectsIterationLimit(t *testing.T) {
	m := &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
		return schema.AssistantMessage("", []schema.ToolCall{mixedCall(fmt.Sprint(turn), "not_registered", `{}`)}), nil
	}}
	f := newProgressTestFixture(t, m)
	preset := &Preset{ID: "bounded", Tools: []string{"file_read"}, PermissionMode: tools.PermBalanced, MaxIterations: 2}
	_, _, done, err := f.engine.RunWithPresetAndOptions(t.Context(), f.conversation.ID, "重复未知调用", "p::m", preset, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.StopReason != storage.RunStopIterationLimit || m.turn != preset.MaxIterations || f.invocations.Load() != 0 {
		t.Fatalf("stop=%s turns=%d calls=%d", result.StopReason, m.turn, f.invocations.Load())
	}
}

func TestUnknownToolCancellationAndRestrictedLogging(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	e := NewEngine(EngineDeps{Logger: zap.New(core)})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	regular := e.newRunLog("r", "c", "m", "chat", RunOptions{}, time.Now())
	if reply, err := regular.unknownToolHandler(nil)(ctx, "missing", "{}"); !errors.Is(err, context.Canceled) || reply != "" {
		t.Fatal("cancelled run returned model feedback")
	}
	restricted := e.newRunLog("r", "c", "m", "chat", RunOptions{fullAccess: &fullAccessExecution{}}, time.Now())
	reply, err := restricted.unknownToolHandler(nil)(t.Context(), "missing", "{}")
	if err != nil || reply != unknownToolNotice || logs.Len() != 0 {
		t.Fatal("restricted run must give a fixed notice without component logs")
	}
}
