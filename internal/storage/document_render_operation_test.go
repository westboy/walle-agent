package storage

import (
	"errors"
	"strings"
	"testing"
)

func TestLatestTaskWritesIncludesDocumentRenderHighestRevision(t *testing.T) {
	operations := []TaskOperation{
		{ID: "old-document", ToolName: "document_render", Status: TaskOperationSucceeded, ResultRevision: 4, Evidence: `{"path":"output/report.pdf","sha256":"old"}`},
		{ID: "new-document", ToolName: "document_render", Status: TaskOperationSucceeded, ResultRevision: 9, TargetPath: "output/report.pdf", Evidence: `{"path":"output/report.pdf","sha256":"new"}`},
		{ID: "failed-document", ToolName: "document_render", Status: TaskOperationFailed, ResultRevision: 10, TargetPath: "output/report.pdf"},
		{ID: "text-write", ToolName: "file_write", Status: TaskOperationSucceeded, ResultRevision: 5, TargetPath: "notes.md"},
	}
	latest := LatestTaskWrites(operations)
	if got := latest["output/report.pdf"].ID; got != "new-document" {
		t.Fatalf("latest document = %q, want highest successful result revision", got)
	}
	if got := latest["notes.md"].ID; got != "text-write" {
		t.Fatalf("latest text write = %q", got)
	}
	if len(latest) != 2 {
		t.Fatalf("latest writes = %#v", latest)
	}
}

func TestDocumentRenderRespectsRequestAndFallbackWriteConflicts(t *testing.T) {
	ctx := t.Context()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("保留文档目标写冲突"))
	conflict, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "conflicted-write",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", TargetPath: "output/report.docx",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: conflict.ID, AttemptID: conflict.AttemptID,
		Status: TaskOperationFailed, Evidence: "写入冲突", NotStarted: true, TargetPath: "output/report.docx",
		ConflictVersion: strings.Repeat("a", 64),
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		targets []string
		blocked bool
	}{
		{name: "requested pdf", targets: []string{"output/report.pdf"}, blocked: false},
		{name: "fallback docx", targets: []string{"output/report.pdf", "output/report.docx"}, blocked: true},
		{name: "direct docx", targets: []string{"output/report.docx"}, blocked: true},
		{name: "unrelated", targets: []string{"output/other.pdf", "output/other.docx"}, blocked: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			operation, err := f.items.BeginOperation(ctx, TaskOperationInput{
				ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "document-" + tc.name,
				ToolName: "document_render", ToolIdentity: "document_render", ConflictTargetPaths: tc.targets,
			})
			if tc.blocked {
				if !errors.Is(err, ErrTaskWriteConflict) || operation != nil {
					t.Fatalf("conflicted document admitted: %+v, %v", operation, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if operation.TargetPath != "" {
				t.Fatalf("candidate paths were persisted as the document target: %q", operation.TargetPath)
			}
		})
	}
}

func TestDocumentRenderCannotBypassConflictWithUnknownTarget(t *testing.T) {
	ctx := t.Context()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("无目标写冲突"))
	conflict, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "unknown-target-write",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", TargetPath: "legacy.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: conflict.ID, AttemptID: conflict.AttemptID,
		Status: TaskOperationFailed, Evidence: "写入冲突", NotStarted: true, TargetPath: "legacy.txt",
		ConflictVersion: strings.Repeat("b", 64),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.SQL.Exec(`UPDATE conversation_task_operations SET target_path='' WHERE id=?`, conflict.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "document-unknown-target",
		ToolName: "document_render", ToolIdentity: "document_render", ConflictTargetPaths: []string{"output/report.docx"},
	}); !errors.Is(err, ErrTaskWriteConflict) {
		t.Fatalf("document bypassed conflict without a known target: %v", err)
	}
}

func TestHasSuccessfulFileWriteIncludesDocumentRenderButNotSuperseded(t *testing.T) {
	for _, tc := range []struct {
		name       string
		tool       string
		superseded bool
		want       ConversationTaskState
	}{
		{name: "text write", tool: "file_write", want: ConversationTaskReady},
		{name: "document render", tool: "document_render", want: ConversationTaskReady},
		{name: "superseded document", tool: "document_render", superseded: true, want: ConversationTaskEnded},
		{name: "other tool", tool: "shell_exec", want: ConversationTaskEnded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f := newTaskRepositoryFixture(t)
			run := prepareTaskTestRun(t, f, f.input("空清单交付"))
			operation, err := f.items.BeginOperation(ctx, TaskOperationInput{
				ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: tc.name,
				ToolName: tc.tool, ToolIdentity: "test:" + tc.tool,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
				ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
				Status: TaskOperationSucceeded, Evidence: `{"path":"report.docx"}`,
			}); err != nil {
				t.Fatal(err)
			}
			if tc.superseded {
				if _, err := f.db.SQL.Exec(`UPDATE conversation_task_operations SET superseded=1 WHERE id=?`, operation.ID); err != nil {
					t.Fatal(err)
				}
			}
			finishTaskTestRun(t, f, run, RunDone, "", false)
			view, err := f.tasks.GetView(ctx, f.conv.ID, operation.TaskID)
			if err != nil {
				t.Fatal(err)
			}
			if view.Task.State != tc.want {
				t.Fatalf("terminal state = %q, want %q", view.Task.State, tc.want)
			}
		})
	}
}
