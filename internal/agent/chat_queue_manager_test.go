package agent

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/storage"
)

type stubChatQueueDispatcher struct {
	dispatch func(context.Context, *ForegroundReservation, storage.ChatQueueClaim) (*storage.ChatQueueDispatchResult, error)
	validate func(context.Context, string, storage.ChatQueueItem) error
	cancel   func(context.Context, string, string) error
}

func (s stubChatQueueDispatcher) Dispatch(ctx context.Context, reservation *ForegroundReservation, claim storage.ChatQueueClaim) (*storage.ChatQueueDispatchResult, error) {
	if s.dispatch == nil {
		return nil, errors.New("unexpected dispatch")
	}
	return s.dispatch(ctx, reservation, claim)
}

func (s stubChatQueueDispatcher) ValidateSteer(ctx context.Context, conversationID string, item storage.ChatQueueItem) error {
	if s.validate != nil {
		return s.validate(ctx, conversationID, item)
	}
	return nil
}

func (s stubChatQueueDispatcher) CancelTarget(ctx context.Context, conversationID, runID string) error {
	if s.cancel != nil {
		return s.cancel(ctx, conversationID, runID)
	}
	return nil
}

type chatQueueManagerFixture struct {
	db      *storage.DB
	conv    *storage.Conversation
	repo    *storage.ChatInputQueueRepo
	runs    *storage.RunRepo
	engine  *Engine
	manager *ChatQueueManager
}

