package builtin

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

type fileWriteInput struct {
	Path    string `json:"path" jsonschema_description:"目标文件路径（相对 workspace 或绝对路径，必须在 workspace 内）"`
	Content string `json:"content" jsonschema_description:"要写入的完整文件内容（整文件覆盖）"`
	Append  bool   `json:"append" jsonschema_description:"是否追加而非覆盖（默认 false）"`
}

// NewFileWrite 创建 file_write 工具（高风险）。
// NewFileWrite 创建 file_write 工具（高风险）：覆盖或追加写文件，自动创建父目录。
func NewFileWrite(workspace string) (tool.InvokableTool, error) {
	return NewFileWriteWithRecorder(workspace, nil)
}

// NewFileWriteWithRecorder 创建文件写入工具，并在成功写入后登记 Run 相关文件证据。
func NewFileWriteWithRecorder(workspace string, recordFile func(context.Context, string, string, string) error) (tool.InvokableTool, error) {
	return utils.InferTool("file_write", "写入文件内容（默认覆盖，可追加）。目录会自动创建。用于创建或修改文件。", func(ctx context.Context, in fileWriteInput) (string, error) {
		root, rel, err := tools.OpenWorkspacePath(ctx, workspace, in.Path)
		if err != nil {
			return "", err
		}
		defer root.Close()
		if err := root.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
			return "", fmt.Errorf("create dir: %w", err)
		}

		flag := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		if in.Append {
			flag = os.O_WRONLY | os.O_CREATE | os.O_APPEND
		}
		f, err := root.OpenFile(rel, flag, 0o644)
		if err != nil {
			return "", fmt.Errorf("open file: %w", err)
		}
		defer f.Close()
		n, err := f.WriteString(in.Content)
		if err != nil {
			return "", fmt.Errorf("write: %w", err)
		}

		if recordFile != nil {
			if rc, ok := tools.RunContextFrom(ctx); ok && rc.RunID != "" {
				if err := recordFile(ctx, rc.RunID, rc.Workspace, filepath.ToSlash(rel)); err != nil {
					return "", fmt.Errorf("file written but result evidence could not be saved: %w", err)
				}
			}
		}

		action := "已写入"
		if in.Append {
			action = "已追加"
		}
		return fmt.Sprintf("%s %s（%d 字节）", action, filepath.ToSlash(rel), n), nil
	})
}
