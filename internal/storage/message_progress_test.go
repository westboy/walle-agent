package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type messageProgressFixture struct {
	db       *DB
	runs     *RunRepo
	messages *MessageRepo
	owner    ProgressOwner
}

func newMessageProgressFixture(t *testing.T) *messageProgressFixture {
	t.Helper()
	db := newTestDB(t)
	return prepareProgressFixture(t, db, false)
}

func prepareProgressFixture(t *testing.T, db *DB, fullAccess bool) *messageProgressFixture {
	t.Helper()
	ctx := context.Background()
	conversation := &Conversation{Title: "执行进度验收"}
	if fullAccess {
		conversation.WorkspaceMode, conversation.WorkspacePath = WorkspaceBound, t.TempDir()
	}
	if err := NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	runs := NewRunRepo(db, testTaskPolicy())
	input := PrepareRunInput{ConversationID: conversation.ID, Content: "说明工具进度", ProgressVersion: ProgressVersionOrdered,
		WorkspaceMode: conversation.WorkspaceMode, WorkspacePath: conversation.WorkspacePath}
	if fullAccess {
		expires := time.Now().UTC().Add(time.Minute)
		input.FullAccess = &FullAccessAuthorization{ID: "protected-fixture", PreparationDigest: "protected-fixture", SnapshotJSON: `{}`,
			ExpiresAt: &expires}
	}
	prepared, err := runs.Prepare(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.ProgressVersion != ProgressVersionOrdered || prepared.Run.ProgressVersion != ProgressVersionOrdered {
		t.Fatalf("prepare omitted the ordered manifest: %+v", prepared)
	}
	return &messageProgressFixture{db: db, runs: runs, messages: NewMessageRepo(db), owner: ProgressOwner{
		ConversationID: conversation.ID, RunID: prepared.Run.ID, MessageID: prepared.AssistantMessage.ID,
	}}
}

func (f *messageProgressFixture) snapshot(t *testing.T) *MessageProgress {
	t.Helper()
	progress, err := f.messages.GetMessageProgress(context.Background(), f.owner.ConversationID, f.owner.RunID, f.owner.MessageID)
	if err != nil {
		t.Fatal(err)
	}
	return progress
}

func TestMessageProgressBatchCommitKeepsCanonicalTextAndStableCallPositions(t *testing.T) {
	ctx := context.Background()
	f := newMessageProgressFixture(t)
	version, err := f.runs.Get(ctx, f.owner.RunID)
	if err != nil || version.ProgressVersion != ProgressVersionOrdered {
		t.Fatalf("durable run progress version: %+v, %v", version, err)
	}
	first := ProgressTextInput{PartID: "text-A", Text: "说明 A"}
	commit, err := f.messages.AppendProgressText(ctx, f.owner, first)
	if err != nil || commit.Revision != 1 || commit.CommittedLength != int64(len(first.Text)) {
		t.Fatalf("first text commit: %+v, %v", commit, err)
	}
	if _, err := f.db.SQL.Exec(`CREATE TRIGGER reject_fixture_call BEFORE INSERT ON message_progress_calls WHEN NEW.id = 'reject-call'
		BEGIN SELECT RAISE(ABORT,'injected commit failure'); END`); err != nil {
		t.Fatal(err)
	}
	tail := &ProgressTextInput{PartID: "text-A", Offset: commit.CommittedLength, Text: " 已检查。"}
	batch := RegisterProgressBatchInput{BatchID: "batch-A", TextTail: tail, Calls: []ProgressCallInput{
		{ID: "first-call", UpstreamID: "call_first_provider", Name: "file_read"}, {ID: "reject-call", Name: "shell_exec"},
	}}
	if _, err := f.messages.RegisterProgressBatch(ctx, f.owner, batch); err == nil {
		t.Fatal("injected call insertion unexpectedly succeeded")
	}
	snapshot := f.snapshot(t)
	if snapshot.Revision != 1 || len(snapshot.Parts) != 1 || snapshot.Parts[0].Text != first.Text || snapshot.Parts[0].Sealed {
		t.Fatalf("failed batch partially committed its text/boundary: %+v", snapshot)
	}
	batch.Calls[1].ID = "second-call"
	batchCommit, err := f.messages.RegisterProgressBatch(ctx, f.owner, batch)
	if err != nil || batchCommit.Ordinal != 2 || batchCommit.Revision != 2 {
		t.Fatalf("committed batch: %+v, %v", batchCommit, err)
	}
	replay, err := f.messages.RegisterProgressBatch(ctx, f.owner, batch)
	if err != nil || !replay.Replayed || replay.Revision != batchCommit.Revision {
		t.Fatalf("replayed batch changed history: %+v, %v", replay, err)
	}
	if _, err := f.messages.AppendProgressText(ctx, f.owner, ProgressTextInput{PartID: "text-B", Text: "说明 B。"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first-call", "second-call"} {
		if _, err := f.messages.UpdateProgressCall(ctx, f.owner, ProgressCallUpdate{BatchID: "batch-A", CallID: id, State: ProgressCallRunning}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"second-call", "first-call"} {
		if _, err := f.messages.UpdateProgressCall(ctx, f.owner, ProgressCallUpdate{BatchID: "batch-A", CallID: id, State: ProgressCallSucceeded}); err != nil {
			t.Fatal(err)
		}
	}
	beforeStale := f.snapshot(t).Revision
	stale, err := f.messages.UpdateProgressCall(ctx, f.owner, ProgressCallUpdate{BatchID: "batch-A", CallID: "first-call", State: ProgressCallRunning})
	if err != nil || !stale.Replayed || stale.Revision != beforeStale {
		t.Fatalf("stale execution was not safely ignored: %+v, %v", stale, err)
	}
	snapshot = f.snapshot(t)
	if len(snapshot.Parts) != 3 || snapshot.Parts[0].Text != first.Text+tail.Text || !snapshot.Parts[0].Sealed || snapshot.Parts[2].Text != "说明 B。" ||
		snapshot.Parts[1].Calls[0].ID != "first-call" || snapshot.Parts[1].Calls[1].ID != "second-call" ||
		snapshot.Parts[1].Calls[0].State != ProgressCallSucceeded || snapshot.Parts[1].Calls[0].UpstreamID != "call_first_provider" {
		t.Fatalf("snapshot lost semantic or call order: %+v", snapshot)
	}
	messages, err := f.messages.ListByConversationWithProgress(ctx, f.owner.ConversationID)
	if err != nil || len(messages) != 2 || messages[1].Progress.Revision != snapshot.Revision {
		t.Fatalf("inconsistent conversation hydration: %+v, %v", messages, err)
	}
	var canonical strings.Builder
	for _, part := range messages[1].Parts {
		if part.Type == PartText {
			canonical.WriteString(part.Content)
		}
	}
	if canonical.String() != first.Text+tail.Text+"说明 B。" {
		t.Fatalf("canonical text duplicated or dropped: %q", canonical.String())
	}
	if _, err := f.messages.GetMessageProgress(ctx, "other-conversation", f.owner.RunID, f.owner.MessageID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign owner saw ordered progress: %v", err)
	}
}

func TestMessageProgressLinksThinkingToOrderedPositions(t *testing.T) {
	ctx := context.Background()
	f := newMessageProgressFixture(t)
	first, err := f.messages.AppendProgressThinking(ctx, f.owner, ProgressThinkingInput{PartID: "thinking-A", Text: "第一段思考", Seal: true})
	if err != nil || first.Ordinal != 1 || first.Revision != 1 {
		t.Fatalf("first thinking commit: %+v, %v", first, err)
	}
	if _, err := f.messages.AppendProgressText(ctx, f.owner, ProgressTextInput{PartID: "text-A", Text: "第一段正文"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.messages.RegisterProgressBatch(ctx, f.owner, RegisterProgressBatchInput{BatchID: "batch-A", Calls: []ProgressCallInput{
		{ID: "call-A", Name: "file_read"},
	}}); err != nil {
		t.Fatal(err)
	}
	second, err := f.messages.AppendProgressThinking(ctx, f.owner, ProgressThinkingInput{PartID: "thinking-B", Text: "第二段思考", Seal: true})
	if err != nil || second.Ordinal != 4 || second.Revision != 4 {
		t.Fatalf("second thinking commit: %+v, %v", second, err)
	}
	replay, err := f.messages.AppendProgressThinking(ctx, f.owner, ProgressThinkingInput{PartID: "thinking-B", Text: "第二段思考", Seal: true})
	if err != nil || !replay.Replayed || replay.Revision != second.Revision {
		t.Fatalf("thinking replay changed history: %+v, %v", replay, err)
	}
	sealReplay, err := f.messages.AppendProgressThinking(ctx, f.owner, ProgressThinkingInput{PartID: "thinking-B",
		Offset: int64(len("第二段思考")), Seal: true})
	if err != nil || !sealReplay.Replayed || sealReplay.Revision != second.Revision {
		t.Fatalf("empty thinking seal replay = %+v, %v", sealReplay, err)
	}
	if _, err := f.messages.AppendProgressThinking(ctx, f.owner, ProgressThinkingInput{PartID: "thinking-B",
		Text: "第二", Offset: 0, Seal: true}); !errors.Is(err, ErrProgressConflict) {
		t.Fatalf("partial thinking seal was accepted: %v", err)
	} else if conflict, ok := ProgressConflictInfo(err); !ok || conflict.Kind != ProgressConflictSealedUpdate {
		t.Fatalf("partial thinking seal conflict = %+v", conflict)
	}
	snapshot := f.snapshot(t)
	if len(snapshot.Parts) != 4 || !snapshot.Parts[0].IsThinking || snapshot.Parts[0].Thinking != "第一段思考" ||
		snapshot.Parts[1].Text != "第一段正文" || snapshot.Parts[2].Kind != ProgressPartToolBatch ||
		!snapshot.Parts[3].IsThinking || snapshot.Parts[3].Thinking != "第二段思考" || !snapshot.Parts[3].Sealed {
		t.Fatalf("thinking order = %+v", snapshot)
	}
}

func TestMessageProgressThinkingReplayAppendsVerifiedOverlap(t *testing.T) {
	ctx := t.Context()
	f := newMessageProgressFixture(t)
	if _, err := f.messages.AppendProgressThinking(ctx, f.owner, ProgressThinkingInput{PartID: "thinking-overlap", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	appended, err := f.messages.AppendProgressThinking(ctx, f.owner, ProgressThinkingInput{
		PartID: "thinking-overlap", Text: "llo world", Offset: 2, Seal: true,
	})
	if err != nil || appended.Replayed {
		t.Fatalf("thinking overlap append = %+v, %v", appended, err)
	}
	replay, err := f.messages.AppendProgressThinking(ctx, f.owner, ProgressThinkingInput{
		PartID: "thinking-overlap", Text: "llo world", Offset: 2, Seal: true,
	})
	if err != nil || !replay.Replayed || replay.Revision != appended.Revision {
		t.Fatalf("thinking overlap replay = %+v, %v", replay, err)
	}
	if _, err := f.messages.AppendProgressThinking(ctx, f.owner, ProgressThinkingInput{
		PartID: "thinking-overlap", Text: "llo wurld", Offset: 2,
	}); !errors.Is(err, ErrProgressConflict) {
		t.Fatalf("mismatched thinking overlap error = %v", err)
	} else if conflict, ok := ProgressConflictInfo(err); !ok || conflict.Kind != ProgressConflictContentMismatch {
		t.Fatalf("thinking overlap conflict = %+v", conflict)
	}
	snapshot := f.snapshot(t)
	if len(snapshot.Parts) != 1 || snapshot.Parts[0].Thinking != "hello world" || !snapshot.Parts[0].Sealed {
		t.Fatalf("thinking overlap snapshot = %+v", snapshot)
	}
}

func TestMessageProgressThinkingFallbackIsIdempotentAndOrderedSealWins(t *testing.T) {
	ctx := t.Context()
	f := newMessageProgressFixture(t)
	fallback, err := f.messages.AppendThinkingFallback(ctx, f.owner, "thinking-fallback", "fallback complete")
	if err != nil || fallback.Replayed {
		t.Fatalf("thinking fallback = %+v, %v", fallback, err)
	}
	snapshot := f.snapshot(t)
	if len(snapshot.Parts) != 1 || !snapshot.Parts[0].IsThinking || snapshot.Parts[0].Sealed || snapshot.Parts[0].Thinking != "fallback complete" {
		t.Fatalf("fallback snapshot = %+v", snapshot)
	}
	replay, err := f.messages.AppendThinkingFallback(ctx, f.owner, "thinking-fallback", "fallback complete")
	if err != nil || !replay.Replayed || replay.Revision != fallback.Revision {
		t.Fatalf("fallback replay = %+v, %v", replay, err)
	}
	if _, err := f.messages.AppendThinkingFallback(ctx, f.owner, "thinking-fallback", "different"); !errors.Is(err, ErrProgressConflict) {
		t.Fatalf("changed fallback error = %v", err)
	}
	if _, err := f.messages.AppendProgressThinking(ctx, f.owner, ProgressThinkingInput{
		PartID: "thinking-fallback", Text: "ordered complete", Seal: true,
	}); err != nil {
		t.Fatal(err)
	}
	snapshot = f.snapshot(t)
	if len(snapshot.Parts) != 1 || !snapshot.Parts[0].Sealed || snapshot.Parts[0].Thinking != "ordered complete" {
		t.Fatalf("ordered seal did not override fallback: %+v", snapshot)
	}
	messages, err := f.messages.ListByConversationWithProgress(ctx, f.owner.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range messages {
		for _, part := range message.Parts {
			if part.Type == PartThinkingFallback {
				t.Fatalf("internal fallback leaked into generic message parts: %+v", part)
			}
		}
	}
}

func TestMessageProgressFinishAtomicallySealsTailAndClassifiesOpenCalls(t *testing.T) {
	ctx := context.Background()
	f := newMessageProgressFixture(t)
	if _, err := f.messages.RegisterProgressBatch(ctx, f.owner, RegisterProgressBatchInput{BatchID: "batch-first", Calls: []ProgressCallInput{
		{ID: "started", Name: "file_write"}, {ID: "waiting", Name: "shell_exec"},
	}}); err != nil {
		t.Fatal(err)
	}
	for _, update := range []ProgressCallUpdate{
		{BatchID: "batch-first", CallID: "started", State: ProgressCallRunning},
		{BatchID: "batch-first", CallID: "started", State: ProgressCallWaitingApproval},
		{BatchID: "batch-first", CallID: "waiting", State: ProgressCallWaitingApproval},
	} {
		if _, err := f.messages.UpdateProgressCall(ctx, f.owner, update); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.messages.RegisterProgressBatch(ctx, f.owner, RegisterProgressBatchInput{
		BatchID: "batch-second", Calls: []ProgressCallInput{{ID: "new-slot", Name: "grep"}},
	}); err != nil {
		t.Fatal(err)
	}
	before := f.snapshot(t)
	if !before.Parts[1].BreakBefore {
		t.Fatal("new batch lost the independent preceding approval boundary")
	}
	var committed ProgressCommit
	finish := FinishRunInput{RunID: f.owner.RunID, ConversationID: f.owner.ConversationID,
		AssistantMessageID: f.owner.MessageID, MessageStatus: StatusCancelled,
		ProgressTail: &ProgressTextInput{PartID: "terminal-text", Text: "已保存的尾部", Offset: 123}, ProgressCommit: &committed}
	if err := f.runs.Finish(ctx, finish); !errors.Is(err, ErrProgressConflict) {
		t.Fatalf("invalid terminal flush did not roll back: %v", err)
	}
	run, err := f.runs.Get(ctx, f.owner.RunID)
	if err != nil || run.Status != RunRunning || committed.Revision != 0 || f.snapshot(t).Revision != before.Revision {
		t.Fatalf("failed finish partially committed: %+v, %+v, %v", run, committed, err)
	}
	finish.ProgressTail.Offset = 0
	if err := f.runs.Finish(ctx, finish); err != nil {
		t.Fatal(err)
	}
	result := f.snapshot(t)
	if !result.Finalized || result.Revision != before.Revision+1 || result.Revision != committed.Revision ||
		result.Parts[2].Text != finish.ProgressTail.Text || !result.Parts[2].Sealed ||
		result.Parts[0].Calls[0].State != ProgressCallUnknown || !result.Parts[0].Calls[0].Started ||
		result.Parts[0].Calls[1].State != ProgressCallNotExecuted || result.Parts[0].Calls[1].Started ||
		result.Parts[0].Calls[1].Reason != ProgressReasonCancelledBeforeStart {
		t.Fatalf("incorrect terminal commit: %+v", result)
	}
	if _, err := f.messages.UpdateProgressCall(ctx, f.owner, ProgressCallUpdate{BatchID: "batch-first", CallID: "started", State: ProgressCallSucceeded}); !errors.Is(err, ErrProgressConflict) {
		t.Fatalf("late call rewrote terminal UI: %v", err)
	} else if conflict, ok := ProgressConflictInfo(err); !ok || conflict.Kind != ProgressConflictFinalizedUpdate {
		t.Fatalf("late call conflict = %+v", conflict)
	}
	callReplay, err := f.messages.UpdateProgressCall(ctx, f.owner, ProgressCallUpdate{BatchID: "batch-first", CallID: "started",
		State: ProgressCallUnknown, Reason: ProgressReasonUnknown})
	if err != nil || !callReplay.Replayed || callReplay.Revision != result.Revision {
		t.Fatalf("exact terminal call replay = %+v, %v", callReplay, err)
	}
	callReplay, err = f.messages.UpdateProgressCall(ctx, f.owner, ProgressCallUpdate{BatchID: "batch-first", CallID: "started",
		State: ProgressCallUnknown})
	if err != nil || !callReplay.Replayed || callReplay.Revision != result.Revision {
		t.Fatalf("exact terminal call replay with omitted fields = %+v, %v", callReplay, err)
	}
	for _, state := range []string{ProgressCallQueued, ProgressCallWaitingApproval, ProgressCallRunning} {
		stale, err := f.messages.UpdateProgressCall(ctx, f.owner, ProgressCallUpdate{BatchID: "batch-first", CallID: "started", State: state})
		if err != nil || !stale.Replayed || stale.Revision != result.Revision {
			t.Fatalf("late %s update after finalization = %+v, %v", state, stale, err)
		}
	}
	if afterStale := f.snapshot(t); afterStale.Revision != result.Revision || afterStale.Parts[0].Calls[0].State != ProgressCallUnknown {
		t.Fatalf("late updates changed finalized history: %+v", afterStale)
	}
	var tailReplay ProgressCommit
	replayInput := finish
	replayInput.ProgressCommit = &tailReplay
	if err := f.runs.Finish(ctx, replayInput); err != nil || !tailReplay.Replayed || tailReplay.Revision != result.Revision {
		t.Fatalf("exact terminal tail replay = %+v, %v", tailReplay, err)
	}
	changedTail := finish
	changedTail.ProgressTail = &ProgressTextInput{PartID: finish.ProgressTail.PartID, Text: "已保存的尾端", Offset: 0}
	if err := f.runs.Finish(ctx, changedTail); !errors.Is(err, ErrProgressConflict) {
		t.Fatalf("changed terminal tail was accepted: %v", err)
	} else if conflict, ok := ProgressConflictInfo(err); !ok || conflict.Kind != ProgressConflictContentMismatch {
		t.Fatalf("changed terminal tail conflict = %+v", conflict)
	}
}

func TestMessageProgressFinishDistinguishesUnavailableFromRunTermination(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status string
		reason string
	}{
		{name: "failed", status: StatusError, reason: ProgressReasonRunFailed},
		{name: "ended", status: StatusDone, reason: ProgressReasonRunEnded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := newMessageProgressFixture(t)
			if _, err := f.messages.RegisterProgressBatch(ctx, f.owner, RegisterProgressBatchInput{BatchID: "terminal-batch", Calls: []ProgressCallInput{
				{ID: "unavailable-call", Name: "unknown_tool", State: ProgressCallNotExecuted, Reason: ProgressReasonUnavailable},
				{ID: "unstarted-call", Name: "shell_exec"},
			}}); err != nil {
				t.Fatal(err)
			}
			finish := FinishRunInput{RunID: f.owner.RunID, ConversationID: f.owner.ConversationID,
				AssistantMessageID: f.owner.MessageID, MessageStatus: tc.status}
			if tc.status == StatusError {
				finish.StopReason = RunStopTemporaryFailure
				finish.FailureCode = string(RunFailureUsagePersistence)
			}
			if err := f.runs.Finish(ctx, finish); err != nil {
				t.Fatal(err)
			}
			calls := f.snapshot(t).Parts[0].Calls
			if len(calls) != 2 || calls[0].Reason != ProgressReasonUnavailable || calls[1].State != ProgressCallNotExecuted ||
				calls[1].Started || calls[1].Reason != tc.reason {
				t.Fatalf("terminal call reasons = %+v", calls)
			}
		})
	}
}

func TestMessageProgressMigrationAddsTerminalReasonsWithoutLosingCalls(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	legacy, err := sql.Open("sqlite", filepath.Join(dir, "walle.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(`CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY,applied_at DATETIME NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	entries, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		var version int
		if _, err := fmt.Sscanf(filepath.Base(entry), "%d_", &version); err != nil {
			t.Fatal(err)
		}
		if version >= 40 {
			break
		}
		script, err := migrationsFS.ReadFile(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := legacy.Exec(string(script)); err != nil {
			t.Fatalf("apply legacy migration %s: %v", entry, err)
		}
		if _, err := legacy.Exec(`INSERT INTO schema_migrations(version,applied_at) VALUES (?,CURRENT_TIMESTAMP)`, version); err != nil {
			t.Fatal(err)
		}
	}
	applyWorkspaceIdentityMigrationForTest(t, legacy)
	old := &DB{SQL: legacy}
	conversation := &Conversation{Title: "迁移前工具进度"}
	if err := NewConversationRepo(old).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	runs := NewRunRepo(old, testTaskPolicy())
	prepared, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, Content: "保留调用", ProgressVersion: ProgressVersionOrdered})
	if err != nil {
		t.Fatal(err)
	}
	messages := NewMessageRepo(old)
	owner := ProgressOwner{ConversationID: conversation.ID, RunID: prepared.Run.ID, MessageID: prepared.AssistantMessage.ID}
	if _, err := messages.RegisterProgressBatch(ctx, owner, RegisterProgressBatchInput{BatchID: "legacy-batch", Calls: []ProgressCallInput{
		{ID: "legacy-call", Name: "unknown_tool", State: ProgressCallNotExecuted, Reason: ProgressReasonUnavailable},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	t.Setenv("WALLE_DATA_DIR", dir)
	upgraded, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	upgradedMessages := NewMessageRepo(upgraded)
	if _, err := upgradedMessages.RegisterProgressBatch(ctx, owner, RegisterProgressBatchInput{BatchID: "terminal-batch", Calls: []ProgressCallInput{
		{ID: "terminal-call", Name: "shell_exec"},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := NewRunRepo(upgraded, testTaskPolicy()).Finish(ctx, FinishRunInput{
		RunID: owner.RunID, ConversationID: owner.ConversationID, AssistantMessageID: owner.MessageID,
		MessageStatus: StatusError, StopReason: RunStopTemporaryFailure, FailureCode: string(RunFailureToolBatchFailed),
	}); err != nil {
		t.Fatal(err)
	}
	progress, err := upgradedMessages.GetMessageProgress(ctx, owner.ConversationID, owner.RunID, owner.MessageID)
	if err != nil {
		t.Fatal(err)
	}
	if len(progress.Parts) != 2 || progress.Parts[0].Calls[0].Reason != ProgressReasonUnavailable ||
		progress.Parts[1].Calls[0].Reason != ProgressReasonRunFailed {
		t.Fatalf("migration changed progress semantics: %+v", progress)
	}
}

func TestMessageProgressRecoversAsOneFinalSnapshotWithoutDiagnostics(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dir)
	opened, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = opened.Close() })
	f := prepareProgressFixture(t, opened, true)
	batch := RegisterProgressBatchInput{BatchID: "mock-batch", TextTail: &ProgressTextInput{PartID: "already-saved", Text: "步骤一。"}, Calls: []ProgressCallInput{
		{ID: "executed", UpstreamID: "call_sensitive_context", Name: "shell_exec"}, {ID: "not-started", Name: "file_write"},
	}}
	if _, err := f.messages.RegisterProgressBatch(ctx, f.owner, batch); err != nil {
		t.Fatal(err)
	}
	if _, err := f.messages.UpdateProgressCall(ctx, f.owner, ProgressCallUpdate{BatchID: "mock-batch", CallID: "executed", State: ProgressCallRunning}); err != nil {
		t.Fatal(err)
	}
	if err := opened.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	f.db, f.runs, f.messages = reopened, NewRunRepo(reopened, testTaskPolicy()), NewMessageRepo(reopened)
	if n, err := f.messages.MarkStreamingInterrupted(ctx); n != 0 || err != nil {
		t.Fatalf("ordered message closed before its Run: %d, %v", n, err)
	}
	if n, err := f.runs.RecoverInterrupted(ctx); n != 1 || err != nil {
		t.Fatalf("unexpected recovered run count: %d, %v", n, err)
	}
	progress := f.snapshot(t)
	if !progress.Finalized || progress.Parts[0].Text != batch.TextTail.Text || progress.Parts[1].Calls[0].State != ProgressCallUnknown ||
		progress.Parts[1].Calls[0].UpstreamID != "" || progress.Parts[1].Calls[1].State != ProgressCallNotExecuted {
		t.Fatalf("recovery lost committed/private boundary: %+v", progress)
	}
	if n, err := f.runs.RecoverInterrupted(ctx); n != 0 || err != nil || f.snapshot(t).Revision != progress.Revision {
		t.Fatalf("repeated recovery changed a finalized snapshot: %d, %v", n, err)
	}
}

func TestMessageProgressMigrationRetainsLegacyMessageAndParts(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	legacy, err := sql.Open("sqlite", filepath.Join(dir, "walle.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	if _, err := legacy.Exec(`CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY,applied_at DATETIME NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	entries, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		var version int
		if _, err := fmt.Sscanf(filepath.Base(entry), "%d_", &version); err != nil {
			t.Fatal(err)
		}
		if version >= 20 {
			break
		}
		script, err := migrationsFS.ReadFile(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := legacy.Exec(string(script)); err != nil {
			t.Fatal(err)
		}
		if _, err := legacy.Exec(`INSERT INTO schema_migrations(version,applied_at) VALUES (?,CURRENT_TIMESTAMP)`, version); err != nil {
			t.Fatal(err)
		}
	}
	applyWorkspaceIdentityMigrationForTest(t, legacy)
	old := &DB{SQL: legacy}
	conversation := &Conversation{Title: "旧消息"}
	if err := NewConversationRepo(old).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	message := &Message{ConversationID: conversation.ID, Role: RoleAssistant, Status: StatusDone, RunID: "legacy-run"}
	previous := NewMessageRepo(old)
	if err := previous.Create(ctx, message); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"保留原文。", "再保留这一段。"} {
		if err := previous.AppendPart(ctx, &MessagePart{MessageID: message.ID, Type: PartText, Content: content}); err != nil {
			t.Fatal(err)
		}
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALLE_DATA_DIR", dir)
	upgraded, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	messages := NewMessageRepo(upgraded)
	snapshot, err := messages.GetMessageProgress(ctx, conversation.ID, message.RunID, message.ID)
	if err != nil || snapshot.Version != ProgressVersionLegacy || len(snapshot.Parts) != 0 {
		t.Fatalf("migration manufactured a chronology for old data: %+v, %v", snapshot, err)
	}
	result, err := messages.ListByConversationWithProgress(ctx, conversation.ID)
	if err != nil || len(result) != 1 || result[0].Progress.Version != ProgressVersionLegacy || len(result[0].Parts) != 2 ||
		result[0].Parts[0].Content != "保留原文。" || result[0].Parts[1].Content != "再保留这一段。" {
		t.Fatalf("old message order changed after upgrade: %+v, %v", result, err)
	}
}

func TestMessageProgressSuccessRequiresMatchingOperationReceipt(t *testing.T) {
	ctx := context.Background()
	f := newMessageProgressFixture(t)
	other := prepareProgressFixture(t, f.db, false)
	work := NewWorkItemRepo(f.db, testTaskPolicy())
	begin := func(owner ProgressOwner) *TaskOperation {
		operation, err := work.BeginOperation(ctx, TaskOperationInput{ConversationID: owner.ConversationID, RunID: owner.RunID,
			OperationKey: "fixture-write", ToolName: "file_write", ToolIdentity: "builtin:file_write"})
		if err != nil {
			t.Fatal(err)
		}
		return operation
	}
	operation, unrelated := begin(f.owner), begin(other.owner)
	if _, err := f.messages.RegisterProgressBatch(ctx, f.owner, RegisterProgressBatchInput{BatchID: "receipt-batch",
		Calls: []ProgressCallInput{{ID: "receipt-call", Name: "file_write"}}}); err != nil {
		t.Fatal(err)
	}
	update := ProgressCallUpdate{BatchID: "receipt-batch", CallID: "receipt-call", State: ProgressCallRunning, OperationID: unrelated.ID}
	if _, err := f.messages.UpdateProgressCall(ctx, f.owner, update); !errors.Is(err, ErrNotFound) {
		t.Fatalf("accepted a receipt from a different Run: %v", err)
	}
	update.OperationID = operation.ID
	if _, err := f.messages.UpdateProgressCall(ctx, f.owner, update); err != nil {
		t.Fatal(err)
	}
	update.State = ProgressCallSucceeded
	if _, err := f.messages.UpdateProgressCall(ctx, f.owner, update); !errors.Is(err, ErrProgressConflict) {
		t.Fatalf("pending receipt published success: %v", err)
	}
	if err := work.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.owner.ConversationID, RunID: f.owner.RunID,
		OperationID: operation.ID, AttemptID: operation.AttemptID, Status: TaskOperationSucceeded, Evidence: "确认结果"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.messages.UpdateProgressCall(ctx, f.owner, update); err != nil {
		t.Fatal(err)
	}
	if call := f.snapshot(t).Parts[0].Calls[0]; call.State != ProgressCallSucceeded || call.OperationID != operation.ID {
		t.Fatalf("confirmed receipt not reflected on its call: %+v", call)
	}
	second, err := work.BeginOperation(ctx, TaskOperationInput{ConversationID: f.owner.ConversationID, RunID: f.owner.RunID,
		OperationKey: "fixture-write-again", ToolName: "file_write", ToolIdentity: "builtin:file_write"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.messages.RegisterProgressBatch(ctx, f.owner, RegisterProgressBatchInput{BatchID: "receipt-batch-2",
		Calls: []ProgressCallInput{{ID: "receipt-call-2", Name: "file_write"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.messages.UpdateProgressCall(ctx, f.owner, ProgressCallUpdate{
		BatchID: "receipt-batch-2", CallID: "receipt-call-2", State: ProgressCallRunning, OperationID: second.ID,
	}); err != nil {
		t.Fatal(err)
	}
	if err := work.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.owner.ConversationID, RunID: f.owner.RunID,
		OperationID: second.ID, AttemptID: second.AttemptID, Status: TaskOperationSucceeded, Evidence: "结果在展示更新前已提交"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.runs.RecoverInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	if call := f.snapshot(t).Parts[1].Calls[0]; call.State != ProgressCallSucceeded || call.OperationID != second.ID {
		t.Fatalf("recovery lost the exact completed business receipt: %+v", call)
	}
}

func TestMessageProgressNotExecutedRequiresFailedOperationReceipt(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status       TaskOperationStatus
		wantConflict bool
	}{
		{name: "succeeded receipt conflicts", status: TaskOperationSucceeded, wantConflict: true},
		{name: "failed receipt matches", status: TaskOperationFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := newMessageProgressFixture(t)
			work := NewWorkItemRepo(f.db, testTaskPolicy())
			operation, err := work.BeginOperation(ctx, TaskOperationInput{ConversationID: f.owner.ConversationID, RunID: f.owner.RunID,
				OperationKey: "not-executed-receipt", ToolName: "file_write", ToolIdentity: "builtin:file_write"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.messages.RegisterProgressBatch(ctx, f.owner, RegisterProgressBatchInput{BatchID: "not-executed-batch",
				Calls: []ProgressCallInput{{ID: "not-executed-call", Name: "file_write"}}}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.messages.UpdateProgressCall(ctx, f.owner, ProgressCallUpdate{BatchID: "not-executed-batch",
				CallID: "not-executed-call", State: ProgressCallRunning, OperationID: operation.ID}); err != nil {
				t.Fatal(err)
			}
			if err := work.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.owner.ConversationID, RunID: f.owner.RunID,
				OperationID: operation.ID, AttemptID: operation.AttemptID, Status: tc.status, Evidence: "核对回执"}); err != nil {
				t.Fatal(err)
			}
			_, err = f.messages.UpdateProgressCall(ctx, f.owner, ProgressCallUpdate{BatchID: "not-executed-batch",
				CallID: "not-executed-call", State: ProgressCallNotExecuted, Reason: ProgressReasonNotStarted, OperationID: operation.ID})
			if tc.wantConflict {
				if !errors.Is(err, ErrProgressConflict) {
					t.Fatalf("not-executed update with succeeded receipt = %v", err)
				}
				if conflict, ok := ProgressConflictInfo(err); !ok || conflict.Kind != ProgressConflictReceiptMismatch {
					t.Fatalf("receipt conflict = %+v", conflict)
				}
				if call := f.snapshot(t).Parts[0].Calls[0]; call.State != ProgressCallRunning {
					t.Fatalf("conflicting update changed call state: %+v", call)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if call := f.snapshot(t).Parts[0].Calls[0]; call.State != ProgressCallNotExecuted || call.Reason != ProgressReasonNotStarted {
				t.Fatalf("failed receipt did not match not-executed state: %+v", call)
			}
		})
	}
}

func TestMessageProgressFinalizationPreservesNotStartedReceipt(t *testing.T) {
	ctx := context.Background()
	f := newMessageProgressFixture(t)
	work := NewWorkItemRepo(f.db, testTaskPolicy())
	operation, err := work.BeginOperation(ctx, TaskOperationInput{ConversationID: f.owner.ConversationID, RunID: f.owner.RunID,
		OperationKey: "terminal-not-started", ToolName: "file_write", ToolIdentity: "builtin:file_write"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.messages.RegisterProgressBatch(ctx, f.owner, RegisterProgressBatchInput{BatchID: "terminal-not-started-batch",
		Calls: []ProgressCallInput{{ID: "terminal-not-started-call", Name: "file_write"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.messages.UpdateProgressCall(ctx, f.owner, ProgressCallUpdate{BatchID: "terminal-not-started-batch",
		CallID: "terminal-not-started-call", State: ProgressCallRunning, OperationID: operation.ID}); err != nil {
		t.Fatal(err)
	}
	if err := work.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.owner.ConversationID, RunID: f.owner.RunID,
		OperationID: operation.ID, AttemptID: operation.AttemptID, Status: TaskOperationFailed, NotStarted: true, Evidence: "启动前失败"}); err != nil {
		t.Fatal(err)
	}
	if err := f.runs.Finish(ctx, FinishRunInput{RunID: f.owner.RunID, ConversationID: f.owner.ConversationID,
		AssistantMessageID: f.owner.MessageID, MessageStatus: StatusError, FailurePhase: "run_error",
		FailureCode: string(RunFailureInternal), StopReason: RunStopTemporaryFailure}); err != nil {
		t.Fatal(err)
	}
	call := f.snapshot(t).Parts[0].Calls[0]
	if call.State != ProgressCallNotExecuted || call.Reason != ProgressReasonNotStarted || call.OperationID != operation.ID {
		t.Fatalf("terminal not-started receipt = %+v", call)
	}
}

func TestMessageProgressCreatedOnPlanClaimAndCascadeScoped(t *testing.T) {
	ctx := context.Background()
	f := newMessageProgressFixture(t)
	plans := NewPlanRepo(f.db, testTaskPolicy())
	plan := &Plan{ConversationID: f.owner.ConversationID, Status: PlanDraft}
	if err := plans.Create(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if err := plans.PublishVersion(ctx, PublishVersionInput{PlanID: plan.ID, ExpectedVersion: 0,
		FromStatus: PlanDraft, ToStatus: PlanAwaiting, Version: PlanVersion{PlanID: plan.ID, Version: 1, Body: "等待实施"}}); err != nil {
		t.Fatal(err)
	}
	const planRun = "reserved-plan-progress"
	if err := plans.ConfirmVersion(ctx, ConfirmPlanInput{PlanID: plan.ID, ConversationID: plan.ConversationID,
		ExpectedVersion: 1, RunID: planRun}); err != nil {
		t.Fatal(err)
	}
	reserved, err := f.runs.Get(ctx, planRun)
	if err != nil || reserved.ProgressVersion != ProgressVersionLegacy || reserved.AssistantMessageID != "" {
		t.Fatalf("reserved run got a phantom assistant progress: %+v, %v", reserved, err)
	}
	claimed, err := f.runs.ClaimPendingWithMessages(ctx, ClaimPendingInput{RunID: planRun, ConversationID: plan.ConversationID,
		Content: "执行", ProgressVersion: ProgressVersionOrdered})
	if err != nil || claimed.ProgressVersion != ProgressVersionOrdered {
		t.Fatalf("claim omitted ordered assistant identity: %+v, %v", claimed, err)
	}
	owner := ProgressOwner{ConversationID: plan.ConversationID, RunID: planRun, MessageID: claimed.AssistantMessage.ID}
	if _, err := f.messages.RegisterProgressBatch(ctx, owner, RegisterProgressBatchInput{BatchID: "claimed-batch",
		Calls: []ProgressCallInput{{ID: "claimed-call", Name: "file_read"}}}); err != nil {
		t.Fatal(err)
	}
	other := prepareProgressFixture(t, f.db, false)
	if err := NewConversationRepo(f.db).Delete(ctx, plan.ConversationID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.messages.GetMessageProgress(ctx, plan.ConversationID, planRun, owner.MessageID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted conversation retained readable message progress: %v", err)
	}
	var remaining int
	if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM message_progress_calls WHERE id = 'claimed-call'`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("deletion retained orphaned calls: %d, %v", remaining, err)
	}
	if snapshot := other.snapshot(t); snapshot.Version != ProgressVersionOrdered {
		t.Fatal("deleting one conversation damaged another's progress")
	}
}

func TestMessageProgressAcceptsNotExecutedAfterRunning(t *testing.T) {
	ctx := context.Background()
	f := newMessageProgressFixture(t)
	if _, err := f.messages.RegisterProgressBatch(ctx, f.owner, RegisterProgressBatchInput{BatchID: "batch-rejected",
		Calls: []ProgressCallInput{{ID: "call-not-started", Name: "file_write"}, {ID: "call-rejected", Name: "file_write"}}}); err != nil {
		t.Fatal(err)
	}
	for _, callID := range []string{"call-not-started", "call-rejected"} {
		if _, err := f.messages.UpdateProgressCall(ctx, f.owner, ProgressCallUpdate{BatchID: "batch-rejected", CallID: callID,
			State: ProgressCallRunning}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.messages.UpdateProgressCall(ctx, f.owner, ProgressCallUpdate{BatchID: "batch-rejected", CallID: "call-not-started",
		State: ProgressCallNotExecuted, Reason: ProgressReasonNotStarted}); err != nil {
		t.Fatalf("rejected write call not recorded as not executed: %v", err)
	}
	if _, err := f.messages.UpdateProgressCall(ctx, f.owner, ProgressCallUpdate{BatchID: "batch-rejected", CallID: "call-rejected",
		State: ProgressCallNotExecuted, Reason: ProgressReasonRejected}); err != nil {
		t.Fatalf("rejected reason not accepted: %v", err)
	}
	snapshot := f.snapshot(t)
	calls := snapshot.Parts[len(snapshot.Parts)-1].Calls
	if len(calls) != 2 || calls[0].State != ProgressCallNotExecuted || calls[0].Reason != ProgressReasonNotStarted ||
		calls[1].State != ProgressCallNotExecuted || calls[1].Reason != ProgressReasonRejected {
		t.Fatalf("rejected write calls = %+v", calls)
	}
}

func TestMessageProgressTextReplayIsIdempotent(t *testing.T) {
	ctx := context.Background()
	f := newMessageProgressFixture(t)
	first, err := f.messages.AppendProgressText(ctx, f.owner, ProgressTextInput{PartID: "text-replay", Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []ProgressTextInput{
		{PartID: "text-replay", Text: "hello", Offset: 0},
		{PartID: "text-replay", Text: "llo", Offset: 2},
	} {
		replay, err := f.messages.AppendProgressText(ctx, f.owner, input)
		if err != nil || !replay.Replayed || replay.Revision != first.Revision || replay.CommittedLength != first.CommittedLength {
			t.Fatalf("text replay = %+v, %v", replay, err)
		}
	}
	sealed, err := f.messages.AppendProgressText(ctx, f.owner, ProgressTextInput{PartID: "text-replay", Offset: 5, Seal: true})
	if err != nil || sealed.Replayed || sealed.Revision != first.Revision+1 {
		t.Fatalf("text seal = %+v, %v", sealed, err)
	}
	sealReplay, err := f.messages.AppendProgressText(ctx, f.owner, ProgressTextInput{PartID: "text-replay", Offset: 5, Seal: true})
	if err != nil || !sealReplay.Replayed || sealReplay.Revision != sealed.Revision {
		t.Fatalf("seal replay = %+v, %v", sealReplay, err)
	}
	if _, err := f.messages.AppendProgressText(ctx, f.owner, ProgressTextInput{PartID: "text-replay", Text: "llo world", Offset: 2}); !errors.Is(err, ErrProgressConflict) {
		t.Fatalf("sealed overlap append = %v", err)
	} else if conflict, ok := ProgressConflictInfo(err); !ok || conflict.Kind != ProgressConflictSealedUpdate {
		t.Fatalf("sealed overlap conflict = %+v", conflict)
	}
	snapshot := f.snapshot(t)
	if snapshot.Revision != sealed.Revision || len(snapshot.Parts) != 1 || snapshot.Parts[0].Text != "hello" || !snapshot.Parts[0].Sealed {
		t.Fatalf("text replay changed history: %+v", snapshot)
	}
}

func TestMessageProgressTextReplayAppendsVerifiedOverlap(t *testing.T) {
	ctx := context.Background()
	f := newMessageProgressFixture(t)
	first, err := f.messages.AppendProgressText(ctx, f.owner, ProgressTextInput{PartID: "text-overlap", Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	appended, err := f.messages.AppendProgressText(ctx, f.owner, ProgressTextInput{PartID: "text-overlap", Text: "llo world", Offset: 2})
	if err != nil || appended.Replayed || appended.Revision != first.Revision+1 || appended.CommittedLength != 11 {
		t.Fatalf("overlap append = %+v, %v", appended, err)
	}
	replay, err := f.messages.AppendProgressText(ctx, f.owner, ProgressTextInput{PartID: "text-overlap", Text: "llo world", Offset: 2})
	if err != nil || !replay.Replayed || replay.Revision != appended.Revision {
		t.Fatalf("overlap append replay = %+v, %v", replay, err)
	}
	if _, err := f.messages.AppendProgressText(ctx, f.owner, ProgressTextInput{PartID: "text-overlap", Text: "llo wurld", Offset: 2}); !errors.Is(err, ErrProgressConflict) {
		t.Fatalf("mismatched overlap append = %v", err)
	} else if conflict, ok := ProgressConflictInfo(err); !ok || conflict.Kind != ProgressConflictContentMismatch {
		t.Fatalf("overlap conflict = %+v", conflict)
	}
	snapshot := f.snapshot(t)
	if snapshot.Revision != appended.Revision || len(snapshot.Parts) != 1 || snapshot.Parts[0].Text != "hello world" {
		t.Fatalf("overlap append changed history incorrectly: %+v", snapshot)
	}
}

func TestMessageProgressTextStructuralConflictsAreTyped(t *testing.T) {
	ctx := context.Background()
	f := newMessageProgressFixture(t)
	if _, err := f.messages.AppendProgressText(ctx, f.owner, ProgressTextInput{PartID: "text-conflict", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		input ProgressTextInput
		kind  ProgressConflictKind
	}{
		{name: "content", input: ProgressTextInput{PartID: "text-conflict", Text: "jello", Offset: 0}, kind: ProgressConflictContentMismatch},
		{name: "offset", input: ProgressTextInput{PartID: "text-conflict", Text: "!", Offset: 6}, kind: ProgressConflictOffsetGap},
		{name: "new part offset", input: ProgressTextInput{PartID: "text-gap", Text: "!", Offset: 1}, kind: ProgressConflictOffsetGap},
		{name: "empty append", input: ProgressTextInput{PartID: "text-conflict", Offset: 5}, kind: ProgressConflictInvalidInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.messages.AppendProgressText(ctx, f.owner, tc.input)
			if !errors.Is(err, ErrProgressConflict) {
				t.Fatalf("conflict = %v", err)
			}
			conflict, ok := ProgressConflictInfo(err)
			if !ok || conflict.Kind != tc.kind || conflict.PartID == "" {
				t.Fatalf("typed conflict = %+v", conflict)
			}
		})
	}
}

func TestMessageProgressRejectsCorruptedCommittedLength(t *testing.T) {
	ctx := context.Background()
	f := newMessageProgressFixture(t)
	if _, err := f.messages.AppendProgressText(ctx, f.owner, ProgressTextInput{PartID: "text-length", Text: "abc"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.SQL.Exec(`UPDATE message_progress_parts SET committed_length = 99 WHERE id = 'text-length'`); err != nil {
		t.Fatal(err)
	}
	_, err := f.messages.AppendProgressText(ctx, f.owner, ProgressTextInput{PartID: "text-length", Text: "d", Offset: 3})
	if !errors.Is(err, ErrProgressConflict) {
		t.Fatalf("corrupted length error = %v", err)
	}
	conflict, ok := ProgressConflictInfo(err)
	if !ok || conflict.Kind != ProgressConflictLengthMismatch || conflict.ExpectedLength != 99 || conflict.ActualLength != 3 {
		t.Fatalf("length conflict = %+v", conflict)
	}
}

func TestMessageProgressBatchReplayRejectsChangedInitialState(t *testing.T) {
	ctx := context.Background()
	f := newMessageProgressFixture(t)
	batch := RegisterProgressBatchInput{BatchID: "batch-initial", Calls: []ProgressCallInput{{
		ID: "call-initial", Name: "file_read", State: ProgressCallNotExecuted, Reason: ProgressReasonInvalidRequest,
	}}}
	if _, err := f.messages.RegisterProgressBatch(ctx, f.owner, batch); err != nil {
		t.Fatal(err)
	}
	batch.Calls[0].State = ProgressCallQueued
	batch.Calls[0].Reason = ""
	if _, err := f.messages.RegisterProgressBatch(ctx, f.owner, batch); !errors.Is(err, ErrProgressConflict) {
		t.Fatalf("changed initial batch state error = %v", err)
	}
}
