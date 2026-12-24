package rag

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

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

// IsTextExtension 判断后缀是否属于内置纯文本类扩展名表（含常见代码与配置文件），供外部复用同一来源。
func IsTextExtension(ext string) bool {
	return textExtensions[strings.ToLower(ext)]
}

// ParsePDFBytes 从内存字节解析 PDF 文本层，供附件等不落盘场景复用；无文本层时返回 ErrNoExtractableText。
// maxBytes > 0 时按字节预算提前停止抽取并令 truncated=true（避免多页共享或单页超大内容流放大内存），
// maxBytes <= 0 表示不设总字节上限；两种模式都限制单页内容流解压字节数。返回的 text 长度不超过 maxBytes。
func ParsePDFBytes(data []byte, maxBytes int) (text string, truncated bool, err error) {
	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", false, fmt.Errorf("解析 PDF 结构失败（文件可能损坏或非 PDF）: %w", err)
	}
	return extractPDFTextWithLimit(newNativePDFReader(reader), maxBytes)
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

// pageStreamGuard 在 GetPlainText 全量物化页面前预检内容流解压字节数。
// 返回本次实际解压读取的字节数供调用方统计全文档解压扫描总预算；ok=false 表示超过单页上限或读取异常。
type pageStreamGuard interface {
	contentStreamWithinLimit(limit int64) (consumed int64, ok bool)
}

const (
	// maxPDFPageContentBytes 限制单页 PDF 内容流解压后的字节数（正常文字页通常远小于 1 MiB）。
	// GetPlainText 内部一次性构造整页字符串与 token 栈，必须先限量流式读取拦截超大 Flate 流。
	maxPDFPageContentBytes = 4 << 20
	// maxExtractPages 限制抽取页数上限，防止畸形 PDF 页树构造超大页数。
	maxExtractPages = 2000
	// maxPDFTotalGuardScanBytes 限制整份 PDF 预检阶段累计解压扫描的字节数（含被跳过的页），
	// 防止上千页共享同一超限流时反复 inflate 造成 CPU 放大。
	maxPDFTotalGuardScanBytes = 64 << 20
	// maxPDFContentStreamsPerPage 限制单页 /Contents 数组的流个数上限，防止大量微小流反复创建解压器。
	maxPDFContentStreamsPerPage = 256
	// maxPDFPageTreeDepth / maxPDFPageTreeNodes 限制一次性收集页树时的深度与访问节点数（防环与恶意页树）。
	maxPDFPageTreeDepth = 64
	maxPDFPageTreeNodes = 20000
)

type nativePDFPage struct{ page pdf.Page }

func (p nativePDFPage) GetPlainText(fonts map[string]*pdf.Font) (string, error) {
	return p.page.GetPlainText(fonts)
}

func (p nativePDFPage) contentStreamWithinLimit(limit int64) (consumed int64, ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	strm := p.page.V.Key("Contents")
	if strm.Kind() == pdf.Null {
		return 0, true
	}
	if strm.Kind() == pdf.Array && strm.Len() > maxPDFContentStreamsPerPage {
		return 0, false
	}
	remaining := limit
	// 每次迭代在独立闭包内打开并消费单个流，返回后 rc 立即失去引用可被 GC 回收；
	// 绝不预建 reader 切片（每个 Flate reader 的 zlib 状态约百 KB，上万个同时驻留可达数 GB）。
	consumeStream := func(elem pdf.Value) (int64, bool) {
		rc := elem.Reader()
		defer func() { _ = rc.Close() }()
		n, err := io.CopyN(io.Discard, rc, remaining+1)
		if err != nil && !errors.Is(err, io.EOF) {
			return n, false
		}
		return n, true
	}
	if strm.Kind() == pdf.Array {
		for i := 0; i < strm.Len(); i++ {
			n, good := consumeStream(strm.Index(i))
			consumed += n
			if !good || n > remaining {
				return consumed, false
			}
			remaining -= n
		}
		return consumed, true
	}
	n, good := consumeStream(strm)
	return n, good && n <= limit
}

type pageReader interface {
	NumPage() int
	page(int) textPage
}

