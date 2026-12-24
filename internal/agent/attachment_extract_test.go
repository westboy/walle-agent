package agent

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"walle-agent/internal/storage"
)

func buildAttachmentZip(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range parts {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encodeAttachmentBytes(data []byte) string {
	return base64.StdEncoding.EncodeToString(data)
}

func TestDecodeAttachmentExtractsDocxParagraphs(t *testing.T) {
	raw := buildAttachmentZip(t, map[string]string{
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:r><w:t>王宇扬</w:t></w:r><w:r><w:t xml:space="preserve"> 简历</w:t></w:r></w:p>
    <w:p><w:r><w:t>熟悉 Go &amp; Python</w:t></w:r></w:p>
    <w:p/>
  </w:body>
</w:document>`,
	})
	info, got, err := DecodeAttachment("王宇扬—java开发工程师.docx", encodeAttachmentBytes(raw))
	if err != nil {
		t.Fatal(err)
	}
	if info.Delivery != storage.AttachmentDeliveryInline || info.MediaType != "text/plain" {
		t.Fatalf("delivery = %+v", info)
	}
	text := string(got)
	if !strings.Contains(text, "王宇扬 简历") || !strings.Contains(text, "熟悉 Go & Python") {
		t.Fatalf("extracted text = %q", text)
	}
	// Data 保存的是抽取文本而非 zip 字节；原始文件名保留在 Name 供审批展示。
	if bytes.HasPrefix(got, []byte("PK")) {
		t.Fatal("expected extracted text bytes, got zip bytes")
	}
	if info.Name != "王宇扬—java开发工程师.docx" {
		t.Fatalf("name = %q", info.Name)
	}
}

func TestDecodeAttachmentExtractsXlsxSheetsAndCells(t *testing.T) {
	raw := buildAttachmentZip(t, map[string]string{
		"xl/sharedStrings.xml": `<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>姓名</t></si><si><r><t>城</t></r><r><t>市</t></r></si></sst>`,
		"xl/workbook.xml": `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <sheets><sheet name="人员表" sheetId="1" r:id="rId2"/><sheet name="空表" sheetId="2" r:id="rId1"/></sheets>
</workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet2.xml"/>
  <Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>
</Relationships>`,
		"xl/worksheets/sheet1.xml": `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>
  <row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="s"><v>1</v></c></row>
  <row r="2"><c r="A2" t="inlineStr"><is><t>张三</t></is></c><c r="B2"><v>28</v></c></row>
</sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml": `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData/></worksheet>`,
	})
	info, got, err := DecodeAttachment("名单.xlsx", encodeAttachmentBytes(raw))
	if err != nil || info.Delivery != storage.AttachmentDeliveryInline {
		t.Fatalf("info=%+v err=%v", info, err)
	}
	text := string(got)
	if !strings.Contains(text, "【Sheet: 人员表】") || !strings.Contains(text, "姓名\t\t城市") || !strings.Contains(text, "张三\t28") {
		t.Fatalf("xlsx text = %q", text)
	}
	// workbook.xml 中第一个 sheet 是 rId2 -> sheet1.xml，内容必须按 workbook 关系映射；空表不输出正文。
	if !strings.Contains(text, "【Sheet: 人员表】\n姓名\t\t城市\n张三\t28") || strings.Contains(text, "空表") {
		t.Fatalf("sheet order or empty sheet handling wrong: %q", text)
	}
}

func TestDecodeAttachmentExtractsPptxSortedSlidesAndTruncatesLongText(t *testing.T) {
	longText := strings.Repeat("正文段落", 25000) // 超过 128 KiB
	raw := buildAttachmentZip(t, map[string]string{
		"ppt/slides/slide2.xml": `<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:t>第二页</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`,
		"ppt/slides/slide1.xml": `<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:t>` + longText + `</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`,
	})
	_, got, err := DecodeAttachment("汇报.pptx", encodeAttachmentBytes(raw))
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if len(text) > maxTextBytes || !strings.Contains(text, attachmentTruncateNote) || !strings.HasPrefix(text, "【第 1 页】") {
		t.Fatalf("pptx truncation/len invalid: len=%d head=%q", len(text), text[:20])
	}

	short := buildAttachmentZip(t, map[string]string{
		"ppt/slides/slide2.xml": `<p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><a:t>二</a:t></p:sld>`,
		"ppt/slides/slide1.xml": `<p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><a:t>一</a:t></p:sld>`,
	})
	_, shortBytes, err := DecodeAttachment("小汇报.pptx", encodeAttachmentBytes(short))
	if err != nil {
		t.Fatal(err)
	}
	shortText := string(shortBytes)
	oneIdx, twoIdx := strings.Index(shortText, "【第 1 页】\n一"), strings.Index(shortText, "【第 2 页】\n二")
	if oneIdx < 0 || twoIdx < 0 || oneIdx > twoIdx {
		t.Fatalf("slide natural order wrong: %q", shortText)
	}
}

func TestDecodeAttachmentFallsBackToWorkspaceOnBrokenOrHugeDocx(t *testing.T) {
	// 1) 结构损坏的 docx → 回退 B，保留原始字节。
	broken := []byte("PK\x03\x04 broken office bytes")
	info, got, err := DecodeAttachment("损坏.docx", encodeAttachmentBytes(broken))
	if err != nil || info.Delivery != storage.AttachmentDeliveryWorkspace || !bytes.Equal(got, broken) {
		t.Fatalf("broken docx fallback failed: info=%+v err=%v", info, err)
	}

	// 2) 正文字段超过单部件解压上限的 docx → 回退 B 而非报错。
	bigPart := strings.Repeat("a", maxExtractPartBytes+1024)
	huge := buildAttachmentZip(t, map[string]string{
		"word/document.xml": `<document><p><t>` + bigPart + `</t></p></document>`,
	})
	info, got, err = DecodeAttachment("超大部件.docx", encodeAttachmentBytes(huge))
	if err != nil || info.Delivery != storage.AttachmentDeliveryWorkspace || !bytes.Equal(got, huge) {
		t.Fatalf("huge docx fallback failed: info=%+v err=%v", info, err)
	}

	// 3) 无正文的空文档 → 回退 B。
	empty := buildAttachmentZip(t, map[string]string{"word/document.xml": `<document/>`})
	info, _, err = DecodeAttachment("空.docx", encodeAttachmentBytes(empty))
	if err != nil || info.Delivery != storage.AttachmentDeliveryWorkspace {
		t.Fatalf("empty docx fallback failed: info=%+v err=%v", info, err)
	}
}

func TestDecodeAttachmentArbitraryTypesAndDataFormats(t *testing.T) {
	for _, name := range []string{"简历.pdf", "代码.zip", "运行.exe", "无后缀"} {
		payload := []byte("%PDF-1.7\nbinary\x00\xffcontent")
		info, got, err := DecodeAttachment(name, encodeAttachmentBytes(payload))
		if err != nil {
			t.Fatalf("%s rejected: %v", name, err)
		}
		if info.Delivery != storage.AttachmentDeliveryWorkspace || info.Width != 0 || !bytes.Equal(got, payload) {
			t.Fatalf("%s info = %+v", name, info)
		}
		part, _, err := attachmentPart(&storage.Attachment{AttachmentInfo: info, Data: got})
		if err != nil || strings.Contains(part.Text, "binary\x00") || !strings.Contains(part.Text, attachmentWorkspaceDir) || !strings.Contains(part.Text, "file_read") {
			t.Fatalf("workspace attachmentPart wrong: %+v", part)
		}
	}

	for _, name := range []string{"data.json", "table.csv", "app.log", "config.yaml", "conf.yml"} {
		info, _, err := DecodeAttachment(name, encodeAttachmentBytes([]byte("key: value\n")))
		if err != nil || info.Delivery != storage.AttachmentDeliveryInline || info.MediaType != "text/plain" {
			t.Fatalf("%s not inline text: %+v %v", name, info, err)
		}
	}

	if info, _, err := DecodeAttachment("简历.pdf", encodeAttachmentBytes([]byte("pdf"))); err != nil || info.MediaType != "application/pdf" {
		t.Fatalf("pdf media type = %+v err=%v", info, err)
	}
}

func buildTestPDFForAttachment(t *testing.T, contentStream string) []byte {
	t.Helper()
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		"PLACEHOLDER_STREAM",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	objects[3] = fmtStream(contentStream)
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
	return []byte(sb.String())
}

func fmtStream(content string) string {
	return fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content)
}

func TestDecodeAttachmentExtractsPDFTextLayerAndFallsBackForScanned(t *testing.T) {
	pdfBytes := buildTestPDFForAttachment(t, "BT /F1 12 Tf 72 720 Td (Resume 2026 - Wang) Tj ET")
	info, got, err := DecodeAttachment("简历.pdf", encodeAttachmentBytes(pdfBytes))
	if err != nil || info.Delivery != storage.AttachmentDeliveryInline || info.MediaType != "text/plain" {
		t.Fatalf("pdf info=%+v err=%v", info, err)
	}
	if !strings.Contains(string(got), "Resume 2026 - Wang") || bytes.Equal(got, pdfBytes) {
		t.Fatalf("pdf extracted = %q", got)
	}

	// 无文本层（扫描件特征）PDF → 回退 B，保留原 PDF 字节。
	blankPDF := buildTestPDFForAttachment(t, "")
	info, got, err = DecodeAttachment("扫描件.pdf", encodeAttachmentBytes(blankPDF))
	if err != nil || info.Delivery != storage.AttachmentDeliveryWorkspace || info.MediaType != "application/pdf" || !bytes.Equal(got, blankPDF) {
		t.Fatalf("scanned pdf fallback = %+v err=%v", info, err)
	}
}
