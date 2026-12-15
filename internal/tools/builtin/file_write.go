package builtin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"walle-agent/internal/gitdiff"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

type fileWriteInput struct {
	Path    string  `json:"path" jsonschema_description:"目标文件路径（相对工作区或绝对路径；项目外绝对路径需要本轮完全访问授权）"`
	Content string  `json:"content" jsonschema_description:"默认写入完整内容，追加时传新增内容，局部替换时传替换后的片段"`
	Append  bool    `json:"append" jsonschema_description:"是否追加而非覆盖（默认 false）"`
	OldText *string `json:"oldText,omitempty" jsonschema_description:"仅局部替换时填写。精确匹配的非空原文，必须恰好出现一次，不可与 append 同用"`
}

// NewFileWrite 创建 file_write 工具（高风险）：覆盖或追加写文件，自动创建父目录。
func NewFileWrite(workspace string) (tool.InvokableTool, error) {
	return NewFileWriteWithRecorder(workspace, nil, nil)
}

// NewFileWriteWithRecorder 创建文件写入工具，并在成功写入后登记 Run 相关文件证据。
func NewFileWriteWithRecorder(workspace string, recordFile func(context.Context, *storage.RunFile) error, saveOriginal func(string) (string, error)) (tool.InvokableTool, error) {
	return utils.InferTool("file_write", "创建、覆盖、追加或局部替换工作区文件。修改已有文本时优先用 oldText 和 content 精确替换，保留本轮快照。", func(ctx context.Context, in fileWriteInput) (string, error) {
		tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "写入未启动"})
		target, err := tools.OpenFileToolPath(ctx, "file_write", workspace, in.Path)
		if err != nil {
			return "", err
		}
		defer target.Close()
		if err := ctx.Err(); err != nil {
			return "", err
		}
		rc, _ := tools.RunContextFrom(ctx)
		tracked := recordFile != nil && rc != nil && rc.RunID != "" && !target.IsFullAccess()
		var version gitdiff.FileVersion
		if in.OldText != nil && (in.Append || *in.OldText == "" || target.IsFullAccess()) {
			return "", fmt.Errorf("%w: 局部替换仅支持普通工作区文件，oldText 不能为空或与 append 同用", tools.ErrToolRejected)
		}
		if tracked || in.OldText != nil {
			version = gitdiff.ReadVersion(target.Root, target.Relative)
		}
		if in.OldText != nil {
			if version.Missing || version.Unavailable != "" {
				return "", fmt.Errorf("%w: 无法读取原文，局部替换已取消", tools.ErrToolRejected)
			}
			old := *in.OldText
			pos := strings.Index(version.Text, old)
			if pos < 0 || pos != strings.LastIndex(version.Text, old) {
				return "", fmt.Errorf("%w: 原文未匹配或匹配多处，请读取文件后提供唯一的 oldText", tools.ErrToolRejected)
			}
			in.Content = version.Text[:pos] + in.Content + version.Text[pos+len(old):]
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
			capture, err = rc.Writes.CaptureWrite(target.Relative, version, in.Content, in.Append, saveOriginal)
			if err != nil {
				return "", fmt.Errorf("写入前核对或备份失败: %w", err)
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
				return "", fmt.Errorf("file written but result evidence could not be saved: %w", err)
			}
		}

		action := "已写入"
		if in.Append {
			action = "已追加"
		} else if in.OldText != nil {
			action = "已替换"
		}
		return fmt.Sprintf("%s %s（%d 字节）", action, evidencePath, n), nil
	})
}
