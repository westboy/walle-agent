package docgen

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"sort"
	"strings"
	"testing"
)

func TestDocxPackageStructureAndOrder(t *testing.T) {
	imageData := testPNG(t, 40, 20)
	document := DocumentIR{SchemaVersion: 1, Meta: DocumentMeta{Title: "报告", Author: "作者", Date: "2026-12-23"}, Page: PageSpec{Size: "A4", Header: "页眉 {page}", PageNumbers: true}, Blocks: []Block{
		{Type: "heading", Level: 1, Text: "一、标题"},
		{Type: "paragraph", Runs: []InlineRun{{Text: " 粗体", Bold: true}, {Text: "斜体", Italic: true}, {Text: "代码", Code: true, Underline: true}, {Text: "链接", Link: "https://example.com/a?x=1&y=2"}}},
		{Type: "paragraph", Text: "控制\x00字符 <w:p>evil</w:p> & 结尾 "},
		{Type: "list", Ordered: true, Items: []ListItem{{Text: "第一项"}, {Text: "第二项", Level: 1}}},
		{Type: "list", Ordered: true, Items: []ListItem{{Text: "第三项"}}},
		{Type: "table", Header: []string{"名称", "值"}, Widths: []float64{2, 1}, Rows: [][]TableCell{{{Text: "甲"}, {Text: "1"}}, {{Text: "乙", Bold: true, Align: "center"}, {Text: "2"}}}, Caption: "表 1"},
		{Type: "quote", Text: "引用内容"},
		{Type: "code", Text: "first\nsecond", Language: "go"},
		{Type: "page_break"},
		{Type: "toc"},
		{Type: "image", Path: "assets/test.png", WidthCm: 4, Caption: "图 1"},
	}}
	output := renderTestDocument(t, document, "", nil, []Asset{{Path: "assets/test.png", Bytes: imageData}})
	parts := readTestDOCX(t, output.Bytes)
	for _, required := range []string{"[Content_Types].xml", "_rels/.rels", "docProps/core.xml", "docProps/app.xml", "word/document.xml", "word/styles.xml", "word/settings.xml", "word/numbering.xml", "word/_rels/document.xml.rels", "word/header1.xml", "word/footer1.xml", "word/media/image1.png"} {
		if _, exists := parts[required]; !exists {
			t.Fatalf("缺少部件 %s", required)
		}
	}
	for name, data := range parts {
		if !isDOCXXMLPart(name) {
			continue
		}
		decoder := xml.NewDecoder(bytes.NewReader(data))
		decoder.Strict = true
		checkedRoot := false
		for {
			token, err := decoder.Token()
			if err == nil {
				if start, ok := token.(xml.StartElement); ok && !checkedRoot {
					if start.Name.Space == "" {
						t.Fatalf("部件 %s 根元素缺少命名空间: %s", name, start.Name.Local)
					}
					if name == "word/document.xml" && start.Name.Space != docxNamespace {
						t.Fatalf("document.xml 根命名空间错误: %s", start.Name.Space)
					}
					checkedRoot = true
				}
				continue
			}
			if err.Error() == "EOF" {
				break
			}
			t.Fatalf("部件 %s XML 无效: %v", name, err)
		}
	}
	if _, err := inspectDOCX(output.Bytes); err != nil {
		t.Fatalf("关系闭包自验失败: %v", err)
	}
	documentXML := string(parts["word/document.xml"])
	for _, expected := range []string{"w:tblHeader", `xml:space="preserve"`, "&lt;w:p&gt;evil&lt;/w:p&gt;", `<w:jc w:val="center"`} {
		if !strings.Contains(documentXML, expected) {
			t.Fatalf("document.xml 缺少 %q", expected)
		}
	}
	if strings.Contains(documentXML, "控制\x00字符") || strings.Contains(documentXML, "<w:p>evil</w:p>") {
		t.Fatal("控制字符未清理或原始 XML 未转义")
	}
	if strings.Index(documentXML, `w:defaultTabStop`) > strings.Index(documentXML, `w:updateFields`) {
		t.Fatal("settings 子元素顺序错误")
	}
	if !strings.Contains(documentXML, `w:w="11906"`) || !strings.Contains(documentXML, `w:h="16838"`) {
		t.Fatal("A4 页尺寸换算错误")
	}
	if got := strings.Count(documentXML, `w:numId w:val="1"`); got != 3 {
		t.Fatalf("连续列表应共享 numId=1，实际 %d", got)
	}
	rels := string(parts["word/_rels/document.xml.rels"])
	if !strings.Contains(rels, `TargetMode="External"`) || !strings.Contains(rels, `relationships/image" Target="media/image1.png"`) {
		t.Fatal("图片或超链接关系类型错误")
	}
	properties, err := marshalOOXML(docxRunProperties{Highlight: &docxHighlight{Value: "yellow"}, Underline: &docxUnderline{Value: "single"}, Shading: &docxShading{Value: "clear", Fill: "EEEEEE"}})
	if err != nil {
		t.Fatal(err)
	}
	text := string(properties)
	if !(strings.Index(text, "w:highlight") < strings.Index(text, "w:u") && strings.Index(text, "w:u") < strings.Index(text, "w:shd")) {
		t.Fatalf("rPr 顺序错误: %s", text)
	}
	if output.Report.Stats["images"] != 1 || output.Report.Stats["tables"] != 1 {
		t.Fatalf("统计错误: %#v", output.Report.Stats)
	}
}

