package rag

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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

func TestParsePDFBytesAndIsTextExtension(t *testing.T) {
	text, truncated, err := ParsePDFBytes([]byte(buildTestPDF("Hello PDF")), 128)
	if err != nil || truncated || !strings.Contains(text, "Hello PDF") {
		t.Fatalf("ParsePDFBytes = %q truncated=%v err=%v", text, truncated, err)
	}
	if _, _, err := ParsePDFBytes([]byte("not pdf"), 128); err == nil {
		t.Fatal("expected invalid pdf error")
	}
	if !IsTextExtension(".PY") || !IsTextExtension(".toml") || IsTextExtension(".pdf") {
		t.Fatal("IsTextExtension mismatch")
	}
}

func TestExtractPDFTextWithLimitStopsBeforeSharedStreamAmplification(t *testing.T) {
	pageText := strings.Repeat("重复页面文本", 2000) // 约 28KB
	pages := make([]fakePDFPage, 500)
	for i := range pages {
		pages[i] = fakePDFPage{text: pageText}
	}
	got, truncated, err := extractPDFTextWithLimit(fakePDFReader{pages: pages}, 4096)
	if err != nil || !truncated || len(got) > 4096 {
		t.Fatalf("limited PDF text len=%d truncated=%v err=%v", len(got), truncated, err)
	}
	// 不设限的旧接口对同样输入仍可完整读取（知识库导入行为不变）。
	full, err := extractPDFText(fakePDFReader{pages: pages[:5]})
	if err != nil || len(full) < len(pageText)*5 {
		t.Fatalf("unlimited RAG extraction changed: len=%d err=%v", len(full), err)
	}
}

type guardedFakePDFPage struct {
	fakePDFPage
	withinLimit bool
	called      bool
}

func (p *guardedFakePDFPage) GetPlainText(fonts map[string]*pdf.Font) (string, error) {
	p.called = true
	return p.fakePDFPage.GetPlainText(fonts)
}

func (p *guardedFakePDFPage) contentStreamWithinLimit(int64) (int64, bool) {
	return 0, p.withinLimit
}

type guardedFakePDFReader struct {
	pages []*guardedFakePDFPage
}

func (r guardedFakePDFReader) NumPage() int            { return len(r.pages) }
func (r guardedFakePDFReader) page(index int) textPage { return r.pages[index-1] }

func TestPDFContentStreamGuardSkipsOversizedPageWithoutCallingGetPlainText(t *testing.T) {
	p1 := &guardedFakePDFPage{fakePDFPage: fakePDFPage{text: "第一页正文"}, withinLimit: true}
	p2 := &guardedFakePDFPage{fakePDFPage: fakePDFPage{text: "超大页不应被读取"}, withinLimit: false}
	p3 := &guardedFakePDFPage{fakePDFPage: fakePDFPage{text: "第三页正文"}, withinLimit: true}
	got, truncated, err := extractPDFTextWithLimit(guardedFakePDFReader{pages: []*guardedFakePDFPage{p1, p2, p3}}, 4096)
	if err != nil || !truncated || !strings.Contains(got, "第一页正文") || !strings.Contains(got, "第三页正文") || strings.Contains(got, "超大页") {
		t.Fatalf("guarded extraction got=%q truncated=%v err=%v", got, truncated, err)
	}
	if p2.called {
		t.Fatal("oversized page GetPlainText must not be called")
	}
	// RAG 无预算导入路径对超限页显式报错，不静默丢页。
	if _, _, err := extractPDFTextWithLimit(guardedFakePDFReader{pages: []*guardedFakePDFPage{p1, p2}}, 0); err == nil || !strings.Contains(err.Error(), "内容流超过安全上限") {
		t.Fatalf("unlimited path should reject oversized page stream, err=%v", err)
	}
}

