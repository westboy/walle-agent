package builtin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walle-agent/internal/gitdiff"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

// TestFileWriteSnapshotFailureIsTrueFileSnapshotEvidence 锁定写前快照保存失败属于 §5.7 真 operation_evidence 白名单：
// 内层即使包 context.DeadlineExceeded 也只能作为诊断根因，绝不洗进业务分类链；文件内容保持未写状态。
func TestFileWriteSnapshotFailureIsTrueFileSnapshotEvidence(t *testing.T) {
	ws := t.TempDir()
	targetPath := filepath.Join(ws, "existing.txt")
	if err := os.WriteFile(targetPath, []byte("before content"), 0o644); err != nil {
		t.Fatal(err)
	}
	snapshotCause := errors.New("injected snapshot backup storage failure")
	writer, err := NewFileWriteWithRecorder(ws, func(context.Context, *storage.RunFile) error { return nil },
		func(string) (string, error) {
			return "", errors.Join(snapshotCause, context.DeadlineExceeded)
		})
	if err != nil {
		t.Fatal(err)
	}
	journal := &taskEffectReceiptJournal{}
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{
		ConversationID: "conversation", RunID: "run", Workspace: ws, WorkspaceBound: true,
		WorkspaceMode: storage.WorkspaceBound, PermissionMode: tools.PermAuto,
		OperationJournal: journal, Writes: &gitdiff.WriteHistory{},
	})
	entry := tools.Entry{Name: "file_write", Identity: "builtin:file_write", Risk: tools.RiskLow, Effect: tools.EffectReported, Tool: writer}
	out, err := tools.ExecuteGuarded(ctx, entry, `{"path":"existing.txt","content":"after content"}`, nil)
	if err == nil || !errors.Is(err, tools.ErrOperationEvidence) {
		t.Fatalf("snapshot failure must stop as fatal ErrOperationEvidence, out=%q err=%v", out, err)
	}
	stage, _, ok := tools.OperationEvidenceDetails(err)
	if !ok || stage != tools.OperationEvidenceFileSnapshot {
		t.Fatalf("evidence stage = %q ok=%v, want %s", stage, ok, tools.OperationEvidenceFileSnapshot)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, snapshotCause) {
		t.Fatalf("snapshot evidence leaked inner cause into classification chain: %v", err)
	}
	if !storage.DiagnosticErrorIs(err, context.DeadlineExceeded) || !storage.DiagnosticErrorIs(err, snapshotCause) ||
		!strings.Contains(storage.DiagnosticErrorText(err), "injected snapshot backup storage failure") {
		t.Fatalf("diagnostic chain lost snapshot root cause: %s", storage.DiagnosticErrorText(err))
	}
	data, readErr := os.ReadFile(targetPath)
	if readErr != nil || string(data) != "before content" {
		t.Fatalf("snapshot failure modified target file: %q %v", string(data), readErr)
	}
	if journal.result.Status == storage.TaskOperationSucceeded {
		t.Fatalf("snapshot failure recorded succeeded receipt: %+v", journal.result)
	}
}

