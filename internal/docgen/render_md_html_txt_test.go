package docgen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

func renderTextTestDocument(t *testing.T, blocks ...Block) *DocumentIR {
	t.Helper()
	if blocks == nil {
		blocks = []Block{}
	}
	return &DocumentIR{SchemaVersion: 1, Blocks: blocks}
}

func renderTextTestRequest(t *testing.T, format Format, document *DocumentIR) RenderRequest {
	t.Helper()
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("marshal document: %v", err)
	}
	return RenderRequest{Format: format, RawDocument: raw}
}

func renderTextTestOutput(t *testing.T, format Format, document *DocumentIR, assets []Asset) *Output {
	t.Helper()
	output, err := NewEngine(Config{PDFBackends: []PDFBackend{}}).Render(context.Background(), renderTextTestRequest(t, format, document), assets)
	if err != nil {
		t.Fatalf("render %s: %v", format, err)
	}
	return output
}

func renderTextTestPNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 2, 1))
	picture.SetRGBA(0, 0, color.RGBA{R: 255, A: 255})
	picture.SetRGBA(1, 0, color.RGBA{G: 255, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buffer.Bytes()
}

func TestMDRichTextListsTablesCodeAndRawHTMLEscaping(t *testing.T) {
	pngBytes := renderTextTestPNG(t)
	document := renderTextTestDocument(t,
		Block{Type: "heading", Level: 1, Text: "一、标题 <script>"},
		Block{Type: "paragraph", Runs: []InlineRun{
			{Text: "粗体", Bold: true},
			{Text: "斜体", Italic: true},
			{Text: "删除", Strike: true},
			{Text: "下划线", Underline: true},
			{Text: "a`<b>", Code: true},
			{Text: "彩色", Color: "C00000"},
			{Text: "链接", Link: "https://example.com/a(b)?x=1&y=2"},
			{Text: " & <img src=x onerror=alert(1)>"},
		}},
		Block{Type: "quote", Text: "引用 <script>"},
		Block{Type: "list", Ordered: true, Items: []ListItem{
			{Text: "第一项"}, {Text: "嵌套项", Level: 1}, {Text: "第三项"},
		}},
		Block{Type: "list", Level: 1, Items: []ListItem{{Text: "无序项"}}},
		Block{Type: "table", Header: []string{"列一", "列二"}, Rows: [][]TableCell{
			{{Text: "a|b\nc"}, {Text: "<b>粗</b>", Bold: true}},
		}},
		Block{Type: "code", Language: `go" onmouseover="`, Text: "before ``` <script>alert(1)</script> after"},
		Block{Type: "image", Path: "assets/logo.png", Caption: "标志 <logo>"},
		Block{Type: "chart", Caption: "图 <表>", Chart: &ChartSpec{
			Kind:       "bar",
			Categories: []string{"<img onerror=x>", "乙"},
			Series:     []ChartSeries{{Name: "<script>", Values: []float64{1.5, -2}}},
		}},
		Block{Type: "toc"},
	)
	output := renderTextTestOutput(t, FormatMarkdown, document, []Asset{{Path: "assets/logo.png", Bytes: pngBytes, ContentType: "image/png"}})
	text := string(output.Bytes)
	for _, want := range []string{
		"# 一、标题 &lt;script&gt;",
		"**粗体**",
		"*斜体*",
		"~~删除~~",
		"<u>下划线</u>",
		"<span style=\"color:#C00000\">彩色</span>",
		"``a`<b>``",
		`[链接](https://example.com/a\(b\)?x=1&y=2)`,
		"&lt;img src=x onerror=alert(1)&gt;",
		"> 引用 &lt;script&gt;",
		"1. 第一项\n  1. 嵌套项\n2. 第三项",
		"  - 无序项",
		"a\\|b<br>c",
		"**&lt;b&gt;粗&lt;/b&gt;**",
		"````go\nbefore ``` <script>alert(1)</script> after\n````",
		"![标志 &lt;logo&gt;](<assets/logo.png>)",
		"- [一、标题 &lt;script&gt;](#一标题-script)",
		"图 &lt;表&gt;",
		"&lt;img onerror=x&gt;",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("Markdown output missing %q\n%s", want, text)
		}
	}
	if strings.Contains(text, "<img src=x") {
		t.Fatalf("raw image HTML leaked into Markdown:\n%s", text)
	}
	if output.Format != FormatMarkdown || output.ArtifactType != "markdown" || output.PreviewText != text {
		t.Fatalf("unexpected Markdown output metadata: format=%s artifact=%q preview_equal=%t", output.Format, output.ArtifactType, output.PreviewText == text)
	}
	if output.Report.RequestedFormat != "md" || output.Report.ActualFormat != "md" || output.Report.Renderer != "builtin-md" || output.Report.Degraded {
		t.Fatalf("unexpected Markdown report: %+v", output.Report)
	}
	for key, want := range map[string]int{
		"blocks": 10, "paragraphs": 1, "headings": 1, "quotes": 1, "lists": 2,
		"list_items": 4, "tables": 1, "rows": 1, "images": 1, "charts": 1,
		"code_blocks": 1, "toc_blocks": 1,
	} {
		if got := output.Report.Stats[key]; got != want {
			t.Errorf("Stats[%q]=%d, want %d", key, got, want)
		}
	}
	if !utf8.Valid(output.Bytes) {
		t.Fatal("Markdown output is not UTF-8")
	}
	second := renderTextTestOutput(t, FormatMarkdown, document, []Asset{{Path: "assets/logo.png", Bytes: pngBytes, ContentType: "image/png"}})
	if !bytes.Equal(output.Bytes, second.Bytes) {
		t.Fatal("Markdown rendering is not reproducible")
	}
}