func buildFlateTestPDF(t *testing.T, rawContent []byte) []byte {
	t.Helper()
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	if _, err := zw.Write(rawContent); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	stream := compressed.Bytes()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
	}
	offsets := []int{0}
	for i, obj := range objects {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	offsets = append(offsets, buf.Len())
	fmt.Fprintf(&buf, "4 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", len(stream))
	buf.Write(stream)
	buf.WriteString("\nendstream\nendobj\n")
	offsets = append(offsets, buf.Len())
	buf.WriteString("5 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n")
	xrefStart := buf.Len()
	buf.WriteString("xref\n0 6\n0000000000 65535 f \n")
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xrefStart)
	return buf.Bytes()
}

func TestParsePDFBytesBoundsSinglePageFlateAmplification(t *testing.T) {
	// 单页 32 MiB 解压内容流压缩后仅几十 KB：预检在 4 MiB 处停止，不进入 GetPlainText。
	raw := []byte("BT /F1 12 Tf 72 720 Td " + strings.Repeat("(AAAAAAAAAAAAAAAA) Tj ", 32<<20/21) + "ET")
	pdfBytes := buildFlateTestPDF(t, raw)
	if len(pdfBytes) > 1<<20 {
		t.Fatalf("test PDF unexpectedly large: %d", len(pdfBytes))
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	text, truncated, err := ParsePDFBytes(pdfBytes, 128<<10)
	runtime.ReadMemStats(&after)
	// 单页全部超大被跳过后无可提取正文 → 报错并回退工作区交付；总分配量保持低位。
	if err == nil || text != "" {
		t.Fatalf("expected oversized-only page to yield error, len(text)=%d truncated=%v err=%v", len(text), truncated, err)
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 64<<20 {
		t.Fatalf("single-page Flate amplification still unbounded: TotalAlloc delta = %d", alloc)
	}
}

// buildPDFWithObjects 按 1..len(objects) 的对象编号拼装合法 xref 的 PDF；字符串以 "RAW:" 前缀表示原始二进制流字典+数据。
func buildPDFWithObjects(objects []string) []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects)+1)
	for i, obj := range objects {
		num := i + 1
		offsets[num] = buf.Len()
		if strings.HasPrefix(obj, "RAW:") {
			// RAW:<header>\n<hex>
			rest := obj[len("RAW:"):]
			nl := strings.IndexByte(rest, '\n')
			header, hexPart := rest[:nl], rest[nl+1:]
			raw := make([]byte, len(hexPart)/2)
			for j := range raw {
				_, _ = fmt.Sscanf(hexPart[2*j:2*j+2], "%02x", &raw[j])
			}
			fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, header)
			buf.Write(raw)
			buf.WriteString("\nendstream\nendobj\n")
		} else {
			fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, obj)
		}
	}
	xrefStart := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for num := 1; num <= len(objects); num++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[num])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xrefStart)
	return buf.Bytes()
}

func flateStreamObject(raw string) string {
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	_, _ = zw.Write([]byte(raw))
	_ = zw.Close()
	b := compressed.Bytes()
	return fmt.Sprintf("RAW:<< /Length %d /Filter /FlateDecode >>\n%x", len(b), b)
}

func TestPDFContentsArrayRefsDoNotPrebuildReaders(t *testing.T) {
	// 第 2 页 /Contents 是 20000 次同一小流引用（仅 ~120KB PDF）：超过数组长度上限 256 直接拒读该页，不建任何 reader。
	refs := strings.TrimSpace(strings.Repeat("4 0 R ", 20000))
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 5 0 R] /Count 2 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 6 0 R >> >> >>",
		"<< /Length 26 >>\nstream\nBT /F1 12 Tf (ok) Tj ET\nendstream",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents [" + refs + "] /Resources << /Font << /F1 6 0 R >> >> >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	pdfBytes := buildPDFWithObjects(objects)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	text, truncated, err := ParsePDFBytes(pdfBytes, 128<<10)
	runtime.ReadMemStats(&after)
	if err != nil || !truncated || !strings.Contains(text, "ok") {
		t.Fatalf("expected page1 inline with truncation from array cap, text=%q truncated=%v err=%v", text, truncated, err)
	}
	if alloc, heap := after.TotalAlloc-before.TotalAlloc, after.HeapAlloc-before.HeapAlloc; alloc > 64<<20 || heap > 64<<20 {
		t.Fatalf("Contents array refs retained readers: TotalAlloc delta=%d HeapAlloc delta=%d", alloc, heap)
	}
}

