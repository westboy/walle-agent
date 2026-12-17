package rag

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ledongthuc/pdf"
)

// 解析层可判定错误：服务层据此生成稳定错误码，前端不解析自然语言。
var (
	ErrUnsupportedFileType = errors.New("不支持的文件类型")
	ErrNoExtractableText   = errors.New("文档没有可提取文字")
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
			return "", fmt.Errorf("%w：Word 文档（DOCX/DOC）暂不支持，请转换为 MD/TXT 或 PDF", ErrUnsupportedFileType)
		}
		return "", fmt.Errorf("%w %q（支持 TXT/MD/常见代码文件/PDF）", ErrUnsupportedFileType, ext)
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

type textPage interface {
	GetPlainText(map[string]*pdf.Font) (string, error)
}

type pageReader interface {
	NumPage() int
	page(int) textPage
}

type nativePDFReader struct{ reader *pdf.Reader }

func (r nativePDFReader) NumPage() int            { return r.reader.NumPage() }
func (r nativePDFReader) page(index int) textPage { return r.reader.Page(index) }

// parsePDF 逐页提取 PDF 文本层；任何一页失败都显式返回，避免把不完整文档标为可用。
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
	return extractPDFText(nativePDFReader{reader: reader})
}

func extractPDFText(reader pageReader) (string, error) {
	var sb strings.Builder
	for i := 1; i <= reader.NumPage(); i++ {
		text, err := reader.page(i).GetPlainText(nil)
		if err != nil {
			return "", fmt.Errorf("解析 PDF 第 %d 页: %w", i, err)
		}
		sb.WriteString(text)
		sb.WriteString("\n")
	}
	out := strings.TrimSpace(sb.String())
	if out == "" {
		return "", fmt.Errorf("%w：扫描件不支持 OCR，请提供带文本层的 PDF", ErrNoExtractableText)
	}
	return out, nil
}
