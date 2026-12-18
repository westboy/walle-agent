package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workitem"

	"github.com/cloudwego/eino/components/model"
)

func TestEnginePersistsProviderFailureCodeAndRecoveryProjection(t *testing.T) {
	tests := []struct {
		name      string
		message   string
		code      storage.RunFailureCode
		kind      workitem.RecoveryKind
		retryable bool
	}{
		{name: "unauthorized", message: "HTTP 401 Unauthorized", code: storage.RunFailureProviderAuth, kind: workitem.RecoveryFixConfiguration},
		{name: "quota", message: "HTTP 402 Insufficient Balance", code: storage.RunFailureProviderQuota, kind: workitem.RecoveryFixConfiguration},
		{name: "rate limit", message: "HTTP 429 Too Many Requests", code: storage.RunFailureProviderRateLimit, kind: workitem.RecoveryRetryLater, retryable: true},
		{name: "server", message: "HTTP 503 Service Unavailable", code: storage.RunFailureProviderServer, kind: workitem.RecoveryRetryLater, retryable: true},
		{name: "missing model", message: "HTTP 404 model not found", code: storage.RunFailureModelNotFound, kind: workitem.RecoveryFixConfiguration},
		{name: "unprocessable entity", message: "HTTP 422 Unprocessable Entity", code: storage.RunFailureInvalidRequest, kind: workitem.RecoveryFixConfiguration},
		{name: "internal", message: "compose internal error", code: storage.RunFailureInternal, kind: workitem.RecoveryInspectFailure},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			bus, db := newTestEnv(t)
			conversations := storage.NewConversationRepo(db)
			conversation := &storage.Conversation{Title: "Provider 失败恢复", ModelID: MakeModelRef("provider", "model"), WorkspaceMode: storage.WorkspaceUnbound}
			if err := conversations.Create(ctx, conversation); err != nil {
				t.Fatal(err)
			}
			runRepo := storage.NewRunRepo(db, testTaskPolicy())
			taskRepo := storage.NewConversationTaskRepo(db, testTaskPolicy())
			manager := workitem.NewManager(storage.NewWorkItemRepo(db, testTaskPolicy()), bus)
			engine := NewEngine(EngineDeps{
				Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: runRepo,
				WorkTasks: manager, TaskRepo: taskRepo, ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(bus),
				ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
					return nil, errors.New(test.message)
				},
			})
			changes, unsubscribe := bus.Subscribe("chat:event")
			defer unsubscribe()
			preset := &Preset{ID: "recovery-test", Tools: []string{}, PermissionMode: tools.PermBalanced, MaxIterations: 1}
			_, assistant, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "执行任务", MakeModelRef("provider", "model"), preset, RunOptions{})
			if err != nil {
				t.Fatal(err)
			}
			var result RunResult
			select {
			case result = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("run did not finish")
			}
			if result.Status != storage.StatusError || result.FailureCode != test.code {
				t.Fatalf("run result = %+v, want failure code %s", result, test.code)
			}
			run, err := runRepo.Get(ctx, assistant.RunID)
			if err != nil || run.FailureCode != string(test.code) || run.StopReason != storage.RunStopTemporaryFailure {
				t.Fatalf("persisted run = %+v, %v", run, err)
			}
			tasks, err := taskRepo.List(ctx, conversation.ID)
			if err != nil || len(tasks) != 1 || tasks[0].State != storage.ConversationTaskReady {
				t.Fatalf("tasks = %+v, %v", tasks, err)
			}
			view, err := taskRepo.GetView(ctx, conversation.ID, tasks[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			projection := workitem.ProjectRecovery(view.Task, view.Items, view.Operations, run)
			if projection.Kind != test.kind {
				t.Fatalf("recovery projection = %+v, want %s", projection, test.kind)
			}
			var errorEvent events.StreamEvent
			for {
				select {
				case value := <-changes:
					event := value.(events.StreamEvent)
					if event.Type == events.EventError {
						errorEvent = event
					}
				case <-time.After(2 * time.Second):
					t.Fatal("missing error event")
				}
				if errorEvent.Type == events.EventError {
					break
				}
			}
			payload, ok := errorEvent.Payload.(events.ErrorPayload)
			if !ok || payload.FailureCode != string(test.code) || payload.Message == "" || payload.Retryable != test.retryable {
				t.Fatalf("error payload = %+v", errorEvent.Payload)
			}
		})
	}
}