func TestPDFTwoThousandPageTreeTraversalBounded(t *testing.T) {
	// 2000 个微小真实页（含两个中间 /Pages 子树验证 DFS 顺序）：O(1) 取页，分配量与耗时保持低位。
	const n = 2000
	objCount := 4 + 2*n + 1
	all := make([]string, objCount)
	all[0] = "<< /Type /Catalog /Pages 2 0 R >>"
	var groupA, groupB []string
	for i := 0; i < n; i++ {
		pageNum := 5 + 2*i
		if i < n/2 {
			groupA = append(groupA, fmt.Sprintf("%d 0 R", pageNum))
		} else {
			groupB = append(groupB, fmt.Sprintf("%d 0 R", pageNum))
		}
		all[pageNum-1] = fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 612 792] /Contents %d 0 R /Resources << /Font << /F1 %d 0 R >> >> >>", map[bool]int{true: 3, false: 4}[i < n/2], pageNum+1, objCount)
		all[pageNum] = fmt.Sprintf("<< /Length %d >>\nstream\nBT /F1 12 Tf (%d) Tj ET\nendstream", len(fmt.Sprintf("BT /F1 12 Tf (%d) Tj ET", i)), i)
	}
	all[1] = fmt.Sprintf("<< /Type /Pages /Kids [3 0 R 4 0 R] /Count %d >>", n)
	all[2] = fmt.Sprintf("<< /Type /Pages /Parent 2 0 R /Kids [%s] /Count %d >>", strings.Join(groupA, " "), len(groupA))
	all[3] = fmt.Sprintf("<< /Type /Pages /Parent 2 0 R /Kids [%s] /Count %d >>", strings.Join(groupB, " "), len(groupB))
	all[objCount-1] = "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"
	tinyPDF := buildPDFWithObjects(all)

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	text, truncated, err := ParsePDFBytes(tinyPDF, 128<<10)
	runtime.ReadMemStats(&after)
	fields := strings.Fields(text)
	inOrder := err == nil && !truncated && len(fields) == n
	if inOrder {
		for i, f := range fields {
			if f != fmt.Sprint(i) {
				inOrder = false
				break
			}
		}
	}
	if !inOrder {
		t.Fatalf("2000 tiny pages should extract fully in order: truncated=%v err=%v fields=%d", truncated, err, len(fields))
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 256<<20 {
		t.Fatalf("2000 tiny pages O(N^2) allocation residual: TotalAlloc delta=%d", alloc)
	}

	// 2000 页共享同一个解压后 >4 MiB 的 Flate 流：页树 O(1) 收集 + 全局 64 MiB guard 解压预算提前 break，不再跑满 2000 次 inflate。
	sharedRaw := "BT /F1 12 Tf 72 720 Td " + strings.Repeat("(shared-text) Tj ", 5<<20/17) + "ET"
	sharedPDF := func() []byte {
		objs := make([]string, 3+n)
		k := make([]string, n)
		objs[0] = "<< /Type /Catalog /Pages 2 0 R >>"
		for i := 0; i < n; i++ {
			pageNum := 3 + i
			k[i] = fmt.Sprintf("%d 0 R", pageNum)
			objs[pageNum-1] = fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents %d 0 R >>", 3+n)
		}
		objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(k, " "), n)
		objs[2] = fmt.Sprintf("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
		objs = append(objs, flateStreamObject(sharedRaw))
		return buildPDFWithObjects(objs)
	}()
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, _, err = ParsePDFBytes(sharedPDF, 128<<10)
	runtime.ReadMemStats(&after)
	// 所有页都引用同一超限流，最终无文本可内联（附件侧回退工作区交付）。
	if err == nil {
		t.Fatal("shared oversized stream should not yield text")
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 256<<20 {
		t.Fatalf("2000 pages shared stream guard scan amplification: TotalAlloc delta=%d", alloc)
	}
}
