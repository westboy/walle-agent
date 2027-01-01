package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workitem"
	"walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type queueModelCall struct {
	index    int
	lastUser string
	allText  string
}

type chatQueueTestModel struct {
	mu      sync.Mutex
	calls   []queueModelCall
	handler func(ctx context.Context, call queueModelCall) (*schema.Message, error)
}

func (m *chatQueueTestModel) record(messages []*schema.Message) queueModelCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	call := queueModelCall{index: len(m.calls) + 1}
	for _, msg := range messages {
		call.allText += "\n" + msg.Content
		if msg.Role == schema.User {
			call.lastUser = msg.Content
		}
	}
	m.calls = append(m.calls, call)
	return call
}

func (m *chatQueueTestModel) Generate(ctx context.Context, in []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	call := m.record(in)
	if m.handler != nil {
		return m.handler(ctx, call)
	}
	return &schema.Message{Role: schema.Assistant, Content: "answer"}, nil
}

func (m *chatQueueTestModel) Stream(ctx context.Context, in []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *chatQueueTestModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *chatQueueTestModel) snapshotCalls() []queueModelCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]queueModelCall(nil), m.calls...)
}

type chatQueueFixture struct {
	chat     *ChatService
	engine   *agent.Engine
	manager  *agent.ChatQueueManager
	repo     *storage.ChatInputQueueRepo
	runs     *storage.RunRepo
	msgs     *storage.MessageRepo
	db       *storage.DB
	planRepo *storage.PlanRepo
	root     string
	bus      *eventbus.Bus
	life     *lifecycle.Manager
	conv     *storage.Conversation
	model    *chatQueueTestModel
}

func newChatQueueFixture(t *testing.T, chatModel *chatQueueTestModel) *chatQueueFixture {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	policy := testTaskPolicy()
	bus, life := eventbus.New(256), lifecycle.New()
	convRepo, msgRepo := storage.NewConversationRepo(db), storage.NewMessageRepo(db)
	runRepo := storage.NewRunRepo(db, policy)
	workItems, taskRepo := storage.NewWorkItemRepo(db, policy), storage.NewConversationTaskRepo(db, policy)
	planRepo, goalRepo := storage.NewPlanRepo(db, policy), storage.NewGoalRepo(db)

	root := t.TempDir()
	project, err := workspace.NewManager(storage.NewProjectRepo(db), convRepo).OpenProject(t.Context(), root, "队列项目")
	if err != nil {
		t.Fatal(err)
	}
	conv, err := workspace.NewManager(storage.NewProjectRepo(db), convRepo).CreateProjectConversation(t.Context(), project.ID, &storage.Conversation{
		Title: "队列会话", ModelID: agent.MakeModelRef("p", "m"), PresetID: "standard",
	})
	if err != nil {
		t.Fatal(err)
	}

	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo, RunRepo: runRepo,
		UsageRepo: storage.NewUsageRepo(db), ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(bus),
		WorkTasks: workitem.NewManager(workItems, bus), TaskRepo: taskRepo, Lifecycle: life,
		ModelFactory:               func(string, string) (model.ToolCallingChatModel, error) { return chatModel, nil },
		EnableConversationProgress: true,
	})
	chat := NewChatServiceWithPlanGuard(engine, convRepo, msgRepo, workspace.NewResolver(convRepo, root), planRepo, life)
	ConfigureDesktopChatRunner(chat, agent.NewDesktopChatRunner(engine))
	ConfigureConversationTasks(chat, taskRepo, bus, runRepo)
	ConfigureChatGoalGuard(chat, goalRepo)

	queueRepo := storage.NewChatInputQueueRepo(db, msgRepo)
	queueManager := ConfigureChatQueueService(chat, queueRepo, runRepo, planRepo, goalRepo, life, bus)
	t.Cleanup(func() {
		queueManager.BeginStop(context.Background())
		life.BeginStop(context.Background())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = life.Wait(ctx)
	})
	return &chatQueueFixture{
		chat: chat, engine: engine, manager: queueManager, repo: queueRepo, db: db, planRepo: planRepo,
		runs: runRepo, msgs: msgRepo, root: root, bus: bus, life: life, conv: conv, model: chatModel,
	}
}

