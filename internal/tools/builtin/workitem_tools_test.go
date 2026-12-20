package builtin

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workitem"
)

func testTaskPolicy() storage.TaskPolicy {
	return storage.TaskPolicy{Terminal: workitem.DecideTaskTerminal, Operation: workitem.DecideTaskOperation, Settlement: workitem.DecideTaskSettlement, Review: workitem.DecideTaskOperationReview}
}

func TestWorkItemToolsLifecycle(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	convRepo := storage.NewConversationRepo(db)
	conv := &storage.Conversation{Title: "tools"}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	mgr := workitem.NewManager(storage.NewWorkItemRepo(db, testTaskPolicy()), nil)
	createTool, err := NewTaskCreate(mgr)
	if err != nil {
		t.Fatal(err)
	}
	listTool, err := NewTaskList(mgr)
	if err != nil {
		t.Fatal(err)
	}
	getTool, err := NewTaskGet(mgr)
	if err != nil {
		t.Fatal(err)
	}
	updateTool, err := NewTaskUpdate(mgr)
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{ConversationID: conv.ID, RunID: "run-1"})

	createdJSON, err := createTool.InvokableRun(ctx, `{"subject":"实现工作项","activeForm":"正在实现工作项"}`)
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		Task struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"task"`
	}
	if err := json.Unmarshal([]byte(createdJSON), &created); err != nil {
		t.Fatalf("decode create output %q: %v", createdJSON, err)
	}
	if created.Task.ID == "" || created.Task.Status != storage.WorkItemPending {
		t.Fatalf("unexpected create output: %s", createdJSON)
	}

	listJSON, err := listTool.InvokableRun(ctx, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(listJSON, created.Task.ID) || !strings.Contains(listJSON, "实现工作项") {
		t.Fatalf("list missing created item: %s", listJSON)
	}

	updatedJSON, err := updateTool.InvokableRun(ctx, `{"taskId":"`+created.Task.ID+`","status":"completed","subject":"完成工作项"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(updatedJSON, `"status":"completed"`) || !strings.Contains(updatedJSON, `"subject":"完成工作项"`) {
		t.Fatalf("unexpected update output: %s", updatedJSON)
	}

	gotJSON, err := getTool.InvokableRun(ctx, `{"taskId":"`+created.Task.ID+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotJSON, `"activeForm":"正在实现工作项"`) || !strings.Contains(gotJSON, `"status":"completed"`) {
		t.Fatalf("unexpected get output: %s", gotJSON)
	}
}

func TestWorkItemToolsIsolateRuns(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	convRepo := storage.NewConversationRepo(db)
	conv := &storage.Conversation{Title: "tools"}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	mgr := workitem.NewManager(storage.NewWorkItemRepo(db, testTaskPolicy()), nil)
	createTool, _ := NewTaskCreate(mgr)
	listTool, _ := NewTaskList(mgr)
	getTool, _ := NewTaskGet(mgr)
	ctx1 := tools.WithRunContext(context.Background(), &tools.RunContext{ConversationID: conv.ID, RunID: "run-1"})
	ctx2 := tools.WithRunContext(context.Background(), &tools.RunContext{ConversationID: conv.ID, RunID: "run-2"})

	createdJSON, err := createTool.InvokableRun(ctx1, `{"subject":"Run 1 任务"}`)
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	if err := json.Unmarshal([]byte(createdJSON), &created); err != nil {
		t.Fatal(err)
	}
	listJSON, err := listTool.InvokableRun(ctx2, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(listJSON, created.Task.ID) {
		t.Fatalf("run 2 should not see run 1 tasks: %s", listJSON)
	}
	gotJSON, err := getTool.InvokableRun(ctx2, `{"taskId":"`+created.Task.ID+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotJSON, `"task":null`) {
		t.Fatalf("cross-run get should return null: %s", gotJSON)
	}
}

func TestWorkItemToolsRequireRunContext(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mgr := workitem.NewManager(storage.NewWorkItemRepo(db, testTaskPolicy()), nil)
	createTool, err := NewTaskCreate(mgr)
	if err != nil {
		t.Fatal(err)
	}
	out, err := createTool.InvokableRun(context.Background(), `{"subject":"无上下文"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "缺少 Run 上下文") {
		t.Fatalf("unexpected output: %s", out)
	}
}
