package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool/utils"
)

func TestSubagentSummariesSeparatesModelAndUI(t *testing.T) {
	wt := &storage.Worktree{ID: "wt-uuid-1234", Branch: "walle/sub-1", Path: t.TempDir()}
	diff := "--- a/a.go\n+++ b/a.go\n+package secret\n"

	t.Run("failed_with_worktree_and_partial_text", func(t *testing.T) {
		result := RunResult{
			Status: storage.StatusError, Err: errors.New("upstream 429"), FailureCode: storage.RunFailureProviderRateLimit,
			notice: "请求过于频繁，请稍后重试。",
		}
		modelSummary, uiSummary, status, failureCode := subagentSummaries("部分核对结果：文件已读取", result, wt, diff, nil)
		for _, forbidden := range []string{"[子任务未正常完成", "不要盲目原样重放", "worktree_review", "ID: ", "【Worktree", wt.ID, "package secret"} {
			if strings.Contains(uiSummary, forbidden) {
				t.Fatalf("uiSummary leaked %q: %q", forbidden, uiSummary)
			}
		}
		if !strings.Contains(uiSummary, "部分核对结果：文件已读取") || !strings.Contains(uiSummary, "子任务未完成：请求过于频繁，请稍后重试。") {
			t.Fatalf("uiSummary missing clean body/reason: %q", uiSummary)
		}
		if status != "failed" || failureCode != string(storage.RunFailureProviderRateLimit) {
			t.Fatalf("status/failureCode = %s/%s", status, failureCode)
		}
		for _, required := range []string{"【Worktree", wt.ID, diff, "请核对后继续，不要盲目原样重放", "部分核对结果：文件已读取"} {
			if !strings.Contains(modelSummary, required) {
				t.Fatalf("modelSummary missing %q: %q", required, modelSummary)
			}
		}
	})

	t.Run("worktree_diff_error_only_in_model_summary", func(t *testing.T) {
		modelSummary, uiSummary, status, _ := subagentSummaries("已完成修改", RunResult{Status: storage.StatusDone}, wt, "", errors.New("git diff failed"))
		if !strings.Contains(modelSummary, "请使用 worktree_review 再检查") || !strings.Contains(modelSummary, "已完成修改") {
			t.Fatalf("modelSummary lost worktree_review hint: %q", modelSummary)
		}
		if strings.Contains(uiSummary, "worktree_review") || strings.Contains(uiSummary, wt.ID) || strings.Contains(uiSummary, "【Worktree") || uiSummary != "已完成修改" {
			t.Fatalf("uiSummary = %q", uiSummary)
		}
		if status != "done" {
			t.Fatalf("status = %s, want done", status)
		}
	})

	t.Run("failed_empty_body_and_reason_fallback", func(t *testing.T) {
		_, uiSummary, status, failureCode := subagentSummaries("   ", RunResult{Status: storage.StatusError}, nil, "", nil)
		// PublicError 在 Err 为 nil 时返回 nil，回退固定中文。
		if uiSummary != "子任务未完成：子任务执行未完成" || status != "failed" || failureCode != "" {
			t.Fatalf("fallback uiSummary=%q status=%s failureCode=%q", uiSummary, status, failureCode)
		}
	})

	t.Run("cancelled_status", func(t *testing.T) {
		result := RunResult{Status: storage.StatusCancelled, Err: context.Canceled, FailureCode: storage.RunFailureUserCancelled}
		modelSummary, uiSummary, status, failureCode := subagentSummaries("部分进度", result, nil, "", nil)
		if status != "cancelled" || failureCode != string(storage.RunFailureUserCancelled) {
			t.Fatalf("cancelled status/code = %s/%s", status, failureCode)
		}
		if !strings.Contains(uiSummary, "子任务未完成：执行已停止") || strings.Contains(uiSummary, "[子任务") {
			t.Fatalf("cancelled uiSummary = %q", uiSummary)
		}
		if !strings.Contains(modelSummary, "不要盲目原样重放") {
			t.Fatalf("cancelled modelSummary must retain replay guard: %q", modelSummary)
		}
	})

	t.Run("done_success_and_empty_body", func(t *testing.T) {
		_, uiSummary, status, failureCode := subagentSummaries("  干净正文  ", RunResult{Status: storage.StatusDone}, nil, "", nil)
		if uiSummary != "干净正文" || status != "done" || failureCode != "" {
			t.Fatalf("done = %q/%s/%q", uiSummary, status, failureCode)
		}
		_, uiSummary, status, _ = subagentSummaries("", RunResult{Status: storage.StatusDone}, nil, "", nil)
		if uiSummary != "子任务已完成，未留下文本说明。" || status != "done" {
			t.Fatalf("empty done = %q/%s", uiSummary, status)
		}
	})
}

