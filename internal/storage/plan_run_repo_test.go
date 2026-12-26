package storage

import (
	"context"
	"testing"
)

func TestPlanRepoKeepsVersionsImmutableAndOneActiveChain(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversations := NewConversationRepo(db)
	plans := NewPlanRepo(db, testTaskPolicy())
	conversation := &Conversation{Title: "计划会话"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	plan := &Plan{ConversationID: conversation.ID, Status: PlanDraft}
	if err := plans.Create(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if err := plans.Create(ctx, &Plan{ConversationID: conversation.ID, Status: PlanDraft}); err == nil {
		t.Fatal("a second unfinished plan chain must be rejected")
	}
	if err := plans.AddVersion(ctx, &PlanVersion{PlanID: plan.ID, Version: 1, Body: "第一版"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.ExecContext(ctx, `UPDATE plan_versions SET body = '篡改' WHERE plan_id = ? AND version = 1`, plan.ID); err == nil {
		t.Fatal("plan version update must be rejected by the immutable trigger")
	}
	if err := plans.Transition(ctx, plan.ID, PlanDraft, PlanDone, 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := plans.Create(ctx, &Plan{ConversationID: conversation.ID, Status: PlanDraft}); err != nil {
		t.Fatalf("finished chain must release the active slot: %v", err)
	}
}

func TestPlanRepoPublishVersionIsAtomicAndConditional(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversations := NewConversationRepo(db)
	plans := NewPlanRepo(db, testTaskPolicy())
	conversation := &Conversation{Title: "发布计划"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	plan := &Plan{ConversationID: conversation.ID, Status: PlanDraft}
	if err := plans.Create(ctx, plan); err != nil {
		t.Fatal(err)
	}
	version := PlanVersion{PlanID: plan.ID, Version: 1, Body: "第一版", StructuredJSON: `{}`, BaselineJSON: `{}`, ConfigJSON: `{}`}
	if err := plans.PublishVersion(ctx, PublishVersionInput{
		PlanID: plan.ID, ExpectedVersion: 0, FromStatus: PlanDraft, ToStatus: PlanAwaiting,
		GenerationRunID: "generation-1", Version: version,
	}); err != nil {
		t.Fatal(err)
	}
	gotPlan, err := plans.Get(ctx, plan.ID)
	if err != nil || gotPlan.Status != PlanAwaiting || gotPlan.CurrentVersion != 1 || gotPlan.GenerationRunID != "generation-1" || gotPlan.Revision != 1 {
		t.Fatalf("published plan = %+v, %v", gotPlan, err)
	}
	if _, err := plans.GetVersion(ctx, plan.ID, 1); err != nil {
		t.Fatal(err)
	}
	if err := plans.PublishVersion(ctx, PublishVersionInput{
		PlanID: plan.ID, ExpectedVersion: 0, FromStatus: PlanDraft, ToStatus: PlanAwaiting,
		Version: PlanVersion{PlanID: plan.ID, Version: 2, Body: "过期版本"},
	}); err != ErrNotFound {
		t.Fatalf("stale publish error = %v, want ErrNotFound", err)
	}
	if _, err := plans.GetVersion(ctx, plan.ID, 2); err != ErrNotFound {
		t.Fatalf("stale version survived: %v", err)
	}
	if err := plans.PublishVersion(ctx, PublishVersionInput{
		PlanID: plan.ID, ExpectedVersion: 1, FromStatus: PlanAwaiting, ToStatus: PlanAwaiting,
		Version: PlanVersion{PlanID: plan.ID, Version: 1, Body: "重复版本"},
	}); err == nil {
		t.Fatal("duplicate version must roll back")
	}
	gotPlan, err = plans.Get(ctx, plan.ID)
	if err != nil || gotPlan.Revision != 1 || gotPlan.CurrentVersion != 1 {
		t.Fatalf("failed publish changed plan: %+v, %v", gotPlan, err)
	}
}

func TestPlanRepoConfirmClaimCancelAndRecover(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversations := NewConversationRepo(db)
	messages := NewMessageRepo(db)
	plans := NewPlanRepo(db, testTaskPolicy())
	runs := NewRunRepo(db, testTaskPolicy())
	conversation := &Conversation{Title: "确认实施"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	chain := &Plan{ConversationID: conversation.ID, Status: PlanDraft}
	if err := plans.Create(ctx, chain); err != nil {
		t.Fatal(err)
	}
	if err := plans.PublishVersion(ctx, PublishVersionInput{
		PlanID: chain.ID, ExpectedVersion: 0, FromStatus: PlanDraft, ToStatus: PlanAwaiting,
		Version: PlanVersion{PlanID: chain.ID, Version: 1, Body: "版本一"},
	}); err != nil {
		t.Fatal(err)
	}
	chain, _ = plans.Get(ctx, chain.ID)
	confirm := ConfirmPlanInput{
		PlanID: chain.ID, ExpectedVersion: 1, ExpectedRevision: chain.Revision, RunID: "implementation-1",
		ConversationID: conversation.ID, ModelRef: "p::m", EndpointID: "endpoint", PresetID: "standard",
		WorkspacePath: "workspace", WorkspaceMode: WorkspaceBound, ConfigJSON: `{}`,
	}
	if err := plans.ConfirmVersion(ctx, confirm); err != nil {
		t.Fatal(err)
	}
	confirmedPlan, err := plans.Get(ctx, chain.ID)
	if err != nil {
		t.Fatal(err)
	}
	confirm.RunID = "implementation-duplicate"
	if err := plans.ConfirmVersion(ctx, confirm); err != ErrNotFound {
		t.Fatalf("duplicate confirm error = %v, want ErrNotFound", err)
	}
	prepared, err := runs.ClaimPendingWithMessages(ctx, ClaimPendingInput{
		RunID: "implementation-1", ConversationID: conversation.ID, Content: "实施正文",
	})
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Run.Status != RunRunning || prepared.AssistantMessage.RunID != "implementation-1" {
		t.Fatalf("claimed run = %+v", prepared)
	}
	claimedPlan, err := plans.Get(ctx, chain.ID)
	if err != nil {
		t.Fatal(err)
	}
	if claimedPlan.Revision != confirmedPlan.Revision+1 {
		t.Fatalf("claim revision = %d, want %d", claimedPlan.Revision, confirmedPlan.Revision+1)
	}
	allMessages, err := messages.ListByConversation(ctx, conversation.ID)
	if err != nil || len(allMessages) != 2 {
		t.Fatalf("claimed messages = %+v, %v", allMessages, err)
	}
	parts, err := messages.ListParts(ctx, prepared.UserMessage.ID)
	if err != nil || len(parts) != 1 || parts[0].Content != "实施正文" {
		t.Fatalf("claimed user parts = %+v, %v", parts, err)
	}
	if _, err := runs.ClaimPendingWithMessages(ctx, ClaimPendingInput{RunID: "implementation-1", ConversationID: conversation.ID}); err != ErrNotFound {
		t.Fatalf("second claim error = %v, want ErrNotFound", err)
	}
	afterDuplicateClaim, err := plans.Get(ctx, chain.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterDuplicateClaim.Revision != claimedPlan.Revision {
		t.Fatalf("duplicate claim changed revision to %d", afterDuplicateClaim.Revision)
	}
	if err := runs.Finish(ctx, FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: conversation.ID,
		AssistantMessageID: prepared.AssistantMessage.ID, MessageStatus: StatusDone,
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := plans.RecoverConfirmedFromRuns(ctx); err != nil || n != 1 {
		t.Fatalf("recover confirmed count = %d, %v", n, err)
	}
	gotPlan, err := plans.Get(ctx, chain.ID)
	if err != nil || gotPlan.Status != PlanDone {
		t.Fatalf("completed plan = %+v, %v", gotPlan, err)
	}

	cancelConversation := &Conversation{Title: "取消实施"}
	if err := conversations.Create(ctx, cancelConversation); err != nil {
		t.Fatal(err)
	}
	cancelChain := &Plan{ConversationID: cancelConversation.ID, Status: PlanDraft}
	if err := plans.Create(ctx, cancelChain); err != nil {
		t.Fatal(err)
	}
	if err := plans.PublishVersion(ctx, PublishVersionInput{
		PlanID: cancelChain.ID, ExpectedVersion: 0, FromStatus: PlanDraft, ToStatus: PlanAwaiting,
		Version: PlanVersion{PlanID: cancelChain.ID, Version: 1, Body: "取消版本"},
	}); err != nil {
		t.Fatal(err)
	}
	cancelChain, _ = plans.Get(ctx, cancelChain.ID)
	if err := plans.ConfirmVersion(ctx, ConfirmPlanInput{
		PlanID: cancelChain.ID, ExpectedVersion: 1, ExpectedRevision: cancelChain.Revision, RunID: "implementation-cancel",
		ConversationID: cancelConversation.ID, ModelRef: "p::m", EndpointID: "endpoint", PresetID: "standard",
		WorkspacePath: "workspace", WorkspaceMode: WorkspaceBound, ConfigJSON: `{}`,
	}); err != nil {
		t.Fatal(err)
	}
	if cancelled, err := plans.CancelPendingImplementation(ctx, cancelChain.ID, 1, "implementation-cancel", cancelConversation.ID); err != nil || !cancelled {
		t.Fatalf("cancel pending = %v, %v", cancelled, err)
	}
	if failed, err := plans.FailPendingImplementation(ctx, cancelChain.ID, 1, "implementation-cancel", cancelConversation.ID, "late claim failure"); err != nil || failed {
		t.Fatalf("late claim failure overwrote cancellation: %v, %v", failed, err)
	}
	if _, err := runs.ClaimPendingWithMessages(ctx, ClaimPendingInput{RunID: "implementation-cancel", ConversationID: cancelConversation.ID}); err != ErrNotFound {
		t.Fatalf("claim after cancel error = %v, want ErrNotFound", err)
	}
	gotPlan, err = plans.Get(ctx, cancelChain.ID)
	if err != nil || gotPlan.Status != PlanCancelled {
		t.Fatalf("cancelled plan = %+v, %v", gotPlan, err)
	}
}

func TestPlanRepoRecordsClaimFailureWithNoInitialMessages(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversations := NewConversationRepo(db)
	messages := NewMessageRepo(db)
	plans := NewPlanRepo(db, testTaskPolicy())
	runs := NewRunRepo(db, testTaskPolicy())
	conversation := &Conversation{Title: "认领失败"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	chain := &Plan{ConversationID: conversation.ID, Status: PlanDraft}
	if err := plans.Create(ctx, chain); err != nil {
		t.Fatal(err)
	}
	if err := plans.PublishVersion(ctx, PublishVersionInput{
		PlanID: chain.ID, ExpectedVersion: 0, FromStatus: PlanDraft, ToStatus: PlanAwaiting,
		Version: PlanVersion{PlanID: chain.ID, Version: 1, Body: "确认版本"},
	}); err != nil {
		t.Fatal(err)
	}
	const runID = "implementation-claim-failure"
	if err := plans.ConfirmVersion(ctx, ConfirmPlanInput{
		PlanID: chain.ID, ExpectedVersion: 1, RunID: runID, ConversationID: conversation.ID,
	}); err != nil {
		t.Fatal(err)
	}
	beforeClaim, err := plans.Get(ctx, chain.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 助手消息撞上同一事务已插入的用户消息，整笔认领必须回滚。
	if _, err := runs.ClaimPendingWithMessages(ctx, ClaimPendingInput{
		RunID: runID, ConversationID: conversation.ID, UserMessageID: "same", AssistantMessageID: "same",
	}); err == nil {
		t.Fatal("claim with duplicate message ID succeeded")
	}
	afterFailedClaim, err := plans.Get(ctx, chain.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterFailedClaim.Revision != beforeClaim.Revision {
		t.Fatalf("rolled-back claim changed revision to %d", afterFailedClaim.Revision)
	}
	if changed, err := plans.FailPendingImplementation(ctx, chain.ID, 1, runID, conversation.ID, "无法初始化实施记录，实施未启动，请检查本地存储后重试。"); err != nil || !changed {
		t.Fatalf("record claim failure = %v, %v", changed, err)
	}
	run, err := runs.GetPlanImplementation(ctx, chain.ID, 1)
	if err != nil || run.ID != runID || run.Status != RunFailed || run.FailurePhase != "implementation_not_started" || run.ClaimedAt != nil || run.FinishedAt == nil {
		t.Fatalf("claim failure receipt: %+v, %v", run, err)
	}
	if run.StopReason != RunStopTemporaryFailure || run.FailureCode != string(RunFailureRunPrepareFailed) ||
		run.FailureReason != "无法初始化实施记录，实施未启动，请检查本地存储后重试。" {
		t.Fatalf("claim failure attribution: stop=%q code=%q reason=%q", run.StopReason, run.FailureCode, run.FailureReason)
	}
	gotPlan, err := plans.Get(ctx, chain.ID)
	if err != nil || gotPlan.Status != PlanNeedsUpdate || gotPlan.CurrentVersion != 1 {
		t.Fatalf("plan after claim failure: %+v, %v", gotPlan, err)
	}
	gotMessages, err := messages.ListByConversation(ctx, conversation.ID)
	if err != nil || len(gotMessages) != 0 {
		t.Fatalf("claim left initial messages: %+v, %v", gotMessages, err)
	}
}

func TestFailPendingImplementationStopReasonAttribution(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversations := NewConversationRepo(db)
	plans := NewPlanRepo(db, testTaskPolicy())
	runs := NewRunRepo(db, testTaskPolicy())

	newPending := func(title, runID string) (*Plan, *Conversation) {
		conversation := &Conversation{Title: title}
		if err := conversations.Create(ctx, conversation); err != nil {
			t.Fatal(err)
		}
		chain := &Plan{ConversationID: conversation.ID, Status: PlanDraft}
		if err := plans.Create(ctx, chain); err != nil {
			t.Fatal(err)
		}
		if err := plans.PublishVersion(ctx, PublishVersionInput{
			PlanID: chain.ID, ExpectedVersion: 0, FromStatus: PlanDraft, ToStatus: PlanAwaiting,
			Version: PlanVersion{PlanID: chain.ID, Version: 1, Body: "确认版本"},
		}); err != nil {
			t.Fatal(err)
		}
		chain, _ = plans.Get(ctx, chain.ID)
		if err := plans.ConfirmVersion(ctx, ConfirmPlanInput{
			PlanID: chain.ID, ExpectedVersion: 1, ExpectedRevision: chain.Revision, RunID: runID, ConversationID: conversation.ID,
		}); err != nil {
			t.Fatal(err)
		}
		return chain, conversation
	}

	scopeChain, scopeConv := newPending("显式工作区变化", "implementation-scope")
	if changed, err := plans.FailPendingImplementation(ctx, scopeChain.ID, 1, "implementation-scope", scopeConv.ID, "计划基线工作区已变化，请更新计划并重新确认。", RunStopScopeChanged); err != nil || !changed {
		t.Fatalf("explicit scope failure = %v, %v", changed, err)
	}
	scopeRun, err := runs.Get(ctx, "implementation-scope")
	if err != nil || scopeRun.StopReason != RunStopScopeChanged || scopeRun.FailureCode != string(RunFailureRunPrepareFailed) ||
		scopeRun.FailureReason != "计划基线工作区已变化，请更新计划并重新确认。" {
		t.Fatalf("scope run = %+v, %v", scopeRun, err)
	}

	interruptChain, interruptConv := newPending("停机未启动", "implementation-stop")
	if changed, err := plans.InterruptPendingImplementation(ctx, interruptChain.ID, 1, "implementation-stop", interruptConv.ID, "应用停止，实施尚未启动。"); err != nil || !changed {
		t.Fatalf("interrupt pending = %v, %v", changed, err)
	}
	interruptRun, err := runs.Get(ctx, "implementation-stop")
	if err != nil || interruptRun.Status != RunInterrupted || interruptRun.StopReason != RunStopInterrupted ||
		interruptRun.FailureReason != "应用停止，实施尚未启动。" {
		t.Fatalf("interrupt run = %+v, %v", interruptRun, err)
	}

	cancelChain, cancelConv := newPending("用户取消", "implementation-user-cancel")
	if changed, err := plans.CancelPendingImplementation(ctx, cancelChain.ID, 1, "implementation-user-cancel", cancelConv.ID); err != nil || !changed {
		t.Fatalf("cancel pending = %v, %v", changed, err)
	}
	cancelRun, err := runs.Get(ctx, "implementation-user-cancel")
	if err != nil || cancelRun.Status != RunCancelled || cancelRun.StopReason != RunStopUserCancelled {
		t.Fatalf("cancel run = %+v, %v", cancelRun, err)
	}
}

func TestPlanRepoRecoverConfirmedPendingRunAsInterrupted(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversations := NewConversationRepo(db)
	plans := NewPlanRepo(db, testTaskPolicy())
	runs := NewRunRepo(db, testTaskPolicy())
	conversation := &Conversation{Title: "恢复实施"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	chain := &Plan{ConversationID: conversation.ID, Status: PlanDraft}
	if err := plans.Create(ctx, chain); err != nil {
		t.Fatal(err)
	}
	if err := plans.PublishVersion(ctx, PublishVersionInput{
		PlanID: chain.ID, ExpectedVersion: 0, FromStatus: PlanDraft, ToStatus: PlanAwaiting,
		Version: PlanVersion{PlanID: chain.ID, Version: 1, Body: "恢复版本"},
	}); err != nil {
		t.Fatal(err)
	}
	chain, _ = plans.Get(ctx, chain.ID)
	if err := plans.ConfirmVersion(ctx, ConfirmPlanInput{
		PlanID: chain.ID, ExpectedVersion: 1, ExpectedRevision: chain.Revision, RunID: "implementation-recover",
		ConversationID: conversation.ID, ModelRef: "p::m", EndpointID: "endpoint", PresetID: "standard",
		WorkspacePath: "workspace", WorkspaceMode: WorkspaceBound, ConfigJSON: `{}`,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := runs.RecoverInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := plans.RecoverConfirmedFromRuns(ctx); err != nil {
		t.Fatal(err)
	}
	gotPlan, err := plans.Get(ctx, chain.ID)
	if err != nil || gotPlan.Status != PlanInterrupted {
		t.Fatalf("recovered plan = %+v, %v", gotPlan, err)
	}
	gotRun, err := runs.Get(ctx, "implementation-recover")
	if err != nil || gotRun.Status != RunInterrupted || gotRun.FailurePhase != "recovery" {
		t.Fatalf("recovered run = %+v, %v", gotRun, err)
	}
}

func TestRunRepoPrepareFinishClaimAndRecovery(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversations := NewConversationRepo(db)
	messages := NewMessageRepo(db)
	runs := NewRunRepo(db, testTaskPolicy())
	conversation := &Conversation{Title: "Run 会话"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}

	prepared, err := runs.Prepare(ctx, PrepareRunInput{
		ConversationID: conversation.ID, Source: RunSourceChat, Content: "初始正文",
		ModelRef: "p::m", PresetID: "standard", WorkspaceMode: WorkspaceUnbound,
	})
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Run.Status != RunRunning || prepared.UserMessage.Role != RoleUser || prepared.AssistantMessage.Role != RoleAssistant {
		t.Fatalf("unexpected prepared record: %+v", prepared)
	}
	parts, err := messages.ListParts(ctx, prepared.UserMessage.ID)
	if err != nil || len(parts) != 1 || parts[0].Content != "初始正文" {
		t.Fatalf("initial message parts = %+v, %v", parts, err)
	}
	if err := runs.Finish(ctx, FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: conversation.ID,
		AssistantMessageID: prepared.AssistantMessage.ID, MessageStatus: StatusDone,
	}); err != nil {
		t.Fatal(err)
	}
	gotRun, err := runs.Get(ctx, prepared.Run.ID)
	if err != nil || gotRun.Status != RunDone || gotRun.FinishedAt == nil {
		t.Fatalf("finished run = %+v, %v", gotRun, err)
	}
	gotAssistant, err := messages.Get(ctx, prepared.AssistantMessage.ID)
	if err != nil || gotAssistant.Status != StatusDone {
		t.Fatalf("finished assistant = %+v, %v", gotAssistant, err)
	}

	pending, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, Status: RunPending, Content: "待启动"})
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := runs.ClaimPending(ctx, pending.Run.ID, conversation.ID); err != nil || !claimed {
		t.Fatalf("first claim = %v, %v", claimed, err)
	}
	if claimed, err := runs.ClaimPending(ctx, pending.Run.ID, conversation.ID); err != nil || claimed {
		t.Fatalf("second claim = %v, %v", claimed, err)
	}

	interrupted, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, Status: RunRunning, Content: "中断"})
	if err != nil {
		t.Fatal(err)
	}
	if count, err := runs.RecoverInterrupted(ctx); err != nil || count != 2 {
		t.Fatalf("recover count = %d, %v", count, err)
	}
	gotRun, err = runs.Get(ctx, interrupted.Run.ID)
	if err != nil || gotRun.Status != RunInterrupted || gotRun.FailurePhase != "recovery" {
		t.Fatalf("interrupted run = %+v, %v", gotRun, err)
	}
	gotClaimed, err := runs.Get(ctx, pending.Run.ID)
	if err != nil || gotClaimed.Status != RunInterrupted {
		t.Fatalf("claimed run was not recovered: %+v, %v", gotClaimed, err)
	}
}

func TestRunRepoFinishIsIdempotentAndRollsBackWriteFailures(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversations := NewConversationRepo(db)
	messages := NewMessageRepo(db)
	runs := NewRunRepo(db, testTaskPolicy())
	conversation := &Conversation{Title: "终态会话"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	prepared, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, Content: "终态"})
	if err != nil {
		t.Fatal(err)
	}
	if err := runs.Finish(ctx, FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: conversation.ID,
		AssistantMessageID: "missing-message", MessageStatus: StatusError, FailurePhase: "test",
	}); err != ErrNotFound {
		t.Fatalf("finish error = %v, want ErrNotFound", err)
	}
	gotRun, err := runs.Get(ctx, prepared.Run.ID)
	if err != nil || gotRun.Status != RunRunning || gotRun.FinishedAt != nil {
		t.Fatalf("run changed after failed finish: %+v, %v", gotRun, err)
	}
	gotAssistant, err := messages.Get(ctx, prepared.AssistantMessage.ID)
	if err != nil || gotAssistant.Status != StatusStreaming {
		t.Fatalf("assistant changed after failed finish: %+v, %v", gotAssistant, err)
	}

	finishInput := FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: conversation.ID,
		AssistantMessageID: prepared.AssistantMessage.ID, MessageStatus: StatusDone,
	}
	if err := runs.Finish(ctx, finishInput); err != nil {
		t.Fatal(err)
	}
	finishInput.MessageStatus = StatusError
	finishInput.FailurePhase = "late"
	if err := runs.Finish(ctx, finishInput); err != nil {
		t.Fatalf("repeated finish should be idempotent: %v", err)
	}
	gotRun, err = runs.Get(ctx, prepared.Run.ID)
	if err != nil || gotRun.Status != RunDone || gotRun.FailurePhase != "" {
		t.Fatalf("late finish overwrote terminal run: %+v, %v", gotRun, err)
	}
	gotAssistant, err = messages.Get(ctx, prepared.AssistantMessage.ID)
	if err != nil || gotAssistant.Status != StatusDone {
		t.Fatalf("late finish overwrote terminal message: %+v, %v", gotAssistant, err)
	}
}

func TestRunRepoPrepareRollsBackAllInitialWrites(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversations := NewConversationRepo(db)
	messages := NewMessageRepo(db)
	runs := NewRunRepo(db, testTaskPolicy())
	conversation := &Conversation{Title: "回滚会话"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	_, err := runs.Prepare(ctx, PrepareRunInput{
		RunID: "run-rollback", ConversationID: conversation.ID, Content: "正文",
		UserMessageID: "duplicate-message", AssistantMessageID: "duplicate-message",
	})
	if err == nil {
		t.Fatal("expected duplicate message ID to abort preparation")
	}
	if _, err := runs.Get(ctx, "run-rollback"); err != ErrNotFound {
		t.Fatalf("run survived rollback: %v", err)
	}
	list, err := messages.ListByConversation(ctx, conversation.ID)
	if err != nil || len(list) != 0 {
		t.Fatalf("messages survived rollback: %+v, %v", list, err)
	}
}

func TestRunResultRepoPersistsEvidence(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversations := NewConversationRepo(db)
	runs := NewRunRepo(db, testTaskPolicy())
	results := NewRunResultRepo(db)
	artifacts := NewArtifactRepo(db)
	conversation := &Conversation{Title: "证据会话"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	prepared, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, Content: "证据"})
	if err != nil {
		t.Fatal(err)
	}
	validation := &RunValidation{RunID: prepared.Run.ID, ItemID: "v1", Action: "go test ./...", CallID: "call-1"}
	if err := results.StartValidation(ctx, validation); err != nil {
		t.Fatal(err)
	}
	exitCode := 0
	if err := results.FinishValidation(ctx, validation.ID, ValidationPassed, &exitCode, "通过"); err != nil {
		t.Fatal(err)
	}
	if err := results.AddFile(ctx, &RunFile{RunID: prepared.Run.ID, WorkspacePath: "/workspace", RelativePath: "main.go", Source: "file_write"}); err != nil {
		t.Fatal(err)
	}
	artifact := &Artifact{ConversationID: conversation.ID, RunID: prepared.Run.ID, Title: "报告", Type: "markdown"}
	if err := artifacts.Create(ctx, artifact, "内容"); err != nil {
		t.Fatal(err)
	}
	if err := results.AddArtifact(ctx, &RunArtifact{RunID: prepared.Run.ID, ArtifactID: artifact.ID, Version: 1}); err != nil {
		t.Fatal(err)
	}
	validations, err := results.ListValidations(ctx, prepared.Run.ID)
	if err != nil || len(validations) != 1 || validations[0].Status != ValidationPassed {
		t.Fatalf("validations = %+v, %v", validations, err)
	}
	files, err := results.ListFiles(ctx, prepared.Run.ID)
	if err != nil || len(files) != 1 || files[0].RelativePath != "main.go" {
		t.Fatalf("files = %+v, %v", files, err)
	}
	artifactsForRun, err := results.ListArtifacts(ctx, prepared.Run.ID)
	if err != nil || len(artifactsForRun) != 1 || artifactsForRun[0].Version != 1 {
		t.Fatalf("artifacts = %+v, %v", artifactsForRun, err)
	}
}
