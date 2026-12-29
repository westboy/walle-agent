package storage

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestTrajectoryTransientPurgeProtectsUncoveredRuns(t *testing.T) {
	db := newTestDB(t)
	covered := prepareProgressFixture(t, db, false)
	if _, err := covered.messages.AppendProgressThinking(t.Context(), covered.owner, ProgressThinkingInput{PartID: "covered-thinking", Text: "thought", Seal: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := covered.messages.AppendProgressText(t.Context(), covered.owner, ProgressTextInput{PartID: "covered-text", Text: "body", Seal: true}); err != nil {
		t.Fatal(err)
	}
	repo := NewTrajectoryRepo(db)
	for _, event := range []RunEvent{
		{RunID: covered.owner.RunID, Seq: 1, Type: "thinking", Payload: json.RawMessage(`{"text":"thought"}`)},
		{RunID: covered.owner.RunID, Seq: 2, Type: "delta", Payload: json.RawMessage(`{"text":"body"}`)},
	} {
		if err := repo.Append(t.Context(), &event); err != nil {
			t.Fatal(err)
		}
	}
	protected := prepareProgressFixture(t, db, false)
	if err := repo.Append(t.Context(), &RunEvent{
		RunID: protected.owner.RunID, Seq: 1, Type: "delta", Payload: json.RawMessage(`{"text":"orphan"}`),
	}); err != nil {
		t.Fatal(err)
	}

	plan, err := repo.PreviewTransientPurge(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if plan.SelectionHash == "" || plan.TotalRuns != 2 || plan.EligibleRuns != 1 || plan.ProtectedRuns != 1 ||
		plan.TotalEvents != 3 || plan.EligibleEvents != 2 || plan.ProtectedEvents != 1 {
		t.Fatalf("transient purge plan = %+v", plan)
	}
	var lastRowID int64
	for {
		batch, err := repo.PurgeTransientBatch(t.Context(), plan, lastRowID, 1)
		if err != nil {
			t.Fatal(err)
		}
		lastRowID = batch.LastRowID
		if batch.Done {
			break
		}
	}
	coveredEvents, err := repo.ListByRun(t.Context(), covered.owner.RunID)
	if err != nil || len(coveredEvents) != 0 {
		t.Fatalf("covered events were not purged: %+v, %v", coveredEvents, err)
	}
	protectedEvents, err := repo.ListByRun(t.Context(), protected.owner.RunID)
	if err != nil || len(protectedEvents) != 1 {
		t.Fatalf("protected events were removed: %+v, %v", protectedEvents, err)
	}
}

func TestTrajectoryRawThinkingPurgeDeletesOnlyExactDuplicates(t *testing.T) {
	db := newTestDB(t)
	exact := prepareProgressFixture(t, db, false)
	if _, err := exact.messages.AppendProgressThinking(t.Context(), exact.owner, ProgressThinkingInput{PartID: "exact-thinking", Text: "same", Seal: true}); err != nil {
		t.Fatal(err)
	}
	if err := exact.messages.AppendPart(t.Context(), &MessagePart{MessageID: exact.owner.MessageID, Type: PartThinking, Content: "same"}); err != nil {
		t.Fatal(err)
	}
	different := prepareProgressFixture(t, db, false)
	if _, err := different.messages.AppendProgressThinking(t.Context(), different.owner, ProgressThinkingInput{PartID: "different-thinking", Text: "ordered", Seal: true}); err != nil {
		t.Fatal(err)
	}
	if err := different.messages.AppendPart(t.Context(), &MessagePart{MessageID: different.owner.MessageID, Type: PartThinking, Content: "different"}); err != nil {
		t.Fatal(err)
	}

	repo := NewTrajectoryRepo(db)
	plan, err := repo.PreviewRawThinkingPurge(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if plan.Messages != 1 || plan.Parts != 1 || plan.Bytes != 4 || len(plan.PartIDs) != 1 {
		t.Fatalf("raw thinking plan = %+v", plan)
	}
	batch, err := repo.PurgeRawThinkingBatch(t.Context(), plan, 500)
	if err != nil {
		t.Fatal(err)
	}
	if batch.DeletedParts != 1 || !batch.Done {
		t.Fatalf("raw thinking batch = %+v", batch)
	}
	for _, tc := range []struct {
		messageID string
		want      int
	}{{exact.owner.MessageID, 0}, {different.owner.MessageID, 1}} {
		var count int
		if err := db.SQL.QueryRow(`SELECT COUNT(*) FROM message_parts WHERE message_id=? AND type='thinking' AND progress_part_id IS NULL`, tc.messageID).Scan(&count); err != nil || count != tc.want {
			t.Fatalf("raw thinking count for %s = %d, want %d, err=%v", tc.messageID, count, tc.want, err)
		}
	}
}

func TestTrajectoryDatabaseBackupUsesSQLiteSnapshot(t *testing.T) {
	db := newTestDB(t)
	destination := filepath.Join(t.TempDir(), "walle-backup.db")
	if err := db.BackupDatabase(t.Context(), destination); err != nil {
		t.Fatal(err)
	}
	backup, err := sql.Open("sqlite", destination)
	if err != nil {
		t.Fatal(err)
	}
	defer backup.Close()
	var migrations int
	if err := backup.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&migrations); err != nil || migrations == 0 {
		t.Fatalf("backup migrations = %d, err=%v", migrations, err)
	}
}

func TestTrajectoryTransientPurgeResumeAlignsPartialDeletion(t *testing.T) {
	db := newTestDB(t)
	covered := prepareProgressFixture(t, db, false)
	if _, err := covered.messages.AppendProgressThinking(t.Context(), covered.owner, ProgressThinkingInput{PartID: "resume-thinking", Text: "thought", Seal: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := covered.messages.AppendProgressText(t.Context(), covered.owner, ProgressTextInput{PartID: "resume-text", Text: "body", Seal: true}); err != nil {
		t.Fatal(err)
	}
	protected := prepareProgressFixture(t, db, false)
	repo := NewTrajectoryRepo(db)
	for _, event := range []RunEvent{
		{RunID: covered.owner.RunID, Seq: 1, Type: "thinking", Payload: json.RawMessage(`{"text":"th"}`)},
		{RunID: covered.owner.RunID, Seq: 2, Type: "thinking", Payload: json.RawMessage(`{"text":"ought"}`)},
		{RunID: covered.owner.RunID, Seq: 3, Type: "delta", Payload: json.RawMessage(`{"text":"bo"}`)},
		{RunID: covered.owner.RunID, Seq: 4, Type: "delta", Payload: json.RawMessage(`{"text":"dy"}`)},
		{RunID: protected.owner.RunID, Seq: 1, Type: "delta", Payload: json.RawMessage(`{"text":"orphan"}`)},
	} {
		if err := repo.Append(t.Context(), &event); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := repo.PreviewTransientPurge(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if plan.EligibleEvents != 4 || plan.ProtectedEvents != 1 || len(plan.ProtectedRunIDs) != 1 {
		t.Fatalf("resume plan = %+v", plan)
	}
	first, err := repo.PurgeTransientBatch(t.Context(), plan, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if first.Deleted != 2 || first.Done {
		t.Fatalf("first batch = %+v", first)
	}
	progress, err := repo.ReconcileTransientPurgeResume(t.Context(), plan, first.LastRowID, first.Deleted)
	if err != nil {
		t.Fatal(err)
	}
	if progress.Deleted != 2 || progress.LastRowID != first.LastRowID {
		t.Fatalf("aligned progress = %+v, first=%+v", progress, first)
	}
	lastRowID := progress.LastRowID
	for {
		batch, err := repo.PurgeTransientBatch(t.Context(), plan, lastRowID, 2)
		if err != nil {
			t.Fatal(err)
		}
		lastRowID = batch.LastRowID
		if batch.Done {
			break
		}
	}
	remaining, err := repo.CountTransientEvents(t.Context())
	if err != nil || remaining != 1 {
		t.Fatalf("remaining = %d, want protected event only, err=%v", remaining, err)
	}
}

func TestTrajectoryTransientPurgeResumeRecoversUncheckpointedCommit(t *testing.T) {
	db := newTestDB(t)
	covered := prepareProgressFixture(t, db, false)
	if _, err := covered.messages.AppendProgressText(t.Context(), covered.owner, ProgressTextInput{PartID: "crash-text", Text: "body", Seal: true}); err != nil {
		t.Fatal(err)
	}
	repo := NewTrajectoryRepo(db)
	for index, text := range []string{"a", "b", "c"} {
		if err := repo.Append(t.Context(), &RunEvent{RunID: covered.owner.RunID, Seq: int64(index + 1), Type: "delta", Payload: json.RawMessage(`{"text":"` + text + `"}`)}); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := repo.PreviewTransientPurge(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	batch, err := repo.PurgeTransientBatch(t.Context(), plan, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	progress, err := repo.ReconcileTransientPurgeResume(t.Context(), plan, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if progress.Deleted != batch.Deleted || progress.LastRowID < batch.LastRowID {
		t.Fatalf("crash recovery progress = %+v, committed batch = %+v", progress, batch)
	}
}

func TestTrajectoryTransientPurgeResumeRejectsSelectionChanges(t *testing.T) {
	t.Run("new transient event", func(t *testing.T) {
		db := newTestDB(t)
		covered := prepareProgressFixture(t, db, false)
		if _, err := covered.messages.AppendProgressText(t.Context(), covered.owner, ProgressTextInput{PartID: "new-event-text", Text: "body", Seal: true}); err != nil {
			t.Fatal(err)
		}
		repo := NewTrajectoryRepo(db)
		if err := repo.Append(t.Context(), &RunEvent{RunID: covered.owner.RunID, Seq: 1, Type: "delta", Payload: json.RawMessage(`{"text":"body"}`)}); err != nil {
			t.Fatal(err)
		}
		plan, err := repo.PreviewTransientPurge(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.Append(t.Context(), &RunEvent{RunID: covered.owner.RunID, Seq: 2, Type: "thinking", Payload: json.RawMessage(`{"text":"new"}`)}); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.ReconcileTransientPurgeResume(t.Context(), plan, 0, 0); err == nil {
			t.Fatal("new transient event was accepted on resume")
		}
	})
	t.Run("protected event removed", func(t *testing.T) {
		db := newTestDB(t)
		protected := prepareProgressFixture(t, db, false)
		repo := NewTrajectoryRepo(db)
		event := &RunEvent{RunID: protected.owner.RunID, Seq: 1, Type: "delta", Payload: json.RawMessage(`{"text":"orphan"}`)}
		if err := repo.Append(t.Context(), event); err != nil {
			t.Fatal(err)
		}
		plan, err := repo.PreviewTransientPurge(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.SQL.Exec(`DELETE FROM run_events WHERE id=?`, event.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.ReconcileTransientPurgeResume(t.Context(), plan, 0, 0); err == nil {
			t.Fatal("protected event deletion was accepted on resume")
		}
	})
}

func TestTrajectoryRawThinkingPurgeRevalidatesExactDuplicate(t *testing.T) {
	db := newTestDB(t)
	fixture := prepareProgressFixture(t, db, false)
	if _, err := fixture.messages.AppendProgressThinking(t.Context(), fixture.owner, ProgressThinkingInput{PartID: "revalidate-thinking", Text: "same", Seal: true}); err != nil {
		t.Fatal(err)
	}
	if err := fixture.messages.AppendPart(t.Context(), &MessagePart{MessageID: fixture.owner.MessageID, Type: PartThinking, Content: "same"}); err != nil {
		t.Fatal(err)
	}
	repo := NewTrajectoryRepo(db)
	plan, err := repo.PreviewRawThinkingPurge(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.PartIDs) != 1 {
		t.Fatalf("raw thinking plan = %+v", plan)
	}
	if _, err := db.SQL.Exec(`UPDATE message_parts SET content='changed' WHERE id=?`, plan.PartIDs[0]); err != nil {
		t.Fatal(err)
	}
	batch, err := repo.PurgeRawThinkingBatch(t.Context(), plan, 500)
	if err != nil {
		t.Fatal(err)
	}
	if batch.DeletedParts != 0 || batch.DeletedMessages != 0 || !batch.Done {
		t.Fatalf("changed raw thinking was deleted: %+v", batch)
	}
	var count int
	if err := db.SQL.QueryRow(`SELECT COUNT(*) FROM message_parts WHERE id=?`, plan.PartIDs[0]).Scan(&count); err != nil || count != 1 {
		t.Fatalf("raw thinking count = %d, err=%v", count, err)
	}
}
