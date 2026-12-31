package storage

import (
	"errors"
	"testing"
)

func queueTestConversation(t *testing.T, db *DB) *Conversation {
	t.Helper()
	conv := &Conversation{Title: "队列测试", ModelID: "p::m"}
	if err := NewConversationRepo(db).Create(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	return conv
}

func TestChatQueueSubmitIdempotencyOrderAndCAS(t *testing.T) {
	db := newTestDB(t)
	conv := queueTestConversation(t, db)
	repo := NewChatInputQueueRepo(db, nil)
	ctx := t.Context()

	a, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "r-a", Content: "A", ModelRef: "p::m"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "r-b", Content: "B", ModelRef: "p::m"})
	if err != nil {
		t.Fatal(err)
	}
	steer, err := repo.Submit(ctx, SubmitChatQueueItemInput{
		ConversationID: conv.ID, RequestID: "r-s", Delivery: "steer", TargetRunID: "run-target", Content: "S", ModelRef: "p::m",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(steer.Snapshot.Items) != 3 || steer.Snapshot.Items[0].ID != steer.Item.ID {
		t.Fatalf("steer should lead queue: %+v", steer.Snapshot.Items)
	}
	replay, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "r-a", Content: "A", ModelRef: "p::m"})
	if err != nil || !replay.Existing || replay.Item.ID != a.Item.ID {
		t.Fatalf("expected idempotent replay, got %+v %v", replay, err)
	}
	if _, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "r-a", Content: "different"}); !errors.Is(err, ErrQueueRequestConflict) {
		t.Fatalf("expected request conflict, got %v", err)
	}

	// 普通置顶不能越过插话项。
	topB, err := repo.MoveItem(ctx, MoveChatQueueItemInput{
		ConversationID: conv.ID, ItemID: b.Item.ID, ExpectedQueueRevision: steer.Snapshot.Revision,
		ExpectedItemRevision: b.Item.Revision, Direction: "top",
	})
	if err != nil {
		t.Fatal(err)
	}
	if topB.Items[0].ID != steer.Item.ID || topB.Items[1].ID != b.Item.ID {
		t.Fatalf("top moved across steer: %+v", topB.Items)
	}
	if _, err := repo.DeleteItem(ctx, DeleteChatQueueItemInput{
		ConversationID: conv.ID, ItemID: a.Item.ID, ExpectedQueueRevision: 1, ExpectedItemRevision: a.Item.Revision,
	}); !errors.Is(err, ErrQueueRevision) {
		t.Fatalf("expected stale revision rejection, got %v", err)
	}

	afterDelete, err := repo.DeleteItem(ctx, DeleteChatQueueItemInput{
		ConversationID: conv.ID, ItemID: a.Item.ID, ExpectedQueueRevision: topB.Revision, ExpectedItemRevision: a.Item.Revision,
	})
	if err != nil {
		t.Fatal(err)
	}
	afterDelete, err = repo.SetPaused(ctx, SetChatQueuePausedInput{ConversationID: conv.ID, ExpectedQueueRevision: afterDelete.Revision, Paused: true, Reason: "manual"})
	if err != nil || !afterDelete.Paused || afterDelete.PauseReason != "manual" {
		t.Fatalf("pause failed: %+v %v", afterDelete, err)
	}
	resumed, err := repo.SetPaused(ctx, SetChatQueuePausedInput{ConversationID: conv.ID, ExpectedQueueRevision: afterDelete.Revision, Paused: false})
	if err != nil || resumed.Paused || resumed.PauseReason != "" {
		t.Fatalf("resume failed: %+v %v", resumed, err)
	}
}

