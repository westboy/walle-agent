package agent

import (
	"context"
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

type fileWriteScriptModel struct {
	t               *testing.T
	mode            string
	turn            int
	rejectedID      string
	itemID          string
	revision        int64
	successID       string
	successRevision int64
	manager         *workitem.Manager
}

func (m *fileWriteScriptModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *fileWriteScriptModel) Stream(ctx context.Context, input []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *fileWriteScriptModel) needsWorkItemSetup() bool {
	switch m.mode {
	case "wrong", "invalid_append", "ambiguous", "snapshot_limit":
		return true
	default:
		return false
	}
}

func (m *fileWriteScriptModel) Generate(ctx context.Context, input []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.turn++
	if m.needsWorkItemSetup() {
		switch m.turn {
		case 1:
			return autoTaskToolCall("create", "TaskCreate", `{"subject":"编辑目标文件"}`), nil
		case 2:
			rc, ok := tools.RunContextFrom(ctx)
			if !ok {
				return nil, fmt.Errorf("missing run")
			}
			items, err := m.manager.List(ctx, rc.RunID)
			if err != nil || len(items) != 1 {
				return nil, fmt.Errorf("missing item: %v", err)
			}
			m.itemID = items[0].ID
			return autoTaskToolCall("start", "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":"in_progress"}`, m.itemID)), nil
		}
	}
	if m.mode == "cross" || m.mode == "unrelated" {
		switch m.turn {
		case 1:
			return autoTaskToolCall("create", "TaskCreate", `{"subject":"按用户指定的路径编辑"}`), nil
		case 2:
			rc, ok := tools.RunContextFrom(ctx)
			if !ok {
				return nil, fmt.Errorf("missing run")
			}
			items, err := m.manager.List(ctx, rc.RunID)
			if err != nil || len(items) != 1 {
				return nil, fmt.Errorf("missing item: %v", err)
			}
			m.itemID = items[0].ID
			return autoTaskToolCall("start", "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":"in_progress"}`, m.itemID)), nil
		case 3:
			return autoTaskToolCall("wrong-path", "file_write", `{"path":"other.txt","oldText":"missing","content":"x"}`), nil
		case 4:
			_, tail, _ := strings.Cut(input[len(input)-1].Content, "rejectedOperationId=")
			if _, err := fmt.Sscanf(tail, "%s rejectedResultRevision=%d", &m.rejectedID, &m.revision); err != nil {
				return nil, err
			}
			return autoTaskToolCall("correct", "file_write", `{"path":"a.txt","oldText":"a\nb","content":"c\nd"}`), nil
		case 5:
			_, tail, _ := strings.Cut(input[len(input)-1].Content, "replacementOperationId=")
			if _, err := fmt.Sscanf(tail, "%s replacementResultRevision=%d", &m.successID, &m.successRevision); err != nil {
				return nil, err
			}
			return autoTaskToolCall("finish", "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":"completed"}`, m.itemID)), nil
		case 6:
			return autoTaskToolCall("complete", "TaskComplete", fmt.Sprintf(`{"summary":"已交付","evidence":"已核对目标文件","correctedOperations":[{"rejectedOperationId":%q,"rejectedResultRevision":%d,"replacementOperationId":%q,"replacementResultRevision":%d}]}`, m.rejectedID, m.revision, m.successID, m.successRevision)), nil
		}
		return schema.AssistantMessage("结束", nil), nil
	}
	if m.needsWorkItemSetup() && m.turn == 5 {
		return autoTaskToolCall("finish", "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":"completed"}`, m.itemID)), nil
	}
	if n := len(input); n > 0 && input[n-1].Role == schema.Tool {
		result := input[n-1].Content
		m.t.Logf("tool result: %q", result)
		if marker := "supersededOperationIds 中包含 "; strings.Contains(result, marker) {
			m.rejectedID = strings.TrimSpace(result[strings.Index(result, marker)+len(marker):])
		}
	}
	turn := m.turn
	if m.needsWorkItemSetup() {
		turn -= 2
	}
	switch turn {
	case 1:
		switch m.mode {
		case "replay":
			return autoTaskToolCall("first", "file_write", `{"path":"a.txt","oldText":"a\r\nb","content":"a\r\nb\r\nx"}`), nil
		case "wrong":
			return autoTaskToolCall("first", "file_write", `{"path":"a.txt","oldText":"wrong","content":"c\nd"}`), nil
		case "invalid_append":
			return autoTaskToolCall("first", "file_write", `{"path":"a.txt","oldText":"a\nb","content":"c\nd","append":true}`), nil
		case "ambiguous":
			return autoTaskToolCall("first", "file_write", `{"path":"a.txt","oldText":"\r\n","content":"x"}`), nil
		case "snapshot_limit":
			return autoTaskToolCall("first", "file_write", `{"path":"a.txt","oldText":"a\nb","content":"X\n\nY"}`), nil
		case "control":
			m.turn++
		}
		fallthrough
	case 2:
		if m.mode == "replay" {
			return autoTaskToolCall("again", "file_write", `{"path":"a.txt","oldText":"a\nb","content":"a\nb\nx"}`), nil
		}
		return autoTaskToolCall("second", "file_write", `{"path":"a.txt","oldText":"a\nb","content":"c\nd"}`), nil
	case 3:
		if m.rejectedID != "" {
			return autoTaskToolCall("complete", "TaskComplete", fmt.Sprintf(`{"summary":"编辑完成","evidence":"已核对文件","supersededOperationIds":[%q]}`, m.rejectedID)), nil
		}
		return autoTaskToolCall("complete", "TaskComplete", `{"summary":"编辑完成","evidence":"已核对文件"}`), nil
	case 4:
		if m.needsWorkItemSetup() {
			if m.rejectedID != "" {
				return autoTaskToolCall("complete", "TaskComplete", fmt.Sprintf(`{"summary":"编辑完成","evidence":"已核对文件","supersededOperationIds":[%q]}`, m.rejectedID)), nil
			}
			return autoTaskToolCall("complete", "TaskComplete", `{"summary":"编辑完成","evidence":"已核对文件"}`), nil
		}
	}
	return schema.AssistantMessage("结束", nil), nil
}

