package agent

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/schema"
)

func TestDeliverWorkspaceAttachmentsWritesAtomicallyAndSkipsIdentical(t *testing.T) {
	workspace := t.TempDir()
	payload := []byte("%PDF-1.7\nhello resume")
	file := &storage.Attachment{
		AttachmentInfo: storage.AttachmentInfo{
			ID: "12345678-abcd-4abc-8def-123456789012", Name: "王 简历.pdf", MediaType: "application/pdf",
			Size: len(payload), Delivery: storage.AttachmentDeliveryWorkspace,
		},
		Data: payload,
	}
	turn := &attachmentTurn{
		refs:  []storage.RunAttachmentRefInput{{AttachmentID: file.ID}},
		files: map[string]*storage.Attachment{file.ID: file},
	}
	if err := deliverWorkspaceAttachments(t.Context(), workspace, turn); err != nil {
		t.Fatal(err)
	}
	rel := workspaceAttachmentRelPath(file)
	full := filepath.Join(workspace, filepath.FromSlash(rel))
	got, err := os.ReadFile(full)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("delivered content = %q err = %v", got, err)
	}

	// 同内容重复交付不得重写（保护 mtime，也避免覆盖已打开的句柄导致无谓失败）。
	past := time.Now().Add(-1 * time.Hour)
	if err := os.Chtimes(full, past, past); err != nil {
		t.Fatal(err)
	}
	if err := deliverWorkspaceAttachments(t.Context(), workspace, turn); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(full); err != nil || !st.ModTime().Equal(past) {
		t.Fatalf("identical file was rewritten: %v", err)
	}

	// 外部改动后下次交付应恢复原内容。
	if err := os.WriteFile(full, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := deliverWorkspaceAttachments(t.Context(), workspace, turn); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(full); !bytes.Equal(got, payload) {
		t.Fatalf("tampered file not restored: %q", got)
	}
}

func TestDeliverWorkspaceAttachmentsRejectsUnboundWorkspaceAndEscapes(t *testing.T) {
	payload := []byte("binary")
	file := &storage.Attachment{
		AttachmentInfo: storage.AttachmentInfo{
			ID: "abcdef12-0000-0000-0000-000000000000", Name: "..", MediaType: "application/octet-stream",
			Size: len(payload), Delivery: storage.AttachmentDeliveryWorkspace,
		},
		Data: payload,
	}
	turn := &attachmentTurn{
		refs:  []storage.RunAttachmentRefInput{{AttachmentID: file.ID}},
		files: map[string]*storage.Attachment{file.ID: file},
	}

	if err := deliverWorkspaceAttachments(t.Context(), "", turn); err == nil || strings.Contains(err.Error(), filepath.VolumeName("F:")) {
		t.Fatalf("expected sanitized unbound workspace error, got %v", err)
	}
	nonDir := filepath.Join(t.TempDir(), "missing-dir")
	if err := deliverWorkspaceAttachments(t.Context(), nonDir, turn); err == nil || strings.Contains(err.Error(), nonDir) {
		t.Fatalf("expected error without host path, got %v", err)
	}

	// 文件名 .. 必须被清理，且落点仍在 .walle/attachments 内。
	rel := workspaceAttachmentRelPath(file)
	if strings.Contains(rel, "..") {
		t.Fatalf("rel path contains traversal: %q", rel)
	}
	workspace := t.TempDir()
	if err := deliverWorkspaceAttachments(t.Context(), workspace, turn); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(workspace, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}

	// .walle/attachments 是指向 workspace 外部的符号链接时，os.Root 必须拦截且外部目录不被写入。
	outside := t.TempDir()
	linkedWorkspace := t.TempDir()
	if err := os.Mkdir(filepath.Join(linkedWorkspace, ".walle"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(linkedWorkspace, ".walle", "attachments")); err != nil {
		t.Skipf("当前环境不允许创建符号链接: %v", err)
	}
	if err := deliverWorkspaceAttachments(t.Context(), linkedWorkspace, turn); err == nil {
		t.Fatal("expected symlink escape to fail")
	} else if strings.Contains(err.Error(), outside) {
		t.Fatalf("error leaked outside path: %v", err)
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 0 {
		t.Fatalf("outside directory was written: %v", entries)
	}
}

func TestPrepareAndDeliverWorkspaceAttachmentEndToEnd(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	ctx := t.Context()
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	conv := &storage.Conversation{Title: "附件", ModelID: "p::m"}
	if err := conversations.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}
	staged, err := messages.StageAttachment(ctx, conv.ID, storage.AttachmentInfo{
		Name: "简历.pdf", MediaType: "application/pdf", Delivery: storage.AttachmentDeliveryWorkspace,
	}, []byte("%PDF-1.7 payload"))
	if err != nil || staged.Delivery != storage.AttachmentDeliveryWorkspace {
		t.Fatalf("stage = %+v err=%v", staged, err)
	}
	// prepareAttachmentTurn 需要 registry 解析端点；直接构造 turn 等价结构验证提示与落盘一致性。
	file, err := messages.Attachment(ctx, conv.ID, staged.ID)
	if err != nil {
		t.Fatal(err)
	}
	part, _, err := attachmentPart(file)
	if err != nil {
		t.Fatal(err)
	}
	turn := &attachmentTurn{
		input: &schema.Message{Role: schema.User, Content: part.Text},
		refs:  []storage.RunAttachmentRefInput{{AttachmentID: file.ID, Source: storage.AttachmentRefNew}},
		files: map[string]*storage.Attachment{file.ID: file},
	}
	workspace := t.TempDir()
	if err := deliverWorkspaceAttachments(ctx, workspace, turn); err != nil {
		t.Fatal(err)
	}
	rel := workspaceAttachmentRelPath(file)
	if !strings.Contains(turn.input.Content, rel) {
		t.Fatalf("notice missing rel path %q: %s", rel, turn.input.Content)
	}
	got, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(rel)))
	if err != nil || string(got) != "%PDF-1.7 payload" {
		t.Fatalf("file content = %q err = %v", got, err)
	}
}