func TestMDTOCUsesHeadingAnchorsAndSkipsDeepHeadings(t *testing.T) {
	document := renderTextTestDocument(t,
		Block{Type: "heading", Level: 1, Text: "重复"},
		Block{Type: "heading", Level: 2, Text: "重复"},
		Block{Type: "heading", Level: 4, Text: "深层标题"},
	)
	document.Page.TOC = true
	output := renderTextTestOutput(t, FormatMarkdown, document, nil)
	text := string(output.Bytes)
	for _, want := range []string{"## 目录", "- [重复](#重复)", "  - [重复](#重复-1)", "#### 深层标题"} {
		if !strings.Contains(text, want) {
			t.Errorf("TOC output missing %q\n%s", want, text)
		}
	}
	if strings.Contains(text, "](#深层标题)") {
		t.Fatalf("TOC must only include levels 1-3:\n%s", text)
	}
}

func TestHTMLCompleteSelfContainedDocumentAndXSSEscaping(t *testing.T) {
	pngBytes := renderTextTestPNG(t)
	document := renderTextTestDocument(t,
		Block{Type: "heading", Level: 1, Text: "标题 <script>"},
		Block{Type: "paragraph", Runs: []InlineRun{
			{Text: "<script>alert(1)</script>"},
			{Text: "<img src=x onerror=alert(1)>"},
			{Text: "安全链接", Link: `https://example.com/?a=1&b="x"`},
			{Text: "邮件", Link: "mailto:docs@example.com"},
		}},
		Block{Type: "table", Header: []string{"名称", "数值"}, Widths: []float64{2, 1}, Rows: [][]TableCell{
			{{Text: "<b>甲</b>"}, {Text: "1", Align: "right", Bold: true}},
		}},
		Block{Type: "code", Language: "go", Text: "<script>alert(1)</script>"},
		Block{Type: "image", Path: "assets/logo.png", Caption: `标志 "quoted"`, WidthCm: 5},
	)
	document.Meta.Title = "元数据标题"
	request := renderTextTestRequest(t, FormatHTML, document)
	request.Title = `覆盖 <title> & "引号"`
	output, err := NewEngine(Config{PDFBackends: []PDFBackend{}}).Render(context.Background(), request, []Asset{{Path: "assets/logo.png", Bytes: pngBytes, ContentType: "image/png"}})
	if err != nil {
		t.Fatalf("render HTML: %v", err)
	}
	text := string(output.Bytes)
	for _, want := range []string{
		"<!DOCTYPE html>",
		`<html lang="zh-CN">`,
		`<meta charset="utf-8">`,
		`<title>覆盖 &lt;title&gt; &amp; &#34;引号&#34;</title>`,
		`content="default-src 'none'; script-src 'none'; object-src 'none'`,
		"max-width: 860px",
		"@media print",
		"break-inside: avoid",
		`id="标题-script"`,
		"&lt;script&gt;alert(1)&lt;/script&gt;",
		"&lt;img src=x onerror=alert(1)&gt;",
		`href="https://example.com/?a=1&amp;b=&#34;x&#34;"`,
		`href="mailto:docs@example.com"`,
		`<th scope="col">名称</th>`,
		`<td class="cell-align-right"><strong>1</strong></td>`,
		`<pre><code class="language-go">&lt;script&gt;alert(1)&lt;/script&gt;</code></pre>`,
		`data:image/png;base64,`,
		`alt="标志 &#34;quoted&#34;"`,
		`style="width:5cm;max-width:100%;height:auto"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("HTML output missing %q", want)
		}
	}
	if strings.Contains(text, "<script") || strings.Contains(text, "<img src=x") {
		t.Fatalf("raw active HTML leaked into output:\n%s", text)
	}
	if regexp.MustCompile(`(?i)<[^>]+\son[a-z]+\s*=`).MatchString(text) {
		t.Fatal("HTML output contains an event handler attribute")
	}
	if strings.Contains(text, `src="http`) || strings.Contains(text, "<link") {
		t.Fatal("HTML output references an external resource")
	}
	match := regexp.MustCompile(`src="data:image/png;base64,([^"]+)"`).FindStringSubmatch(text)
	if len(match) != 2 {
		t.Fatal("PNG data URL not found")
	}
	decoded, err := base64.StdEncoding.DecodeString(match[1])
	if err != nil || !bytes.Equal(decoded, pngBytes) {
		t.Fatalf("embedded PNG differs from source: err=%v", err)
	}
	if output.Format != FormatHTML || output.ArtifactType != "html" || output.PreviewText != text {
		t.Fatalf("unexpected HTML output metadata: format=%s artifact=%q preview_equal=%t", output.Format, output.ArtifactType, output.PreviewText == text)
	}
	if output.Report.Renderer != "builtin-html" || output.Report.Stats["blocks"] != 5 || output.Report.Stats["images"] != 1 || output.Report.Stats["tables"] != 1 || output.Report.Stats["rows"] != 1 {
		t.Fatalf("unexpected HTML report: %+v", output.Report)
	}
	if !utf8.Valid(output.Bytes) {
		t.Fatal("HTML output is not UTF-8")
	}
	second, err := NewEngine(Config{PDFBackends: []PDFBackend{}}).Render(context.Background(), request, []Asset{{Path: "assets/logo.png", Bytes: pngBytes, ContentType: "image/png"}})
	if err != nil || !bytes.Equal(output.Bytes, second.Bytes) {
		t.Fatalf("HTML rendering is not reproducible: err=%v", err)
	}
}

