package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"
	"walle-agent/internal/workitem"
	workspacepkg "walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type taskAttemptModel struct {
	turn                   int
	continuation           bool
	itemID                 string
	updated                bool
	completed              bool
	requireWorkspaceNotice bool
	requireCurrentContent  string
	readCurrentContent     bool
}

func (m *taskAttemptModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *taskAttemptModel) Generate(_ context.Context, input []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.turn++
	if m.continuation {
		var history strings.Builder
		for _, message := range input {
			if message.Role == schema.System && strings.Contains(message.Content, "待核对后续结果") {
				return nil, fmt.Errorf("persisted user data entered the system instruction")
			}
			history.WriteString(message.Content)
		}
		text := history.String()
		if !strings.Contains(text, "当前会话任务") || !strings.Contains(text, "待核对后续结果") || !strings.Contains(text, "文件写入完成") {
			return nil, fmt.Errorf("missing durable continuation facts")
		}
		if m.requireWorkspaceNotice && (!strings.Contains(text, "工作区已重新同步") || !strings.Contains(text, "历史回执过期")) {
			return nil, fmt.Errorf("missing workspace reconciliation notice")
		}
		if m.requireCurrentContent != "" && !m.readCurrentContent {
			m.readCurrentContent = true
			read := schema.ToolCall{ID: "read-current", Type: "function", Function: schema.FunctionCall{Name: "file_read", Arguments: `{"path":"receipt.txt"}`}}
			return schema.AssistantMessage("", []schema.ToolCall{read}), nil
		}
		if m.requireCurrentContent != "" && !strings.Contains(text, m.requireCurrentContent) {
			return nil, fmt.Errorf("missing current workspace content %q", m.requireCurrentContent)
		}
		if !m.updated {
			m.updated = true
			update := schema.ToolCall{ID: "update", Type: "function", Function: schema.FunctionCall{Name: "TaskUpdate", Arguments: fmt.Sprintf(`{"taskId":%q,"status":"completed"}`, m.itemID)}}
			return schema.AssistantMessage("", []schema.ToolCall{update}), nil
		}
		if !m.completed {
			m.completed = true
			complete := schema.ToolCall{ID: "complete", Type: "function", Function: schema.FunctionCall{Name: "TaskComplete", Arguments: `{"summary":"文件写入已完成并核验","evidence":"receipt.txt 内容一致"}`}}
			return schema.AssistantMessage("", []schema.ToolCall{complete}), nil
		}
		return schema.AssistantMessage("请核对已完成的文件，剩余工作继续保留。", nil), nil
	}
	if m.turn != 1 {
		return schema.AssistantMessage("请核对已完成的文件，剩余工作继续保留。", nil), nil
	}
	write := schema.ToolCall{ID: "write", Type: "function", Function: schema.FunctionCall{Name: "file_write", Arguments: `{"path":"receipt.txt","content":"known result"}`}}
	item := schema.ToolCall{ID: "item", Type: "function", Function: schema.FunctionCall{Name: "TaskCreate", Arguments: `{"subject":"待核对后续结果"}`}}
	return schema.AssistantMessage("", []schema.ToolCall{item, write}), nil
}

func (m *taskAttemptModel) Stream(ctx context.Context, input []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	message, err := m.Generate(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{message}), nil
}

