package builtin

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"unicode/utf8"

	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

const (
	// maxFileReadLines 单次读取的最大行数。
	maxFileReadLines = 2000
	// maxOutputChars 所有只读工具输出的字符上限。
	maxOutputChars   = 30000
	maxFileReadBytes = 2 << 20
)

type fileReadInput struct {
	Path   string `json:"path" jsonschema_description:"文件路径（相对主工作区，或主工作区/已授权只读附加工作区的绝对路径；其他项目外路径需要完全访问）"`
	Offset int    `json:"offset" jsonschema_description:"起始行号（从 1 开始，默认 1）"`
	Limit  int    `json:"limit" jsonschema_description:"读取行数上限（默认 500，最大 2000）"`
}

type fileReadNotFoundError struct {
	path string
	err  error
}

func (e *fileReadNotFoundError) Error() string {
	return "文件不存在 " + e.path + "。请先用 dir_list、grep 或可用搜索确认实际路径，再修改 path 重试；不要原样重复读取同一路径。若该文件不存在是预期结果，请改用其他方案或明确报告阻塞。"
}
func (e *fileReadNotFoundError) Unwrap() error { return e.err }

// NewFileRead 创建 file_read 工具。
// NewFileRead 创建 file_read 工具（低风险）：带行号读取文本文件，支持分段，输出限长。
func NewFileRead(workspace string) (tool.InvokableTool, error) {
	return utils.InferTool("file_read", "读取文本文件内容，返回带行号的文本。支持 offset/limit；单文件最多读取 2 MiB，更大文件请用 grep 定位。", func(ctx context.Context, in fileReadInput) (string, error) {
		target, err := tools.OpenFileToolPath(ctx, "file_read", workspace, in.Path)
		if err != nil {
			return "", err
		}
		defer target.Close()
		data, err := target.ReadFileLimited(ctx, target.Relative, maxFileReadBytes)
		if err := tools.ObserveWorkspaceFile(ctx, target.Relative, data, err); err != nil {
			if errors.Is(err, tools.ErrFileTooLarge) {
				return "", fmt.Errorf("文件超过 %d MiB，请改用 grep 或更小范围读取", maxFileReadBytes>>20)
			}
			if errors.Is(err, fs.ErrNotExist) {
				return "", &fileReadNotFoundError{path: target.DisplayPath(target.Relative), err: err}
			}
			return "", fmt.Errorf("read file: %w", err)
		}
		if isBinary(data) {
			return "", fmt.Errorf("%s appears to be a binary file", in.Path)
		}
		if rc, ok := tools.RunContextFrom(ctx); ok && rc != nil && rc.ObserveTaskFileRead != nil && !target.IsAdditionalRoot() && !target.IsHostPath() {
			rc.ObserveTaskFileRead(target.Relative, data)
		}

		lines := strings.Split(string(data), "\n")
		total := len(lines)

		offset := in.Offset
		if offset < 1 {
			offset = 1
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 500
		}
		if limit > maxFileReadLines {
			limit = maxFileReadLines
		}

		start := offset - 1
		if start >= total {
			return fmt.Sprintf("（文件共 %d 行，offset %d 超出范围）", total, offset), nil
		}
		end := start + limit
		truncated := false
		if end > total {
			end = total
		} else {
			truncated = true
		}

		var sb strings.Builder
		for i := start; i < end; i++ {
			fmt.Fprintf(&sb, "%d\t%s\n", i+1, lines[i])
		}
		out := sb.String()
		if truncated {
			out += fmt.Sprintf("\n（已截断：文件共 %d 行，本次显示 %d-%d。用 offset=%d 继续读取）", total, offset, end, end+1)
		}
		return truncate(out), nil
	})
}

// isBinary 通过探测前 8KB 是否含 NUL 字节判断二进制文件。
func isBinary(data []byte) bool {
	if len(data) > 8000 {
		data = data[:8000]
	}
	for _, b := range data {
		if b == 0 {
			return true
		}
	}
	return false
}

// truncate 把工具输出截断到统一上限并附提示。
func truncate(s string) string {
	if len(s) <= maxOutputChars {
		return s
	}
	cut := maxOutputChars
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + fmt.Sprintf("\n（输出超过 %d 字符已截断，请缩小范围）", maxOutputChars)
}
