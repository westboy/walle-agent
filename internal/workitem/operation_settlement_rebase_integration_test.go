package workitem

import (
	"context"
	"strings"
	"testing"

	"walle-agent/internal/storage"
)

// TestLocalReplaySupersedesWorkItemLessAndForeignItemConflicts 复刻事故现场：
// 工作项全部完成后残留多条同路径写冲突（work_item_id 分别为空、属于已完成工作项、属于另一工作项），
// 一次无工作项的 oldText 局部写入成功后应在同事务把同路径合格冲突全部置 superseded（same_path_rebase），
// 同时不牵连跨路径冲突、unverified 冲突与普通非冲突失败。
func TestLocalReplaySupersedesWorkItemLessAndForeignItemConflicts(t *testing.T) {
	f := newSettlementIntegrationFixture(t)
	ctx := context.Background()
	itemA := f.createItem(t)

	newConflict := func(key, targetPath, workItemID, version string) *storage.TaskOperation {
		t.Helper()
		op, err := f.items.BeginOperation(ctx, storage.TaskOperationInput{
			ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationKey: key, KeyVersion: 2,
			ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: workItemID,
			Scope: f.conv.WorkspacePath, TargetPath: targetPath,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.items.FinishOperation(ctx, storage.FinishTaskOperationInput{
			ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationID: op.ID, AttemptID: op.AttemptID,
			Status: storage.TaskOperationFailed, Evidence: "写冲突", NotStarted: true, TargetPath: targetPath,
			ConflictVersion: version,
		}); err != nil {
			t.Fatal(err)
		}
		return op
	}

	versionA := strings.Repeat("b", 64)
	// 工作项 A in_progress 期间产生的冲突 1（有归属）。
	conflictItemA := newConflict("conflict-a", "a.txt", itemA.ID, versionA)
	// 完成 A 后新建 B 并置 in_progress，让冲突 2 归属 B。
	if _, err := f.items.UpdateForExecution(ctx, f.run.Run.ID, itemA.ID, storage.WorkItemChanges{Status: storage.WorkItemCompleted}); err != nil {
		t.Fatal(err)
	}
	itemB := f.createItem(t)
	conflictItemB := newConflict("conflict-b", "a.txt", itemB.ID, versionA)
	// 完成 B，确保后续没有任何 in_progress 工作项。
	if _, err := f.items.UpdateForExecution(ctx, f.run.Run.ID, itemB.ID, storage.WorkItemChanges{Status: storage.WorkItemCompleted}); err != nil {
		t.Fatal(err)
	}
	// 无工作项写冲突（截图中残留的类型）以及对照行：跨路径冲突、unverified 冲突。
	conflictNoItem := newConflict("conflict-no-item", "a.txt", "", versionA)
	conflictOtherPath := newConflict("conflict-other-path", "other.txt", "", strings.Repeat("c", 64))
	conflictUnverified := newConflict("conflict-unverified", "a.txt", "", "unverified")

	// 无 in_progress 工作项下，同路径 KeyVersion=2 局部重放不带 work_item_id 也应准入且不携带 WriteConflict 标记。
	replacement, err := f.items.BeginOperation(ctx, storage.TaskOperationInput{
		ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationKey: "rebase-local-edit", KeyVersion: 2,
		ToolName: "file_write", ToolIdentity: "builtin:file_write",
		Scope: f.conv.WorkspacePath, TargetPath: "a.txt",
	})
	if err != nil {
		t.Fatalf("work-item-less local replay rejected: %v", err)
	}
	if replacement.WriteConflict || replacement.WorkItemID != "" {
		t.Fatalf("local replay unexpected flags: %+v", replacement)
	}
	committed := int64(0)
	if err := f.items.FinishOperation(ctx, storage.FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationID: replacement.ID, AttemptID: replacement.AttemptID,
		Status: storage.TaskOperationSucceeded, Evidence: `{"path":"a.txt"}`, TargetPath: "a.txt", CommittedRevision: &committed,
	}); err != nil {
		t.Fatal(err)
	}

	view, err := f.tasks.GetView(ctx, f.conv.ID, itemA.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	supersededByID := make(map[string]bool)
	for _, op := range view.Operations {
		supersededByID[op.ID] = op.Superseded
	}
	for _, id := range []string{conflictItemA.ID, conflictItemB.ID, conflictNoItem.ID} {
		if !supersededByID[id] {
			t.Fatalf("conflict %s was not superseded by local replay", id)
		}
	}
	for _, id := range []string{conflictOtherPath.ID, conflictUnverified.ID} {
		if supersededByID[id] {
			t.Fatalf("ineligible conflict %s was wrongly superseded", id)
		}
	}
	if committed <= 0 || committed >= view.Task.Revision {
		t.Fatalf("committed revision=%d task revision=%d", committed, view.Task.Revision)
	}

	rows, err := f.db.SQL.Query(`SELECT rejected_operation_id,reason_code FROM conversation_task_operation_supersessions WHERE replacement_operation_id=?`, replacement.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	reasons := make(map[string]string)
	for rows.Next() {
		var id, reason string
		if err := rows.Scan(&id, &reason); err != nil {
			t.Fatal(err)
		}
		reasons[id] = reason
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(reasons) != 3 {
		t.Fatalf("supersession rows = %v, want 3 rows", reasons)
	}
	for _, id := range []string{conflictItemA.ID, conflictItemB.ID, conflictNoItem.ID} {
		if reasons[id] != "same_path_rebase" {
			t.Fatalf("conflict %s supersession reason = %q, want same_path_rebase", id, reasons[id])
		}
	}
}