// TestFileWriteAppendReceiptHashFailureIsTrueFileReceiptEvidence 锁定追加写后哈希回执失败属于 file_receipt 白名单：
// 文件已真实追加（不能伪装 not_started 或写前拒绝），审计回执保持 unknown 未确认，Run 按 ErrOperationEvidence 停轮核验。
func TestFileWriteAppendReceiptHashFailureIsTrueFileReceiptEvidence(t *testing.T) {
	ws := t.TempDir()
	targetPath := filepath.Join(ws, "append.txt")
	if err := os.WriteFile(targetPath, []byte("head"), 0o644); err != nil {
		t.Fatal(err)
	}
	writer, err := NewFileWrite(ws)
	if err != nil {
		t.Fatal(err)
	}
	originalHasher := hashWrittenFileAfterAppend
	hashWrittenFileAfterAppend = func(*os.Root, string, os.FileInfo) (string, error) {
		return "", errors.New("injected append receipt hash failure")
	}
	t.Cleanup(func() { hashWrittenFileAfterAppend = originalHasher })

	journal := &taskEffectReceiptJournal{}
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{
		ConversationID: "conversation", RunID: "run", Workspace: ws, WorkspaceBound: true,
		WorkspaceMode: storage.WorkspaceBound, PermissionMode: tools.PermAuto,
		OperationJournal: journal,
	})
	entry := tools.Entry{Name: "file_write", Identity: "builtin:file_write", Risk: tools.RiskLow, Effect: tools.EffectReported, Tool: writer}
	out, err := tools.ExecuteGuarded(ctx, entry, `{"path":"append.txt","content":"+tail","append":true}`, nil)
	if err == nil || !errors.Is(err, tools.ErrOperationEvidence) {
		t.Fatalf("append hash failure must stop as fatal ErrOperationEvidence, out=%q err=%v", out, err)
	}
	stage, _, ok := tools.OperationEvidenceDetails(err)
	if !ok || stage != tools.OperationEvidenceFileReceipt {
		t.Fatalf("evidence stage = %q ok=%v, want %s", stage, ok, tools.OperationEvidenceFileReceipt)
	}
	if !strings.Contains(storage.DiagnosticErrorText(err), "injected append receipt hash failure") {
		t.Fatalf("diagnostic chain lost hash root cause: %s", storage.DiagnosticErrorText(err))
	}
	data, readErr := os.ReadFile(targetPath)
	if readErr != nil || string(data) != "head+tail" {
		t.Fatalf("append write was expected to have happened before hash failure: %q %v", string(data), readErr)
	}
	if journal.result.Status != storage.TaskOperationUnknown || journal.result.NotStarted {
		t.Fatalf("post-write receipt failure must record unknown non-not_started audit, got %+v", journal.result)
	}
}

// TestFileWritePathAndJSONRefusalsAreNotOperationEvidence 对照验证：路径越界与非法 JSON 属于非致命写前拒绝，
// 不触发 operation_evidence，不产生执行账本行，也不修改目标文件。
func TestFileWritePathAndJSONRefusalsAreNotOperationEvidence(t *testing.T) {
	ws := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("outside sentinel"), 0o644); err != nil {
		t.Fatal(err)
	}
	writer, err := NewFileWrite(ws)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		args      string
		wantBegan bool
	}{
		{name: "path traversal", args: `{"path":"` + strings.ReplaceAll(filepath.Join(outsideDir, "outside.txt"), `\`, `\\`) + `","content":"pwned"}`, wantBegan: false},
		{name: "invalid json", args: `{"path":`, wantBegan: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			journal := &taskEffectReceiptJournal{}
			ctx := tools.WithRunContext(t.Context(), &tools.RunContext{
				ConversationID: "conversation", RunID: "run", Workspace: ws, WorkspaceBound: true,
				WorkspaceMode: storage.WorkspaceBound, PermissionMode: tools.PermAuto,
				OperationJournal: journal,
			})
			entry := tools.Entry{Name: "file_write", Identity: "builtin:file_write", Risk: tools.RiskLow, Effect: tools.EffectReported, Tool: writer}
			out, err := tools.ExecuteGuarded(ctx, entry, tc.args, nil)
			if err != nil || errors.Is(err, tools.ErrOperationEvidence) || strings.TrimSpace(out) == "" {
				t.Fatalf("write-before refusal must be non-fatal tool text, out=%q err=%v", out, err)
			}
			if journal.began != tc.wantBegan {
				t.Fatalf("BeginOperation called=%v, want %v", journal.began, tc.wantBegan)
			}
		})
	}
	data, err := os.ReadFile(outsideFile)
	if err != nil || string(data) != "outside sentinel" {
		t.Fatalf("outside file was modified by refused write: %q %v", string(data), err)
	}
}