func TestDocxReproducibleAndNoRawXml(t *testing.T) {
	document := DocumentIR{SchemaVersion: 1, Meta: DocumentMeta{Title: "固定"}, Blocks: []Block{{Type: "paragraph", Text: "<w:p>evil</w:p> & 文本"}}}
	first := renderTestDocument(t, document, "report-cn", nil, nil)
	second := renderTestDocument(t, document, "report-cn", nil, nil)
	if !bytes.Equal(first.Bytes, second.Bytes) {
		t.Fatal("相同输入未生成可重现字节")
	}
	parts := readTestDOCX(t, first.Bytes)
	if !strings.Contains(string(parts["docProps/core.xml"]), "2000-01-01T00:00:00Z") {
		t.Fatal("固定基准时间未写入 core.xml")
	}
	decoder := xml.NewDecoder(bytes.NewReader(parts["word/document.xml"]))
	found := false
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		if value, ok := token.(xml.CharData); ok && strings.Contains(string(value), "<w:p>evil</w:p>") {
			found = true
		}
	}
	if !found {
		t.Fatal("恶意字面值未作为文本保留")
	}
}

func TestDocxChartGeometryAndData(t *testing.T) {
	for _, kind := range []string{"bar", "line", "pie"} {
		t.Run(kind, func(t *testing.T) {
			document := DocumentIR{SchemaVersion: 1, Blocks: []Block{{Type: "chart", Chart: &ChartSpec{Kind: kind, Title: "图表", Categories: []string{"一月", "二月"}, Series: []ChartSeries{{Name: "收入", Values: []float64{10, 20}}, {Name: "成本", Values: []float64{8, 12}}}}}}}
			output := renderTestDocument(t, document, "compact", nil, nil)
			parts := readTestDOCX(t, output.Bytes)
			var chartPNG []byte
			for name, data := range parts {
				if strings.HasPrefix(name, "word/media/") && strings.HasSuffix(name, ".png") {
					chartPNG = data
				}
			}
			config, err := png.DecodeConfig(bytes.NewReader(chartPNG))
			if err != nil || config.Width != 1200 || config.Height != 720 {
				t.Fatalf("图表 PNG 无效: %#v, %v", config, err)
			}
			if _, err := png.Decode(bytes.NewReader(chartPNG)); err != nil {
				t.Fatalf("图表 PNG 损坏: %v", err)
			}
			documentXML := string(parts["word/document.xml"])
			for _, expected := range []string{"一月", "二月", "收入", "成本", "10", "20"} {
				if !strings.Contains(documentXML, expected) {
					t.Fatalf("图表数据表缺少 %q", expected)
				}
			}
			codes := map[string]bool{}
			for _, warning := range output.Report.Warnings {
				codes[warning.Code] = true
			}
			if !codes["chart_simplified"] || !codes["chart_label_fallback"] {
				t.Fatalf("缺少图表降级警告: %#v", output.Report.Warnings)
			}
		})
	}
}