func TestTaskContinuationUsesDurableFactsAndDoesNotReplayFileWrite(t *testing.T) {
	ctx := context.Background()
	bus, db := newTestEnv(t)
	workspace := initGitRepo(t)
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "会话任务恢复", WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	manager := workitem.NewManager(storage.NewWorkItemRepo(db, testTaskPolicy()), bus)
	create, err := builtin.NewTaskCreate(manager)
	if err != nil {
		t.Fatal(err)
	}
	complete, err := builtin.NewTaskComplete(manager)
	if err != nil {
		t.Fatal(err)
	}
	update, err := builtin.NewTaskUpdate(manager)
	if err != nil {
		t.Fatal(err)
	}
	var writes int
	write, err := builtin.NewFileWriteWithRecorder(workspace, func(context.Context, *storage.RunFile) error {
		writes++
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	read, err := builtin.NewFileRead(workspace)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.Register(tools.Entry{Name: "TaskCreate", Risk: tools.RiskLow, Effect: tools.EffectNone, Tool: create}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "TaskComplete", Risk: tools.RiskLow, Effect: tools.EffectNone, Tool: complete}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "TaskUpdate", Risk: tools.RiskLow, Effect: tools.EffectNone, Tool: update}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "file_write", Risk: tools.RiskHigh, Effect: tools.EffectReported, Tool: write}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "file_read", Risk: tools.RiskLow, Effect: tools.EffectNone, Tool: read}); err != nil {
		t.Fatal(err)
	}
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	taskRepo := storage.NewConversationTaskRepo(db, testTaskPolicy())
	var models int
	var continuationItemID string
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: runRepo, WorkTasks: manager,
		Workspace: workspace, ToolReg: registry, Approval: tools.NewApprovalManager(bus), TaskRepo: taskRepo,
		Resolver: workspacepkg.NewResolver(conversations, workspace),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			models++
			return &taskAttemptModel{continuation: models > 1, itemID: continuationItemID, requireCurrentContent: "external change"}, nil
		},
	})
	changes, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	wait := func(done <-chan RunResult) RunResult {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for {
			select {
			case result := <-done:
				return result
			case value := <-changes:
				event := value.(events.StreamEvent)
				if event.Type == events.EventInterrupt {
					request := event.Payload.(tools.ApprovalRequest)
					run, err := runRepo.Get(ctx, event.RunID)
					if err != nil || run.ConversationTaskID == "" {
						t.Fatalf("approval lacks its active task: %+v, %v", run, err)
					}
					task, err := taskRepo.Get(ctx, conversation.ID, run.ConversationTaskID)
					if err != nil || task.State != storage.ConversationTaskWaitingApproval {
						t.Fatalf("approval event preceded durable waiting state: %+v, %v", task, err)
					}
					if err := engine.Approval().Resolve(request.ToolCallID, tools.ApprovalDecision{Allow: true}); err != nil {
						t.Fatal(err)
					}
				}
			case <-deadline:
				t.Fatal("run did not complete")
			}
		}
	}
	preset := &Preset{ID: "task-tests", Tools: []string{"TaskCreate", "TaskUpdate", "TaskComplete", "file_read", "file_write"}, PermissionMode: tools.PermBalanced, MaxIterations: 1}
	modelRef := MakeModelRef("p", "m")
	_, original, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "创建结果并逐项核验", modelRef, preset, RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	if result := wait(done); result.StopReason != storage.RunStopIterationLimit || models != 1 {
		t.Fatalf("typed iteration stop = %+v, models = %d", result, models)
	}
	parts, err := storage.NewMessageRepo(db).ListParts(ctx, original.ID)
	if err != nil || len(parts) == 0 || parts[len(parts)-1].Type != storage.PartError || parts[len(parts)-1].Content != iterationLimitMessage {
		t.Fatalf("persisted iteration-stop message = %+v, %v", parts, err)
	}
	if got, err := os.ReadFile(filepath.Join(workspace, "receipt.txt")); err != nil || string(got) != "known result" {
		t.Fatalf("the original file write did not occur: %q, %v", got, err)
	}
	tasks, err := taskRepo.List(ctx, conversation.ID)
	if err != nil || len(tasks) != 1 || tasks[0].State != storage.ConversationTaskReady || tasks[0].LatestRunID != original.RunID ||
		tasks[0].CheckpointID == "" || tasks[0].StopReason != storage.RunStopIterationLimit {
		t.Fatalf("task after soft limit = %+v, %v", tasks, err)
	}
	checkpoint, err := taskRepo.GetCheckpoint(ctx, conversation.ID, tasks[0].ID, tasks[0].CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		WorkspacePath string
		Git           *struct{ Root string }
	}
	if err := json.Unmarshal([]byte(checkpoint.BaselineJSON), &saved); err != nil || saved.Git == nil ||
		filepath.IsAbs(saved.WorkspacePath) || filepath.IsAbs(saved.Git.Root) {
		t.Fatalf("invalid or unredacted task baseline: %v", err)
	}
	digest := sha256.Sum256([]byte(checkpoint.BaselineJSON))
	if checkpoint.BaselineDigest != hex.EncodeToString(digest[:]) {
		t.Fatalf("checkpoint baseline digest = %s, want %s", checkpoint.BaselineDigest, hex.EncodeToString(digest[:]))
	}
	view, err := taskRepo.GetView(ctx, conversation.ID, tasks[0].ID)
	if err != nil || len(view.Items) != 1 || len(view.Operations) != 1 || writes != 1 {
		t.Fatalf("view after soft limit = %+v, %v; writes = %d", view, err, writes)
	}
	continuationItemID = view.Items[0].ID
	path := filepath.Join(workspace, "receipt.txt")
	if err := os.WriteFile(path, []byte("external change"), 0o644); err != nil {
		t.Fatal(err)
	}
	preset.MaxIterations = 4
	options := RunOptions{TaskContinuation: &RunTaskContinuation{TaskID: view.Task.ID, RequestID: "continue-once", ExpectedRevision: view.Task.Revision}}
	_, continued, continuedDone, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "继续剩余事项", modelRef, preset, options)
	if err != nil || continuedDone == nil || continued.RunID == original.RunID {
		t.Fatalf("continuation did not start a distinct run: %v, %v", continued, err)
	}
	_, duplicate, duplicateDone, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "继续剩余事项", modelRef, preset, options)
	if err != nil || duplicateDone != nil || duplicate.RunID != continued.RunID {
		t.Fatalf("duplicate start mismatch: %+v, %v", duplicate, err)
	}
	if result := wait(continuedDone); result.Status != storage.StatusDone || result.Err != nil || result.StopReason == storage.RunStopScopeChanged {
		t.Fatalf("continuation result = %+v", result)
	}
	after, err := taskRepo.GetView(ctx, conversation.ID, view.Task.ID)
	if err != nil || len(after.Items) != 1 || after.Items[0].ID != view.Items[0].ID || len(after.Operations) != 1 || writes != 1 || models != 2 {
		t.Fatalf("resumed task changed original evidence: %+v, %v; writes = %d; models = %d", after, err, writes, models)
	}
	if !after.Operations[0].EvidenceStale {
		t.Fatalf("external change did not stale the original receipt: %+v", after.Operations[0])
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "external change" {
		t.Fatalf("continuation replayed the original file write: %q, %v", got, err)
	}
	if after.Task.State != storage.ConversationTaskCompleted {
		t.Fatalf("explicit TaskComplete did not complete the task: %+v", after.Task)
	}
}