func dumpQueueDebug(f *chatQueueFixture) string {
	snap, err := f.repo.GetSnapshot(context.Background(), f.conv.ID)
	runs, _ := f.runs.ListByConversation(context.Background(), f.conv.ID)
	runSummary := ""
	for _, r := range runs {
		runSummary += string(r.Status) + "/" + string(r.FailureCode) + "/" + string(r.StopReason) + " "
	}
	tasks, _ := f.chat.taskRepo.List(context.Background(), f.conv.ID, true)
	taskSummary := ""
	for _, task := range tasks {
		taskSummary += fmt.Sprintf("{id=%s state=%s status=%s active=%s latest=%s rev=%d stop=%s} ", task.ID, task.State, task.Status, task.ActiveRunID, task.LatestRunID, task.Revision, task.StopReason)
	}
	return fmt.Sprintf("snap=%+v err=%v runs=[%s] tasks=[%s] callsCount=%d", snap, err, runSummary, taskSummary, len(f.model.snapshotCalls()))
}

func waitQueueCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !cond() {
		t.Fatalf("timeout waiting for: %s", desc)
	}
}

func TestChatQueueAutoSerializesAndHidesUndispatchedItems(t *testing.T) {
	startedFirst := make(chan struct{})
	releaseFirst := make(chan struct{})
	m := &chatQueueTestModel{}
	var once sync.Once
	m.handler = func(ctx context.Context, call queueModelCall) (*schema.Message, error) {
		if call.index == 1 {
			once.Do(func() { close(startedFirst) })
			select {
			case <-releaseFirst:
				return &schema.Message{Role: schema.Assistant, Content: "first done"}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return &schema.Message{Role: schema.Assistant, Content: "reply:" + call.lastUser}, nil
	}
	f := newChatQueueFixture(t, m)

	first, err := f.chat.SubmitChatInput(ChatInputSubmitInput{ConversationID: f.conv.ID, RequestID: "q-a", Delivery: "auto", Content: "A", ModelRef: f.conv.ModelID})
	if err != nil || !first.OK || first.Disposition != "started" {
		t.Fatalf("first submit = %+v, %v", first, err)
	}
	<-startedFirst

	second, err := f.chat.SubmitChatInput(ChatInputSubmitInput{ConversationID: f.conv.ID, RequestID: "q-b", Delivery: "auto", Content: "B", ModelRef: f.conv.ModelID})
	if err != nil || !second.OK || second.Disposition != "queued" {
		t.Fatalf("second submit = %+v, %v", second, err)
	}
	third, err := f.chat.SubmitChatInput(ChatInputSubmitInput{ConversationID: f.conv.ID, RequestID: "q-c", Delivery: "auto", Content: "C", ModelRef: f.conv.ModelID})
	if err != nil || !third.OK || third.Disposition != "queued" {
		t.Fatalf("third submit = %+v, %v", third, err)
	}
	// B/C 未派发前不得进入正式消息或模型历史。
	msgs, err := f.msgs.ListByConversation(t.Context(), f.conv.ID)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("queued items must not write messages early: %d %v", len(msgs), err)
	}

	close(releaseFirst)
	waitQueueCondition(t, 10*time.Second, "all three queued messages complete", func() bool {
		msgs, err := f.msgs.ListByConversation(t.Context(), f.conv.ID)
		if err != nil || len(msgs) != 6 {
			return false
		}
		for _, msg := range msgs {
			if msg.Message.Status != storage.StatusDone {
				return false
			}
		}
		snap, err := f.repo.GetSnapshot(t.Context(), f.conv.ID)
		return err == nil && len(snap.Items) == 0
	})

	calls := m.snapshotCalls()
	if len(calls) != 3 || calls[0].lastUser != "A" || calls[1].lastUser != "B" || calls[2].lastUser != "C" {
		t.Fatalf("model execution order mismatch: %+v", calls)
	}
	// B 不应在 A 完成前的模型上下文里出现；C 能看到 B 的回答。
	if containsQueueText(calls[1].allText, "\nC") || !containsQueueText(calls[2].allText, "reply:B") {
		t.Fatalf("context visibility mismatch: %+v", calls)
	}
}

func containsQueueText(haystack, needle string) bool {
	return strings.Contains(haystack, needle)
}

func TestChatQueueConsecutiveSteerOnlyCancelsOriginalTarget(t *testing.T) {
	aStarted := make(chan struct{})
	m := &chatQueueTestModel{}
	m.handler = func(ctx context.Context, call queueModelCall) (*schema.Message, error) {
		switch call.index {
		case 1:
			close(aStarted)
			// 模拟安全收尾延迟，让用户连续两次插话都在同一目标 Run 上被接收。
			select {
			case <-ctx.Done():
				select {
				case <-time.After(200 * time.Millisecond):
				case <-time.After(1 * time.Second):
				}
				return nil, ctx.Err()
			}
		default:
			return &schema.Message{Role: schema.Assistant, Content: "handled:" + call.lastUser}, nil
		}
	}
	f := newChatQueueFixture(t, m)
	defer func() {
		if t.Failed() {
			t.Log(dumpQueueDebug(f))
		}
	}()

	a, err := f.chat.SubmitChatInput(ChatInputSubmitInput{ConversationID: f.conv.ID, RequestID: "steer-a", Content: "原始任务", ModelRef: f.conv.ModelID})
	if err != nil || a.Disposition != "started" {
		t.Fatalf("submit A: %+v %v", a, err)
	}
	<-aStarted

	s1, err := f.chat.SubmitChatInput(ChatInputSubmitInput{
		ConversationID: f.conv.ID, RequestID: "steer-s1", Delivery: "steer", Content: "S1 不要改后端",
		ExpectedActiveRunID: a.RunID, ModelRef: f.conv.ModelID,
	})
	if err != nil || !s1.OK {
		t.Fatalf("submit S1: %+v %v", s1, err)
	}
	s2, err := f.chat.SubmitChatInput(ChatInputSubmitInput{
		ConversationID: f.conv.ID, RequestID: "steer-s2", Delivery: "steer", Content: "S2 前端不加依赖",
		ExpectedActiveRunID: a.RunID, ModelRef: f.conv.ModelID,
	})
	if err != nil || !s2.OK {
		t.Fatalf("submit S2 (both must share original target A): %+v %v", s2, err)
	}

	waitQueueCondition(t, 15*time.Second, "S1 and S2 each execute once", func() bool {
		calls := m.snapshotCalls()
		snap, _ := f.repo.GetSnapshot(t.Context(), f.conv.ID)
		runs, err := f.runs.ListByConversation(t.Context(), f.conv.ID)
		if err != nil || len(calls) != 3 || len(snap.Items) != 0 || len(runs) != 3 {
			return false
		}
		for _, run := range runs {
			if run.Status == storage.RunRunning || run.Status == storage.RunPending {
				return false
			}
		}
		return true
	})

	runs, err := f.runs.ListByConversation(t.Context(), f.conv.ID)
	if err != nil || len(runs) != 3 {
		t.Fatalf("expected exactly 3 materialized runs: %d %v", len(runs), err)
	}
	statusByID := map[string]string{}
	for _, r := range runs {
		statusByID[r.ID] = r.Status
	}
	if statusByID[a.RunID] != storage.RunCancelled {
		t.Fatalf("target A must be cancelled, got %s", statusByID[a.RunID])
	}
	// 只有 A 是 cancelled，S1 的 Run 不能被 S2 误取消。
	cancelledOthers := 0
	for id, st := range statusByID {
		if id != a.RunID && st != storage.RunDone {
			cancelledOthers++
		}
	}
	if cancelledOthers != 0 {
		t.Fatalf("batch follow-up cancelled S1 run: %+v", statusByID)
	}
	calls := m.snapshotCalls()
	if calls[1].lastUser != "S1 不要改后端" || calls[2].lastUser != "S2 前端不加依赖" {
		t.Fatalf("steer order mismatch: %+v", calls)
	}
	// 消息终态落库顺序必须与派发顺序一致。
	msgs, err := f.msgs.ListByConversation(t.Context(), f.conv.ID)
	if err != nil || len(msgs) != 6 || msgs[2].Message.ID == "" || msgs[4].Message.ID == "" {
		t.Fatalf("unexpected materialized message pairs: %d %v", len(msgs), err)
	}
}

func TestChatQueueUserStopPausesAndResumeContinues(t *testing.T) {
	aStarted := make(chan struct{})
	m := &chatQueueTestModel{}
	m.handler = func(ctx context.Context, call queueModelCall) (*schema.Message, error) {
		if call.index == 1 {
			close(aStarted)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return &schema.Message{Role: schema.Assistant, Content: "after resume"}, nil
	}
	f := newChatQueueFixture(t, m)
	defer func() {
		if t.Failed() {
			t.Log(dumpQueueDebug(f))
		}
	}()
	a, err := f.chat.SubmitChatInput(ChatInputSubmitInput{ConversationID: f.conv.ID, RequestID: "stop-a", Content: "A", ModelRef: f.conv.ModelID})
	if err != nil || a.Disposition != "started" {
		t.Fatalf("submit A: %+v %v", a, err)
	}
	<-aStarted
	if _, err := f.chat.SubmitChatInput(ChatInputSubmitInput{ConversationID: f.conv.ID, RequestID: "stop-b", Content: "B", ModelRef: f.conv.ModelID}); err != nil {
		t.Fatal(err)
	}
	stopRes, err := f.chat.StopChatQueueCurrent(StopChatQueueCurrentInput{ConversationID: f.conv.ID, ExpectedActiveRunID: a.RunID})
	if err != nil || !stopRes.OK || stopRes.Snapshot == nil || !stopRes.Snapshot.Paused || stopRes.Snapshot.PauseReason != "user_cancelled" {
		t.Fatalf("stop current: %+v %v", stopRes, err)
	}
	waitQueueCondition(t, 5*time.Second, "A cancelled", func() bool {
		run, err := f.runs.Get(t.Context(), a.RunID)
		return err == nil && run.Status == storage.RunCancelled
	})
	time.Sleep(300 * time.Millisecond)
	if len(m.snapshotCalls()) != 1 {
		t.Fatal("queued B must not run while user-stop paused")
	}

	snap, err := f.chat.GetChatQueue(f.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.chat.SetChatQueuePaused(SetChatQueuePausedInput{ConversationID: f.conv.ID, ExpectedQueueRevision: snap.Revision, Paused: false}); err != nil {
		t.Fatal(err)
	}
	waitQueueCondition(t, 8*time.Second, "B runs after resume", func() bool { return len(m.snapshotCalls()) == 2 })
	if m.snapshotCalls()[1].lastUser != "B" {
		t.Fatalf("expected B after resume: %+v", m.snapshotCalls())
	}
}

func TestChatQueuePositionActions(t *testing.T) {
	names := func(in []string) string {
		out := ""
		for i, s := range in {
			if i > 0 {
				out += ","
			}
			out += s
		}
		return out
	}
	autoA := storage.ChatQueueItem{ID: "a", Delivery: storage.ChatQueueDeliveryAuto, State: storage.ChatQueueItemQueued}
	autoB := storage.ChatQueueItem{ID: "b", Delivery: storage.ChatQueueDeliveryAuto, State: storage.ChatQueueItemQueued}
	steer := storage.ChatQueueItem{ID: "s", Delivery: storage.ChatQueueDeliverySteer, State: storage.ChatQueueItemQueued}

	if got := names(chatQueuePositionActions([]storage.ChatQueueItem{autoA}, autoA)); got != "edit,delete" {
		t.Fatalf("single item actions = %q, want edit,delete", got)
	}
	pair := []storage.ChatQueueItem{autoA, autoB}
	if got := names(chatQueuePositionActions(pair, autoA)); got != "down,edit,delete" {
		t.Fatalf("first of two actions = %q", got)
	}
	if got := names(chatQueuePositionActions(pair, autoB)); got != "up,top,edit,delete" {
		t.Fatalf("second of two actions = %q", got)
	}
	mixed := []storage.ChatQueueItem{steer, autoA}
	if got := names(chatQueuePositionActions(mixed, autoA)); got != "edit,delete" {
		t.Fatalf("auto head behind steer must not offer top = %q", got)
	}
	locked := autoA
	locked.State = storage.ChatQueueItemStarting
	if got := chatQueuePositionActions([]storage.ChatQueueItem{locked}, locked); len(got) != 0 {
		t.Fatalf("starting item actions = %v, want empty", got)
	}
}

// TestChatQueueFollowsNonQueueForegroundRun 复刻线上场景：
// 先由普通 SendMessage 启动非队列前台 Run，运行期间排入第一条队列消息；该 Run 自然结束后队列必须自动接力。
func TestChatQueueFollowsNonQueueForegroundRun(t *testing.T) {
	startedFirst := make(chan struct{})
	releaseFirst := make(chan struct{})
	m := &chatQueueTestModel{}
	var once sync.Once
	m.handler = func(ctx context.Context, call queueModelCall) (*schema.Message, error) {
		if call.index == 1 {
			once.Do(func() { close(startedFirst) })
			select {
			case <-releaseFirst:
				return &schema.Message{Role: schema.Assistant, Content: "non-queue done"}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return &schema.Message{Role: schema.Assistant, Content: "queued reply:" + call.lastUser}, nil
	}
	f := newChatQueueFixture(t, m)

	first, err := f.chat.SendMessage(f.conv.ID, "first manual", f.conv.ModelID, f.conv.PresetID, "")
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	<-startedFirst

	sub, err := f.chat.SubmitChatInput(ChatInputSubmitInput{
		ConversationID: f.conv.ID, RequestID: "q-after-manual", Delivery: "auto",
		Content: "queued while manual running", ModelRef: f.conv.ModelID,
	})
	if err != nil || !sub.OK || sub.Disposition != "queued" {
		t.Fatalf("submit while manual running = %+v, %v", sub, err)
	}

	close(releaseFirst)
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		msgs, _ := f.msgs.ListByConversation(t.Context(), f.conv.ID)
		if len(msgs) >= 4 {
			allDone := true
			for _, msg := range msgs {
				if msg.Message.Status != "done" {
					allDone = false
				}
			}
			if allDone {
				t.Logf("non-queue run %s followed by queued run ok", first.RunID)
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("queued item did not auto-run after non-queue run finished: %s", dumpQueueDebug(f))
}

func TestChatQueueRestartPausedSubmitAutoResumes(t *testing.T) {
	m := &chatQueueTestModel{handler: func(ctx context.Context, call queueModelCall) (*schema.Message, error) {
		return &schema.Message{Role: schema.Assistant, Content: "ok:" + call.lastUser}, nil
	}}
	f := newChatQueueFixture(t, m)
	if _, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{
		ConversationID: f.conv.ID, RequestID: "q-before-restart", Content: "before restart", ModelRef: f.conv.ModelID,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	snapBefore, err := f.repo.GetSnapshot(t.Context(), f.conv.ID)
	if err != nil || !snapBefore.Paused || snapBefore.PauseReason != "restart" {
		t.Fatalf("expected real restart pause before submit: snap=%+v err=%v", snapBefore, err)
	}
	sub, err := f.chat.SubmitChatInput(ChatInputSubmitInput{
		ConversationID: f.conv.ID, RequestID: "q-after-restart", Delivery: "auto",
		Content: "after restart", ModelRef: f.conv.ModelID,
	})
	if err != nil || !sub.OK {
		t.Fatalf("submit on restart-paused queue failed: %+v, %v", sub, err)
	}
	waitQueueCondition(t, 5*time.Second, "restart-paused items complete", func() bool {
		snap, _ := f.repo.GetSnapshot(t.Context(), f.conv.ID)
		return snap != nil && !snap.Paused && len(snap.Items) == 0 && len(m.snapshotCalls()) == 2
	})
}

func TestChatQueueManualPausedSubmitKeepsPausedWithHint(t *testing.T) {
	m := &chatQueueTestModel{handler: func(ctx context.Context, call queueModelCall) (*schema.Message, error) {
		return &schema.Message{Role: schema.Assistant, Content: "ok:" + call.lastUser}, nil
	}}
	f := newChatQueueFixture(t, m)
	if _, err := f.repo.SetPaused(t.Context(), storage.SetChatQueuePausedInput{ConversationID: f.conv.ID, Paused: true}); err != nil {
		t.Fatal(err)
	}
	sub, err := f.chat.SubmitChatInput(ChatInputSubmitInput{
		ConversationID: f.conv.ID, RequestID: "q-manual-paused", Delivery: "auto",
		Content: "hold until resumed", ModelRef: f.conv.ModelID,
	})
	if err != nil || !sub.OK || sub.Disposition != "queued" || sub.Message == "" {
		t.Fatalf("manual-paused submit should queue with hint = %+v, %v", sub, err)
	}
	time.Sleep(150 * time.Millisecond)
	if len(m.snapshotCalls()) != 0 {
		t.Fatalf("manual-paused queue must not auto-dispatch: %d", len(m.snapshotCalls()))
	}
}

func TestChatQueueModelFailureDoesNotPauseEmptyQueue(t *testing.T) {
	m := &chatQueueTestModel{handler: func(ctx context.Context, call queueModelCall) (*schema.Message, error) {
		if call.lastUser == "bad-1" {
			return nil, errors.New("当前供应商已停用，请重新选择模型")
		}
		return &schema.Message{Role: schema.Assistant, Content: "ok:" + call.lastUser}, nil
	}}
	f := newChatQueueFixture(t, m)

	sub, err := f.chat.SubmitChatInput(ChatInputSubmitInput{
		ConversationID: f.conv.ID, RequestID: "q-fail-single", Delivery: "auto",
		Content: "bad-1", ModelRef: f.conv.ModelID,
	})
	if err != nil || !sub.OK {
		t.Fatalf("submit bad-1 failed: %+v %v", sub, err)
	}
	waitQueueCondition(t, 5*time.Second, "bad-1 materializes", func() bool {
		item, err := f.repo.GetItem(t.Context(), f.conv.ID, sub.ItemID)
		return err == nil && item.State == storage.ChatQueueItemStarted && item.RunID != ""
	})
	materialized, err := f.repo.GetItem(t.Context(), f.conv.ID, sub.ItemID)
	if err != nil {
		t.Fatal(err)
	}
	sub.RunID = materialized.RunID
	waitQueueCondition(t, 5*time.Second, "bad-1 run reaches failed", func() bool {
		run, err := f.runs.Get(t.Context(), sub.RunID)
		return err == nil && run.Status == storage.RunFailed && !f.engine.IsBusy(f.conv.ID)
	})
	// 给调度器终态核对留出执行窗口，确保失败处理确实已经跑过且没有留下失败暂停。
	time.Sleep(400 * time.Millisecond)
	snap, err := f.repo.GetSnapshot(t.Context(), f.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Paused {
		t.Fatalf("empty queue must not enter failure pause after single model error: %+v", snap)
	}

	next, err := f.chat.SubmitChatInput(ChatInputSubmitInput{
		ConversationID: f.conv.ID, RequestID: "q-after-single-fail", Delivery: "auto",
		Content: "good-after-fail", ModelRef: f.conv.ModelID,
	})
	if err != nil || !next.OK || next.Disposition != "started" {
		t.Fatalf("next message after single model failure must start immediately: %+v %v", next, err)
	}
	waitQueueCondition(t, 5*time.Second, "good-after-fail completes", func() bool {
		run, err := f.runs.Get(t.Context(), next.RunID)
		return err == nil && run.Status == storage.RunDone && !f.engine.IsBusy(f.conv.ID)
	})
}

func TestChatQueueFailurePausesRemainingItemsOnly(t *testing.T) {
	m := &chatQueueTestModel{handler: func(ctx context.Context, call queueModelCall) (*schema.Message, error) {
		return nil, errors.New("当前供应商已停用，请重新选择模型")
	}}
	f := newChatQueueFixture(t, m)

	// 先预置 1 条在队列中但暂停，入队满 3 条后恢复，确保 3 条同时在队列里，第一条启动后还有 2 条剩余。
	if _, err := f.repo.SetPaused(t.Context(), storage.SetChatQueuePausedInput{ConversationID: f.conv.ID, Paused: true}); err != nil {
		t.Fatal(err)
	}
	for i, content := range []string{"fail-a", "fail-b", "fail-c"} {
		res, err := f.chat.SubmitChatInput(ChatInputSubmitInput{
			ConversationID: f.conv.ID, RequestID: fmt.Sprintf("q-batch-%d", i), Delivery: "auto",
			Content: content, ModelRef: f.conv.ModelID,
		})
		if err != nil || !res.OK {
			t.Fatalf("submit %s failed: %+v %v", content, res, err)
		}
	}
	if _, err := f.manager.SetPaused(t.Context(), storage.SetChatQueuePausedInput{ConversationID: f.conv.ID, Paused: false}); err != nil {
		t.Fatal(err)
	}
	f.manager.Wake(f.conv.ID)

	waitQueueCondition(t, 5*time.Second, "first failure pauses remaining 2 items", func() bool {
		snap, err := f.repo.GetSnapshot(t.Context(), f.conv.ID)
		return err == nil && snap.Paused && snap.PauseReason == "run_failed" && len(snap.Items) == 2
	})
	// 后续两条不能被继续调用模型白跑。
	time.Sleep(400 * time.Millisecond)
	if calls := len(m.snapshotCalls()); calls != 1 {
		t.Fatalf("paused remaining items must not call model, got %d calls", calls)
	}
}

func TestChatQueueItemDTOIncludesEditableExecutionParameters(t *testing.T) {
	dto := toChatQueueItemDTO(storage.ChatQueueItem{ReasoningEffort: "high", ApprovalMode: "strict"})
	if dto.ReasoningEffort != "high" || dto.ApprovalMode != "strict" {
		t.Fatalf("queue DTO must expose editable execution parameters: %+v", dto)
	}
}

func TestChatQueueOriginalSubmitRetryReturnsEditedItemWithoutDispatch(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	m := &chatQueueTestModel{}
	var once sync.Once
	m.handler = func(ctx context.Context, call queueModelCall) (*schema.Message, error) {
		if call.index == 1 {
			once.Do(func() { close(started) })
			select {
			case <-release:
				return &schema.Message{Role: schema.Assistant, Content: "done"}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return &schema.Message{Role: schema.Assistant, Content: "unexpected"}, nil
	}
	f := newChatQueueFixture(t, m)
	first, err := f.chat.SubmitChatInput(ChatInputSubmitInput{ConversationID: f.conv.ID, RequestID: "retry-a", Content: "A", ModelRef: f.conv.ModelID})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	queuedInput := ChatInputSubmitInput{ConversationID: f.conv.ID, RequestID: "retry-b", Content: "B", ModelRef: f.conv.ModelID, ReasoningEffort: "high", ApprovalMode: "strict"}
	queued, err := f.chat.SubmitChatInput(queuedInput)
	if err != nil || !queued.OK {
		t.Fatalf("queue B: %+v %v", queued, err)
	}
	snap, err := f.repo.GetSnapshot(t.Context(), f.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.UpdateItem(t.Context(), storage.UpdateChatQueueItemInput{
		ConversationID: f.conv.ID, ItemID: queued.ItemID, ExpectedQueueRevision: snap.Revision, ExpectedItemRevision: snap.Items[0].Revision,
		Content: "B edited", AttachmentIDs: []string{}, ModelRef: f.conv.ModelID, PresetID: f.conv.PresetID,
	}); err != nil {
		t.Fatal(err)
	}
	retry, err := f.chat.SubmitChatInput(queuedInput)
	if err != nil || !retry.OK || retry.ItemID != queued.ItemID {
		t.Fatalf("original retry must return same item: %+v %v", retry, err)
	}
	if retry.Snapshot == nil || len(retry.Snapshot.Items) != 1 || !strings.Contains(retry.Snapshot.Items[0].ContentPreview, "B edited") {
		t.Fatalf("retry must expose edited current content: %+v", retry.Snapshot)
	}
	if calls := len(m.snapshotCalls()); calls != 1 {
		t.Fatalf("retry must not dispatch, model calls=%d", calls)
	}
	if msgs, err := f.msgs.ListByConversation(t.Context(), f.conv.ID); err != nil || len(msgs) != 2 {
		t.Fatalf("retry must not create messages: %d %v", len(msgs), err)
	}
	close(release)
	waitQueueCondition(t, 10*time.Second, "queued edited item completes", func() bool {
		snap, err := f.repo.GetSnapshot(t.Context(), f.conv.ID)
		return err == nil && len(snap.Items) == 0 && len(m.snapshotCalls()) == 2
	})
	if first.RunID == "" {
		t.Fatal("first run id missing")
	}
}

func TestChatQueueOriginalRetryUsesFrozenRequestIdentity(t *testing.T) {
	started := make(chan struct{})
	m := &chatQueueTestModel{}
	m.handler = func(ctx context.Context, call queueModelCall) (*schema.Message, error) {
		if call.index == 1 {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return &schema.Message{Role: schema.Assistant, Content: "answer"}, nil
	}
	f := newChatQueueFixture(t, m)
	first, err := f.chat.SubmitChatInput(ChatInputSubmitInput{
		ConversationID: f.conv.ID, RequestID: "frozen-request", Content: "原始请求",
	})
	if err != nil || !first.OK {
		t.Fatalf("first submit = %+v, %v", first, err)
	}
	waitQueueCondition(t, 5*time.Second, "first request materializes", func() bool {
		item, err := f.repo.GetItem(t.Context(), f.conv.ID, first.ItemID)
		return err == nil && item.State == storage.ChatQueueItemStarted && item.RunID != ""
	})
	materialized, err := f.repo.GetItem(t.Context(), f.conv.ID, first.ItemID)
	if err != nil {
		t.Fatal(err)
	}
	first.RunID = materialized.RunID
	<-started
	conversations := storage.NewConversationRepo(f.db)
	if err := conversations.SetModel(t.Context(), f.conv.ID, agent.MakeModelRef("p", "changed")); err != nil {
		t.Fatal(err)
	}
	if err := conversations.SetPreset(t.Context(), f.conv.ID, "auto"); err != nil {
		t.Fatal(err)
	}

	replay, err := f.chat.SubmitChatInput(ChatInputSubmitInput{
		ConversationID: f.conv.ID, RequestID: "frozen-request", Content: "原始请求",
	})
	if err != nil || !replay.OK || replay.ItemID != first.ItemID || replay.Disposition != "started" || replay.RunID != first.RunID {
		t.Fatalf("original retry must survive default drift: %+v, %v", replay, err)
	}

	conflict, err := f.chat.SubmitChatInput(ChatInputSubmitInput{
		ConversationID: f.conv.ID, RequestID: "frozen-request", Content: "不同内容", FullAccessSessionID: "missing-session",
	})
	if err != nil || conflict.OK || conflict.ErrorCode != "request_conflict" {
		t.Fatalf("changed payload must conflict before current admission: %+v, %v", conflict, err)
	}
}

func TestChatQueueSteerPrecheckAllowsRunningTargetTask(t *testing.T) {
	f := newChatQueueFixture(t, &chatQueueTestModel{})
	effective, err := f.chat.resolver.Resolve(t.Context(), f.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := f.runs.Prepare(t.Context(), storage.PrepareRunInput{
		ConversationID: f.conv.ID, ProjectID: effective.ProjectID, Content: "历史任务", ModelRef: f.conv.ModelID, Source: storage.RunSourceChat,
		WorkspacePath: effective.Path, WorkspaceMode: effective.Mode, WorkspaceIdentity: effective.Identity,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.runs.Finish(t.Context(), storage.FinishRunInput{
		RunID: legacy.Run.ID, ConversationID: f.conv.ID, AssistantMessageID: legacy.AssistantMessage.ID,
		MessageStatus: storage.StatusDone,
	}); err != nil {
		t.Fatal(err)
	}
	running, err := f.runs.Prepare(t.Context(), storage.PrepareRunInput{
		ConversationID: f.conv.ID, ProjectID: effective.ProjectID, Content: "原始任务", ModelRef: f.conv.ModelID, Source: storage.RunSourceChat,
		WorkspacePath: effective.Path, WorkspaceMode: effective.Mode, WorkspaceIdentity: effective.Identity,
		TaskContinuation: &storage.TaskContinuationInput{LegacyRunID: legacy.Run.ID, RequestID: "running-task"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.SetPaused(t.Context(), storage.SetChatQueuePausedInput{ConversationID: f.conv.ID, Paused: true, Reason: "manual"}); err != nil {
		t.Fatal(err)
	}
	steer, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{
		ConversationID: f.conv.ID, RequestID: "running-task-steer", Delivery: "steer", Content: "补充任务",
		TargetRunID: running.Run.ID, ModelRef: f.conv.ModelID,
	})
	if err != nil {
		t.Fatal(err)
	}
	item, err := f.repo.GetItem(t.Context(), f.conv.ID, steer.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	dispatcher := newChatQueueDispatcher(f.chat)
	continuation, err := dispatcher.continuationFor(t.Context(), *item)
	if err != nil || continuation == nil || continuation.TaskID == "" {
		t.Fatalf("steer must resolve the running task: continuation=%+v err=%v", continuation, err)
	}
	if err := dispatcher.ValidateSteer(t.Context(), f.conv.ID, *item); err != nil {
		t.Fatalf("running target task must pass read-only steer precheck: %v", err)
	}
}

func TestChatQueueLegacyRequestRetryPrecedesCurrentSteerAdmission(t *testing.T) {
	f := newChatQueueFixture(t, &chatQueueTestModel{})
	legacy, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{
		ConversationID: f.conv.ID, RequestID: "legacy-retry", Delivery: "steer", TargetRunID: "finished-target",
		Content: "旧请求", ModelRef: f.conv.ModelID, PresetID: f.conv.PresetID,
	})
	if err != nil {
		t.Fatal(err)
	}
	replay, err := f.chat.SubmitChatInput(ChatInputSubmitInput{
		ConversationID: f.conv.ID, RequestID: "legacy-retry", Delivery: "steer", ExpectedActiveRunID: "finished-target",
		Content: "旧请求", ModelRef: f.conv.ModelID,
	})
	if err != nil || !replay.OK || replay.ItemID != legacy.Item.ID || replay.Disposition != "queued" {
		t.Fatalf("legacy original retry must precede current steer admission: %+v, %v", replay, err)
	}
}
