package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/hooks"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"
	"walle-agent/internal/workitem"
	workspacepkg "walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
)

func TestTaskRejectedFileWriteDoesNotBlockCompletionAndPostHookFailureIsNonFatal(t *testing.T) {
	ctx := context.Background()
	bus, db := newTestEnv(t)
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "receipt.txt"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "拒绝后重试", ModelID: MakeModelRef("p", "m"), WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	manager := workitem.NewManager(storage.NewWorkItemRepo(db, testTaskPolicy()), bus)
	create, err := builtin.NewTaskCreate(manager)
	if err != nil {
		t.Fatal(err)
	}
	update, err := builtin.NewTaskUpdate(manager)
	if err != nil {
		t.Fatal(err)
	}
	complete, err := builtin.NewTaskComplete(manager)
	if err != nil {
		t.Fatal(err)
	}
	write, err := builtin.NewFileWrite(workspace)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	for name, implementation := range map[string]tool.InvokableTool{
		"TaskCreate":   create,
		"TaskUpdate":   update,
		"TaskComplete": complete,
		"file_write":   write,
	} {
		effect := tools.EffectNone
		risk := tools.RiskLow
		if name == "file_write" {
			effect, risk = tools.EffectReported, tools.RiskHigh
		}
		if err := registry.Register(tools.Entry{Name: name, Tool: implementation, Risk: risk, Effect: effect}); err != nil {
			t.Fatal(err)
		}
	}
	hookDir := t.TempDir()
	command := "exit 7"
	config, err := json.Marshal(map[string]any{"hooks": []map[string]any{{"event": hooks.EventPostToolUse, "matcher": "file_write", "command": command}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hookDir, "hooks.json"), config, 0o644); err != nil {
		t.Fatal(err)
	}
	hooksEngine, err := hooks.Load(hookDir)
	if err != nil {
		t.Fatal(err)
	}
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	taskRepo := storage.NewConversationTaskRepo(db, testTaskPolicy())
	var itemID string
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: runRepo,
		WorkTasks: manager, TaskRepo: taskRepo, ToolReg: registry, Approval: tools.NewApprovalManager(bus), Hooks: hooksEngine,
		Workspace: workspace, Resolver: workspacepkg.NewResolver(conversations, workspace),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: func(ctx context.Context, turn int) (*schema.Message, error) {
				switch turn {
				case 1:
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"拒绝后完成"}`), nil
				case 2:
					run, ok := tools.RunContextFrom(ctx)
					if !ok {
						return nil, fmt.Errorf("missing run context")
					}
					items, err := manager.List(ctx, run.RunID)
					if err != nil || len(items) != 1 {
						return nil, fmt.Errorf("missing task item: %v", err)
					}
					itemID = items[0].ID
					return autoTaskToolCall("start", "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":"in_progress"}`, itemID)), nil
				case 3:
					return autoTaskToolCall("rejected", "file_write", `{"path":"receipt.txt","oldText":"missing","content":"corrected"}`), nil
				case 4:
					return autoTaskToolCall("retry", "file_write", `{"path":"receipt.txt","oldText":"original","content":"corrected"}`), nil
				case 5:
					return autoTaskToolCall("update", "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":"completed"}`, itemID)), nil
				case 6:
					view, err := taskRepo.List(ctx, conversation.ID)
					if err != nil || len(view) != 1 {
						return nil, fmt.Errorf("expected one active task, got %d: %v", len(view), err)
					}
					operations, err := taskRepo.ListOperations(ctx, conversation.ID, view[0].ID)
					if err != nil {
						return nil, err
					}
					for _, op := range operations {
						if op.ToolName == "file_write" && op.NotStarted {
							return autoTaskToolCall("complete", "TaskComplete", fmt.Sprintf(`{"summary":"已重试并完成","evidence":"文件内容已核验","supersededOperationIds":[%q]}`, op.ID)), nil
						}
					}
					return nil, fmt.Errorf("missing rejected write")
				default:
					return schema.AssistantMessage("已完成。", nil), nil
				}
			}}, nil
		},
	})
	preset := &Preset{ID: "rejected-write", Tools: []string{"TaskCreate", "TaskUpdate", "TaskComplete", "file_write"}, PermissionMode: tools.PermAuto}
	changes, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	_, _, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "写入并完成任务", MakeModelRef("p", "m"), preset, RunOptions{maxIterations: 8})
	if err != nil {
		t.Fatal(err)
	}
	var result RunResult
	deadline := time.After(15 * time.Second)
	for {
		select {
		case result = <-done:
			goto finished
		case value := <-changes:
			event := value.(events.StreamEvent)
			if event.Type == events.EventInterrupt {
				request := event.Payload.(tools.ApprovalRequest)
				if err := engine.Approval().Resolve(request.ToolCallID, tools.ApprovalDecision{Allow: true}); err != nil {
					t.Fatal(err)
				}
			}
		case <-deadline:
			t.Fatal("task run did not finish")
		}
	}
finished:
	if result.Status != storage.StatusDone {
		t.Fatalf("result = %+v", result)
	}
	tasks, err := taskRepo.List(ctx, conversation.ID)
	if err != nil || len(tasks) != 1 || tasks[0].State != storage.ConversationTaskCompleted {
		t.Fatalf("task after rejected write = %+v, %v", tasks, err)
	}
	view, err := taskRepo.GetView(ctx, conversation.ID, tasks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var rejected, succeeded, postHooks int
	for _, operation := range view.Operations {
		switch {
		case operation.ToolName == "file_write" && operation.Status == storage.TaskOperationFailed:
			rejected++
			if !operation.NotStarted || !operation.Superseded || operation.AcceptedFailure {
				t.Fatalf("rejected write was not explicitly superseded: %+v", operation)
			}
		case operation.ToolName == "file_write" && operation.Status == storage.TaskOperationSucceeded:
			succeeded++
		case operation.ToolName == hooks.EventPostToolUse:
			postHooks++
			if operation.Status != storage.TaskOperationUnknown {
				t.Fatalf("post hook failure was not recorded as unknown: %+v", operation)
			}
		}
	}
	if rejected != 1 || succeeded != 1 || postHooks != 1 {
		t.Fatalf("operation receipts = rejected:%d succeeded:%d postHooks:%d", rejected, succeeded, postHooks)
	}
	if content, err := os.ReadFile(filepath.Join(workspace, "receipt.txt")); err != nil || string(content) != "corrected" {
		t.Fatalf("retry content = %q, %v", content, err)
	}
}
