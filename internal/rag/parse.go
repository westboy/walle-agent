package rag

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ledongthuc/pdf"
)

// textExtensions 按标准库整读的文本类扩展名（TXT/MD/常见代码与配置文件，设计 D4）。
var textExtensions = map[string]bool{
	".txt": true, ".md": true, ".markdown": true, ".rst": true,
	".go": true, ".mod": true, ".sum": true,
	".js": true, ".jsx": true, ".ts": true, ".tsx": true, ".vue": true,
	".py": true, ".java": true, ".kt": true, ".scala": true, ".rb": true,
	".php": true, ".c": true, ".h": true, ".cc": true, ".cpp": true, ".hpp": true,
	".rs": true, ".swift": true, ".m": true,
	".sh": true, ".bash": true, ".zsh": true, ".ps1": true, ".bat": true,
	".sql": true, ".json": true, ".yaml": true, ".yml": true, ".toml": true,
	".ini": true, ".cfg": true, ".conf": true, ".env": true,
	".xml": true, ".html": true, ".htm": true, ".css": true, ".scss": true, ".less": true,
	".csv": true, ".tsv": true, ".log": true,
}

// ParseDocument 按扩展名把文档解析为纯文本：
// TXT/MD/常见代码文件走标准库整读；PDF 走 ledongthuc/pdf（纯 Go，免 CGO，设计 D4）。
// 扫描件 PDF 无文本层时返回明确错误（不支持 OCR）。
func ParseDocument(path string) (string, error) {
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case ext == ".pdf":
		return parsePDF(path)
	case textExtensions[ext]:
		return readText(path)
	default:
		if ext == ".docx" || ext == ".doc" {
			return "", fmt.Errorf("Word 文档（%s）暂不支持，请转换为 MD/TXT 或 PDF（DOCX 解析排期 M6+）", ext)
		}
		return "", fmt.Errorf("不支持的文件类型 %q（支持 TXT/MD/常见代码文件/PDF）", ext)
	}
}

// readText 标准库整读文本类文件。
func readText(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取文件失败: %w", err)
	}
	return string(b), nil
}

// parsePDF 逐页提取 PDF 文本层；提取为空判定为扫描件，明确报错。
func parsePDF(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("打开 PDF 失败: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("读取 PDF 信息失败: %w", err)
	}
	reader, err := pdf.NewReader(f, st.Size())
	if err != nil {
		return "", fmt.Errorf("解析 PDF 结构失败（文件可能损坏或非 PDF）: %w", err)
	}
	var sb strings.Builder
	for i := 1; i <= reader.NumPage(); i++ {
		text, err := reader.Page(i).GetPlainText(nil)
		if err != nil {
			// 单页解析失败不阻断整篇：跳过该页，最终以是否有文本判定
			fmt.Fprintf(&sb, "\n")
			continue
		}
		sb.WriteString(text)
		sb.WriteString("\n")
	}
	out := strings.TrimSpace(sb.String())
	if out == "" {
		return "", errors.New("PDF 无可提取文本（扫描件不支持 OCR，请提供带文本层的文件）")
	}
	return out, nil
}