func TestDocxUserTemplateHandling(t *testing.T) {
	template := testTemplateParts()
	document := DocumentIR{SchemaVersion: 1, Meta: DocumentMeta{Title: "新标题", Author: "新作者", Date: "2026-12-23", Subject: "主题"}, Page: PageSpec{Size: "A4", Orientation: "portrait"}, Blocks: []Block{{Type: "heading", Level: 1, Text: "正文标题"}, {Type: "paragraph", Text: "正文内容"}}}
	output := renderTestDocument(t, document, "templates/base.docx", testTemplateZip(t, template), nil)
	parts := readTestDOCX(t, output.Bytes)
	documentXML := string(parts["word/document.xml"])
	for _, expected := range []string{"固定前言", "固定结尾", "新标题", "正文标题", "正文内容", `w:w="16838"`, `w:h="11906"`} {
		if !strings.Contains(documentXML, expected) {
			t.Fatalf("模板正文缺少 %q: %s", expected, documentXML)
		}
	}
	if strings.Contains(documentXML, "{{walle:body}}") || strings.Contains(documentXML, "{{title}}") {
		t.Fatal("模板占位符未处理")
	}
	if !strings.Contains(documentXML, "{{custom}}") {
		t.Fatal("未知占位符应保留并报告")
	}
	if !strings.Contains(string(parts["word/styles.xml"]), `w:styleId="Heading1"`) {
		t.Fatal("模板缺失样式未补齐")
	}
	if _, exists := parts["word/media/logo.png"]; !exists {
		t.Fatal("页眉 Logo 媒体未传递")
	}
	if !strings.Contains(string(parts["word/header1.xml"]), `r:embed="rId1"`) {
		t.Fatal("页眉 Logo 关系未保留")
	}
	if !bytes.Equal(parts["word/settings.xml"], template["word/settings.xml"]) {
		t.Fatal("无 attachedTemplate 时普通 settings 字节被修改")
	}
	codes := map[string]bool{}
	for _, warning := range output.Report.Warnings {
		codes[warning.Code] = true
	}
	if !codes["placeholder_leftover"] || !codes["template_page_override"] {
		t.Fatalf("缺少模板警告: %#v", output.Report.Warnings)
	}

	t.Run("no marker drops sample body", func(t *testing.T) {
		withoutMarker := testTemplateParts()
		withoutMarker["word/document.xml"] = []byte(testDocumentXML("", false, false))
		output := renderTestDocument(t, document, "templates/base.docx", testTemplateZip(t, withoutMarker), nil)
		parts := readTestDOCX(t, output.Bytes)
		body := string(parts["word/document.xml"])
		if strings.Contains(body, "固定前言") || strings.Contains(body, "模板示例正文") || !strings.Contains(body, "正文内容") {
			t.Fatal("无标记模板未仅保留外壳")
		}
	})

	t.Run("multiple markers rejected", func(t *testing.T) {
		multiple := testTemplateParts()
		multiple["word/document.xml"] = []byte(testDocumentXML(testBodyMarker()+testBodyMarker(), false, false))
		_, err := renderTestDocumentError(document, "templates/base.docx", testTemplateZip(t, multiple))
		if !errors.Is(err, ErrTemplateInvalid) {
			t.Fatalf("多个标记应拒绝，实际 %v", err)
		}
	})

	t.Run("marker in table rejected", func(t *testing.T) {
		nested := testTemplateParts()
		nested["word/document.xml"] = []byte(testDocumentXML("<w:tbl><w:tr><w:tc><w:p>"+testBodyMarker()+"</w:p></w:tc></w:tr></w:tbl>", false, false))
		_, err := renderTestDocumentError(document, "templates/base.docx", testTemplateZip(t, nested))
		if !errors.Is(err, ErrTemplateInvalid) {
			t.Fatalf("表格内标记应拒绝，实际 %v", err)
		}
	})

	t.Run("numbering ids are offset", func(t *testing.T) {
		numbering := testTemplateParts()
		numbering["word/numbering.xml"] = []byte(`<w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:abstractNum w:abstractNumId="7"><w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/></w:lvl></w:abstractNum><w:num w:numId="9"><w:abstractNumId w:val="7"/></w:num></w:numbering>`)
		numbering["word/_rels/document.xml.rels"] = bytes.ReplaceAll(numbering["word/_rels/document.xml.rels"], []byte("</Relationships>"), []byte(`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/numbering" Target="numbering.xml"/></Relationships>`))
		numbering["[Content_Types].xml"] = bytes.ReplaceAll(numbering["[Content_Types].xml"], []byte("</Types>"), []byte(`<Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/></Types>`))
		abstractBase, numBase, err := templateNumberingOffsets(numbering)
		if err != nil || abstractBase != 107 || numBase != 109 {
			t.Fatalf("模板编号偏移错误: abstract=%d num=%d err=%v", abstractBase, numBase, err)
		}
		loaded, err := loadDOCXTemplate(testTemplateZip(t, numbering))
		if err != nil {
			t.Fatal(err)
		}
		loadedAbstract, loadedNum, err := templateNumberingOffsets(loaded.Parts)
		if err != nil || loadedAbstract != 107 || loadedNum != 109 {
			t.Fatalf("加载后编号偏移错误: abstract=%d num=%d err=%v", loadedAbstract, loadedNum, err)
		}
		listDocument := DocumentIR{SchemaVersion: 1, Blocks: []Block{{Type: "list", Ordered: true, Items: []ListItem{{Text: "第一项"}}}}}
		output := renderTestDocument(t, listDocument, "templates/base.docx", testTemplateZip(t, numbering), nil)
		parts := readTestDOCX(t, output.Bytes)
		if !strings.Contains(string(parts["word/document.xml"]), `w:numId w:val="109"`) {
			t.Fatal("新列表未使用偏移后的 numId")
		}
		numberingXML := string(parts["word/numbering.xml"])
		for _, expected := range []string{`w:abstractNumId="7"`, `w:numId="9"`, `w:abstractNumId="107"`, `w:numId="109"`} {
			if !strings.Contains(numberingXML, expected) {
				t.Fatalf("numbering.xml 缺少 %s", expected)
			}
		}
	})

	t.Run("page merges when template has no references", func(t *testing.T) {
		noRefs := testTemplateParts()
		noRefs["word/document.xml"] = bytes.ReplaceAll(noRefs["word/document.xml"], []byte(`<w:headerReference w:type="default" r:id="rId5"/>`), nil)
		noRefs["word/document.xml"] = bytes.ReplaceAll(noRefs["word/document.xml"], []byte(`<w:footerReference w:type="default" r:id="rId6"/>`), nil)
		pageDocument := DocumentIR{SchemaVersion: 1, Page: PageSpec{Size: "A4", Orientation: "portrait", MarginsCm: MarginsCm{Top: 1, Bottom: 1, Left: 1, Right: 1}}, Blocks: []Block{{Type: "paragraph", Text: "正文"}}}
		output := renderTestDocument(t, pageDocument, "templates/base.docx", testTemplateZip(t, noRefs), nil)
		parts := readTestDOCX(t, output.Bytes)
		body := string(parts["word/document.xml"])
		if !strings.Contains(body, `w:w="11906"`) || !strings.Contains(body, `w:h="16838"`) || !strings.Contains(body, `w:top="567"`) {
			t.Fatal("无页眉页脚引用时未合并 IR 页面设置")
		}
	})

	t.Run("toc enables field updates", func(t *testing.T) {
		tocDocument := DocumentIR{SchemaVersion: 1, Blocks: []Block{{Type: "toc"}}}
		output := renderTestDocument(t, tocDocument, "templates/base.docx", testTemplateZip(t, testTemplateParts()), nil)
		parts := readTestDOCX(t, output.Bytes)
		settings := string(parts["word/settings.xml"])
		if !strings.Contains(settings, `w:updateFields w:val="true"`) || strings.Index(settings, `w:defaultTabStop`) > strings.Index(settings, `w:updateFields`) {
			t.Fatal("模板 TOC 未按 schema 顺序启用字段更新")
		}
	})
}

