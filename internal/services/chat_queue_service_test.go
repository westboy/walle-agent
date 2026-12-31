package services

import (
	"context"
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
		return len(calls) == 3 && len(snap.Items) == 0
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
