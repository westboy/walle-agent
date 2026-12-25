package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workitem"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
)

type circuitE2EModel struct {
	mu     sync.Mutex
	turn   int
	script func(ctx context.Context, turn int, msgs []*schema.Message) (*schema.Message, error)
}

func (m *circuitE2EModel) Generate(ctx context.Context, msgs []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.mu.Lock()
	m.turn++
	turn := m.turn
	m.mu.Unlock()
	return m.script(ctx, turn, msgs)
}

func (m *circuitE2EModel) Stream(ctx context.Context, msgs []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, msgs, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *circuitE2EModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func lastCircuitToolText(msgs []*schema.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i] != nil && msgs[i].Role == schema.Tool {
			return msgs[i].Content
		}
	}
	return ""
}

func bindCircuitWorkspace(t *testing.T, h *autoTaskHarness) string {
	t.Helper()
	workspace := t.TempDir()
	if _, err := h.db.SQL.Exec(`UPDATE conversations SET workspace_mode=?,workspace_path=? WHERE id=?`,
		storage.WorkspaceBound, workspace, h.conversation.ID); err != nil {
		t.Fatal(err)
	}
	h.conversation.WorkspaceMode, h.conversation.WorkspacePath = storage.WorkspaceBound, workspace
	return workspace
}