func TestFileWriteTaskCompletion(t *testing.T) {
	for _, mode := range []string{"control", "wrong", "invalid_append", "ambiguous", "snapshot_limit", "replay", "cross", "unrelated"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			bus, db := newTestEnv(t)
			root := t.TempDir()
			path := filepath.Join(root, "a.txt")
			initial := "a\r\nb\r\n"
			if mode == "snapshot_limit" {
				initial = "a\r\nb" + strings.Repeat("z", (512<<10)-4)
			}
			if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
				t.Fatal(err)
			}
			convs := storage.NewConversationRepo(db)
			conversation := &storage.Conversation{Title: "编辑", WorkspacePath: root, WorkspaceMode: storage.WorkspaceBound}
			if err := convs.Create(ctx, conversation); err != nil {
				t.Fatal(err)
			}
			registry := tools.NewRegistry()
			repo := storage.NewRunResultRepo(db)
			writer, err := builtin.NewFileWriteWithRecorder(root, repo.AddFile, repo.SaveOriginal)
			if err != nil {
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
			for _, entry := range []tools.Entry{
				{Name: "TaskCreate", Tool: create, Risk: tools.RiskLow, Effect: tools.EffectNone},
				{Name: "TaskUpdate", Tool: update, Risk: tools.RiskLow, Effect: tools.EffectNone},
				{Name: "file_write", Tool: writer, Risk: tools.RiskHigh, Effect: tools.EffectReported},
				{Name: "TaskComplete", Tool: complete, Risk: tools.RiskLow, Effect: tools.EffectNone},
			} {
				if err := registry.Register(entry); err != nil {
					t.Fatal(err)
				}
			}
			tasks := storage.NewConversationTaskRepo(db, testTaskPolicy())
			script := &fileWriteScriptModel{t: t, mode: mode, manager: manager}
			engine := NewEngine(EngineDeps{
				Bus: bus, Workspace: root, ConvRepo: convs, MsgRepo: storage.NewMessageRepo(db),
				RunRepo: storage.NewRunRepo(db, testTaskPolicy()), WorkTasks: manager, TaskRepo: tasks,
				ToolReg: registry, Approval: tools.NewApprovalManager(bus), Resolver: workspacepkg.NewResolver(convs, root),
				ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return script, nil },
			})
			preset := &Preset{ID: "file-write-test", Tools: []string{"file_write", "TaskComplete", "TaskCreate", "TaskUpdate"}, PermissionMode: tools.PermAuto}
			changes, unsubscribe := bus.Subscribe("chat:event")
			defer unsubscribe()
			waitResult := func(done <-chan RunResult) RunResult {
				deadline := time.After(10 * time.Second)
				for {
					select {
					case result := <-done:
						return result
					case value := <-changes:
						event := value.(events.StreamEvent)
						if event.Type == events.EventInterrupt {
							req := event.Payload.(tools.ApprovalRequest)
							if err := engine.Approval().Resolve(req.ToolCallID, tools.ApprovalDecision{Allow: true}); err != nil {
								t.Fatal(err)
							}
						}
					case <-deadline:
						t.Fatal("run timed out")
					}
				}
			}
			request := "编辑 a.txt"
			if mode == "unrelated" {
				request = "编辑 report.txt"
			}
			_, reply, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, request, "p::m", preset, RunOptions{maxIterations: 8})
			if err != nil {
				t.Fatal(err)
			}
			result := waitResult(done)
			if result.Status != storage.StatusDone || result.Err != nil {
				t.Fatalf("run result = %+v", result)
			}
			list, err := tasks.List(ctx, conversation.ID)
			if err != nil || len(list) != 1 {
				t.Fatalf("tasks = %d, %v", len(list), err)
			}
			view, err := tasks.GetView(ctx, conversation.ID, list[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			content, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			files, err := repo.ListFiles(ctx, reply.RunID)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "replay" {
				if string(content) != "a\r\nb\r\nx\r\nx\r\n" || list[0].State != storage.ConversationTaskCompleted {
					t.Fatalf("model-driven repeat result: task %s file %q", list[0].State, content)
				}
				succeeded := 0
				for _, operation := range view.Operations {
					if operation.ToolName == "file_write" && operation.Status == storage.TaskOperationSucceeded {
						succeeded++
					}
				}
				if succeeded != 2 {
					t.Fatalf("newline-equivalent model attempts recorded %d writes", succeeded)
				}
				return
			}
			if mode == "unrelated" {
				if view.Task.State == storage.ConversationTaskCompleted || len(view.Operations) != 2 || view.Operations[0].Superseded || view.Operations[1].Status != storage.TaskOperationSucceeded {
					t.Fatalf("unrelated success settled task: %+v", view)
				}
				return
			}
			want := "c\r\nd\r\n"
			if mode == "snapshot_limit" {
				want = "c\r\nd" + strings.Repeat("z", (512<<10)-4)
			}
			if string(content) != want || list[0].State != storage.ConversationTaskCompleted || len(files) != 1 {
				t.Fatalf("corrected edit: task %s file %q snapshots %d", list[0].State, content, len(files))
			}
			if mode == "control" {
				return
			}
			settled := false
			for _, operation := range view.Operations {
				if operation.ToolName == "file_write" && operation.Status == storage.TaskOperationFailed && operation.NotStarted && operation.Superseded {
					settled = true
				}
			}
			if !settled {
				t.Fatalf("rejected operation was not explicitly settled: %+v", view.Operations)
			}
		})
	}
}