func TestDocxTemplateSecurityRejections(t *testing.T) {
	document := DocumentIR{SchemaVersion: 1, Blocks: []Block{{Type: "paragraph", Text: "正文"}}}
	tests := []struct {
		name   string
		mutate func(map[string][]byte)
	}{
		{"macro part", func(parts map[string][]byte) { parts["word/vbaProject.bin"] = []byte("macro") }},
		{"macro extension", func(parts map[string][]byte) { parts["word/embedded.docm"] = []byte("macro") }},
		{"activex", func(parts map[string][]byte) { parts["word/activeX/activeX1.xml"] = []byte("<activeX/>") }},
		{"activex relationship with dat target", func(parts map[string][]byte) {
			parts["word/activeX1.dat"] = []byte("active")
			parts["word/_rels/document.xml.rels"] = bytes.ReplaceAll(parts["word/_rels/document.xml.rels"], []byte("</Relationships>"), []byte(`<Relationship Id="rId80" Type="http://schemas.microsoft.com/office/2006/relationships/activeXControl" Target="activeX1.dat"/></Relationships>`))
		}},
		{"vba project content type", func(parts map[string][]byte) {
			parts["[Content_Types].xml"] = bytes.ReplaceAll(parts["[Content_Types].xml"], []byte("</Types>"), []byte(`<Override PartName="/word/vbaData.dat" ContentType="application/vnd.ms-office.vbaProject"/></Types>`))
		}},
		{"macro content type", func(parts map[string][]byte) {
			parts["[Content_Types].xml"] = bytes.ReplaceAll(parts["[Content_Types].xml"], []byte("application/xml"), []byte("application/vnd.ms-word.document.macroEnabled.main.xml"))
		}},
		{"doctype", func(parts map[string][]byte) {
			parts["word/document.xml"] = []byte(`<!DOCTYPE w:document [<!ENTITY x "y">]>` + string(parts["word/document.xml"]))
		}},
		{"external header image", func(parts map[string][]byte) {
			parts["word/_rels/header1.xml.rels"] = []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="https://evil.example/x.png" TargetMode="External"/></Relationships>`)
		}},
		{"dangerous field", func(parts map[string][]byte) {
			parts["word/document.xml"] = bytes.ReplaceAll(parts["word/document.xml"], []byte("固定前言"), []byte(`<w:r><w:instrText> INCLUDEPICTURE "file:///c:/secret" </w:instrText></w:r>`))
		}},
		{"mail merge", func(parts map[string][]byte) {
			parts["word/settings.xml"] = []byte(`<w:settings xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:mailMerge/></w:settings>`)
		}},
		{"missing relationship target", func(parts map[string][]byte) {
			parts["word/_rels/document.xml.rels"] = bytes.ReplaceAll(parts["word/_rels/document.xml.rels"], []byte(`Target="styles.xml"`), []byte(`Target="missing.xml"`))
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parts := testTemplateParts()
			test.mutate(parts)
			_, err := renderTestDocumentError(document, "templates/base.docx", testTemplateZip(t, parts))
			if !errors.Is(err, ErrTemplateInvalid) {
				t.Fatalf("应返回 ErrTemplateInvalid，实际 %v", err)
			}
		})
	}

	t.Run("duplicate entry rejected", func(t *testing.T) {
		data := testDuplicateTemplateZip(t, testTemplateParts())
		_, err := renderTestDocumentError(document, "templates/base.docx", data)
		if !errors.Is(err, ErrTemplateInvalid) {
			t.Fatalf("重复 entry 应拒绝，实际 %v", err)
		}
	})

	for _, name := range []string{"../evil.xml", "/abs.xml", `..\evil.xml`, "C:/evil.xml"} {
		t.Run("path "+name, func(t *testing.T) {
			parts := testTemplateParts()
			parts[name] = []byte("<x/>")
			_, err := renderTestDocumentError(document, "templates/base.docx", testRawTemplateZip(t, parts))
			if !errors.Is(err, ErrTemplateInvalid) {
				t.Fatalf("非法路径应拒绝，实际 %v", err)
			}
		})
	}
}

func TestDocxTemplateAttachedTemplateStripped(t *testing.T) {
	document := DocumentIR{SchemaVersion: 1, Blocks: []Block{{Type: "paragraph", Text: "正文"}}}
	parts := testTemplateParts()
	parts["word/settings.xml"] = []byte(`<w:settings xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><w:zoom w:percent="100"/><w:attachedTemplate r:id="rId9"/><w:defaultTabStop w:val="420"/></w:settings>`)
	parts["word/_rels/settings.xml.rels"] = []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId9" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/attachedTemplate" Target="file:///c:/outside.dotx" TargetMode="External"/></Relationships>`)
	output := renderTestDocument(t, document, "templates/base.docx", testTemplateZip(t, parts), nil)
	result := readTestDOCX(t, output.Bytes)
	if strings.Contains(string(result["word/settings.xml"]), "attachedTemplate") || strings.Contains(string(result["word/_rels/settings.xml.rels"]), "rId9") {
		t.Fatal("attachedTemplate 节点或关系未剥离")
	}
	found := false
	for _, warning := range output.Report.Warnings {
		if warning.Code == "template_attached_template_stripped" {
			found = true
		}
	}
	if !found {
		t.Fatal("缺少 attachedTemplate 剥离警告")
	}
}

func TestDocxInspectRejectsDanglingRelationship(t *testing.T) {
	document := DocumentIR{SchemaVersion: 1, Blocks: []Block{{Type: "paragraph", Text: "正文"}}}
	output := renderTestDocument(t, document, "", nil, nil)
	parts := readTestDOCX(t, output.Bytes)
	parts["word/_rels/document.xml.rels"] = bytes.ReplaceAll(parts["word/_rels/document.xml.rels"], []byte(`Target="styles.xml"`), []byte(`Target="missing.xml"`))
	data := testTemplateZip(t, parts)
	if _, err := inspectDOCX(data); err == nil {
		t.Fatal("悬空关系应被自验拒绝")
	}
}

func TestValidateDOCXRendererInput(t *testing.T) {
	engine := NewEngine(Config{})
	if err := engine.ValidateInput(context.Background(), RenderRequest{Format: FormatDOCX, RawDocument: json.RawMessage(`{"schemaVersion":1,"blocks":[]}`)}); err != nil {
		t.Fatalf("合法 DOCX 输入被拒绝: %v", err)
	}
	err := engine.ValidateInput(context.Background(), RenderRequest{Format: FormatDOCX, RawDocument: json.RawMessage(`{"schemaVersion":1,"blocks":[{"type":"paragraph","runs":[{"text":"x","link":"javascript:alert(1)"}]}]}`)})
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("危险链接应拒绝，实际 %v", err)
	}
}

func renderTestDocument(t *testing.T, document DocumentIR, template string, templateBytes []byte, assets []Asset) *Output {
	t.Helper()
	output, err := renderTestDocumentError(document, template, templateBytes, assets...)
	if err != nil {
		t.Fatalf("渲染失败: %v", err)
	}
	if output == nil || len(output.Bytes) == 0 {
		t.Fatal("渲染输出为空")
	}
	return output
}

func renderTestDocumentError(document DocumentIR, template string, templateBytes []byte, assets ...Asset) (*Output, error) {
	raw, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	engine := NewEngine(Config{})
	return engine.Render(context.Background(), RenderRequest{Format: FormatDOCX, Template: template, TemplateBytes: templateBytes, RawDocument: raw}, assets)
}

func readTestDOCX(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	parts := make(map[string][]byte, len(reader.File))
	for _, file := range reader.File {
		if file.FileInfo().IsDir() {
			continue
		}
		if _, exists := parts[file.Name]; exists {
			t.Fatalf("重复 ZIP 部件 %s", file.Name)
		}
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := readAllAndClose(reader)
		if err != nil {
			t.Fatal(err)
		}
		parts[file.Name] = content
	}
	return parts
}

func readAllAndClose(reader io.ReadCloser) ([]byte, error) {
	data, readErr := io.ReadAll(reader)
	closeErr := reader.Close()
	if readErr != nil {
		return nil, readErr
	}
	return data, closeErr
}

func testPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			canvas.Set(x, y, color.RGBA{R: 0x25, G: 0x7d, B: 0xe0, A: 0xff})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, canvas); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func testTemplateParts() map[string][]byte {
	return map[string][]byte{
		"[Content_Types].xml":          []byte(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Default Extension="png" ContentType="image/png"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/><Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/><Override PartName="/word/settings.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.settings+xml"/><Override PartName="/word/header1.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.header+xml"/><Override PartName="/word/footer1.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.footer+xml"/></Types>`),
		"_rels/.rels":                  []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`),
		"word/document.xml":            []byte(testDocumentXML(testBodyMarker(), true, false)),
		"word/_rels/document.xml.rels": []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/settings" Target="settings.xml"/><Relationship Id="rId5" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/header" Target="header1.xml"/><Relationship Id="rId6" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/footer" Target="footer1.xml"/></Relationships>`),
		"word/styles.xml":              []byte(`<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:style w:type="paragraph" w:styleId="Normal" w:default="1"><w:name w:val="Normal"/></w:style></w:styles>`),
		"word/settings.xml":            []byte(`<w:settings xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:zoom w:percent="100"/><w:defaultTabStop w:val="420"/></w:settings>`),
		"word/header1.xml":             []byte(`<w:hdr xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"><w:p><w:r><w:t>模板页眉</w:t></w:r><w:r><w:drawing><wp:inline><wp:extent cx="952500" cy="476250"/><wp:docPr id="1" name="Logo"/><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture"><pic:pic><pic:blipFill><a:blip r:embed="rId1"/></pic:blipFill></pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p></w:hdr>`),
		"word/_rels/header1.xml.rels":  []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/logo.png"/></Relationships>`),
		"word/footer1.xml":             []byte(`<w:ftr xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:p><w:r><w:t>模板页脚</w:t></w:r></w:p></w:ftr>`),
		"word/media/logo.png":          testPNGNoTest(10, 5),
	}
}