func registerCircuitShell(t *testing.T, h *autoTaskHarness, calls *atomic.Int32) {
	t.Helper()
	probe, err := utils.InferTool("shell_exec", "circuit deterministic shell fixture", func(ctx context.Context, in struct {
		Command string `json:"command"`
	}) (string, error) {
		calls.Add(1)
		if in.Command == "A" {
			tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "命令非零退出"})
			return "exit status 1", nil
		}
		tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, tools.EffectEvidence{Summary: "命令成功"})
		return "ok", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.registry.Register(tools.Entry{
		Name: "shell_exec", Identity: "builtin:shell_exec", Tool: probe, Risk: tools.RiskLow, Effect: tools.EffectReported,
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(h.preset.Tools, "shell_exec") {
		h.preset.Tools = append(h.preset.Tools, "shell_exec")
	}
}

func itemStatusCall(id string, itemID string, status string) *schema.Message {
	return autoTaskToolCall(id, "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":%q}`, itemID, status))
}

// E1：同 Run 内 A 失败 3 次后换方案 B 成功，不触发熔断停止，长任务在同一 Run 内进入下一段并完成。
func TestCircuitE1SameRunRecoversAndAutoContinues(t *testing.T) {
	var h *autoTaskHarness
	var probeCalls atomic.Int32
	m := &circuitE2EModel{}
	m.script = func(ctx context.Context, turn int, _ []*schema.Message) (*schema.Message, error) {
		rc, _ := tools.RunContextFrom(ctx)
		switch turn {
		case 1:
			return autoTaskToolCall("create", "TaskCreate", `{"subject":"自愈任务"}`), nil
		case 2:
			items, err := h.tasks.List(ctx, rc.RunID)
			if err != nil || len(items) != 1 {
				return nil, fmt.Errorf("items after create = %+v, err=%v", items, err)
			}
			return itemStatusCall("start", items[0].ID, storage.WorkItemInProgress), nil
		case 3, 4, 5:
			return autoTaskToolCall(fmt.Sprintf("fail-a-%d", turn), "shell_exec", `{"command":"A"}`), nil
		case 6:
			return autoTaskToolCall("success-b", "shell_exec", `{"command":"B"}`), nil
		case 7:
			return schema.AssistantMessage("第一阶段尝试后已切换方案，继续推进。", nil), nil
		case 8:
			items, err := h.tasks.List(ctx, rc.RunID)
			if err != nil || len(items) != 1 {
				return nil, fmt.Errorf("items in segment 2 = %+v, err=%v", items, err)
			}
			return itemStatusCall("finish-item", items[0].ID, storage.WorkItemCompleted), nil
		case 9:
			return autoTaskToolCall("complete", "TaskComplete", `{"summary":"自愈完成","evidence":"方案 B 执行成功"}`), nil
		default:
			return schema.AssistantMessage("全部完成。", nil), nil
		}
	}
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) { return m, nil }
	})
	bindCircuitWorkspace(t, h)
	registerCircuitShell(t, h, &probeCalls)

	_, assistant, done, err := NewDesktopChatRunner(h.engine).Run(t.Context(), h.conversation.ID, "完成自愈任务", "p::m", h.preset.ID, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	runs, err := h.runRepo.ListByConversation(t.Context(), h.conversation.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != assistant.RunID {
		t.Fatalf("expected single Run, got %+v, err=%v", runs, err)
	}
	if probeCalls.Load() != 4 {
		t.Fatalf("shell calls = %d, want 4 (3 fail A + 1 success B), must not be pre-blocked", probeCalls.Load())
	}
	if task := onlyAutoTask(t, h); task.State != storage.ConversationTaskCompleted {
		t.Fatalf("task after same-run recovery = %+v, want completed", task)
	}
}

// E2：同 Run 内无进展累计 3 次失败后正常段末暂停一次，Run 与任务状态口径一致且不执行第 4 次。
func TestCircuitE2NoProgressCircuitStopsAtCheckpoint(t *testing.T) {
	var h *autoTaskHarness
	var probeCalls atomic.Int32
	m := &circuitE2EModel{}
	m.script = func(ctx context.Context, turn int, _ []*schema.Message) (*schema.Message, error) {
		rc, _ := tools.RunContextFrom(ctx)
		switch turn {
		case 1:
			return autoTaskToolCall("create", "TaskCreate", `{"subject":"无进展任务"}`), nil
		case 2:
			items, err := h.tasks.List(ctx, rc.RunID)
			if err != nil || len(items) != 1 {
				return nil, fmt.Errorf("items = %+v, err=%v", items, err)
			}
			return itemStatusCall("start", items[0].ID, storage.WorkItemInProgress), nil
		case 3, 4, 5:
			return autoTaskToolCall(fmt.Sprintf("fail-%d", turn), "shell_exec", `{"command":"A"}`), nil
		default:
			return schema.AssistantMessage("尝试多次仍未成功，等待指示。", nil), nil
		}
	}
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) { return m, nil }
	})
	bindCircuitWorkspace(t, h)
	registerCircuitShell(t, h, &probeCalls)

	_, assistant, done, err := NewDesktopChatRunner(h.engine).Run(t.Context(), h.conversation.ID, "执行无进展任务", "p::m", h.preset.ID, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusDone || result.Err != nil || result.FailureCode != storage.RunFailureNone {
		t.Fatalf("circuit should end Run done without model failure code: %+v", result)
	}
	storedRun, err := h.runRepo.Get(t.Context(), assistant.RunID)
	if err != nil || storedRun.Status != storage.RunDone || storedRun.FailureCode != "" || storedRun.StopReason != "" {
		t.Fatalf("stored run = %+v, err=%v", storedRun, err)
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskReady || task.StopReason != storage.RunStopNoProgress || task.LatestRunID != assistant.RunID {
		t.Fatalf("task terminal = %+v", task)
	}
	if probeCalls.Load() != 3 {
		t.Fatalf("shell executed %d times, want exactly 3 (no pre-execution guard block)", probeCalls.Load())
	}
	review, err := h.taskRepo.ReviewOperations(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	proj := workitem.ProjectRecoveryWithReview(task, nil, nil, storedRun, &review)
	if review.CircuitBreaker != storage.RunFailureOperationFailedRepeated || proj.Kind != workitem.RecoveryInspectFailure ||
		proj.ReasonCode != string(storage.RunFailureOperationFailedRepeated) ||
		slices.Contains(proj.AllowedActions, workitem.TaskActionContinue) ||
		!slices.Contains(proj.AllowedActions, workitem.TaskActionSupplement) ||
		!slices.Contains(proj.AllowedActions, workitem.TaskActionViewRun) || !slices.Contains(proj.AllowedActions, workitem.TaskActionEnd) {
		t.Fatalf("circuit review/projection = %+v / %+v", review, proj)
	}
}

// E3 + E7：关闭诊断轨迹后，补充信息认领新 Run 不继承旧熔断，真实 TaskComplete 成功，轨迹始终无记录且重启恢复不改写结果。
func TestCircuitE3AndE7SupplementRunCompletesWithoutTrajectory(t *testing.T) {
	var h *autoTaskHarness
	var probeCalls atomic.Int32
	var completeToolText string
	m := &circuitE2EModel{}
	m.script = func(ctx context.Context, turn int, msgs []*schema.Message) (*schema.Message, error) {
		rc, _ := tools.RunContextFrom(ctx)
		switch turn {
		case 1:
			return autoTaskToolCall("create", "TaskCreate", `{"subject":"跨 Run 治愈"}`), nil
		case 2:
			items, err := h.tasks.List(ctx, rc.RunID)
			if err != nil || len(items) != 1 {
				return nil, fmt.Errorf("items = %+v, err=%v", items, err)
			}
			return itemStatusCall("start", items[0].ID, storage.WorkItemInProgress), nil
		case 3, 4, 5:
			return autoTaskToolCall(fmt.Sprintf("fail-%d", turn), "shell_exec", `{"command":"A"}`), nil
		case 6:
			return schema.AssistantMessage("第一轮多次失败，暂停。", nil), nil
		case 7:
			return autoTaskToolCall("run-b", "shell_exec", `{"command":"B"}`), nil
		case 8:
			items, err := h.tasks.List(ctx, rc.RunID)
			if err != nil || len(items) != 1 {
				return nil, fmt.Errorf("items run2 = %+v, err=%v", items, err)
			}
			return itemStatusCall("finish", items[0].ID, storage.WorkItemCompleted), nil
		case 9:
			return autoTaskToolCall("complete", "TaskComplete", `{"summary":"第二轮已完成","evidence":"方案 B 成功验证"}`), nil
		default:
			completeToolText = lastCircuitToolText(msgs)
			return schema.AssistantMessage("全部完成。", nil), nil
		}
	}
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) { return m, nil }
	})
	bindCircuitWorkspace(t, h)
	registerCircuitShell(t, h, &probeCalls)
	runner := NewDesktopChatRunner(h.engine)

	_, first, done1, err := runner.Run(t.Context(), h.conversation.ID, "开始任务", "p::m", h.preset.ID, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if r1 := waitAutoTaskResult(t, done1); r1.Status != storage.StatusDone || r1.FailureCode != storage.RunFailureNone {
		t.Fatalf("run1 result = %+v", r1)
	}
	paused := onlyAutoTask(t, h)
	if paused.StopReason != storage.RunStopNoProgress {
		t.Fatalf("run1 task stop = %+v", paused)
	}
	traj := storage.NewTrajectoryRepo(h.db)
	if records, err := traj.ListByRun(t.Context(), first.RunID); err != nil || len(records) != 0 {
		t.Fatalf("unexpected trajectory records: %v, err=%v", records, err)
	}
	if n, err := h.runRepo.RecoverInterrupted(t.Context()); err != nil || n != 0 {
		t.Fatalf("RecoverInterrupted runs = %d, err=%v", n, err)
	}
	if n, err := h.taskRepo.RecoverInterrupted(t.Context()); err != nil || n != 0 {
		t.Fatalf("RecoverInterrupted tasks = %d, err=%v", n, err)
	}
	stillPaused := onlyAutoTask(t, h)
	if stillPaused.State != storage.ConversationTaskReady || stillPaused.StopReason != storage.RunStopNoProgress {
		t.Fatalf("recovery changed circuit-paused task: %+v", stillPaused)
	}

	_, second, done2, err := runner.Run(t.Context(), h.conversation.ID, "补充指令：换用方案 B 验证后交付", "p::m", h.preset.ID, RunOptions{
		TaskContinuation: &RunTaskContinuation{
			TaskID: stillPaused.ID, ExpectedRevision: stillPaused.Revision,
			RequestID: "e3-supplement", Action: storage.TaskContinuationActionSupplement,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r2 := waitAutoTaskResult(t, done2); r2.Status != storage.StatusDone || r2.Err != nil {
		t.Fatalf("run2 result = %+v", r2)
	}
	if !strings.Contains(completeToolText, `"completion"`) || strings.Contains(completeToolText, "任务完成失败") {
		t.Fatalf("TaskComplete was not accepted in new Run: %q", completeToolText)
	}
	finalTask := onlyAutoTask(t, h)
	if finalTask.State != storage.ConversationTaskCompleted || finalTask.LatestRunID != second.RunID {
		t.Fatalf("final task = %+v, want completed with second Run", finalTask)
	}
	if _, err := h.runRepo.RecoverInterrupted(t.Context()); err != nil {
		t.Fatal(err)
	}
	if after := onlyAutoTask(t, h); after.State != storage.ConversationTaskCompleted {
		t.Fatalf("RecoverInterrupted reopened completed task: %+v", after)
	}
	for _, runID := range []string{first.RunID, second.RunID} {
		if records, err := traj.ListByRun(t.Context(), runID); err != nil || len(records) != 0 {
			t.Fatalf("trajectory enabled unexpectedly for %s: %d, %v", runID, len(records), err)
		}
	}
}

// E4：未解除熔断下相同参数反复 TaskComplete 被拒，失败文本确定且不产生业务操作行，第 4 个相同批次由 toolLoopGuard 终止。
func TestCircuitE4RepeatedTaskCompleteRejectedWithoutBusinessOps(t *testing.T) {
	var h *autoTaskHarness
	m := &circuitE2EModel{}
	m.script = func(ctx context.Context, turn int, msgs []*schema.Message) (*schema.Message, error) {
		rc, _ := tools.RunContextFrom(ctx)
		switch turn {
		case 1:
			return autoTaskToolCall("create", "TaskCreate", `{"subject":"熔断中重复提交"}`), nil
		case 2:
			items, err := h.tasks.List(ctx, rc.RunID)
			if err != nil || len(items) != 1 {
				return nil, fmt.Errorf("items = %+v, err=%v", items, err)
			}
			return itemStatusCall("done", items[0].ID, storage.WorkItemCompleted), nil
		case 3, 4, 5:
			return autoTaskToolCall(fmt.Sprintf("fail-%d", turn), "shell_exec", `{"command":"A"}`), nil
		default:
			if turn >= 7 {
				last := lastCircuitToolText(msgs)
				if !strings.Contains(last, "任务完成失败") || !strings.Contains(last, "已停止自动推进") {
					return nil, fmt.Errorf("expected circuit rejection for TaskComplete at turn %d, got: %q", turn, last)
				}
			}
			return autoTaskToolCall(fmt.Sprintf("complete-%d", turn), "TaskComplete", `{"summary":"强行完成","evidence":"未验证"}`), nil
		}
	}
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) { return m, nil }
	})
	bindCircuitWorkspace(t, h)
	var probeCalls atomic.Int32
	registerCircuitShell(t, h, &probeCalls)

	_, _, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "重复提交测试", "p::m", h.preset, RunOptions{maxIterations: 30})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if m.turn != 9 || result.FailureCode != storage.RunFailureNoProgress || result.StopReason != storage.RunStopNoProgress {
		t.Fatalf("turn=%d result=%+v, want turn 9 and no_progress", m.turn, result)
	}
	task := onlyAutoTask(t, h)
	ops, err := h.taskRepo.ListOperations(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range ops {
		if op.ToolName == "TaskComplete" {
			t.Fatalf("TaskComplete created a business operation row: %+v", op)
		}
	}
	if probeCalls.Load() != 3 {
		t.Fatalf("shell calls = %d, want 3", probeCalls.Load())
	}
}

// E5：同一 Shell 参数与相同确定性失败文本重复执行，仍按既有 4 个相同批次触发 no_progress（提示文案未破坏批次哈希）。
func TestCircuitE5ShellFailureTextPreservesToolLoopGuard(t *testing.T) {
	m := &circuitE2EModel{}
	m.script = func(_ context.Context, turn int, _ []*schema.Message) (*schema.Message, error) {
		if turn == 1 {
			return autoTaskToolCall("create", "TaskCreate", `{"subject":"重复失败命令"}`), nil
		}
		return autoTaskToolCall(fmt.Sprintf("shell-%d", turn), "shell_exec", `{"command":"exit 1"}`), nil
	}
	h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) { return m, nil }
	})
	bindCircuitWorkspace(t, h)
	var shellCalls atomic.Int32
	shellTool, err := utils.InferTool("shell_exec", "deterministic shell failure", func(ctx context.Context, _ struct {
		Command string `json:"command"`
	}) (string, error) {
		shellCalls.Add(1)
		tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "命令非零退出"})
		return "exit status 1\n（固定失败提示文本）", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.registry.Register(tools.Entry{Name: "shell_exec", Identity: "builtin:shell_exec", Tool: shellTool, Risk: tools.RiskLow, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	h.preset.Tools = append(h.preset.Tools, "shell_exec")

	_, _, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "执行失败命令", "p::m", h.preset, RunOptions{maxIterations: 30})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if m.turn != 5 || result.FailureCode != storage.RunFailureNoProgress || shellCalls.Load() != 4 {
		t.Fatalf("turn=%d shellCalls=%d result=%+v, want turn 5 / 4 calls and no_progress", m.turn, shellCalls.Load(), result)
	}
	task := onlyAutoTask(t, h)
	review, err := h.taskRepo.ReviewOperations(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if review.CircuitBreaker != storage.RunFailureOperationFailedRepeated {
		t.Fatalf("4 shell failures in current Run should still be current circuit: %+v", review)
	}
}

// E6：Goal / Plan 来源任务即使传入当前 CircuitBreaker review，仍走专属恢复入口而非对话紧凑中断卡。
func TestCircuitE6GoalAndPlanSourcesKeepDedicatedRecovery(t *testing.T) {
	review := &storage.TaskOperationReviewDecision{CircuitBreaker: storage.RunFailureOperationFailedRepeated, AllowSupplement: true}
	goal := &storage.ConversationTask{ID: "g-task", Source: storage.ConversationTaskSourceGoal, State: storage.ConversationTaskReady}
	if p := workitem.ProjectRecoveryWithReview(goal, nil, nil, nil, review); p.Kind != workitem.RecoveryViewGoal || p.ReasonCode == string(review.CircuitBreaker) {
		t.Fatalf("goal circuit projection = %+v", p)
	}
	plan := &storage.ConversationTask{ID: "p-task", Source: storage.ConversationTaskSourcePlan, State: storage.ConversationTaskReady}
	if p := workitem.ProjectRecoveryWithReview(plan, nil, nil, nil, review); p.Kind != workitem.RecoveryAwaitPlan || p.ReasonCode == string(review.CircuitBreaker) {
		t.Fatalf("plan circuit projection = %+v", p)
	}
}
