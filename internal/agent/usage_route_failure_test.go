package agent

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// TestEngineClassifiesUsageRouteWithoutMisleadingModelOutage 端到端验证路由拒绝经传输层与 Eino 包装后：
// Run 终态 failure_code/notice、ErrorPayload、日志 code/cause_kind 一致且不伪装成「本轮执行遇到未预期的错误」的内部兜底，也不触发模型重试。
func TestEngineClassifiesUsageRouteWithoutMisleadingModelOutage(t *testing.T) {
	var calls atomic.Int32
	h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: func(_ context.Context, _ int) (*schema.Message, error) {
				calls.Add(1)
				// 与 usageTransport.check / registry.validate 一致：errors.Join(ErrUsageRoute, ...) 再被 http.Client 包成 *url.Error。
				return nil, &url.Error{Op: "Post", URL: "http://127.0.0.1/v1/chat/completions",
					Err: errors.Join(provider.ErrUsageRoute, errors.New("usage attempt not sent"))}
			}}, nil
		}
	})
	workspace := t.TempDir()
	if _, err := h.db.SQL.Exec(`UPDATE conversations SET workspace_mode = ?, workspace_path = ? WHERE id = ?`, storage.WorkspaceBound, workspace, h.conversation.ID); err != nil {
		t.Fatal(err)
	}
	h.conversation.WorkspaceMode, h.conversation.WorkspacePath = storage.WorkspaceBound, workspace
	core, logs := observer.New(zap.DebugLevel)
	h.engine.logger = zap.New(core)
	changes, unsubscribe := h.bus.Subscribe("chat:event")
	defer unsubscribe()

	_, assistant, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "触发模型路由拒绝", "p::m", h.preset, RunOptions{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusError || result.FailureCode != storage.RunFailureModelRouteChanged || result.StopReason != storage.RunStopTemporaryFailure {
		t.Fatalf("result status/code/stop = %s/%s/%s", result.Status, result.FailureCode, result.StopReason)
	}
	if !errors.Is(result.Err, provider.ErrUsageRoute) {
		t.Fatalf("result.Err lost ErrUsageRoute sentinel: %v", result.Err)
	}
	publicErr := result.PublicError()
	if publicErr == nil || publicErr.Error() != provider.UsageRouteChangedNotice || strings.Contains(publicErr.Error(), "模型服务暂时无法完成") {
		t.Fatalf("public error = %v, want %q", publicErr, provider.UsageRouteChangedNotice)
	}
	if calls.Load() != 1 {
		t.Fatalf("route rejection must not be retried by model retry/failover: calls = %d", calls.Load())
	}

	runs, err := h.runRepo.ListByConversation(t.Context(), h.conversation.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != assistant.RunID {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	run := runs[0]
	if run.FailureCode != string(storage.RunFailureModelRouteChanged) || run.FailureReason != provider.UsageRouteChangedNotice || run.StopReason != storage.RunStopTemporaryFailure {
		t.Fatalf("persisted run = %+v", run)
	}

	var errorPayload *events.ErrorPayload
	deadline := time.After(2 * time.Second)
	for errorPayload == nil {
		select {
		case value := <-changes:
			event, ok := value.(events.StreamEvent)
			if !ok || event.Type != events.EventError || event.RunID != assistant.RunID {
				continue
			}
			payload, ok := event.Payload.(events.ErrorPayload)
			if !ok {
				t.Fatalf("unexpected error payload type %T", event.Payload)
			}
			errorPayload = &payload
		case <-deadline:
			t.Fatal("missing usage route error event")
		}
	}
	if errorPayload.Code != string(storage.RunFailureModelRouteChanged) || errorPayload.FailureCode != string(storage.RunFailureModelRouteChanged) ||
		errorPayload.Message != provider.UsageRouteChangedNotice || errorPayload.Retryable {
		t.Fatalf("error payload = %+v", errorPayload)
	}

	foundLog := false
	for _, entry := range logs.FilterMessage("run.failed").All() {
		fields := entry.ContextMap()
		if fields["code"] == string(storage.RunFailureModelRouteChanged) &&
			fields["failure_code"] == string(storage.RunFailureModelRouteChanged) &&
			fields["cause_kind"] == "model_route_changed" &&
			fields["root_cause_kind"] == "model_route_changed" {
			foundLog = true
		}
	}
	if !foundLog {
		t.Fatalf("run.failed log fields inconsistent with model_route_changed: %+v", logs.FilterMessage("run.failed").All())
	}
}