func testDocumentXML(body string, fixed bool, _ bool) string {
	prefix := ""
	if fixed {
		prefix = `<w:p><w:r><w:t>固定前言</w:t></w:r></w:p><w:p><w:r><w:t>{{ti</w:t></w:r><w:r><w:t>tle}}</w:t></w:r></w:p><w:p><w:r><w:t>{{custom}}</w:t></w:r></w:p>`
	}
	suffix := ""
	if fixed {
		suffix = `<w:p><w:r><w:t>固定结尾</w:t></w:r></w:p>`
	} else if body == "" {
		body = `<w:p><w:r><w:t>模板示例正文</w:t></w:r></w:p>`
	}
	return `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><w:body>` + prefix + body + suffix + `<w:sectPr><w:headerReference w:type="default" r:id="rId5"/><w:footerReference w:type="default" r:id="rId6"/><w:pgSz w:w="16838" w:h="11906" w:orient="landscape"/><w:pgMar w:top="1134" w:right="1134" w:bottom="1134" w:left="1134" w:header="720" w:footer="720"/></w:sectPr></w:body></w:document>`
}

func testBodyMarker() string {
	return `<w:p><w:r><w:t>{{walle:</w:t></w:r><w:r><w:t>body}}</w:t></w:r></w:p>`
}

func testTemplateZip(t *testing.T, parts map[string][]byte) []byte {
	t.Helper()
	data, err := writeReproducibleDOCX(parts)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func testDuplicateTemplateZip(t *testing.T, parts map[string][]byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, data := range parts {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	entry, err := writer.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(parts["word/document.xml"]); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func testRawTemplateZip(t *testing.T, parts map[string][]byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	names := make([]string, 0, len(parts))
	for name := range parts {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		entry, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(parts[name]); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func testPNGNoTest(width, height int) []byte {
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	var buffer bytes.Buffer
	_ = png.Encode(&buffer, canvas)
	return buffer.Bytes()
}