// nativePDFReader 在初始化时一次性按文档顺序收集页树叶子页，避免库 Page(i) 每次从根线性扫描造成 O(N²)。
type nativePDFReader struct {
	declared int
	pages    []pdf.Value
}

func newNativePDFReader(reader *pdf.Reader) (r nativePDFReader) {
	r.declared = reader.NumPage()
	defer func() {
		if recover() != nil {
			r.pages = nil
		}
	}()
	type nodeAtDepth struct {
		value pdf.Value
		depth int
	}
	stack := []nodeAtDepth{{value: reader.Trailer().Key("Root").Key("Pages"), depth: 0}}
	visited := 0
	// 收集上限取页数安全上限+1，供上层页数超限判断使用。
	const maxCollect = maxExtractPages + 1
	for len(stack) > 0 && len(r.pages) < maxCollect {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		visited++
		if visited > maxPDFPageTreeNodes || cur.depth > maxPDFPageTreeDepth {
			break
		}
		if cur.value.Kind() == pdf.Null {
			continue
		}
		if cur.value.Key("Type").Name() != "Pages" {
			r.pages = append(r.pages, cur.value)
			continue
		}
		kids := cur.value.Key("Kids")
		if kids.Kind() != pdf.Array {
			continue
		}
		// 逆序入栈保证弹出顺序与 Kids 文档顺序一致。
		for i := kids.Len() - 1; i >= 0; i-- {
			stack = append(stack, nodeAtDepth{value: kids.Index(i), depth: cur.depth + 1})
		}
	}
	return r
}

func (r nativePDFReader) NumPage() int { return r.declared }
func (r nativePDFReader) page(index int) textPage {
	if index < 1 || index > len(r.pages) {
		return nativePDFPage{}
	}
	return nativePDFPage{page: pdf.Page{V: r.pages[index-1]}}
}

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
	return extractPDFText(newNativePDFReader(reader))
}

func extractPDFText(reader pageReader) (string, error) {
	text, _, err := extractPDFTextWithLimit(reader, 0)
	return text, err
}

func extractPDFTextWithLimit(reader pageReader, maxBytes int) (string, bool, error) {
	// 防止畸形 PDF 页树构造超大页数导致长时间循环（单页读取本身也有内容开销）。
	if pages := reader.NumPage(); pages > maxExtractPages {
		return "", false, fmt.Errorf("%w：PDF 页数超过安全上限 %d", ErrNoExtractableText, maxExtractPages)
	}
	var (
		sb         strings.Builder
		truncated  bool
		guardBytes int64
	)
	pages := reader.NumPage()
	for i := 1; i <= pages; i++ {
		if maxBytes > 0 && sb.Len() >= maxBytes {
			truncated = true
			break
		}
		p := reader.page(i)
		if guard, ok := p.(pageStreamGuard); ok {
			consumed, within := guard.contentStreamWithinLimit(maxPDFPageContentBytes)
			guardBytes += consumed
			if guardBytes > maxPDFTotalGuardScanBytes {
				// 全文档预检累计解压量超预算：停止继续翻页，避免病态多页重复大流耗尽 CPU。
				if maxBytes <= 0 {
					return "", false, fmt.Errorf("%w：PDF 累计内容流解压量超过安全上限", ErrNoExtractableText)
				}
				truncated = true
				break
			}
			if !within {
				if maxBytes <= 0 {
					return "", false, fmt.Errorf("%w：PDF 第 %d 页内容流超过安全上限", ErrNoExtractableText, i)
				}
				truncated = true
				continue
			}
		}
		text, err := p.GetPlainText(nil)
		if err != nil {
			return "", false, fmt.Errorf("解析 PDF 第 %d 页: %w", i, err)
		}
		add := text + "\n"
		if maxBytes > 0 && sb.Len()+len(add) > maxBytes {
			remaining := maxBytes - sb.Len()
			for remaining > 0 && !utf8.RuneStart(add[remaining]) {
				remaining--
			}
			sb.WriteString(add[:remaining])
			truncated = true
			break
		}
		sb.WriteString(add)
	}
	out := strings.TrimSpace(sb.String())
	if out == "" {
		return "", false, fmt.Errorf("%w：扫描件不支持 OCR，请提供带文本层的 PDF", ErrNoExtractableText)
	}
	return out, truncated, nil
}
