package rag

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ledongthuc/pdf"
)

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	return path
}

func TestParseDocumentTextLike(t *testing.T) {
	content := "# 标题\n\n正文内容\nfunc main() {}"
	for _, ext := range []string{".md", ".txt", ".go", ".py", ".json", ".yaml", ".html"} {
		path := writeTemp(t, "sample"+ext, content)
		got, err := ParseDocument(path)
		if err != nil {
			t.Fatalf("parse %s: %v", ext, err)
		}
		if got != content {
			t.Fatalf("parse %s: got %q want %q", ext, got, content)
		}
	}
}

func TestParseDocumentUnsupportedTypes(t *testing.T) {
	if _, err := ParseDocument(writeTemp(t, "a.docx", "x")); err == nil || !strings.Contains(err.Error(), "DOCX") {
		t.Fatalf("expected DOCX hint, got %v", err)
	}
	if _, err := ParseDocument(writeTemp(t, "a.xyz", "x")); err == nil || !strings.Contains(err.Error(), "不支持的文件类型") {
		t.Fatalf("expected unsupported type error, got %v", err)
	}
}

func TestParseDocumentMissingFile(t *testing.T) {
	if _, err := ParseDocument(filepath.Join(t.TempDir(), "nope.md")); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestParseDocumentPDF(t *testing.T) {
	path := writeTemp(t, "sample.pdf", buildTestPDF("Hello PDF"))
	got, err := ParseDocument(path)
	if err != nil {
		t.Fatalf("parse pdf: %v", err)
	}
	if !strings.Contains(got, "Hello") {
		t.Fatalf("pdf text not extracted: %q", got)
	}
}

func TestParseDocumentPDFInvalid(t *testing.T) {
	path := writeTemp(t, "bad.pdf", "this is not a pdf at all")
	if _, err := ParseDocument(path); err == nil {
		t.Fatal("expected error for invalid pdf")
	}
}

// buildTestPDF 构造最小合法 PDF（单页、Helvetica、给定文本），供 PDF 解析链路测试。
func buildTestPDF(text string) string {
	content := fmt.Sprintf("BT /F1 12 Tf 72 720 Td (%s) Tj ET", text)
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var sb strings.Builder
	sb.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects)+1)
	for i, obj := range objects {
		offsets[i+1] = sb.Len()
		fmt.Fprintf(&sb, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xrefStart := sb.Len()
	fmt.Fprintf(&sb, "xref\n0 %d\n", len(objects)+1)
	sb.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objects); i++ {
		fmt.Fprintf(&sb, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&sb, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xrefStart)
	return sb.String()
}

type fakePDFPage struct {
	text string
	err  error
}

func (p fakePDFPage) GetPlainText(map[string]*pdf.Font) (string, error) { return p.text, p.err }

type fakePDFReader struct{ pages []fakePDFPage }

func (r fakePDFReader) NumPage() int            { return len(r.pages) }
func (r fakePDFReader) page(index int) textPage { return r.pages[index-1] }

func TestExtractPDFTextRejectsPartialPageFailure(t *testing.T) {
	reader := fakePDFReader{pages: []fakePDFPage{
		{text: "first"},
		{text: "", err: errors.New("broken second page")},
	}}
	if _, err := extractPDFText(reader); err == nil || !strings.Contains(err.Error(), "第 2 页") {
		t.Fatalf("partial PDF page failure = %v", err)
	}
}
