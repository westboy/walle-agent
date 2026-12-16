package builtin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"walle-agent/internal/gitdiff"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	workspacepkg "walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

type fileWriteInput struct {
	Path    string  `json:"path" jsonschema_description:"目标文件路径（相对主工作区或绝对路径；只读附加工作区不可写，其他项目外路径需要完全访问）"`
	Content string  `json:"content" jsonschema_description:"默认写入完整内容，追加时传新增内容，局部替换时传替换后的片段"`
	Append  bool    `json:"append" jsonschema_description:"是否追加而非覆盖（默认 false）"`
	OldText *string `json:"oldText,omitempty" jsonschema_description:"仅局部替换时填写。非空原文，CRLF/LF 等价匹配后必须恰好出现一次，不可与 append 同用"`
}

func rejectFileWrite(ctx context.Context, reason, path string, err error) (string, error) {
	tools.ReportToolRejected(ctx, reason, path)
	return "", fmt.Errorf("%w: %w", tools.ErrToolRejected, err)
}

// NewFileWrite 创建 file_write 工具（高风险）：覆盖或追加写文件，自动创建父目录。
func NewFileWrite(workspace string) (tool.InvokableTool, error) {
	return NewFileWriteWithRecorder(workspace, nil, nil)
}

// NewFileWriteWithRecorder 创建文件写入工具，并在成功写入后登记 Run 相关文件证据。
func NewFileWriteWithRecorder(workspace string, recordFile func(context.Context, *storage.RunFile) error, saveOriginal func(string) (string, error)) (tool.InvokableTool, error) {
	return utils.InferTool("file_write", "创建、覆盖、追加或局部替换工作区文件。修改已有文本时优先用 oldText 和 content 做唯一局部替换，保留本轮快照。", func(ctx context.Context, in fileWriteInput) (string, error) {
		tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "写入未启动"})
		target, err := tools.OpenFileToolPath(ctx, "file_write", workspace, in.Path)
		if err != nil {
			tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "路径解析失败"})
			return "", fmt.Errorf("%w: %w", tools.ErrOperationScope, err)
		}
		defer target.Close()
		if err := ctx.Err(); err != nil {
			return "", err
		}
		rc, _ := tools.RunContextFrom(ctx)
		tracked := recordFile != nil && rc != nil && rc.RunID != "" && !target.IsFullAccess()
		rejectionPath := ""
		if !target.IsFullAccess() {
			rejectionPath = target.DisplayPath(target.Relative)
		}
		if target.IsAdditionalRoot() {
			tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "附加工作区为只读"})
			return "", fmt.Errorf("%w: %w，请改用单轮完全访问", tools.ErrOperationScope, workspacepkg.ErrWorkspaceRootReadOnly)
		}
		var version gitdiff.FileVersion
		normalizedMatch := false
		if in.OldText != nil && (in.Append || *in.OldText == "" || target.IsFullAccess()) {
			return rejectFileWrite(ctx, "invalid_arguments", rejectionPath, errors.New("局部替换仅支持普通工作区文件，oldText 不能为空或与 append 同用"))
		}
		if tracked || in.OldText != nil {
			version = gitdiff.ReadVersion(target.Root, target.Relative)
		}
		if in.OldText != nil {
			if version.Cause != nil {
				tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "无法安全读取原文", Path: rejectionPath})
				return "", fmt.Errorf("%w: %w", tools.ErrOperationScope, version.Cause)
			}
			if version.Missing {
				return rejectFileWrite(ctx, "original_missing", rejectionPath, errors.New("原文不存在，局部替换已取消"))
			}
			if version.Unavailable != "" {
				return rejectFileWrite(ctx, "original_"+version.Unavailable, rejectionPath, fmt.Errorf("原文不可用于局部替换（%s）", version.Unavailable))
			}
			updated, normalized, err := replaceUniqueText(version.Text, *in.OldText, in.Content)
			switch {
			case errors.Is(err, errOldTextEmpty):
				return rejectFileWrite(ctx, "old_text_empty", rejectionPath, err)
			case errors.Is(err, errOldTextNotFound):
				return rejectFileWrite(ctx, "old_text_not_found", rejectionPath, fmt.Errorf("%w，请读取文件后提供唯一的 oldText", err))
			case errors.Is(err, errOldTextAmbiguous):
				return rejectFileWrite(ctx, "old_text_ambiguous", rejectionPath, fmt.Errorf("%w，请扩大 oldText 的上下文", err))
			case err != nil:
				return "", fmt.Errorf("局部替换失败: %w", err)
			}
			normalizedMatch = normalized
			in.Content = updated
		}

		flag := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		if in.Append {
			flag = os.O_WRONLY | os.O_CREATE | os.O_APPEND
		}
		if target.IsFullAccess() {
			flag &^= os.O_TRUNC
		}
		var capture func() gitdiff.FilePatch
		if tracked {
			if in.OldText != nil {
				capture, err = rc.Writes.CaptureManagedEdit(target.Relative, version, in.Content, saveOriginal)
			} else {
				capture, err = rc.Writes.CaptureWrite(target.Relative, version, in.Content, in.Append, saveOriginal)
			}
			if err != nil {
				switch {
				case errors.Is(err, gitdiff.ErrWriteConflict):
					tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "写入冲突，需核对现场", Path: rejectionPath})
					return "", fmt.Errorf("%w: %w", tools.ErrOperationScope, err)
				case errors.Is(err, gitdiff.ErrSnapshotLimit):
					return rejectFileWrite(ctx, "snapshot_limit", rejectionPath, err)
				default:
					tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "写入证据准备失败", Path: rejectionPath})
					return "", fmt.Errorf("%w: %w", tools.ErrOperationEvidence, err)
				}
			}
		}
		tools.ReportToolEffect(ctx, storage.TaskOperationUnknown, tools.EffectEvidence{Summary: "文件操作已发起，结果待核验", Path: target.DisplayPath(target.Relative)})
		if err := target.Root.MkdirAll(filepath.Dir(target.Relative), 0o755); err != nil {
			return "", fmt.Errorf("create dir: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		f, err := target.Root.OpenFile(target.Relative, flag, 0o644)
		if err != nil {
			return "", fmt.Errorf("open file: %w", err)
		}
		defer target.TrackHandle(ctx, f)()
		evidencePath := filepath.ToSlash(target.Relative)
		if target.IsFullAccess() {
			info, err := f.Stat()
			if err != nil {
				return "", fmt.Errorf("inspect file: %w", err)
			}
			if !info.Mode().IsRegular() {
				return "", fmt.Errorf("只支持写入普通文件")
			}
			evidencePath, err = target.EvidencePath(f, rc.Workspace)
			if err != nil {
				return "", fmt.Errorf("核验实际写入路径: %w", err)
			}
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if !in.Append {
				if err := f.Truncate(0); err != nil {
					return "", fmt.Errorf("truncate: %w", err)
				}
			}
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := f.WriteString(in.Content)
		if err != nil {
			return "", fmt.Errorf("write: %w", err)
		}
		patch := gitdiff.FilePatch{State: "excluded"}
		if capture != nil {
			patch = capture()
		}
		receipt := tools.EffectEvidence{Summary: "文件写入完成", Path: evidencePath, SHA256: patch.AfterHash}
		if receipt.SHA256 == "" && !in.Append {
			digest := sha256.Sum256([]byte(in.Content))
			receipt.SHA256 = hex.EncodeToString(digest[:])
		}
		tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, receipt)

		if recordFile != nil && rc != nil && rc.RunID != "" {
			recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := recordFile(recordCtx, &storage.RunFile{
				RunID: rc.RunID, WorkspacePath: rc.Workspace, RelativePath: evidencePath, Source: "file_write",
				DiffState: patch.State, Diff: patch.Content, Added: patch.Added, Removed: patch.Removed,
				BeforeHash: patch.BeforeHash, AfterHash: patch.AfterHash,
			}); err != nil {
				return "", fmt.Errorf("%w: 文件已写入但结果证据保存失败: %w", tools.ErrOperationEvidence, err)
			}
		}

		action := "已写入"
		if in.Append {
			action = "已追加"
		} else if in.OldText != nil {
			action = "已替换"
		}
		detail := ""
		if normalizedMatch {
			detail = "，换行兼容匹配"
		}
		return fmt.Sprintf("%s %s（%d 字节%s）", action, evidencePath, n, detail), nil
	})
}
