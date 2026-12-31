package app

import (
	"testing"

	"walle-agent/internal/storage"

	"go.uber.org/zap"
)

func TestRecoverInterruptedPausesChatQueueWithoutStartingRuns(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	conv := &storage.Conversation{Title: "恢复队列", ModelID: "p::m"}
	if err := storage.NewConversationRepo(db).Create(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	repo := storage.NewChatInputQueueRepo(db, nil)
	one, err := repo.Submit(t.Context(), storage.SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "boot-1", Content: "不要自动执行"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ClaimItem(t.Context(), conv.ID, one.Item.ID, one.Item.Revision, storage.ChatQueueItemStarting, "stale-lease"); err != nil {
		t.Fatal(err)
	}

	if err := recoverInterrupted(t.Context(), db, zap.NewNop()); err != nil {
		t.Fatal(err)
	}
	snap, err := repo.GetSnapshot(t.Context(), conv.ID)
	if err != nil || !snap.Paused || snap.PauseReason != "restart" || len(snap.Items) != 1 || snap.Items[0].State != storage.ChatQueueItemQueued {
		t.Fatalf("queue should recover paused without losing items: %+v %v", snap, err)
	}
	runs, err := storage.NewRunRepo(db).ListByConversation(t.Context(), conv.ID)
	if err != nil || len(runs) != 0 {
		t.Fatalf("startup queue recovery must not create Runs: %v %v", runs, err)
	}
}
