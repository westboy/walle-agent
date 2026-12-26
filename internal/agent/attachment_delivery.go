package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
)

// 工作区附件统一放在受管子目录 .walle/attachments 下；文件名带附件 ID 前缀保证稳定且跨附件不冲突，
// 历史附件跨轮继承时路径保持不变，用户消息历史重建不会指向失效文件。
const attachmentWorkspaceDir = ".walle/attachments"

var (
	errWorkspaceDeliveryNoWorkspace = errors.New("部分附件需交付到工作区，但当前会话未绑定可用工作区，请绑定工作区后重试或移除相关附件")
	errWorkspaceDeliveryWrite       = errors.New("附件写入工作区失败，请检查工作区目录权限或磁盘空间后重试")
)

func workspaceAttachmentRelPath(file *storage.Attachment) string {
	return path.Join(attachmentWorkspaceDir, workspaceAttachmentSafeName(file))
}

func workspaceAttachmentSafeName(file *storage.Attachment) string {
	prefix := ""
	for _, r := range file.ID {
		if len(prefix) >= 8 {
			break
		}
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			prefix += string(r)
		}
	}
	if prefix == "" {
		sum := sha256.Sum256(file.Data)
		prefix = fmt.Sprintf("%x", sum[:4])
	}

	raw := strings.ReplaceAll(file.Name, `\`, "/")
	base := path.Base(raw)
	base = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '/' || r == '\\' || r == 0 {
			return -1
		}
		return r
	}, base)
	base = strings.TrimLeft(base, ". ")
	base = strings.TrimSpace(base)
	if base == "" {
		base = "attachment.bin"
	}
	// 文件名 UTF-8 字节数上限留出 ID 前缀与重命名余量，避免超出常见文件系统 255 字节限制。
	const maxBaseBytes = 180
	if len(base) > maxBaseBytes {
		cut := maxBaseBytes
		for cut > 0 && !utf8.RuneStart(base[cut]) {
			cut--
		}
		base = strings.TrimSpace(base[:cut])
	}
	return prefix + "-" + base
}

func attachmentWorkspaceNotice(file *storage.Attachment) string {
	rel := workspaceAttachmentRelPath(file)
	return fmt.Sprintf("【用户附件 %q（%s，%d 字节）已保存到工作区文件 %s，内容未内联。如需了解其内容，请使用 file_read 查看（二进制或复杂格式可用 shell_exec 调用 Python 等工具提取）；涉及联网或写操作时仍按当前审批规则执行。】",
		file.Name, file.MediaType, file.Size, rel)
}

// deliverWorkspaceAttachments 在 Run 真正启动前把工作区交付附件写入会话工作区。
// 所有路径经 os.Root 约束在 workspace 内部，防止符号链接逃逸；同内容已存在则跳过重写。
func deliverWorkspaceAttachments(ctx context.Context, workspace string, turn *attachmentTurn) error {
	if turn == nil {
		return nil
	}
	var pending []*storage.Attachment
	for _, ref := range turn.refs {
		file := turn.files[ref.AttachmentID]
		if file != nil && file.Delivery == storage.AttachmentDeliveryWorkspace {
			pending = append(pending, file)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	if workspace == "" {
		return errWorkspaceDeliveryNoWorkspace
	}
	if info, err := os.Stat(workspace); err != nil || !info.IsDir() {
		return errWorkspaceDeliveryNoWorkspace
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return errWorkspaceDeliveryNoWorkspace
	}
	defer root.Close()
	if err := root.MkdirAll(attachmentWorkspaceDir, 0o700); err != nil {
		return errWorkspaceDeliveryWrite
	}

	for _, file := range pending {
		if err := ctx.Err(); err != nil {
			return err
		}
		rel := workspaceAttachmentRelPath(file)
		if sameWorkspaceFile(root, rel, file.Data) {
			continue
		}
		tmpRel := path.Join(attachmentWorkspaceDir, ".partial-"+path.Base(rel))
		_ = root.Remove(tmpRel)
		out, err := root.OpenFile(tmpRel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return errWorkspaceDeliveryWrite
		}
		_, writeErr := io.Copy(out, bytes.NewReader(file.Data))
		closeErr := out.Close()
		if writeErr != nil || closeErr != nil {
			_ = root.Remove(tmpRel)
			return errWorkspaceDeliveryWrite
		}
		if err := root.Rename(tmpRel, rel); err != nil {
			_ = root.Remove(tmpRel)
			return errWorkspaceDeliveryWrite
		}
	}
	return nil
}

func sameWorkspaceFile(root *os.Root, rel string, want []byte) bool {
	info, err := root.Stat(rel)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(want)) {
		return false
	}
	in, err := root.Open(rel)
	if err != nil {
		return false
	}
	defer in.Close()
	got, err := io.ReadAll(io.LimitReader(in, int64(len(want))+1))
	if err != nil || len(got) != len(want) {
		return false
	}
	return sha256.Sum256(got) == sha256.Sum256(want)
}

// attachmentWorkspaceBound 判断本轮工作区附件能否交付：显式指定工作区时以显式参数为准，
// 否则按会话持久工作区（Resolver）或应用默认根解析。options 为 nil 表示预览/确认场景。
func (e *Engine) attachmentWorkspaceBound(ctx context.Context, conversationID string, options *RunOptions) bool {
	if options != nil {
		if options.WorkspaceOverride || options.Workspace != "" {
			return options.Workspace != ""
		}
	}
	if e.resolver != nil {
		if eff, err := e.resolver.Resolve(ctx, conversationID); err == nil {
			return eff.Mode != storage.WorkspaceUnbound
		}
	}
	if options != nil && options.WorkspaceBound {
		return true
	}
	return e.workspace != ""
}

// failUnstartedPreparedRun 收尾已 prepare 落库但未能启动模型调用的 Run：
// 将 Run 标为 failed、助手消息标为 error，并同步终结消息进度/完全访问授权，避免留下永久 running 的脏状态。
func (e *Engine) failUnstartedPreparedRun(prepared *PreparedRun, notice string) error {
	if e.runRepo == nil || prepared == nil || prepared.Conversation == nil || prepared.AssistantMessage == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: prepared.RunID, ConversationID: prepared.Conversation.ID,
		AssistantMessageID: prepared.AssistantMessage.ID, MessageStatus: storage.StatusError,
		FailurePhase: "prepare", FailureReason: notice,
		FailureCode: string(storage.RunFailureRunPrepareFailed), StopReason: storage.RunStopTemporaryFailure,
	}); err != nil {
		e.logPrepareFailure(err, prepared.RunID)
		return fmt.Errorf("收尾未启动的 Run 失败: %w", err)
	}
	if e.bus != nil {
		e.bus.Publish("chat:event", events.StreamEvent{
			ConversationID: prepared.Conversation.ID, MessageID: prepared.AssistantMessage.ID,
			RunID: prepared.RunID, Type: events.EventError, Seq: (&seqCounter{}).Next(),
			Timestamp: time.Now().UnixMilli(), OmitDiagnostics: true,
			Payload: events.ErrorPayload{
				Code: string(storage.RunFailureRunPrepareFailed), Message: notice, Retryable: false,
				FailureCode: string(storage.RunFailureRunPrepareFailed),
			},
		})
	}
	return nil
}
