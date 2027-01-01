package storage

import (
	"context"
	"errors"
	"testing"
)

// 纯附件（无文本片段）的用户消息同样必须建立任务归属，否则首个工具调用会以 ErrTaskNotApplicable 中止整轮。
func TestTaskOperationAdmittedForAttachmentOnlyMessage(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	ctx := context.Background()
	info, err := NewMessageRepo(f.db).StageAttachment(ctx, f.conv.ID,
		AttachmentInfo{Name: "screenshot.png", MediaType: "image/png", Width: 10, Height: 20}, []byte("fixture"))
	if err != nil {
		t.Fatal(err)
	}
	input := f.input("")
	input.AttachmentIDs = []string{info.ID}
	input.AttachmentEndpointHash = "endpoint-a"
	prepared, err := f.runs.Prepare(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	operation, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: prepared.Run.ID, OperationKey: "attachment-only-key",
		ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", Scope: f.conv.WorkspacePath,
	})
	if err != nil || operation == nil {
		t.Fatalf("attachment-only tool evidence: %v", err)
	}
	task, err := f.tasks.GetByRun(ctx, f.conv.ID, prepared.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Title != "附件：screenshot.png" {
		t.Fatalf("attachment-only task title = %q", task.Title)
	}
}

// 既无文本也无附件的用户消息不能凭空建立任务。
func TestTaskOperationRejectedWithoutTextOrAttachment(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	ctx := context.Background()
	prepared, err := f.runs.Prepare(ctx, f.input(""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: prepared.Run.ID, OperationKey: "empty-key",
		ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", Scope: f.conv.WorkspacePath,
	}); !errors.Is(err, ErrTaskNotApplicable) {
		t.Fatalf("empty message must stay inapplicable: %v", err)
	}
}

func TestTaskContinuationDigestIncludesOrderedExplicitAttachments(t *testing.T) {
	base := TaskContinuationInput{TaskID: "task-1", RequestID: "request-1", ExpectedRevision: 3, Action: TaskContinuationActionSupplement}
	withoutAttachments := taskRequestDigest(base, "继续")
	base.AttachmentIDs = []string{"attachment-a", "attachment-b"}
	withAttachments := taskRequestDigest(base, "继续")
	if withAttachments == withoutAttachments {
		t.Fatal("explicit attachments must participate in continuation digest")
	}
	base.AttachmentIDs = []string{"attachment-b", "attachment-a"}
	if reordered := taskRequestDigest(base, "继续"); reordered == withAttachments {
		t.Fatal("attachment order must participate in continuation digest")
	}
	base.AttachmentIDs = nil
	if taskRequestDigest(base, "继续") != withoutAttachments {
		t.Fatal("no-attachment digest must remain backward compatible")
	}
}
