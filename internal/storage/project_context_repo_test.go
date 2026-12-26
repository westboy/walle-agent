package storage

import (
	"context"
	"testing"
)

func TestProjectContextMetricsPersistWithRunTerminalState(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversations := NewConversationRepo(db)
	runs := NewRunRepo(db, testTaskPolicy())
	conversation := &Conversation{Title: "项目上下文指标"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	prepare := func(source string) *PreparedRunRecord {
		t.Helper()
		prepared, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, Source: source, Content: "测试"})
		if err != nil {
			t.Fatal(err)
		}
		return prepared
	}
	finish := func(prepared *PreparedRunRecord, status, variant string, cacheHits int) {
		t.Helper()
		input := FinishRunInput{
			RunID: prepared.Run.ID, ConversationID: conversation.ID, AssistantMessageID: prepared.AssistantMessage.ID,
			MessageStatus: status,
			ProjectContext: &ProjectContextRunMetrics{
				Variant: variant, WorkspaceKey: "sha256:test", MapCalls: 2, MapCacheHits: cacheHits,
				MapOutputTokens: 100, DirListCalls: 1, GrepCalls: 2, FileReadCalls: 3, ToolCalls: 8, ModelRounds: 4,
			},
		}
		if status != StatusDone {
			input.FailurePhase = "test"
			input.FailureCode = string(RunFailureInternal)
			input.StopReason = RunStopTemporaryFailure
		}
		if err := runs.Finish(ctx, input); err != nil {
			t.Fatal(err)
		}
	}

	finish(prepare(RunSourceChat), StatusDone, "treatment", 1)
	finish(prepare(RunSourceChat), StatusError, "control", 0)
	finish(prepare(RunSourceCompare), StatusDone, "treatment", 1)

	rows, err := NewProjectContextRepo(db).Summary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("summary variants = %+v", rows)
	}
	byVariant := make(map[string]ProjectContextVariantSummary, len(rows))
	for _, row := range rows {
		byVariant[row.Variant] = row
	}
	control := byVariant["control"]
	treatment := byVariant["treatment"]
	if control.Runs != 1 || control.SuccessfulRuns != 0 || control.SuccessRate != 0 || control.AvgProjectMapCacheHits != 0 {
		t.Fatalf("control summary = %+v", control)
	}
	if treatment.Runs != 1 || treatment.SuccessfulRuns != 1 || treatment.SuccessRate != 1 ||
		treatment.AvgProjectMapCalls != 2 || treatment.AvgProjectMapCacheHits != 1 || treatment.AvgProjectMapTokens != 100 ||
		treatment.AvgExplorationCalls != 6 || treatment.AvgToolCalls != 8 || treatment.AvgModelRounds != 4 {
		t.Fatalf("treatment summary = %+v", treatment)
	}
}

func TestProjectContextMetricFailureDoesNotChangeRunResult(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversation := &Conversation{Title: "指标失败隔离"}
	if err := NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	runs := NewRunRepo(db, testTaskPolicy())
	prepared, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, Source: RunSourceChat, Content: "测试"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.ExecContext(ctx, `CREATE TRIGGER reject_project_context_metrics BEFORE INSERT ON project_context_runs
		BEGIN SELECT RAISE(ABORT, 'injected metrics failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := runs.Finish(ctx, FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: conversation.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: StatusDone,
		ProjectContext: &ProjectContextRunMetrics{
			Variant: "treatment", WorkspaceKey: "sha256:test", MapCalls: 1,
		},
	}); err != nil {
		t.Fatalf("metrics failure changed run finalization: %v", err)
	}
	run, err := runs.Get(ctx, prepared.Run.ID)
	if err != nil || run.Status != RunDone {
		t.Fatalf("run = %+v, %v", run, err)
	}
	var count int
	if err := db.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM project_context_runs WHERE run_id=?`, prepared.Run.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("failed metrics row was committed: %d", count)
	}
}
