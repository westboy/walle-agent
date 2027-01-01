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
	if _, err := repo.ClaimItem(ctx, conv.ID, one.Item.ID, one.Item.Revision, ChatQueueItemStarting, "crash-lease"); err != nil {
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

func TestChatQueueUpdateItemPreservesExecutionParametersForLegacyClient(t *testing.T) {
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
		ConversationID: conv.ID, RequestID: "edit-params", Content: "原文", ModelRef: "p::m", PresetID: "preset-a",
		ReasoningEffort: "high", ApprovalMode: "strict", AttachmentIDs: []string{a1.ID, a2.ID},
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
		Content: "只改正文", ReasoningEffort: "", ApprovalMode: "",
	})
	if err != nil {
		t.Fatal(err)
	}
	item := updated.Items[0]
	if item.Content != "只改正文" || item.ModelRef != "p::m" || item.PresetID != "preset-a" || item.ReasoningEffort != "high" || item.ApprovalMode != "strict" {
		t.Fatalf("legacy edit must preserve execution parameters: %+v", item)
	}
	if len(item.Attachments) != 2 || item.Attachments[0].ID != a1.ID || item.Attachments[1].ID != a2.ID {
		t.Fatalf("omitted attachments must preserve order: %+v", item.Attachments)
	}

	replay, err := repo.Submit(ctx, SubmitChatQueueItemInput{
		ConversationID: conv.ID, RequestID: "edit-params", Content: "原文", ModelRef: "p::m", PresetID: "preset-a",
		ReasoningEffort: "high", ApprovalMode: "strict", AttachmentIDs: []string{a1.ID, a2.ID},
	})
	if err != nil || !replay.Existing || replay.Item.ID != sub.Item.ID || replay.Item.Content != "只改正文" {
		t.Fatalf("original request replay must return edited item: %+v %v", replay, err)
	}

	updated, err = repo.UpdateItem(ctx, UpdateChatQueueItemInput{
		ConversationID: conv.ID, ItemID: sub.Item.ID, ExpectedQueueRevision: updated.Revision, ExpectedItemRevision: item.Revision,
		Content: item.Content, AttachmentIDs: queueTestAttachmentIDs(item), ReasoningEffort: "medium", ReasoningEffortSet: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	item = updated.Items[0]
	if item.ReasoningEffort != "medium" || item.ApprovalMode != "strict" {
		t.Fatalf("setting reasoning effort must not change approval mode: %+v", item)
	}
	updated, err = repo.UpdateItem(ctx, UpdateChatQueueItemInput{
		ConversationID: conv.ID, ItemID: sub.Item.ID, ExpectedQueueRevision: updated.Revision, ExpectedItemRevision: item.Revision,
		Content: item.Content, AttachmentIDs: queueTestAttachmentIDs(item), ApprovalMode: "", ApprovalModeSet: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	item = updated.Items[0]
	if item.ReasoningEffort != "medium" || item.ApprovalMode != "" {
		t.Fatalf("explicit clear must affect only approval mode: %+v", item)
	}
	if _, err := repo.UpdateItem(ctx, UpdateChatQueueItemInput{
		ConversationID: conv.ID, ItemID: sub.Item.ID, ExpectedQueueRevision: item.Revision, ExpectedItemRevision: item.Revision,
		Content: "stale",
	}); !errors.Is(err, ErrQueueRevision) {
		t.Fatalf("stale queue revision must conflict, got %v", err)
	}
}

func queueTestAttachmentIDs(item ChatQueueItem) []string {
	ids := make([]string, 0, len(item.Attachments))
	for _, attachment := range item.Attachments {
		ids = append(ids, attachment.ID)
	}
	return ids
}

func TestChatQueuePrepareCanReferenceHistoricalAttachments(t *testing.T) {
	db := newTestDB(t)
	conv := queueTestConversation(t, db)
	msgRepo := NewMessageRepo(db)
	repo := NewChatInputQueueRepo(db, msgRepo)
	runs := NewRunRepo(db)
	ctx := t.Context()
	historical, err := msgRepo.StageAttachment(ctx, conv.ID, AttachmentInfo{Name: "history.txt", MediaType: "text/plain"}, []byte("history"))
	if err != nil {
		t.Fatal(err)
	}
	first, err := runs.Prepare(ctx, PrepareRunInput{
		ConversationID: conv.ID, Content: "first", ModelRef: conv.ModelID,
		AttachmentIDs: []string{historical.ID}, AttachmentEndpointHash: "endpoint-a",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		requestID string
		source    string
	}{
		{requestID: "queue-explicit-history", source: AttachmentRefExplicit},
		{requestID: "queue-inherited-history", source: AttachmentRefInherited},
	} {
		sub, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: test.requestID, Content: test.requestID, ModelRef: conv.ModelID})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := repo.ClaimItem(ctx, conv.ID, sub.Item.ID, sub.Item.Revision, ChatQueueItemStarting, "lease-"+test.requestID)
		if err != nil {
			t.Fatal(err)
		}
		prepared, err := runs.Prepare(ctx, PrepareRunInput{
			ConversationID: conv.ID, Content: claim.Item.Content, ModelRef: conv.ModelID,
			AttachmentIDs: []string{historical.ID}, AttachmentEndpointHash: "endpoint-a",
			AttachmentRefs: []RunAttachmentRefInput{{AttachmentID: historical.ID, Source: test.source, Ordinal: 0, EndpointHash: "endpoint-a"}},
			QueueClaim:     &ChatQueueRunClaim{ConversationID: conv.ID, ItemID: claim.ItemID, LeaseToken: claim.LeaseToken},
		})
		if err != nil {
			t.Fatalf("%s historical attachment must be claimable: %v", test.source, err)
		}
		refs, err := runs.ListAttachmentRefs(ctx, conv.ID, prepared.Run.ID)
		if err != nil || len(refs) != 1 || refs[0].Source != test.source || refs[0].Ordinal != 0 {
			t.Fatalf("%s refs = %+v, %v", test.source, refs, err)
		}
	}
	attachment, err := msgRepo.Attachment(ctx, conv.ID, historical.ID)
	if err != nil || attachment.MessageID != first.Run.UserMessageID {
		t.Fatalf("historical attachment ownership changed: %+v %v", attachment, err)
	}
}

func TestChatQueuePrepareRejectsUnboundOrForeignDraftAttachment(t *testing.T) {
	db := newTestDB(t)
	conv := queueTestConversation(t, db)
	msgRepo := NewMessageRepo(db)
	repo := NewChatInputQueueRepo(db, msgRepo)
	runs := NewRunRepo(db)
	ctx := t.Context()
	draft, err := msgRepo.StageAttachment(ctx, conv.ID, AttachmentInfo{Name: "draft.txt", MediaType: "text/plain"}, []byte("draft"))
	if err != nil {
		t.Fatal(err)
	}
	unbound, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "unbound-draft", Content: "unbound", ModelRef: conv.ModelID})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := repo.ClaimItem(ctx, conv.ID, unbound.Item.ID, unbound.Item.Revision, ChatQueueItemStarting, "lease-unbound")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runs.Prepare(ctx, PrepareRunInput{
		ConversationID: conv.ID, Content: claim.Item.Content, ModelRef: conv.ModelID,
		AttachmentIDs: []string{draft.ID}, AttachmentEndpointHash: "endpoint-a",
		AttachmentRefs: []RunAttachmentRefInput{{AttachmentID: draft.ID, Source: AttachmentRefNew, Ordinal: 0, EndpointHash: "endpoint-a"}},
		QueueClaim:     &ChatQueueRunClaim{ConversationID: conv.ID, ItemID: claim.ItemID, LeaseToken: claim.LeaseToken},
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("queue item must not claim an unbound ordinary draft: %v", err)
	}
	var owner string
	if err := db.SQL.QueryRowContext(ctx, `SELECT COALESCE(queue_item_id,'') FROM chat_attachments WHERE id=?`, draft.ID).Scan(&owner); err != nil || owner != "" {
		t.Fatalf("failed claim changed draft owner: %q %v", owner, err)
	}
	if msgs, err := msgRepo.ListByConversation(ctx, conv.ID); err != nil || len(msgs) != 0 {
		t.Fatalf("failed claim must roll back messages: %d %v", len(msgs), err)
	}
	if err := repo.ReleaseClaim(ctx, conv.ID, unbound.Item.ID, claim.LeaseToken, false, ""); err != nil {
		t.Fatal(err)
	}
	afterUnbound, err := repo.GetSnapshot(ctx, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DeleteItem(ctx, DeleteChatQueueItemInput{
		ConversationID: conv.ID, ItemID: unbound.Item.ID, ExpectedQueueRevision: afterUnbound.Revision, ExpectedItemRevision: unbound.Item.Revision + 2,
	}); err != nil {
		t.Fatal(err)
	}

	foreign, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "foreign-draft", Content: "foreign", ModelRef: conv.ModelID})
	if err != nil {
		t.Fatal(err)
	}
	bound, err := repo.Submit(ctx, SubmitChatQueueItemInput{
		ConversationID: conv.ID, RequestID: "bound-draft", Content: "bound", ModelRef: conv.ModelID, AttachmentIDs: []string{draft.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	foreignClaim, err := repo.ClaimItem(ctx, conv.ID, foreign.Item.ID, foreign.Item.Revision, ChatQueueItemStarting, "lease-foreign")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runs.Prepare(ctx, PrepareRunInput{
		ConversationID: conv.ID, Content: foreignClaim.Item.Content, ModelRef: conv.ModelID,
		AttachmentIDs: []string{draft.ID}, AttachmentEndpointHash: "endpoint-a",
		AttachmentRefs: []RunAttachmentRefInput{{AttachmentID: draft.ID, Source: AttachmentRefNew, Ordinal: 0, EndpointHash: "endpoint-a"}},
		QueueClaim:     &ChatQueueRunClaim{ConversationID: conv.ID, ItemID: foreignClaim.ItemID, LeaseToken: foreignClaim.LeaseToken},
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("queue item must not steal another queue item's draft: %v", err)
	}
	if err := repo.ReleaseClaim(ctx, conv.ID, foreign.Item.ID, foreignClaim.LeaseToken, false, ""); err != nil {
		t.Fatal(err)
	}
	afterForeign, err := repo.GetSnapshot(ctx, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	foreignCurrent, err := repo.GetItem(ctx, conv.ID, foreign.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DeleteItem(ctx, DeleteChatQueueItemInput{
		ConversationID: conv.ID, ItemID: foreign.Item.ID, ExpectedQueueRevision: afterForeign.Revision, ExpectedItemRevision: foreignCurrent.Revision,
	}); err != nil {
		t.Fatal(err)
	}
	boundClaim, err := repo.ClaimItem(ctx, conv.ID, bound.Item.ID, bound.Item.Revision, ChatQueueItemStarting, "lease-bound")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runs.Prepare(ctx, PrepareRunInput{
		ConversationID: conv.ID, Content: boundClaim.Item.Content, ModelRef: conv.ModelID,
		AttachmentIDs: []string{draft.ID}, AttachmentEndpointHash: "endpoint-a",
		AttachmentRefs: []RunAttachmentRefInput{{AttachmentID: draft.ID, Source: AttachmentRefNew, Ordinal: 0, EndpointHash: "endpoint-a"}},
		QueueClaim:     &ChatQueueRunClaim{ConversationID: conv.ID, ItemID: boundClaim.ItemID, LeaseToken: boundClaim.LeaseToken},
	}); err != nil {
		t.Fatalf("owning queue item must still claim its draft: %v", err)
	}
}

func TestChatQueuePauseWritesAreIdempotentAndCASStillApplies(t *testing.T) {
	db := newTestDB(t)
	conv := queueTestConversation(t, db)
	repo := NewChatInputQueueRepo(db, nil)
	ctx := t.Context()
	if _, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "pause-item", Content: "waiting"}); err != nil {
		t.Fatal(err)
	}
	first, err := repo.SetPaused(ctx, SetChatQueuePausedInput{ConversationID: conv.ID, Paused: true, Reason: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := repo.SetPaused(ctx, SetChatQueuePausedInput{ConversationID: conv.ID, ExpectedQueueRevision: first.Revision, Paused: true, Reason: "manual"})
	if err != nil || repeated.Revision != first.Revision {
		t.Fatalf("same pause must not bump revision: %+v %v", repeated, err)
	}
	if _, err := repo.SetPaused(ctx, SetChatQueuePausedInput{ConversationID: conv.ID, ExpectedQueueRevision: first.Revision - 1, Paused: true, Reason: "manual"}); !errors.Is(err, ErrQueueRevision) {
		t.Fatalf("idempotent pause must still enforce CAS: %v", err)
	}
	changed, err := repo.SetPaused(ctx, SetChatQueuePausedInput{ConversationID: conv.ID, ExpectedQueueRevision: repeated.Revision, Paused: true, Reason: "user_cancelled"})
	if err != nil || changed.Revision != repeated.Revision+1 || changed.PauseReason != "user_cancelled" {
		t.Fatalf("reason change must bump revision: %+v %v", changed, err)
	}
	if paused, err := repo.PauseForFailure(ctx, conv.ID, "run_failed"); err != nil || !paused {
		t.Fatalf("failure pause with waiting item = %v %v", paused, err)
	}
	afterFailure, err := repo.GetSnapshot(ctx, conv.ID)
	if err != nil || afterFailure.Revision != changed.Revision || afterFailure.PauseReason != "user_cancelled" {
		t.Fatalf("failure cleanup must preserve user stop: %+v %v", afterFailure, err)
	}
}

func TestChatQueuePauseForFailureReportsWaitingWithoutRevisionChurn(t *testing.T) {
	db := newTestDB(t)
	conv := queueTestConversation(t, db)
	repo := NewChatInputQueueRepo(db, nil)
	ctx := t.Context()
	if paused, err := repo.PauseForFailure(ctx, conv.ID, "run_failed"); err != nil || paused {
		t.Fatalf("empty queue failure pause = %v %v", paused, err)
	}
	empty, err := repo.GetSnapshot(ctx, conv.ID)
	if err != nil || empty.Paused {
		t.Fatalf("empty queue must remain unpaused: %+v %v", empty, err)
	}
	if _, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "failure-item", Content: "waiting"}); err != nil {
		t.Fatal(err)
	}
	if paused, err := repo.PauseForFailure(ctx, conv.ID, "run_failed"); err != nil || !paused {
		t.Fatalf("non-empty queue failure pause = %v %v", paused, err)
	}
	first, err := repo.GetSnapshot(ctx, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if paused, err := repo.PauseForFailure(ctx, conv.ID, "run_failed"); err != nil || !paused {
		t.Fatalf("repeated failure pause must still report waiting: %v %v", paused, err)
	}
	second, err := repo.GetSnapshot(ctx, conv.ID)
	if err != nil || second.Revision != first.Revision {
		t.Fatalf("repeated failure pause must not bump revision: %+v %v", second, err)
	}
}

func TestChatQueueResumeResetsBlockedItemsOnlyOnce(t *testing.T) {
	db := newTestDB(t)
	conv := queueTestConversation(t, db)
	repo := NewChatInputQueueRepo(db, nil)
	ctx := t.Context()
	sub, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "blocked-item", Content: "waiting"})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.BlockQueuedItem(ctx, conv.ID, sub.Item.ID, "attachment_unavailable"); err != nil {
		t.Fatal(err)
	}
	paused, err := repo.GetSnapshot(ctx, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := repo.SetPaused(ctx, SetChatQueuePausedInput{ConversationID: conv.ID, ExpectedQueueRevision: paused.Revision, Paused: false})
	if err != nil || resumed.Paused || resumed.Revision != paused.Revision+1 || resumed.Items[0].State != ChatQueueItemQueued {
		t.Fatalf("resume with blocked item must change once: %+v %v", resumed, err)
	}
	repeated, err := repo.SetPaused(ctx, SetChatQueuePausedInput{ConversationID: conv.ID, ExpectedQueueRevision: resumed.Revision, Paused: false})
	if err != nil || repeated.Revision != resumed.Revision {
		t.Fatalf("repeated resume must not bump revision: %+v %v", repeated, err)
	}
}

func TestChatQueueOriginalRetryDoesNotClearRestartPause(t *testing.T) {
	db := newTestDB(t)
	conv := queueTestConversation(t, db)
	repo := NewChatInputQueueRepo(db, nil)
	ctx := t.Context()
	input := SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "restart-retry", Content: "waiting"}
	if _, err := repo.Submit(ctx, input); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetPaused(ctx, SetChatQueuePausedInput{ConversationID: conv.ID, Paused: true, Reason: "restart"}); err != nil {
		t.Fatal(err)
	}
	replayed, err := repo.Submit(ctx, input)
	if err != nil || !replayed.Existing || !replayed.Snapshot.Paused || replayed.Snapshot.PauseReason != "restart" {
		t.Fatalf("original retry must preserve restart pause: %+v %v", replayed, err)
	}
	fresh, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "restart-new", Content: "new"})
	if err != nil || fresh.Existing || fresh.Snapshot.Paused || fresh.Snapshot.PauseReason != "" {
		t.Fatalf("new auto submit must clear only restart pause: %+v %v", fresh, err)
	}
}

func TestChatQueueBlockedClaimPreservesExistingPauseReason(t *testing.T) {
	db := newTestDB(t)
	conv := queueTestConversation(t, db)
	repo := NewChatInputQueueRepo(db, nil)
	ctx := t.Context()
	sub, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "blocked-pause", Content: "waiting"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := repo.ClaimItem(ctx, conv.ID, sub.Item.ID, sub.Item.Revision, ChatQueueItemStarting, "lease-pause")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetPaused(ctx, SetChatQueuePausedInput{ConversationID: conv.ID, Paused: true, Reason: "manual"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.ReleaseClaim(ctx, conv.ID, claim.ItemID, claim.LeaseToken, true, "run_prepare_failed"); err != nil {
		t.Fatal(err)
	}
	snap, err := repo.GetSnapshot(ctx, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Paused || snap.PauseReason != "manual" {
		t.Fatalf("blocked claim must preserve user pause: %+v", snap)
	}
}

func TestChatQueueBlockQueuedItemPreservesExistingPauseReason(t *testing.T) {
	db := newTestDB(t)
	conv := queueTestConversation(t, db)
	repo := NewChatInputQueueRepo(db, nil)
	ctx := t.Context()
	sub, err := repo.Submit(ctx, SubmitChatQueueItemInput{ConversationID: conv.ID, RequestID: "queued-pause", Content: "waiting"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetPaused(ctx, SetChatQueuePausedInput{ConversationID: conv.ID, Paused: true, Reason: "user_cancelled"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.BlockQueuedItem(ctx, conv.ID, sub.Item.ID, "attachment_unavailable"); err != nil {
		t.Fatal(err)
	}
	snap, err := repo.GetSnapshot(ctx, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Paused || snap.PauseReason != "user_cancelled" {
		t.Fatalf("blocking queued item must preserve user stop: %+v", snap)
	}
}

func TestRunMessageStatusNarrowQueryChecksOwnership(t *testing.T) {
	db := newTestDB(t)
	conv := queueTestConversation(t, db)
	other := queueTestConversation(t, db)
	runs := NewRunRepo(db, testTaskPolicy())
	prepared, err := runs.Prepare(t.Context(), PrepareRunInput{ConversationID: conv.ID, Content: "status", ModelRef: conv.ModelID})
	if err != nil {
		t.Fatal(err)
	}
	if status, err := runs.GetMessageStatus(t.Context(), conv.ID, prepared.Run.ID); err != nil || status != StatusStreaming {
		t.Fatalf("initial message status = %q, %v", status, err)
	}
	if _, err := runs.GetMessageStatus(t.Context(), other.ID, prepared.Run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-conversation status query must fail: %v", err)
	}
	if err := runs.Finish(t.Context(), FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: conv.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: StatusDone,
	}); err != nil {
		t.Fatal(err)
	}
	if status, err := runs.GetMessageStatus(t.Context(), conv.ID, prepared.Run.ID); err != nil || status != StatusDone {
		t.Fatalf("terminal message status = %q, %v", status, err)
	}
}