func TestHTMLJPEGImageDataURL(t *testing.T) {
	picture := image.NewRGBA(image.Rect(0, 0, 3, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			picture.SetRGBA(x, y, color.RGBA{R: uint8(40 * x), G: uint8(60 * y), B: 128, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, picture, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	document := renderTextTestDocument(t, Block{Type: "image", Path: "assets/photo.jpg", Caption: "照片"})
	output := renderTextTestOutput(t, FormatHTML, document, []Asset{{Path: "assets/photo.jpg", Bytes: buffer.Bytes(), ContentType: "image/jpeg"}})
	match := regexp.MustCompile(`src="data:image/jpeg;base64,([^"]+)"`).FindStringSubmatch(string(output.Bytes))
	if len(match) != 2 {
		t.Fatal("JPEG data URL not found")
	}
	decoded, err := base64.StdEncoding.DecodeString(match[1])
	if err != nil || !bytes.Equal(decoded, buffer.Bytes()) {
		t.Fatalf("embedded JPEG differs from source: err=%v", err)
	}
}

func TestHTMLChartSVGAndDataTableForEveryKind(t *testing.T) {
	for _, kind := range []string{"bar", "line", "pie"} {
		t.Run(kind, func(t *testing.T) {
			chart := &ChartSpec{
				Kind:       kind,
				Title:      "<script>趋势</script>",
				Categories: []string{"<img onerror=x>", "乙"},
				Series:     []ChartSeries{{Name: "收入 <b>", Values: []float64{10, 20}}},
			}
			if kind != "pie" {
				chart.Series = append(chart.Series, ChartSeries{Name: "成本", Values: []float64{-5, 8}})
			}
			document := renderTextTestDocument(t, Block{Type: "chart", Chart: chart})
			output := renderTextTestOutput(t, FormatHTML, document, nil)
			text := string(output.Bytes)
			for _, want := range []string{"<svg", "<table", "&lt;script&gt;趋势&lt;/script&gt;", "&lt;img onerror=x&gt;", "收入 &lt;b&gt;", ">10<", ">20<"} {
				if !strings.Contains(text, want) {
					t.Errorf("%s chart output missing %q", kind, want)
				}
			}
			if strings.Contains(text, "<script") || strings.Contains(text, "<img onerror") || strings.Contains(text, "NaN") || strings.Contains(text, "+Inf") {
				t.Fatalf("%s chart output is unsafe or invalid:\n%s", kind, text)
			}
			if kind == "bar" && !strings.Contains(text, `class="mark series-1"`) {
				t.Fatal("bar chart did not emit series marks")
			}
			if kind == "line" && !strings.Contains(text, `class="line series-1"`) {
				t.Fatal("line chart did not emit a line")
			}
			if kind == "pie" && (!strings.Contains(text, `class="pie-slice"`) || !strings.Contains(text, "33%")) {
				t.Fatal("pie chart did not emit slices and percentage labels")
			}
			if output.Report.Stats["charts"] != 1 || output.Report.Stats["blocks"] != 1 {
				t.Fatalf("unexpected chart stats: %+v", output.Report.Stats)
			}
		})
	}
}

func TestHTMLTOCAndMetadata(t *testing.T) {
	document := renderTextTestDocument(t,
		Block{Type: "heading", Level: 1, Text: "章节 & 一"},
		Block{Type: "heading", Level: 2, Text: "章节 & 一"},
		Block{Type: "heading", Level: 4, Text: "深层"},
	)
	document.Page.TOC = true
	document.Meta.Author = "作者 <admin>"
	document.Meta.Subject = "主题 & 说明"
	document.Meta.Keywords = []string{"文档", "<安全>"}
	output := renderTextTestOutput(t, FormatHTML, document, nil)
	text := string(output.Bytes)
	for _, want := range []string{
		`<meta name="author" content="作者 &lt;admin&gt;">`,
		`<meta name="description" content="主题 &amp; 说明">`,
		`<meta name="keywords" content="文档,&lt;安全&gt;">`,
		`<nav class="toc" aria-label="目录">`,
		`href="#章节-一"`,
		`href="#章节-一-1"`,
		`id="章节-一"`,
		`id="章节-一-1"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("HTML TOC/metadata missing %q", want)
		}
	}
	if strings.Contains(text, `href="#深层"`) {
		t.Fatal("HTML TOC includes a level deeper than 3")
	}
}

func TestTXTCleanDegradation(t *testing.T) {
	pngBytes := renderTextTestPNG(t)
	document := renderTextTestDocument(t,
		Block{Type: "heading", Level: 1, Text: "标题"},
		Block{Type: "paragraph", Runs: []InlineRun{
			{Text: "粗体", Bold: true}, {Text: "斜体", Italic: true},
			{Text: "链接", Link: "https://example.com"},
			{Text: " <script>alert(1)</script>"},
		}},
		Block{Type: "list", Ordered: true, Items: []ListItem{{Text: "第一项"}, {Text: "嵌套", Level: 1}, {Text: "第三项"}}},
		Block{Type: "list", Items: []ListItem{{Text: "无序项"}}},
		Block{Type: "table", Header: []string{"名称", "数值"}, Rows: [][]TableCell{
			{{Text: "甲"}, {Text: "1", Align: "right"}},
		}},
		Block{Type: "image", Path: "assets/logo.png", Caption: "标志"},
		Block{Type: "chart", Caption: "趋势", Chart: &ChartSpec{
			Kind: "bar", Categories: []string{"一月", "二月"}, Series: []ChartSeries{{Name: "收入", Values: []float64{1, 2}}},
		}},
		Block{Type: "code", Language: "go", Text: "fmt.Println(\"ok\")"},
	)
	output := renderTextTestOutput(t, FormatTXT, document, []Asset{{Path: "assets/logo.png", Bytes: pngBytes, ContentType: "image/png"}})
	text := string(output.Bytes)
	for _, want := range []string{
		"标题",
		"粗体斜体链接 (https://example.com) <script>alert(1)</script>",
		"(1) 第一项\n  (1) 嵌套\n(2) 第三项",
		"• 无序项",
		"名称 | 数值",
		"-----+-----",
		"[图片：标志]",
		"[图表：趋势]",
		"分类 | 收入",
		"fmt.Println(\"ok\")",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("TXT output missing %q\n%s", want, text)
		}
	}
	for _, forbidden := range []string{"#", "**", "```", "~~", "![", "]("} {
		if strings.Contains(text, forbidden) {
			t.Errorf("TXT output retains Markdown marker %q:\n%s", forbidden, text)
		}
	}
	if output.Format != FormatTXT || output.ArtifactType != "" || output.PreviewText != "" {
		t.Fatalf("unexpected TXT output metadata: format=%s artifact=%q preview=%q", output.Format, output.ArtifactType, output.PreviewText)
	}
	if output.Report.Renderer != "builtin-txt" || output.Report.Stats["blocks"] != 8 || output.Report.Stats["images"] != 1 || output.Report.Stats["charts"] != 1 {
		t.Fatalf("unexpected TXT report: %+v", output.Report)
	}
	if !utf8.Valid(output.Bytes) {
		t.Fatal("TXT output is not UTF-8")
	}
}

func TestMDHTMLTXTEmptyDocument(t *testing.T) {
	document := renderTextTestDocument(t)
	for _, format := range []Format{FormatMarkdown, FormatHTML, FormatTXT} {
		t.Run(string(format), func(t *testing.T) {
			output := renderTextTestOutput(t, format, document, nil)
			if len(output.Bytes) == 0 || !utf8.Valid(output.Bytes) || output.Report.Stats["blocks"] != 0 {
				t.Fatalf("invalid empty-document output: bytes=%d stats=%+v", len(output.Bytes), output.Report.Stats)
			}
			if format != FormatTXT && output.PreviewText != string(output.Bytes) {
				t.Fatal("preview does not match empty-document bytes")
			}
		})
	}
}

func TestMDHTMLTXTHonorCanceledContext(t *testing.T) {
	document := renderTextTestDocument(t, Block{Type: "paragraph", Text: "正文"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, format := range []Format{FormatMarkdown, FormatHTML, FormatTXT} {
		t.Run(string(format), func(t *testing.T) {
			_, err := NewEngine(Config{PDFBackends: []PDFBackend{}}).Render(ctx, renderTextTestRequest(t, format, document), nil)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Render error = %v, want context.Canceled", err)
			}
		})
	}
}

func TestValidateTextRenderersRejectUnsafeInput(t *testing.T) {
	document := renderTextTestDocument(t,
		Block{Type: "heading", Level: 0, Text: "标题"},
		Block{Type: "paragraph", Runs: []InlineRun{{Text: "危险链接", Link: "javascript:alert(1)"}}},
		Block{Type: "image", Path: "https://example.com/logo.png"},
	)
	for _, format := range []Format{FormatMarkdown, FormatHTML, FormatTXT} {
		t.Run(string(format), func(t *testing.T) {
			err := NewEngine(Config{PDFBackends: []PDFBackend{}}).ValidateInput(context.Background(), renderTextTestRequest(t, format, document))
			if !errors.Is(err, ErrValidation) {
				t.Fatalf("ValidateInput error = %v, want ErrValidation", err)
			}
			var validation *ValidationError
			if !errors.As(err, &validation) || len(validation.Issues) != 3 {
				t.Fatalf("expected three aggregated issues, got %+v", validation)
			}
		})
	}
}
