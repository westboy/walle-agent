package services

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/storage"
)

func TestChatQueueFullAccessSteerReusesSessionWithFreshRunGrant(t *testing.T) {
	var requests atomic.Int32
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var once sync.Once
	handler := func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			once.Do(func() { close(firstStarted) })
			select {
			case <-releaseFirst:
			case <-r.Context().Done():
				return
			}
		}
		_, _ = fmt.Fprint(w, `data: {"id":"fixture","object":"chat.completion.chunk","model":"mock","choices":[{"index":0,"delta":{"role":"assistant","content":"完成"},"finish_reason":null}]}`+"\n\n"+
			`data: {"id":"fixture","object":"chat.completion.chunk","model":"mock","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}
	f := newFullAccessFixture(t, handler)
	if err := EnableDesktopFullAccess(f.chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := EnableDesktopFullAccessSessions(f.chat); err != nil {
		t.Fatal(err)
	}
	policy := testTaskPolicy()
	queueManager := ConfigureChatQueueService(f.chat, storage.NewChatInputQueueRepo(f.db, f.messages), f.runs,
		storage.NewPlanRepo(f.db, policy), storage.NewGoalRepo(f.db), f.chat.lifecycle, f.bus)
	t.Cleanup(func() { queueManager.BeginStop(context.Background()) })

	preview, err := f.chat.PrepareFullAccess(f.input)
	if err != nil {
		t.Fatal(err)
	}
	first, err := f.chat.ConfirmFullAccess(preview.ID)
	if err != nil || first == nil {
		t.Fatalf("confirm first: %+v %v", first, err)
	}
	<-firstStarted
	sessions, err := f.chat.ListFullAccessSessions(f.input.ConversationID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("session must exist after confirmation: %+v %v", sessions, err)
	}

	steer, err := f.chat.SubmitChatInput(ChatInputSubmitInput{
		ConversationID: f.input.ConversationID, RequestID: "fa-queue-steer", Delivery: "steer",
		Content: "继续整理", ModelRef: f.input.ModelRef, PresetID: f.input.PresetID,
		ExpectedActiveRunID: first.RunID, FullAccessSessionID: sessions[0].ID,
	})
	if err != nil || !steer.OK {
		t.Fatalf("submit full access steer: %+v %v", steer, err)
	}
	close(releaseFirst)

	waitQueueCondition(t, 10*time.Second, "full access steer run finishes", func() bool {
		item, err := f.chat.queueRepo.GetItem(context.Background(), f.input.ConversationID, steer.ItemID)
		if err != nil || item.RunID == "" {
			return false
		}
		run, err := f.runs.Get(context.Background(), item.RunID)
		return err == nil && run.Status == storage.RunDone
	})
	item, _ := f.chat.queueRepo.GetItem(context.Background(), f.input.ConversationID, steer.ItemID)
	if item.RunID == first.RunID {
		t.Fatal("steer must materialize a new run")
	}
	receipt, err := f.runs.GetFullAccess(context.Background(), f.input.ConversationID, item.RunID)
	if err != nil || receipt.SessionID != sessions[0].ID || receipt.ID == "" {
		t.Fatalf("queued full access run must carry its own session-scoped grant: %+v %v", receipt, err)
	}
	sessions, _ = f.chat.ListFullAccessSessions(f.input.ConversationID)
	if len(sessions) != 1 || sessions[0].State != "active" {
		t.Fatalf("session grant must remain active after steer yield: %+v", sessions)
	}
}

func TestChatQueueFullAccessRevocationBlocksWithoutExecution(t *testing.T) {
	var requests atomic.Int32
	f := newFullAccessFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		sendMockFullAccessReply(w, nil)
	})
	if err := EnableDesktopFullAccess(f.chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := EnableDesktopFullAccessSessions(f.chat); err != nil {
		t.Fatal(err)
	}
	policy := testTaskPolicy()
	queueManager := ConfigureChatQueueService(f.chat, storage.NewChatInputQueueRepo(f.db, f.messages), f.runs,
		storage.NewPlanRepo(f.db, policy), storage.NewGoalRepo(f.db), f.chat.lifecycle, f.bus)
	t.Cleanup(func() { queueManager.BeginStop(context.Background()) })

	preview, err := f.chat.PrepareFullAccess(f.input)
	if err != nil {
		t.Fatal(err)
	}
	first, err := f.chat.ConfirmFullAccess(preview.ID)
	if err != nil {
		t.Fatal(err)
	}
	ch, unsubscribe := f.bus.Subscribe("chat:event")
	defer unsubscribe()
	waitFullAccessEvent(t, ch, first.RunID, "ended")
	sessions, err := f.chat.ListFullAccessSessions(f.input.ConversationID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions: %+v %v", sessions, err)
	}
	sessionID := sessions[0].ID
	baselineRequests := requests.Load()

	paused, err := f.chat.SetChatQueuePaused(SetChatQueuePausedInput{ConversationID: f.input.ConversationID, Paused: true})
	if err != nil || !paused.OK {
		t.Fatalf("pause queue: %+v %v", paused, err)
	}
	queued, err := f.chat.SubmitChatInput(ChatInputSubmitInput{
		ConversationID: f.input.ConversationID, RequestID: "fa-revoke-item", Content: "授权后执行",
		ModelRef: f.input.ModelRef, PresetID: f.input.PresetID, FullAccessSessionID: sessionID,
	})
	if err != nil || !queued.OK || queued.Disposition != "queued" {
		t.Fatalf("queue full access item: %+v %v", queued, err)
	}
	if err := f.chat.RevokeFullAccessSession(f.input.ConversationID, sessionID); err != nil {
		t.Fatal(err)
	}
	current, _ := f.chat.GetChatQueue(f.input.ConversationID)
	resumed, err := f.chat.SetChatQueuePaused(SetChatQueuePausedInput{
		ConversationID: f.input.ConversationID, ExpectedQueueRevision: current.Revision, Paused: false,
	})
	if err != nil || !resumed.OK {
		t.Fatalf("resume queue: %+v %v", resumed, err)
	}
	waitQueueCondition(t, 5*time.Second, "revoked session item becomes blocked", func() bool {
		item, err := f.chat.queueRepo.GetItem(context.Background(), f.input.ConversationID, queued.ItemID)
		return err == nil && item.State == storage.ChatQueueItemBlocked
	})
	item, _ := f.chat.queueRepo.GetItem(context.Background(), f.input.ConversationID, queued.ItemID)
	if item.ReasonCode != "full_access_session_unavailable" {
		t.Fatalf("expected full access blocked reason, got %q", item.ReasonCode)
	}
	if got := requests.Load(); got != baselineRequests {
		t.Fatalf("revoked queue item must not call model: before=%d after=%d", baselineRequests, got)
	}
}