func newChatQueueManagerFixture(t *testing.T, dispatcher ChatQueueDispatcher) *chatQueueManagerFixture {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	conv := &storage.Conversation{Title: "队列调度", ModelID: "p::m"}
	if err := storage.NewConversationRepo(db).Create(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	repo := storage.NewChatInputQueueRepo(db, nil)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	engine := NewEngine(EngineDeps{RunRepo: runs})
	manager := newChatQueueManager(ChatQueueManagerDeps{Repo: repo, RunRepo: runs, Engine: engine, Dispatcher: dispatcher}, false)
	t.Cleanup(func() { manager.BeginStop(context.Background()) })
	return &chatQueueManagerFixture{db: db, conv: conv, repo: repo, runs: runs, engine: engine, manager: manager}
}

func TestChatQueueDispatchFailureAfterPreparePausesWithoutConcurrentReplay(t *testing.T) {
	prepared := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	var f *chatQueueManagerFixture
	dispatcher := stubChatQueueDispatcher{dispatch: func(_ context.Context, _ *ForegroundReservation, claim storage.ChatQueueClaim) (*storage.ChatQueueDispatchResult, error) {
		if calls.Add(1) != 1 {
			return nil, errors.New("unexpected second dispatch")
		}
		if _, err := preparedRunForQueueClaim(t, f.runs, claim); err != nil {
			return nil, err
		}
		item, err := f.repo.GetItem(t.Context(), claim.ConversationID, claim.ItemID)
		if err != nil {
			return nil, err
		}
		run, err := f.runs.Get(t.Context(), item.RunID)
		if err != nil {
			return nil, err
		}
		if err := f.runs.Finish(t.Context(), storage.FinishRunInput{
			RunID: run.ID, ConversationID: run.ConversationID, AssistantMessageID: run.AssistantMessageID,
			MessageStatus: storage.StatusError, FailurePhase: "prepare", FailureReason: "附件交付失败",
			FailureCode: string(storage.RunFailureRunPrepareFailed), StopReason: storage.RunStopTemporaryFailure,
		}); err != nil {
			return nil, err
		}
		close(prepared)
		<-release
		return nil, errors.New("attachment delivery failed")
	}}
	f = newChatQueueManagerFixture(t, dispatcher)
	first, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{ConversationID: f.conv.ID, RequestID: "first", Content: "first", ModelRef: f.conv.ModelID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{ConversationID: f.conv.ID, RequestID: "second", Content: "second", ModelRef: f.conv.ModelID}); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, _, err := f.manager.TryStart(context.Background(), f.conv.ID)
		done <- err
	}()
	select {
	case <-prepared:
	case <-time.After(5 * time.Second):
		t.Fatal("dispatcher did not prepare the first run")
	}
	concurrentDone := make(chan struct{})
	go func() {
		_, _, _ = f.manager.TryStart(context.Background(), f.conv.ID)
		close(concurrentDone)
	}()
	select {
	case <-concurrentDone:
	case <-time.After(time.Second):
		t.Fatal("concurrent TryStart must register a wake and return without waiting")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("dispatch calls before failure confirmation = %d, want 1", got)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	snap, err := f.repo.GetSnapshot(t.Context(), f.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Paused || snap.PauseReason != "run_failed" || len(snap.Items) != 1 {
		t.Fatalf("started failure must pause only remaining items: %+v", snap)
	}
	item, err := f.repo.GetItem(t.Context(), f.conv.ID, first.Item.ID)
	if err != nil || item.State != storage.ChatQueueItemStarted || item.RunID == "" {
		t.Fatalf("materialized item must stay bound: %+v %v", item, err)
	}
	runs, err := f.runs.ListByConversation(t.Context(), f.conv.ID)
	if err != nil || len(runs) != 1 || runs[0].Status != storage.RunFailed {
		t.Fatalf("fake dispatcher prepared run = %+v, %v", runs, err)
	}
	if _, _, err := f.manager.TryStart(context.Background(), f.conv.ID); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("paused queue dispatched again: %d", got)
	}
}

func TestChatQueueTerminalUnknownBlocksUntilOriginalRunIsReconciled(t *testing.T) {
	var calls atomic.Int32
	var f *chatQueueManagerFixture
	dispatcher := stubChatQueueDispatcher{dispatch: func(_ context.Context, _ *ForegroundReservation, claim storage.ChatQueueClaim) (*storage.ChatQueueDispatchResult, error) {
		calls.Add(1)
		if _, err := preparedRunForQueueClaim(t, f.runs, claim); err != nil {
			return nil, err
		}
		return nil, errors.New("terminal persistence failed")
	}}
	f = newChatQueueManagerFixture(t, dispatcher)
	first, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{ConversationID: f.conv.ID, RequestID: "unknown-first", Content: "first", ModelRef: f.conv.ModelID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{ConversationID: f.conv.ID, RequestID: "unknown-second", Content: "second", ModelRef: f.conv.ModelID}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.manager.TryStart(context.Background(), f.conv.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.manager.TryStart(context.Background(), f.conv.ID); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("unknown terminal must block dispatch, calls=%d", got)
	}
	snap, err := f.repo.GetSnapshot(t.Context(), f.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Paused {
		t.Fatalf("unknown terminal must not fabricate a failure pause: %+v", snap)
	}
	item, err := f.repo.GetItem(t.Context(), f.conv.ID, first.Item.ID)
	if err != nil || item.RunID == "" {
		t.Fatalf("prepared run id missing: %+v %v", item, err)
	}
	run, err := f.runs.Get(t.Context(), item.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.runs.Finish(t.Context(), storage.FinishRunInput{
		RunID: run.ID, ConversationID: f.conv.ID, AssistantMessageID: run.AssistantMessageID,
		MessageStatus: storage.StatusError, FailurePhase: "prepare", FailureReason: "附件交付失败",
		FailureCode: string(storage.RunFailureRunPrepareFailed), StopReason: storage.RunStopTemporaryFailure,
	}); err != nil {
		t.Fatal(err)
	}
	finishedRun, err := f.runs.Get(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finishedRun.Status != storage.RunFailed {
		t.Fatalf("finished run status = %s", finishedRun.Status)
	}
	if _, _, err := f.manager.TryStart(context.Background(), f.conv.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap, err = f.repo.GetSnapshot(t.Context(), f.conv.ID)
		if err == nil && snap.Paused && snap.PauseReason == "run_failed" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil || !snap.Paused || snap.PauseReason != "run_failed" || len(snap.Items) != 1 {
		t.Fatalf("reconciled terminal must pause remaining queue: %+v %v", snap, err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("reconciliation must not replay run, calls=%d", got)
	}
}

func TestChatQueuePrepareFailureBlocksCurrentItemWithoutRun(t *testing.T) {
	var calls atomic.Int32
	dispatcher := stubChatQueueDispatcher{dispatch: func(_ context.Context, _ *ForegroundReservation, _ storage.ChatQueueClaim) (*storage.ChatQueueDispatchResult, error) {
		calls.Add(1)
		return nil, &ChatQueueRejectError{ReasonCode: "attachment_unavailable"}
	}}
	f := newChatQueueManagerFixture(t, dispatcher)
	sub, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{ConversationID: f.conv.ID, RequestID: "reject", Content: "reject", ModelRef: f.conv.ModelID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.manager.TryStart(context.Background(), f.conv.ID); err != nil {
		t.Fatal(err)
	}
	item, err := f.repo.GetItem(t.Context(), f.conv.ID, sub.Item.ID)
	if err != nil || item.State != storage.ChatQueueItemBlocked || item.ReasonCode != "attachment_unavailable" {
		t.Fatalf("prepare rejection must block item: %+v %v", item, err)
	}
	runs, err := f.runs.ListByConversation(t.Context(), f.conv.ID)
	if err != nil || len(runs) != 0 || calls.Load() != 1 {
		t.Fatalf("prepare rejection must not create a run: %+v calls=%d %v", runs, calls.Load(), err)
	}
}

func preparedRunForQueueClaim(t *testing.T, runs *storage.RunRepo, claim storage.ChatQueueClaim) (*storage.PreparedRunRecord, error) {
	t.Helper()
	return runs.Prepare(t.Context(), storage.PrepareRunInput{
		ConversationID: claim.ConversationID, Content: claim.Item.Content, ModelRef: claim.Item.ModelRef,
		QueueClaim: &storage.ChatQueueRunClaim{ConversationID: claim.ConversationID, ItemID: claim.ItemID, LeaseToken: claim.LeaseToken},
	})
}

func TestChatQueueTerminalReplayDoesNotReactivateForeground(t *testing.T) {
	var f *chatQueueManagerFixture
	dispatcher := stubChatQueueDispatcher{dispatch: func(_ context.Context, _ *ForegroundReservation, claim storage.ChatQueueClaim) (*storage.ChatQueueDispatchResult, error) {
		record, err := preparedRunForQueueClaim(t, f.runs, claim)
		if err != nil {
			return nil, err
		}
		if err := f.runs.Finish(t.Context(), storage.FinishRunInput{
			RunID: record.Run.ID, ConversationID: record.Run.ConversationID, AssistantMessageID: record.AssistantMessage.ID,
			MessageStatus: storage.StatusDone,
		}); err != nil {
			return nil, err
		}
		return &storage.ChatQueueDispatchResult{RunID: record.Run.ID, UserMessageID: record.UserMessage.ID, AssistantMessageID: record.AssistantMessage.ID, Existing: true}, nil
	}}
	f = newChatQueueManagerFixture(t, dispatcher)
	if _, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{ConversationID: f.conv.ID, RequestID: "terminal-replay", Content: "replay", ModelRef: f.conv.ModelID}); err != nil {
		t.Fatal(err)
	}
	result, started, err := f.manager.TryStart(context.Background(), f.conv.ID)
	if err != nil || !started || result == nil || !result.Existing {
		t.Fatalf("terminal replay result = %+v started=%v err=%v", result, started, err)
	}
	if _, busy := f.engine.ForegroundRunID(f.conv.ID); busy {
		t.Fatal("terminal replay must not reserve foreground")
	}
	f.manager.mu.Lock()
	lastID := f.manager.lastQueueRunID[f.conv.ID]
	f.manager.mu.Unlock()
	if lastID != "" {
		t.Fatalf("terminal replay must not become active queue run: %s", lastID)
	}
}

func TestChatQueueUnboundReplayBlocksInsteadOfReportingStarted(t *testing.T) {
	var f *chatQueueManagerFixture
	dispatcher := stubChatQueueDispatcher{dispatch: func(_ context.Context, _ *ForegroundReservation, claim storage.ChatQueueClaim) (*storage.ChatQueueDispatchResult, error) {
		record, err := f.runs.Prepare(t.Context(), storage.PrepareRunInput{ConversationID: claim.ConversationID, Content: claim.Item.Content, ModelRef: claim.Item.ModelRef})
		if err != nil {
			return nil, err
		}
		return &storage.ChatQueueDispatchResult{RunID: record.Run.ID, UserMessageID: record.UserMessage.ID, AssistantMessageID: record.AssistantMessage.ID, Existing: true}, nil
	}}
	f = newChatQueueManagerFixture(t, dispatcher)
	sub, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{ConversationID: f.conv.ID, RequestID: "unbound-replay", Content: "replay", ModelRef: f.conv.ModelID})
	if err != nil {
		t.Fatal(err)
	}
	if _, started, err := f.manager.TryStart(context.Background(), f.conv.ID); err != nil || started {
		t.Fatalf("unbound replay must not report started: started=%v err=%v", started, err)
	}
	item, err := f.repo.GetItem(t.Context(), f.conv.ID, sub.Item.ID)
	if err != nil || item.State != storage.ChatQueueItemBlocked || item.RunID != "" {
		t.Fatalf("unbound replay must block original claim: %+v %v", item, err)
	}
}

func TestChatQueueSteerPrecheckRejectionDoesNotCancelTarget(t *testing.T) {
	var cancels atomic.Int32
	var validations atomic.Int32
	dispatcher := stubChatQueueDispatcher{
		validate: func(_ context.Context, _ string, _ storage.ChatQueueItem) error {
			validations.Add(1)
			return &ChatQueueRejectError{ReasonCode: "attachment_unavailable"}
		},
		cancel: func(_ context.Context, _ string, _ string) error {
			cancels.Add(1)
			return nil
		},
	}
	f := newChatQueueManagerFixture(t, dispatcher)
	reservation, err := f.engine.ReserveForeground(t.Context(), f.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer f.engine.ReleaseForeground(reservation)
	sub, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{
		ConversationID: f.conv.ID, RequestID: "steer-reject", Delivery: "steer", TargetRunID: reservation.RunID,
		Content: "插话", ModelRef: f.conv.ModelID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.manager.TryStart(context.Background(), f.conv.ID); err != nil {
		t.Fatal(err)
	}
	item, err := f.repo.GetItem(t.Context(), f.conv.ID, sub.Item.ID)
	if err != nil || item.State != storage.ChatQueueItemBlocked || item.ReasonCode != "attachment_unavailable" {
		t.Fatalf("precheck rejection must block item: %+v %v", item, err)
	}
	if validations.Load() != 1 || cancels.Load() != 0 {
		t.Fatalf("precheck rejection validations=%d cancels=%d", validations.Load(), cancels.Load())
	}
}

func TestChatQueueSteerPauseBeforeClaimDoesNotCancelTarget(t *testing.T) {
	var cancels atomic.Int32
	var validations atomic.Int32
	dispatcher := stubChatQueueDispatcher{
		validate: func(_ context.Context, _ string, _ storage.ChatQueueItem) error { validations.Add(1); return nil },
		cancel:   func(_ context.Context, _ string, _ string) error { cancels.Add(1); return nil },
	}
	f := newChatQueueManagerFixture(t, dispatcher)
	reservation, err := f.engine.ReserveForeground(t.Context(), f.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer f.engine.ReleaseForeground(reservation)
	sub, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{
		ConversationID: f.conv.ID, RequestID: "steer-paused", Delivery: "steer", TargetRunID: reservation.RunID,
		Content: "插话", ModelRef: f.conv.ModelID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.SetPaused(t.Context(), storage.SetChatQueuePausedInput{ConversationID: f.conv.ID, Paused: true, Reason: "manual"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.manager.TryStart(context.Background(), f.conv.ID); err != nil {
		t.Fatal(err)
	}
	item, err := f.repo.GetItem(t.Context(), f.conv.ID, sub.Item.ID)
	if err != nil || item.State != storage.ChatQueueItemQueued {
		t.Fatalf("paused steer must remain queued: %+v %v", item, err)
	}
	if validations.Load() != 0 || cancels.Load() != 0 {
		t.Fatalf("paused steer validations=%d cancels=%d", validations.Load(), cancels.Load())
	}
}

func TestChatQueueSteerEditDuringPrecheckInvalidatesCancel(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once
	var cancels atomic.Int32
	dispatcher := stubChatQueueDispatcher{
		validate: func(_ context.Context, _ string, _ storage.ChatQueueItem) error {
			enteredOnce.Do(func() { close(entered) })
			<-release
			return nil
		},
		cancel: func(_ context.Context, _ string, _ string) error { cancels.Add(1); return nil },
	}
	f := newChatQueueManagerFixture(t, dispatcher)
	reservation, err := f.engine.ReserveForeground(t.Context(), f.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer f.engine.ReleaseForeground(reservation)
	sub, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{
		ConversationID: f.conv.ID, RequestID: "steer-edit-race", Delivery: "steer", TargetRunID: reservation.RunID,
		Content: "原插话", ModelRef: f.conv.ModelID,
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := f.manager.TryStart(context.Background(), f.conv.ID)
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("steer precheck did not start")
	}
	snap, err := f.repo.GetSnapshot(t.Context(), f.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.UpdateItem(t.Context(), storage.UpdateChatQueueItemInput{
		ConversationID: f.conv.ID, ItemID: sub.Item.ID, ExpectedQueueRevision: snap.Revision, ExpectedItemRevision: sub.Item.Revision,
		Content: "编辑后的插话", AttachmentIDs: []string{}, ModelRef: f.conv.ModelID,
	}); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	item, err := f.repo.GetItem(t.Context(), f.conv.ID, sub.Item.ID)
	if err != nil || item.State != storage.ChatQueueItemQueued || item.Content != "编辑后的插话" {
		t.Fatalf("stale precheck must not claim edited item: %+v %v", item, err)
	}
	if cancels.Load() != 0 {
		t.Fatalf("stale precheck cancelled target %d times", cancels.Load())
	}
}

type fakeChatQueueTimer struct {
	duration time.Duration
	callback func()
	stopped  bool
}

type fakeChatQueueTimerFactory struct {
	mu     sync.Mutex
	timers []*fakeChatQueueTimer
}

func (f *fakeChatQueueTimerFactory) newTimer(duration time.Duration, callback func()) chatQueueTimer {
	timer := &fakeChatQueueTimer{duration: duration, callback: callback}
	f.mu.Lock()
	f.timers = append(f.timers, timer)
	f.mu.Unlock()
	return timer
}

func (f *fakeChatQueueTimerFactory) snapshot() []*fakeChatQueueTimer {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*fakeChatQueueTimer(nil), f.timers...)
}

func (t *fakeChatQueueTimer) Stop() bool {
	wasStopped := t.stopped
	t.stopped = true
	return !wasStopped
}

func (t *fakeChatQueueTimer) fire() {
	if !t.stopped {
		t.callback()
	}
}

func (t *fakeChatQueueTimer) fireLate() {
	t.callback()
}

func TestChatQueueInterruptTimeoutIsPerLeaseAndBlocksWithoutSecondCancel(t *testing.T) {
	var cancels atomic.Int32
	dispatcher := stubChatQueueDispatcher{
		cancel: func(_ context.Context, _ string, _ string) error { cancels.Add(1); return nil },
	}
	f := newChatQueueManagerFixture(t, dispatcher)
	timers := &fakeChatQueueTimerFactory{}
	f.manager.newTimer = timers.newTimer
	reservation, err := f.engine.ReserveForeground(t.Context(), f.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer f.engine.ReleaseForeground(reservation)
	steer, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{
		ConversationID: f.conv.ID, RequestID: "timeout-steer", Delivery: "steer", TargetRunID: reservation.RunID,
		Content: "插话", ModelRef: f.conv.ModelID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.manager.TryStart(context.Background(), f.conv.ID); err != nil {
		t.Fatal(err)
	}
	if len(timers.snapshot()) != 1 || timers.snapshot()[0].duration != 15*time.Second || cancels.Load() != 1 {
		t.Fatalf("interrupt claim timers=%+v cancels=%d", timers, cancels.Load())
	}
	firstTimer := timers.snapshot()[0]
	if _, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{ConversationID: f.conv.ID, RequestID: "timeout-auto", Content: "后续", ModelRef: f.conv.ModelID}); err != nil {
		t.Fatal(err)
	}
	snap, err := f.repo.GetSnapshot(t.Context(), f.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.MoveItem(t.Context(), storage.MoveChatQueueItemInput{
		ConversationID: f.conv.ID, ItemID: snap.Items[1].ID, ExpectedQueueRevision: snap.Revision,
		ExpectedItemRevision: snap.Items[1].Revision, Direction: "top",
	}); err != nil {
		t.Fatal(err)
	}
	if len(timers.snapshot()) != 1 || timers.snapshot()[0] != firstTimer || firstTimer.duration != 15*time.Second {
		t.Fatal("append or reorder must not reset interrupt timeout")
	}
	firstTimer.fire()
	item, err := f.repo.GetItem(t.Context(), f.conv.ID, steer.Item.ID)
	if err != nil || item.State != storage.ChatQueueItemBlocked || item.ReasonCode != "steer_target_timeout" || item.LeaseToken != "" {
		t.Fatalf("timed out interrupt item = %+v, %v", item, err)
	}
	snap, err = f.repo.GetSnapshot(t.Context(), f.conv.ID)
	if err != nil || !snap.Paused || snap.PauseReason != "item_blocked" || len(snap.Items) != 2 {
		t.Fatalf("timeout must preserve visible blocked item and pause followers: %+v %v", snap, err)
	}
	if cancels.Load() != 1 {
		t.Fatalf("timeout must not issue a second cancel: %d", cancels.Load())
	}
	if _, err := f.repo.UpdateItem(t.Context(), storage.UpdateChatQueueItemInput{
		ConversationID: f.conv.ID, ItemID: steer.Item.ID, ExpectedQueueRevision: snap.Revision, ExpectedItemRevision: item.Revision,
		Content: "编辑后继续", AttachmentIDs: []string{}, ModelRef: f.conv.ModelID,
	}); err != nil {
		t.Fatalf("timed out item must be editable: %v", err)
	}
	firstTimer.fireLate()
	item, err = f.repo.GetItem(t.Context(), f.conv.ID, steer.Item.ID)
	if err != nil || item.State != storage.ChatQueueItemQueued || item.Content != "编辑后继续" {
		t.Fatalf("late old timer changed edited item: %+v %v", item, err)
	}
}

func TestChatQueueInterruptTimeoutOldCallbackDoesNotAffectNewLease(t *testing.T) {
	var cancels atomic.Int32
	dispatcher := stubChatQueueDispatcher{
		cancel: func(_ context.Context, _ string, _ string) error { cancels.Add(1); return nil },
	}
	f := newChatQueueManagerFixture(t, dispatcher)
	timers := &fakeChatQueueTimerFactory{}
	f.manager.newTimer = timers.newTimer
	reservation, err := f.engine.ReserveForeground(t.Context(), f.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer f.engine.ReleaseForeground(reservation)
	steer, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{
		ConversationID: f.conv.ID, RequestID: "timeout-reclaim", Delivery: "steer", TargetRunID: reservation.RunID,
		Content: "插话", ModelRef: f.conv.ModelID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.manager.TryStart(context.Background(), f.conv.ID); err != nil {
		t.Fatal(err)
	}
	if len(timers.snapshot()) != 1 {
		t.Fatalf("first claim timers = %d", len(timers.snapshot()))
	}
	oldTimer := timers.snapshot()[0]
	if _, err := f.manager.SetPaused(t.Context(), storage.SetChatQueuePausedInput{ConversationID: f.conv.ID, Paused: true, Reason: "manual", Force: true}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		item, err := f.repo.GetItem(t.Context(), f.conv.ID, steer.Item.ID)
		if err == nil && item.State == storage.ChatQueueItemQueued && item.LeaseToken == "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := f.manager.SetPaused(t.Context(), storage.SetChatQueuePausedInput{ConversationID: f.conv.ID, Paused: false, Force: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.manager.TryStart(context.Background(), f.conv.ID); err != nil {
		t.Fatal(err)
	}
	timerDeadline := time.Now().Add(3 * time.Second)
	for len(timers.snapshot()) != 2 && time.Now().Before(timerDeadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(timers.snapshot()) != 2 {
		t.Fatalf("reclaim must create an independent timer, timers=%d", len(timers.snapshot()))
	}
	oldTimer.fireLate()
	item, err := f.repo.GetItem(t.Context(), f.conv.ID, steer.Item.ID)
	if err != nil || item.State != storage.ChatQueueItemInterrupting || item.LeaseToken == "" {
		t.Fatalf("old timer affected new lease: %+v %v", item, err)
	}
	newTimer := timers.snapshot()[1]
	newTimer.fire()
	item, err = f.repo.GetItem(t.Context(), f.conv.ID, steer.Item.ID)
	if err != nil || item.State != storage.ChatQueueItemBlocked || item.ReasonCode != "steer_target_timeout" {
		t.Fatalf("new timer must block its own lease: %+v %v", item, err)
	}
	if cancels.Load() != 2 {
		t.Fatalf("cancel count = %d, want one per committed lease", cancels.Load())
	}
}

func TestChatQueueInterruptTimeoutRetriesTransientReadFailure(t *testing.T) {
	dispatcher := stubChatQueueDispatcher{
		cancel: func(_ context.Context, _ string, _ string) error { return nil },
	}
	f := newChatQueueManagerFixture(t, dispatcher)
	timers := &fakeChatQueueTimerFactory{}
	f.manager.newTimer = timers.newTimer
	reservation, err := f.engine.ReserveForeground(t.Context(), f.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer f.engine.ReleaseForeground(reservation)
	sub, err := f.repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{
		ConversationID: f.conv.ID, RequestID: "timeout-read-failure", Delivery: "steer", TargetRunID: reservation.RunID,
		Content: "插话", ModelRef: f.conv.ModelID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.manager.TryStart(context.Background(), f.conv.ID); err != nil {
		t.Fatal(err)
	}
	if len(timers.snapshot()) != 1 {
		t.Fatalf("initial timers = %d", len(timers.snapshot()))
	}
	claimed, err := f.repo.GetItem(t.Context(), f.conv.ID, sub.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	timers.snapshot()[0].fire()
	if len(timers.snapshot()) != 2 {
		t.Fatalf("transient read failure must keep timeout recovery armed, timers=%d", len(timers.snapshot()))
	}
	f.manager.mu.Lock()
	_, current := f.manager.interruptTimer[chatQueueInterruptKey{conversationID: f.conv.ID, itemID: claimed.ID, leaseToken: claimed.LeaseToken}]
	f.manager.mu.Unlock()
	if !current {
		t.Fatal("retry timer must remain registered for the original lease")
	}
}