func TestChatQueueCapacityAndCrossConversationIsolation(t *testing.T) {
	db := newTestDB(t)
	conv := queueTestConversation(t, db)
	other := queueTestConversation(t, db)
	repo := NewChatInputQueueRepo(db, nil)
	ctx := t.Context()
	for i := 0; i < MaxChatQueuePendingItems; i++ {
		if _, err := repo.Submit(ctx, SubmitChatQueueItemInput{
			ConversationID: conv.ID, RequestID: string(rune('a'+i)) + "-req", Content: "queued",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "overflow", Content: "overflow"}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("expected queue full, got %v", err)
	}
	snap, err := repo.GetSnapshot(ctx, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetItem(ctx, other.ID, snap.Items[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross conversation read must fail with ErrNotFound, got %v", err)
	}
}

func TestChatQueueRunPrepareAtomicBindAndRollback(t *testing.T) {
	db := newTestDB(t)
	conv := queueTestConversation(t, db)
	repo := NewChatInputQueueRepo(db, nil)
	runs := NewRunRepo(db)
	ctx := t.Context()

	sub, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "prepare-1", Content: "first", ModelRef: "p::m"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := repo.ClaimItem(ctx, conv.ID, sub.Item.ID, sub.Item.Revision, ChatQueueItemStarting, "lease-good")
	if err != nil {
		t.Fatal(err)
	}
	// 错误租约导致整个准备事务回滚，不产生孤立消息或 Run。
	if _, err := runs.Prepare(ctx, PrepareRunInput{
		ConversationID: conv.ID, Content: claim.Item.Content, ModelRef: "p::m",
		QueueClaim: &ChatQueueRunClaim{ConversationID: conv.ID, ItemID: claim.ItemID, LeaseToken: "wrong"},
	}); !errors.Is(err, ErrQueueState) {
		t.Fatalf("expected lease mismatch rollback, got %v", err)
	}
	list, err := NewMessageRepo(db).ListByConversation(ctx, conv.ID)
	if err != nil || len(list) != 0 {
		t.Fatalf("rollback must leave no messages: %v %v", list, err)
	}
	stillStarting, err := repo.GetItem(ctx, conv.ID, claim.ItemID)
	if err != nil || stillStarting.State != ChatQueueItemStarting || stillStarting.LeaseToken != "lease-good" {
		t.Fatalf("failed prepare must keep starting claim: %+v %v", stillStarting, err)
	}

	// 正确租约原子绑定 Run 并清理活动项。
	prepared, err := runs.Prepare(ctx, PrepareRunInput{
		ConversationID: conv.ID, Content: claim.Item.Content, ModelRef: "p::m",
		QueueClaim: &ChatQueueRunClaim{ConversationID: conv.ID, ItemID: claim.ItemID, LeaseToken: "lease-good"},
	})
	if err != nil {
		t.Fatal(err)
	}
	item, err := repo.GetItem(ctx, conv.ID, claim.ItemID)
	if err != nil || item.State != ChatQueueItemStarted || item.RunID != prepared.Run.ID {
		t.Fatalf("expected started item bound to run: %+v %v", item, err)
	}
	snap, err := repo.GetSnapshot(ctx, conv.ID)
	if err != nil || snap.ActiveItemID != "" || len(snap.Items) != 0 {
		t.Fatalf("expected empty active queue: %+v %v", snap, err)
	}
}

func TestChatQueueAttachmentsSurviveRestartAndProtectOwnership(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dir)
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	conv := queueTestConversation(t, db)
	msgRepo := NewMessageRepo(db)
	queueRepo := NewChatInputQueueRepo(db, msgRepo)
	stage, err := msgRepo.StageAttachment(t.Context(), conv.ID, AttachmentInfo{Name: "note.txt", MediaType: "text/plain"}, []byte("queued attachment bytes"))
	if err != nil {
		t.Fatal(err)
	}
	sub, err := queueRepo.Submit(t.Context(), SubmitChatQueueItemInput{
		ConversationID: conv.ID, RequestID: "att-1", Content: "with attachment", ModelRef: "p::m", AttachmentIDs: []string{stage.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if paused, err := queueRepo.PauseForFailure(t.Context(), conv.ID, "manual"); err != nil || !paused {
		t.Fatalf("pause non-empty queue failed: paused=%v err=%v", paused, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open()
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	defer reopened.Close()
	msgRepo2 := NewMessageRepo(reopened)
	queueRepo2 := NewChatInputQueueRepo(reopened, msgRepo2)
	if err := msgRepo2.DiscardAttachment(t.Context(), conv.ID, stage.ID); err != nil {
		t.Fatal(err)
	}
	file, err := msgRepo2.Attachment(t.Context(), conv.ID, stage.ID)
	if err != nil || string(file.Data) != "queued attachment bytes" {
		t.Fatalf("queue attachment lost or damaged after restart: %v", err)
	}
	// 普通发送不能抢走绑定队列项的新附件。
	if _, err := NewRunRepo(reopened).Prepare(t.Context(), PrepareRunInput{
		ConversationID: conv.ID, Content: "steal", ModelRef: "p::m", AttachmentIDs: []string{stage.ID},
		AttachmentRefs: []RunAttachmentRefInput{{AttachmentID: stage.ID, Source: AttachmentRefNew, Ordinal: 0}}, AttachmentEndpointHash: "ep",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ordinary send must not steal queue attachment: %v", err)
	}

	snap, err := queueRepo2.GetSnapshot(t.Context(), conv.ID)
	if err != nil || !snap.Paused || len(snap.Items) != 1 {
		t.Fatalf("queue state after restart: %+v %v", snap, err)
	}
	resumed, err := queueRepo2.SetPaused(t.Context(), SetChatQueuePausedInput{ConversationID: conv.ID, ExpectedQueueRevision: snap.Revision, Paused: false})
	if err != nil || resumed.Paused {
		t.Fatalf("resume: %v", err)
	}
	claim, err := queueRepo2.ClaimItem(t.Context(), conv.ID, sub.Item.ID, sub.Item.Revision, ChatQueueItemStarting, "att-lease")
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := NewRunRepo(reopened).Prepare(t.Context(), PrepareRunInput{
		ConversationID: conv.ID, Content: claim.Item.Content, ModelRef: "p::m", AttachmentIDs: []string{stage.ID},
		AttachmentRefs: []RunAttachmentRefInput{{AttachmentID: stage.ID, Source: AttachmentRefNew, Ordinal: 0}}, AttachmentEndpointHash: "ep",
		QueueClaim: &ChatQueueRunClaim{ConversationID: conv.ID, ItemID: claim.ItemID, LeaseToken: claim.LeaseToken},
	})
	if err != nil {
		t.Fatalf("materialize queued attachment: %v", err)
	}
	file, err = msgRepo2.Attachment(t.Context(), conv.ID, stage.ID)
	if err != nil || file.MessageID != prepared.UserMessage.ID {
		t.Fatalf("attachment should belong to materialized user message: %+v %v", file, err)
	}
}

func TestChatQueueRecoverPausesAndResetsClaims(t *testing.T) {
	db := newTestDB(t)
	conv := queueTestConversation(t, db)
	repo := NewChatInputQueueRepo(db, nil)
	ctx := t.Context()
	one, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "rec-1", Content: "one", FullAccessSessionID: "fa-session"})
	if err != nil {
		t.Fatal(err)
	}
	two, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "rec-2", Content: "two"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ClaimItem(ctx, conv.ID, two.Item.ID, two.Item.Revision, ChatQueueItemStarting, "crash-lease"); err != nil {
		t.Fatal(err)
	}
	report, err := repo.Recover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.ResetClaims != 1 || report.PausedQueues != 1 || report.BlockedFullAccess != 1 {
		t.Fatalf("unexpected recovery report: %+v", report)
	}
	snap, err := repo.GetSnapshot(ctx, conv.ID)
	if err != nil || !snap.Paused || snap.PauseReason != "restart" || snap.ActiveItemID != "" || len(snap.Items) != 2 {
		t.Fatalf("unexpected recovered snapshot: %+v %v", snap, err)
	}
	for _, item := range snap.Items {
		if item.ID == one.Item.ID && item.State != ChatQueueItemBlocked {
			t.Fatalf("full access item must block after restart: %+v", item)
		}
		if item.ID == two.Item.ID && item.State != ChatQueueItemQueued {
			t.Fatalf("crashed starting item must reset queued: %+v", item)
		}
	}
}

func TestChatQueueUpdateItemPreservesKeptAttachmentsAndReleasesRemoved(t *testing.T) {
	db := newTestDB(t)
	conv := queueTestConversation(t, db)
	msgRepo := NewMessageRepo(db)
	repo := NewChatInputQueueRepo(db, msgRepo)
	ctx := t.Context()
	a1, err := msgRepo.StageAttachment(ctx, conv.ID, AttachmentInfo{Name: "one.txt", MediaType: "text/plain"}, []byte("one"))
	if err != nil {
		t.Fatal(err)
	}
	a2, err := msgRepo.StageAttachment(ctx, conv.ID, AttachmentInfo{Name: "two.txt", MediaType: "text/plain"}, []byte("two"))
	if err != nil {
		t.Fatal(err)
	}
	sub, err := repo.Submit(ctx, SubmitChatQueueItemInput{
		ConversationID: conv.ID, RequestID: "edit-att", Content: "原文", AttachmentIDs: []string{a1.ID, a2.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := repo.GetSnapshot(ctx, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := repo.UpdateItem(ctx, UpdateChatQueueItemInput{
		ConversationID: conv.ID, ItemID: sub.Item.ID, ExpectedQueueRevision: snap.Revision, ExpectedItemRevision: sub.Item.Revision,
		Content: "修改后", AttachmentIDs: []string{a2.ID}, ModelRef: "p::m2",
	})
	if err != nil {
		t.Fatalf("update keeping one attachment failed: %v", err)
	}
	if len(updated.Items) != 1 || updated.Items[0].AttachmentCount != 1 || updated.Items[0].Attachments[0].ID != a2.ID {
		t.Fatalf("expected only a2 retained in order: %+v", updated.Items[0].Attachments)
	}
	if _, err := msgRepo.Attachment(ctx, conv.ID, a2.ID); err != nil {
		t.Fatalf("kept attachment must remain readable: %v", err)
	}
	// 被移除且未认领的新附件草稿已释放，Discard 或后续引用按不存在处理。
	if _, err := msgRepo.Attachment(ctx, conv.ID, a1.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed new attachment row should be released: %v", err)
	}
}