func TestSpawnOneEmitsCleanSubagentEndPayload(t *testing.T) {
	runScenario := func(t *testing.T, failModel bool) (spawnResult, subagentEvent, subagentEvent) {
		t.Setenv("WALLE_DATA_DIR", t.TempDir())
		db, err := storage.Open()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		bus := eventbus.New(256)
		convRepo := storage.NewConversationRepo(db)
		msgRepo := storage.NewMessageRepo(db)
		runRepo := storage.NewRunRepo(db, testTaskPolicy())
		toolReg := tools.NewRegistry()
		for _, name := range []string{"file_read", "file_write", "shell_exec"} {
			stub, err := utils.InferTool(name, "stub", func(context.Context, struct{}) (string, error) { return "ok", nil })
			if err != nil {
				t.Fatal(err)
			}
			if err := toolReg.Register(tools.Entry{Name: name, Tool: stub, Risk: tools.RiskLow, Effect: tools.EffectNone}); err != nil {
				t.Fatal(err)
			}
		}

		engine := NewEngine(EngineDeps{
			Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo, RunRepo: runRepo, ToolReg: toolReg,
			Approval: tools.NewApprovalManager(bus),
			ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
				if failModel {
					return nil, errors.New("HTTP 429 Too Many Requests")
				}
				return &staticSubagentTextModel{text: "子任务干净结论"}, nil
			},
		})
		spawner := NewSubagentSpawner(engine, convRepo, msgRepo, bus)
		workspace := t.TempDir()
		parent := &storage.Conversation{Title: "parent", ModelID: MakeModelRef("p", "m"), WorkspaceMode: storage.WorkspaceBound, WorkspacePath: workspace}
		if err := convRepo.Create(context.Background(), parent); err != nil {
			t.Fatal(err)
		}

		ch, unsubscribe := bus.Subscribe("chat:event")
		defer unsubscribe()

		ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
			ConversationID: parent.ID, RunID: "parent-run", MessageID: "parent-message",
			Workspace: workspace, WorkspaceBound: true, PermissionMode: tools.PermAuto,
		})
		res, err := spawner.spawnOne(ctx, taskInput{Brief: "测试子任务摘要拆分"}, spawnOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var startEvent, endEvent subagentEvent
		for len(ch) > 0 {
			ev := (<-ch).(events.StreamEvent)
			switch ev.Type {
			case events.EventSubagentStart:
				startEvent, _ = ev.Payload.(subagentEvent)
			case events.EventSubagentEnd:
				endEvent, _ = ev.Payload.(subagentEvent)
			}
		}
		return res, startEvent, endEvent
	}

	t.Run("success", func(t *testing.T) {
		res, start, end := runScenario(t, false)
		if start.Status != "running" || end.Status != "done" || end.FailureCode != "" {
			t.Fatalf("status fields start=%q end=%q failureCode=%q", start.Status, end.Status, end.FailureCode)
		}
		if end.Summary != "子任务干净结论" || res.summary != "子任务干净结论" {
			t.Fatalf("success summaries = ui:%q model:%q", end.Summary, res.summary)
		}
	})

	t.Run("failure", func(t *testing.T) {
		res, _, end := runScenario(t, true)
		if end.Status != "failed" || end.FailureCode == "" {
			t.Fatalf("failed end status=%q failureCode=%q", end.Status, end.FailureCode)
		}
		if end.Summary == "" || strings.Contains(end.Summary, "[子任务") || strings.Contains(end.Summary, "不要盲目原样重放") ||
			strings.Contains(end.Summary, "Too Many Requests") {
			t.Fatalf("failed end summary leaked model directive or raw error: %q", end.Summary)
		}
		if !strings.Contains(end.Summary, "子任务未完成：") || !strings.Contains(end.Summary, "请求过于频繁，请稍后重试。") {
			t.Fatalf("failed end summary missing clean reason: %q", end.Summary)
		}
		if !strings.Contains(res.summary, "子任务未正常完成") || !strings.Contains(res.summary, "不要盲目原样重放") {
			t.Fatalf("model summary lost replay guard: %q", res.summary)
		}
	})
}
