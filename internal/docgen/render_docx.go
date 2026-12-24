package docgen

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"image"
	"math"
	"path"
	"strconv"
	"strings"
	"time"
)

type docxRenderState struct {
	ctx          context.Context
	request      RenderRequest
	document     *DocumentIR
	theme        Theme
	assets       map[string]Asset
	parts        map[string][]byte
	template     *docxTemplate
	page         PageSpec
	pageWidth    int
	pageHeight   int
	marginTop    int
	marginBottom int
	marginLeft   int
	marginRight  int
	numBase      int
	abstractBase int
	listGroups   []bool
	nextImage    int
	nextDrawing  int
	stats        map[string]int
	warnings     []Issue
}

func renderDOCX(ctx context.Context, req RenderRequest, document *DocumentIR, theme Theme, assets map[string]Asset) (*Output, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if document == nil {
		return nil, renderError("document is nil", nil)
	}
	state := &docxRenderState{
		ctx: ctx, request: req, document: document, theme: theme, assets: assets,
		parts: make(map[string][]byte), stats: make(map[string]int), numBase: 1,
	}
	var err error
	if req.Template != "" && !isBuiltinTemplate(req.Template) {
		state.template, err = loadDOCXTemplate(req.TemplateBytes)
		if err != nil {
			return nil, err
		}
		state.parts = state.template.Parts
		state.warnings = append(state.warnings, state.template.Warnings...)
		if _, exists := state.parts["word/settings.xml"]; !exists {
			settings, err := marshalOOXML(docxSettings{Zoom: &docxZoom{Percent: "100"}, DefaultTabStop: &docxValue{Value: "420"}})
			if err != nil {
				return nil, renderError("补齐模板设置", err)
			}
			state.parts["word/settings.xml"] = settings
		}
	} else {
		state.page = normalizedDOCXPage(document.Page, theme)
		state.setPageGeometry(state.page)
		if err := state.createBuiltinPackage(); err != nil {
			return nil, renderError("创建 DOCX 基包", err)
		}
	}
	if state.template != nil {
		state.page = normalizedDOCXPage(document.Page, theme)
		if state.template.Section != nil {
			state.applyTemplateGeometry()
		} else {
			state.setPageGeometry(state.page)
		}
		state.abstractBase, state.numBase, err = templateNumberingOffsets(state.parts)
		if err != nil {
			return nil, err
		}
		state.nextDrawing, state.nextImage, err = maxTemplateDrawingAndImageIDs(state.parts)
		if err != nil {
			return nil, renderError("检查模板资源 ID", err)
		}
	}
	if state.nextDrawing == 0 {
		state.nextDrawing = 1
	}
	if state.nextImage == 0 {
		state.nextImage = 1
	}
	if state.template != nil && state.template.Section != nil {
		if err := state.mergeTemplatePage(); err != nil {
			return nil, err
		}
	}

	headerID, headerPart, err := state.ensurePageHeader()
	if err != nil {
		return nil, err
	}
	footerID, footerPart, err := state.ensurePageFooter()
	if err != nil {
		return nil, err
	}
	items, err := state.renderBlocks()
	if err != nil {
		return nil, err
	}
	state.collectRenderStats(items)
	if state.template != nil && documentHasTOC(document) {
		if err := ensureTemplateUpdateFields(state.parts); err != nil {
			return nil, err
		}
	}
	if state.template != nil {
		if err := state.finishTemplate(state, items, headerID, headerPart, footerID, footerPart); err != nil {
			return nil, err
		}
	} else {
		section := state.builtinSection(headerID, footerID)
		body := docxBody{Items: items, Section: section}
		data, err := marshalOOXML(docxDocument{Body: body})
		if err != nil {
			return nil, renderError("编码正文", err)
		}
		state.parts["word/document.xml"] = data
	}
	styles := buildDOCXStyles(state.theme)
	if state.template != nil {
		if err := mergeTemplateStyles(state.parts, styles); err != nil {
			return nil, err
		}
	} else {
		data, err := marshalOOXML(styles)
		if err != nil {
			return nil, renderError("编码样式", err)
		}
		state.parts["word/styles.xml"] = data
	}
	numbering := state.buildNumbering()
	if state.template != nil {
		if err := mergeTemplateNumbering(state.parts, numbering); err != nil {
			return nil, err
		}
	} else {
		data, err := marshalOOXML(numbering)
		if err != nil {
			return nil, renderError("编码编号", err)
		}
		state.parts["word/numbering.xml"] = data
	}
	if err := state.ensureStructuralRelationships(); err != nil {
		return nil, err
	}
	if err := ensureDOCXContentTypes(state.parts); err != nil {
		return nil, renderError("补齐内容类型", err)
	}
	data, err := writeReproducibleDOCX(state.parts)
	if err != nil {
		return nil, renderError("打包 DOCX", err)
	}
	placeholderWarnings, err := inspectDOCX(data)
	if err != nil {
		return nil, renderError("DOCX 自验失败", err)
	}
	state.warnings = append(state.warnings, placeholderWarnings...)
	if outputTooLarge(data) {
		return nil, renderError("output exceeds 150 MiB", nil)
	}
	return &Output{
		Bytes: data, Format: FormatDOCX,
		Report: Report{
			RequestedFormat: string(FormatDOCX), ActualFormat: string(FormatDOCX), Renderer: "builtin-docx",
			Stats: state.stats, Warnings: state.warnings,
		},
	}, nil
}

func normalizedDOCXPage(page PageSpec, theme Theme) PageSpec {
	page = page.normalized()
	if theme.Compact && page.MarginsCm.Top == 2.54 && page.MarginsCm.Bottom == 2.54 && page.MarginsCm.Left == 3.18 && page.MarginsCm.Right == 3.18 {
		page.MarginsCm = MarginsCm{Top: 1.8, Bottom: 1.8, Left: 2.0, Right: 2.0}
	}
	return page
}

func cmToTwips(value float64) int { return int(math.Round(value * 360000 / 635)) }

func (s *docxRenderState) setPageGeometry(page PageSpec) {
	width, height := 11906, 16838
	if page.Size == "Letter" {
		width, height = 12240, 15840
	}
	if page.Orientation == "landscape" {
		width, height = height, width
	}
	s.pageWidth, s.pageHeight = width, height
	s.marginTop = cmToTwips(page.MarginsCm.Top)
	s.marginBottom = cmToTwips(page.MarginsCm.Bottom)
	s.marginLeft = cmToTwips(page.MarginsCm.Left)
	s.marginRight = cmToTwips(page.MarginsCm.Right)
}

func (s *docxRenderState) availableWidth() int {
	width := s.pageWidth - s.marginLeft - s.marginRight
	if width < 1 {
		return 1
	}
	return width
}

func (s *docxRenderState) availableWidthCm() float64 {
	return float64(s.availableWidth()) * 635 / 360000
}

func (s *docxRenderState) createBuiltinPackage() error {
	title := s.request.Title
	if title == "" {
		title = s.document.Meta.Title
	}
	date := "2000-01-01T00:00:00Z"
	if s.document.Meta.Date != "" {
		if parsed, err := time.Parse("2006-01-02", s.document.Meta.Date); err == nil {
			date = parsed.UTC().Format(time.RFC3339)
		}
	}
	creator := s.document.Meta.Author
	if creator == "" {
		creator = "walle docgen"
	}
	core := docxCoreProperties{
		Title: sanitizeXMLText(title), Subject: sanitizeXMLText(s.document.Meta.Subject), Creator: sanitizeXMLText(creator),
		Keywords: sanitizeXMLText(strings.Join(s.document.Meta.Keywords, ", ")), LastModified: "walle docgen", Revision: "1", Created: date, Modified: date,
	}
	data, err := marshalOOXML(core)
	if err != nil {
		return err
	}
	s.parts["docProps/core.xml"] = data
	data, err = marshalOOXML(docxExtendedProperties{XMLName: xml.Name{Space: docxExtendedPropNS, Local: "Properties"}, Application: "walle docgen"})
	if err != nil {
		return err
	}
	s.parts["docProps/app.xml"] = data
	settings := docxSettings{Zoom: &docxZoom{Percent: "100"}, DefaultTabStop: &docxValue{Value: "420"}, UpdateFields: &docxValue{Value: "true"}}
	data, err = marshalOOXML(settings)
	if err != nil {
		return err
	}
	s.parts["word/settings.xml"] = data
	fonts := uniqueDOCXFonts(s.theme)
	fontTable := docxFontTable{}
	for _, font := range fonts {
		fontTable.Fonts = append(fontTable.Fonts, docxFont{Name: font})
	}
	data, err = marshalOOXML(fontTable)
	if err != nil {
		return err
	}
	s.parts["word/fontTable.xml"] = data
	if _, err := addDOCXRelationship(s.parts, "", docxRelationship{Type: docxOfficeRelPrefix + "officeDocument", Target: "word/document.xml"}); err != nil {
		return err
	}
	if _, err := addDOCXRelationship(s.parts, "", docxRelationship{Type: "http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties", Target: "docProps/core.xml"}); err != nil {
		return err
	}
	if _, err := addDOCXRelationship(s.parts, "", docxRelationship{Type: docxOfficeRelPrefix + "extended-properties", Target: "docProps/app.xml"}); err != nil {
		return err
	}
	return nil
}

func uniqueDOCXFonts(theme Theme) []string {
	values := []string{theme.BodyFont, theme.EastAsiaFont, theme.HeadingFont, theme.MonoFont}
	var result []string
	seen := make(map[string]struct{})
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func (s *docxRenderState) ensureStructuralRelationships() error {
	relationships := []struct {
		typeName string
		target   string
	}{
		{docxOfficeRelPrefix + "styles", "styles.xml"},
		{docxOfficeRelPrefix + "settings", "settings.xml"},
	}
	if _, exists := s.parts["word/numbering.xml"]; exists {
		relationships = append(relationships, struct {
			typeName string
			target   string
		}{docxOfficeRelPrefix + "numbering", "numbering.xml"})
	}
	for _, relationship := range relationships {
		if _, exists := s.parts["word/"+relationship.target]; !exists {
			continue
		}
		if _, err := addDOCXRelationship(s.parts, "word/document.xml", docxRelationship{Type: relationship.typeName, Target: relationship.target}); err != nil {
			return err
		}
	}
	return nil
}

func (s *docxRenderState) builtinSection(headerID, footerID string) *docxSectionProperties {
	section := &docxSectionProperties{}
	if headerID != "" {
		section.Headers = append(section.Headers, docxHeaderReference{Type: "default", ID: headerID})
	}
	if footerID != "" {
		section.Footers = append(section.Footers, docxHeaderReference{Type: "default", ID: footerID})
	}
	section.PageSize = &docxPageSize{Width: s.pageWidth, Height: s.pageHeight}
	if s.page.Orientation == "landscape" {
		section.PageSize.Orientation = "landscape"
	}
	section.Margins = &docxPageMargins{Top: s.marginTop, Right: s.marginRight, Bottom: s.marginBottom, Left: s.marginLeft, Header: 720, Footer: 720}
	section.Columns = &docxColumns{Space: 720}
	return section
}

func (s *docxRenderState) ensurePageHeader() (string, string, error) {
	text := s.page.Header
	if text == "" {
		if s.template != nil && s.template.HasSectionRefs && s.document.Page.Header != "" {
			s.warnings = append(s.warnings, Issue{Path: "document.page.header", Code: "template_page_override", Message: "页眉沿用模板设置"})
		}
		return "", "", nil
	}
	if s.template != nil && s.template.HasSectionRefs {
		s.warnings = append(s.warnings, Issue{Path: "document.page.header", Code: "template_page_override", Message: "页眉沿用模板设置"})
		return "", "", nil
	}
	part := s.nextHeaderFooterPart("header")
	paragraph := docxParagraph{Inlines: textWithPageFields(text)}
	data, err := marshalOOXML(docxHeaderFooter{XMLName: xml.Name{Space: docxNamespace, Local: "hdr"}, Paragraphs: []docxParagraph{paragraph}})
	if err != nil {
		return "", "", err
	}
	s.parts[part] = data
	id, err := addDOCXRelationship(s.parts, "word/document.xml", docxRelationship{Type: docxOfficeRelPrefix + "header", Target: path.Base(part)})
	return id, part, err
}

func (s *docxRenderState) ensurePageFooter() (string, string, error) {
	text := s.page.Footer
	if text == "" && s.page.PageNumbers {
		text = "第 {page} 页 / 共 {pages} 页"
	}
	if text == "" {
		if s.template != nil && s.template.HasSectionRefs && (s.document.Page.Footer != "" || s.document.Page.PageNumbers) {
			s.warnings = append(s.warnings, Issue{Path: "document.page.footer", Code: "template_page_override", Message: "页脚沿用模板设置"})
		}
		return "", "", nil
	}
	if s.template != nil && s.template.HasSectionRefs {
		s.warnings = append(s.warnings, Issue{Path: "document.page.footer", Code: "template_page_override", Message: "页脚沿用模板设置"})
		return "", "", nil
	}
	part := s.nextHeaderFooterPart("footer")
	paragraph := docxParagraph{Properties: &docxParagraphProperties{Justification: &docxJustification{Value: "center"}}, Inlines: textWithPageFields(text)}
	data, err := marshalOOXML(docxHeaderFooter{XMLName: xml.Name{Space: docxNamespace, Local: "footer"}, Paragraphs: []docxParagraph{paragraph}})
	if err != nil {
		return "", "", err
	}
	s.parts[part] = data
	id, err := addDOCXRelationship(s.parts, "word/document.xml", docxRelationship{Type: docxOfficeRelPrefix + "footer", Target: path.Base(part)})
	return id, part, err
}

func (s *docxRenderState) nextHeaderFooterPart(kind string) string {
	maximum := 0
	for name := range s.parts {
		base := path.Base(name)
		if path.Dir(name) != "word" || !strings.HasPrefix(base, kind) || !strings.HasSuffix(base, ".xml") {
			continue
		}
		value, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(base, kind), ".xml"))
		if value > maximum {
			maximum = value
		}
	}
	return fmt.Sprintf("word/%s%d.xml", kind, maximum+1)
}

func textWithPageFields(text string) []docxInline {
	var result []docxInline
	for {
		index := strings.Index(text, "{page}")
		pagesIndex := strings.Index(text, "{pages}")
		if index < 0 && pagesIndex < 0 {
			result = append(result, docxInline{Run: &docxRun{Text: newDocxText(text)}})
			break
		}
		if pagesIndex >= 0 && (index < 0 || pagesIndex < index) {
			result = append(result, docxInline{Run: &docxRun{Text: newDocxText(text[:pagesIndex])}})
			result = append(result, pageField("NUMPAGES")...)
			text = text[pagesIndex+len("{pages}"):]
			continue
		}
		result = append(result, docxInline{Run: &docxRun{Text: newDocxText(text[:index])}})
		result = append(result, pageField("PAGE")...)
		text = text[index+len("{page}"):]
	}
	return result
}

func pageField(instruction string) []docxInline {
	return []docxInline{
		{Run: &docxRun{FieldChar: &docxFieldChar{Type: "begin"}}},
		{Run: &docxRun{InstrText: &docxInstrText{Space: "preserve", Text: " " + instruction + " "}}},
		{Run: &docxRun{FieldChar: &docxFieldChar{Type: "separate"}}},
		{Run: &docxRun{Text: &docxText{Text: "1"}}},
		{Run: &docxRun{FieldChar: &docxFieldChar{Type: "end"}}},
	}
}

func (s *docxRenderState) renderBlocks() ([]docxBodyItem, error) {
	var items []docxBodyItem
	if s.page.TOC {
		items = append(items, docxBodyItem{Paragraph: tocParagraph()})
	}
	activeList := false
	activeOrdered := false
	for index, block := range s.document.Blocks {
		if err := checkContext(s.ctx); err != nil {
			return nil, err
		}
		if index%64 == 0 {
			if err := checkContext(s.ctx); err != nil {
				return nil, err
			}
		}
		s.stats["blocks"]++
		if block.Type == "list" {
			if !activeList || activeOrdered != block.Ordered {
				s.listGroups = append(s.listGroups, block.Ordered)
			}
			activeList, activeOrdered = true, block.Ordered
		} else {
			activeList = false
		}
		switch block.Type {
		case "heading":
			paragraph, err := s.headingParagraph(block)
			if err != nil {
				return nil, err
			}
			items = append(items, docxBodyItem{Paragraph: paragraph})
		case "paragraph", "quote":
			paragraph, err := s.textParagraph(block)
			if err != nil {
				return nil, err
			}
			items = append(items, docxBodyItem{Paragraph: paragraph})
		case "code":
			items = append(items, s.codeParagraphs(block)...)
		case "list":
			paragraphs, err := s.listParagraphs(block)
			if err != nil {
				return nil, err
			}
			items = append(items, paragraphs...)
		case "table":
			if block.Caption != "" {
				items = append(items, docxBodyItem{Paragraph: captionParagraph(block.Caption)})
			}
			items = append(items, docxBodyItem{Table: s.table(block)})
		case "image":
			asset := s.assets[normalizeAssetPath(block.Path)]
			inline, err := s.embedImage(asset.Bytes, imageFormat(asset.Bytes), block.Caption, block.WidthCm)
			if err != nil {
				return nil, err
			}
			items = append(items, docxBodyItem{Paragraph: &docxParagraph{Properties: &docxParagraphProperties{Justification: &docxJustification{Value: alignmentValue(block.Align)}}, Inlines: []docxInline{{Drawing: inline}}}})
			if block.Caption != "" {
				items = append(items, docxBodyItem{Paragraph: captionParagraph(block.Caption)})
			}
		case "chart":
			chartItems, err := s.chartBlock(block)
			if err != nil {
				return nil, err
			}
			items = append(items, chartItems...)
		case "page_break":
			items = append(items, docxBodyItem{Paragraph: &docxParagraph{Inlines: []docxInline{{Run: &docxRun{Break: &docxBreak{Type: "page"}}}}}})
		case "toc":
			items = append(items, docxBodyItem{Paragraph: tocParagraph()})
		}
	}
	return items, nil
}

func (s *docxRenderState) headingParagraph(block Block) (*docxParagraph, error) {
	paragraph := &docxParagraph{Properties: &docxParagraphProperties{Style: &docxParagraphStyle{Value: fmt.Sprintf("Heading%d", block.Level)}}}
	if block.Align != "" {
		paragraph.Properties.Justification = &docxJustification{Value: alignmentValue(block.Align)}
	}
	inlines, err := s.inlines(block.Text, block.Runs)
	if err != nil {
		return nil, err
	}
	paragraph.Inlines = inlines
	return paragraph, nil
}

func (s *docxRenderState) textParagraph(block Block) (*docxParagraph, error) {
	style := block.Style
	if style == "" || style == "normal" {
		if block.Type == "quote" {
			style = "Quote"
		} else {
			style = "Normal"
		}
	} else if block.Type == "quote" {
		style = "Quote"
	}
	paragraph := &docxParagraph{Properties: &docxParagraphProperties{Style: &docxParagraphStyle{Value: docxStyleID(style)}}}
	if block.Align != "" {
		paragraph.Properties.Justification = &docxJustification{Value: alignmentValue(block.Align)}
	}
	inlines, err := s.inlines(block.Text, block.Runs)
	if err != nil {
		return nil, err
	}
	paragraph.Inlines = inlines
	return paragraph, nil
}

func docxStyleID(style string) string {
	switch style {
	case "subtitle":
		return "Subtitle"
	case "caption":
		return "Caption"
	case "callout":
		return "Callout"
	case "quote":
		return "Quote"
	default:
		return "Normal"
	}
}

func (s *docxRenderState) inlines(text string, runs []InlineRun) ([]docxInline, error) {
	if len(runs) == 0 {
		return []docxInline{{Run: &docxRun{Text: newDocxText(text)}}}, nil
	}
	result := make([]docxInline, 0, len(runs))
	for _, run := range runs {
		properties := s.runProperties(run)
		if run.Link != "" {
			id, err := addDOCXRelationshipUnique(s.parts, "word/document.xml", docxRelationship{Type: docxOfficeRelPrefix + "hyperlink", Target: run.Link, Mode: "External"})
			if err != nil {
				return nil, err
			}
			properties.RunStyle = "Hyperlink"
			result = append(result, docxInline{Hyperlink: &docxHyperlink{ID: id, Runs: []docxRun{{Properties: properties, Text: newDocxText(run.Text)}}}})
			continue
		}
		result = append(result, docxInline{Run: &docxRun{Properties: properties, Text: newDocxText(run.Text)}})
	}
	return result, nil
}

func (s *docxRenderState) runProperties(run InlineRun) *docxRunProperties {
	properties := &docxRunProperties{}
	if run.Bold {
		properties.Bold = docxToggleOn()
	}
	if run.Italic {
		properties.Italic = docxToggleOn()
	}
	if run.Strike {
		properties.Strike = docxToggleOn()
	}
	if run.Code {
		properties.Fonts = &docxFonts{ASCII: s.theme.MonoFont, HAnsi: s.theme.MonoFont, EastAsia: s.theme.EastAsiaFont}
		properties.Shading = &docxShading{Value: "clear", Fill: "F1F5F9"}
	}
	if run.Color != "" {
		properties.Color = &docxColor{Value: strings.TrimPrefix(run.Color, "#")}
	}
	if run.Underline {
		properties.Underline = &docxUnderline{Value: "single"}
	}
	return properties
}

func (s *docxRenderState) codeParagraphs(block Block) []docxBodyItem {
	lines := strings.Split(block.Text, "\n")
	items := make([]docxBodyItem, 0, len(lines))
	for index, line := range lines {
		properties := &docxParagraphProperties{Style: &docxParagraphStyle{Value: "CodeBlock"}, Spacing: &docxSpacing{Before: 0, After: 0, Line: 240, Rule: "auto"}}
		if index == 0 {
			properties.Spacing.Before = 120
		}
		if index == len(lines)-1 {
			properties.Spacing.After = 120
		}
		items = append(items, docxBodyItem{Paragraph: &docxParagraph{Properties: properties, Inlines: []docxInline{{Run: &docxRun{Text: newDocxText(line)}}}}})
	}
	return items
}

func (s *docxRenderState) listParagraphs(block Block) ([]docxBodyItem, error) {
	groupIndex := len(s.listGroups) - 1
	numID := s.numBase + groupIndex
	items := make([]docxBodyItem, 0, len(block.Items))
	for _, item := range block.Items {
		level := item.Level
		if level == 0 && block.Level > 0 {
			level = block.Level
		}
		properties := &docxParagraphProperties{
			Style:     &docxParagraphStyle{Value: "ListParagraph"},
			Numbering: &docxNumberingProperties{Level: &docxNumberingLevel{Level: level}, ID: &docxNumberingID{Value: numID}},
		}
		inlines, err := s.inlines(item.Text, item.Runs)
		if err != nil {
			return nil, err
		}
		items = append(items, docxBodyItem{Paragraph: &docxParagraph{Properties: properties, Inlines: inlines}})
	}
	return items, nil
}

func (s *docxRenderState) table(block Block) *docxTable {
	widths := tableColumnWidths(block.Widths, len(block.Header), s.availableWidth())
	border := &docxTableBorder{Value: "single", Size: "4", Color: "D0D7DE"}
	table := &docxTable{
		Grid: &docxTableGrid{},
		Properties: &docxTableProperties{
			Style:   &docxParagraphStyle{Value: "TableGrid"},
			Width:   &docxTableWidth{Type: "pct", W: 5000},
			Borders: &docxTableBorders{Top: border, Left: border, Bottom: border, Right: border, InsideH: border, InsideV: border},
			Margins: &docxCellMargins{Top: &docxCellMargin{Type: "dxa", W: 60}, Left: &docxCellMargin{Type: "dxa", W: 108}, Bottom: &docxCellMargin{Type: "dxa", W: 60}, Right: &docxCellMargin{Type: "dxa", W: 108}},
			Look:    &docxTableLook{Value: "04A0", FirstRow: "1", LastRow: "0", FirstColumn: "0", LastColumn: "0", NoHBand: "0", NoVBand: "1"},
		},
	}
	for _, width := range widths {
		table.Grid.Columns = append(table.Grid.Columns, docxGridColumn{W: width})
	}
	headerCells := make([]docxTableCell, len(block.Header))
	for column, text := range block.Header {
		headerCells[column] = docxTableCell{
			Properties: &docxCellProperties{Width: &docxTableWidth{Type: "dxa", W: widths[column]}, Shading: &docxShading{Value: "clear", Fill: s.theme.TableHeader}, VerticalAlign: &docxValue{Value: "center"}},
			Paragraphs: []docxParagraph{{Properties: &docxParagraphProperties{Spacing: &docxSpacing{Before: 0, After: 0}}, Inlines: []docxInline{{Run: &docxRun{Properties: &docxRunProperties{Bold: docxToggleOn()}, Text: newDocxText(text)}}}}},
		}
	}
	table.Rows = append(table.Rows, docxTableRow{Properties: &docxTableRowProperties{Header: docxToggleOn(), CantSplit: docxToggleOn()}, Cells: headerCells})
	for rowIndex, row := range block.Rows {
		cells := make([]docxTableCell, len(row))
		for column, cell := range row {
			properties := &docxCellProperties{Width: &docxTableWidth{Type: "dxa", W: widths[column]}, VerticalAlign: &docxValue{Value: "center"}}
			if rowIndex%2 == 1 && s.theme.TableStripe != "" {
				properties.Shading = &docxShading{Value: "clear", Fill: s.theme.TableStripe}
			}
			paragraphs := make([]docxParagraph, 0)
			for _, line := range strings.Split(cell.Text, "\n") {
				run := &docxRun{Text: newDocxText(line)}
				if cell.Bold {
					run.Properties = &docxRunProperties{Bold: docxToggleOn()}
				}
				paragraphProperties := &docxParagraphProperties{Spacing: &docxSpacing{Before: 0, After: 0}}
				if cell.Align != "" {
					paragraphProperties.Justification = &docxJustification{Value: alignmentValue(cell.Align)}
				}
				paragraphs = append(paragraphs, docxParagraph{Properties: paragraphProperties, Inlines: []docxInline{{Run: run}}})
			}
			cells[column] = docxTableCell{Properties: properties, Paragraphs: paragraphs}
		}
		table.Rows = append(table.Rows, docxTableRow{Properties: &docxTableRowProperties{CantSplit: docxToggleOn()}, Cells: cells})
	}
	s.stats["tables"]++
	return table
}

func tableColumnWidths(weights []float64, columns, available int) []int {
	if columns <= 0 {
		return nil
	}
	if len(weights) != columns {
		weights = make([]float64, columns)
		for index := range weights {
			weights[index] = 1
		}
	}
	fractions := tableWidthFractions(weights)
	result := make([]int, columns)
	used := 0
	for index, fraction := range fractions {
		if index == columns-1 {
			result[index] = available - used
			break
		}
		result[index] = int(math.Round(float64(available) * fraction))
		used += result[index]
	}
	return result
}

func (s *docxRenderState) chartBlock(block Block) ([]docxBodyItem, error) {
	pngData, err := renderChartPNG(block.Chart)
	if err != nil {
		return nil, renderError("渲染图表", err)
	}
	s.warnings = append(s.warnings, Issue{Path: "document.chart", Code: "chart_simplified", Message: "图表采用简洁几何渲染并附数据表；如需复杂图表样式建议同时查看数据表"})
	if !isASCIIChartText(block.Chart.Title) || chartHasNonASCII(block.Chart) {
		s.warnings = append(s.warnings, Issue{Path: "document.chart", Code: "chart_label_fallback", Message: "中文标签见紧邻数据表，PNG 仅含几何与数字刻度"})
	}
	inline, err := s.embedImage(pngData, "png", block.Chart.Title, 0)
	if err != nil {
		return nil, err
	}
	items := []docxBodyItem{{Paragraph: &docxParagraph{Properties: &docxParagraphProperties{Justification: &docxJustification{Value: "center"}}, Inlines: []docxInline{{Drawing: inline}}}}}
	caption := block.Caption
	if caption == "" {
		caption = block.Chart.Title
	}
	if caption != "" {
		items = append(items, docxBodyItem{Paragraph: captionParagraph(caption)})
	}
	header := append([]string{"分类"}, make([]string, len(block.Chart.Series))...)
	for index := range block.Chart.Series {
		header[index+1] = block.Chart.Series[index].Name
	}
	rows := make([][]TableCell, len(block.Chart.Categories))
	for category, name := range block.Chart.Categories {
		row := make([]TableCell, len(block.Chart.Series)+1)
		row[0] = TableCell{Text: name}
		for series := range block.Chart.Series {
			row[series+1] = TableCell{Text: strconv.FormatFloat(block.Chart.Series[series].Values[category], 'f', -1, 64), Align: "right"}
		}
		rows[category] = row
	}
	items = append(items, docxBodyItem{Table: s.table(Block{Header: header, Rows: rows})})
	s.stats["charts"]++
	return items, nil
}

func chartHasNonASCII(spec *ChartSpec) bool {
	for _, category := range spec.Categories {
		if !isASCIIChartText(category) {
			return true
		}
	}
	for _, series := range spec.Series {
		if !isASCIIChartText(series.Name) {
			return true
		}
	}
	return false
}

func (s *docxRenderState) embedImage(data []byte, format, descr string, widthCm float64) (*docxDrawingParagraphContent, error) {
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, renderError("读取图片尺寸", err)
	}
	if format == "" {
		format = imageFormat(data)
	}
	if widthCm <= 0 {
		widthCm = float64(config.Width) * 2.54 / 96
	}
	maximum := s.availableWidthCm()
	if widthCm > maximum {
		widthCm = maximum
	}
	cx := int(math.Round(widthCm * 360000))
	cy := int(math.Round(float64(cx) * float64(config.Height) / float64(config.Width)))
	if cx < 1 || cy < 1 {
		return nil, renderError("图片尺寸无效", nil)
	}
	extension := format
	part := fmt.Sprintf("word/media/image%d.%s", s.nextImage, extension)
	s.nextImage++
	s.parts[part] = append([]byte(nil), data...)
	relationshipID, err := addDOCXRelationship(s.parts, "word/document.xml", docxRelationship{Type: docxOfficeRelPrefix + "image", Target: "media/" + path.Base(part)})
	if err != nil {
		return nil, err
	}
	docID := s.nextDrawing
	s.nextDrawing++
	name := fmt.Sprintf("Picture %d", docID)
	drawing := &docxWordDrawing{Inline: &docxInlineDrawingContainer{
		Extent:     &docxExtent{CX: cx, CY: cy},
		Effect:     &docxEffectExtent{},
		Properties: &docxDrawingProperties{ID: docID, Name: name, Descr: sanitizeXMLText(descr)},
		Frame:      &docxGraphicFrameProperties{Locks: &docxGraphicFrameLocks{NoChangeAspect: "1"}},
		Graphic: &docxGraphic{Data: &docxGraphicData{URI: docxPictureNS, Pic: &docxPicture{
			NonVisual: &docxPictureNonVisual{Properties: &docxDrawingProperties{ID: docID, Name: name, Descr: sanitizeXMLText(descr)}, Picture: &struct{}{}},
			BlipFill:  &docxBlipFill{Blip: &docxBlip{Embed: relationshipID}, Stretch: &docxStretch{Fill: &docxFillRectangle{}}},
			Shape:     &docxPictureShape{Transform: &docxTransform{Offset: &docxOffset{}, Extent: &docxExtent{CX: cx, CY: cy}}, Geometry: &docxPresetGeometry{Preset: "rect"}},
		}}},
	}}
	s.stats["images"]++
	return &docxDrawingParagraphContent{Drawing: drawing}, nil
}

func imageFormat(data []byte) string {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte("\x89PNG\r\n\x1a\n")) {
		return "png"
	}
	if len(data) >= 3 && bytes.Equal(data[:3], []byte("\xff\xd8\xff")) {
		return "jpeg"
	}
	return ""
}

func captionParagraph(text string) *docxParagraph {
	return &docxParagraph{Properties: &docxParagraphProperties{Style: &docxParagraphStyle{Value: "Caption"}}, Inlines: []docxInline{{Run: &docxRun{Text: newDocxText(text)}}}}
}

func alignmentValue(value string) string {
	switch value {
	case "center":
		return "center"
	case "right":
		return "right"
	case "justify":
		return "both"
	default:
		return "left"
	}
}

func tocParagraph() *docxParagraph {
	titleRun := docxRun{Properties: &docxRunProperties{Bold: docxToggleOn(), Size: &docxValue{Value: "32"}}, Text: newDocxText("目录")}
	return &docxParagraph{Properties: &docxParagraphProperties{Spacing: &docxSpacing{After: 160}, Justification: &docxJustification{Value: "left"}}, Inlines: []docxInline{
		{Run: &titleRun},
		{Run: &docxRun{FieldChar: &docxFieldChar{Type: "begin"}}},
		{Run: &docxRun{InstrText: &docxInstrText{Space: "preserve", Text: ` TOC \o "1-3" \h \z \u `}}},
		{Run: &docxRun{FieldChar: &docxFieldChar{Type: "separate"}}},
		{Run: &docxRun{Text: newDocxText("目录将在打开文档时更新")}},
		{Run: &docxRun{FieldChar: &docxFieldChar{Type: "end"}}},
	}}
}

func (s *docxRenderState) buildNumbering() docxNumbering {
	numbering := docxNumbering{}
	if s.template != nil && len(s.listGroups) == 0 {
		return numbering
	}
	for kind := 0; kind < 2; kind++ {
		abstract := docxAbstractNumbering{ID: s.abstractBase + kind, MultiLevel: "multilevel"}
		for level := 0; level < 3; level++ {
			definition := docxNumberingLevelDefinition{Start: 1, Format: "bullet", Text: []string{"•", "◦", "▪"}[level], Justify: "left", Paragraph: &docxParagraphProperties{Indent: &docxIndent{Left: 420 + level*360, Hanging: 360}}}
			if kind == 1 {
				definition.Format = []string{"decimal", "decimal", "lowerLetter"}[level]
				definition.Text = fmt.Sprintf("%%%d.", level+1)
			}
			abstract.Levels = append(abstract.Levels, definition)
		}
		numbering.Abstracts = append(numbering.Abstracts, abstract)
	}
	for index, ordered := range s.listGroups {
		abstractID := s.abstractBase
		if ordered {
			abstractID++
		}
		numbering.Instances = append(numbering.Instances, docxNumberingInstance{ID: s.numBase + index, AbstractID: &docxValue{Value: strconv.Itoa(abstractID)}})
	}
	return numbering
}

func buildDOCXStyles(theme Theme) docxStyles {
	defaultFonts := &docxFonts{ASCII: theme.BodyFont, HAnsi: theme.BodyFont, EastAsia: theme.EastAsiaFont}
	styles := docxStyles{Defaults: &docxDocumentDefaults{
		Run:       &docxRunDefaults{Run: &docxRunProperties{Fonts: defaultFonts, Size: &docxValue{Value: strconv.Itoa(theme.BodySizeHalf)}, SizeCS: &docxValue{Value: strconv.Itoa(theme.BodySizeHalf)}}},
		Paragraph: &docxParagraphDefaults{Paragraph: &docxParagraphProperties{Spacing: &docxSpacing{After: 100, Line: theme.LineSpacing, Rule: "auto"}}},
	}}
	styles.Styles = append(styles.Styles, docxStyle{Type: "paragraph", ID: "Normal", Default: "1", Name: "Normal", QFormat: docxToggleOn()})
	headingSizes := []int{32, 26, 22, 20, 18, 16}
	for level := 1; level <= 6; level++ {
		outline := level - 1
		styles.Styles = append(styles.Styles, docxStyle{
			Type: "paragraph", ID: fmt.Sprintf("Heading%d", level), Name: fmt.Sprintf("heading %d", level), BasedOn: "Normal", Next: "Normal", QFormat: docxToggleOn(),
			Paragraph: &docxParagraphProperties{KeepNext: docxToggleOn(), KeepLines: docxToggleOn(), Spacing: &docxSpacing{Before: 240, After: 120, Line: theme.LineSpacing, Rule: "auto"}, OutlineLevel: &outline},
			Run:       &docxRunProperties{Fonts: &docxFonts{ASCII: theme.HeadingFont, HAnsi: theme.HeadingFont, EastAsia: theme.EastAsiaFont}, Bold: docxToggleOn(), Color: &docxColor{Value: theme.HeadingColor}, Size: &docxValue{Value: strconv.Itoa(headingSizes[level-1])}},
		})
	}
	styles.Styles = append(styles.Styles,
		docxStyle{Type: "character", ID: "DefaultParagraphFont", Name: "Default Paragraph Font", Default: "1"},
		docxStyle{Type: "paragraph", ID: "Subtitle", Name: "Subtitle", BasedOn: "Normal", Next: "Normal", QFormat: docxToggleOn(), Run: &docxRunProperties{Color: &docxColor{Value: "475569"}, Size: &docxValue{Value: "28"}}},
		docxStyle{Type: "paragraph", ID: "Quote", Name: "Quote", BasedOn: "Normal", Next: "Normal", QFormat: docxToggleOn(), Paragraph: &docxParagraphProperties{Borders: &docxParagraphBorders{Left: &docxParagraphBorder{Value: "single", Size: "18", Space: "8", Color: "3B82F6"}}, Shading: &docxShading{Value: "clear", Fill: "EFF6FF"}, Indent: &docxIndent{Left: 240}, Spacing: &docxSpacing{Before: 120, After: 120}}, Run: &docxRunProperties{Italic: docxToggleOn(), Color: &docxColor{Value: "374151"}}},
		docxStyle{Type: "paragraph", ID: "Callout", Name: "Callout", BasedOn: "Normal", Next: "Normal", QFormat: docxToggleOn(), Paragraph: &docxParagraphProperties{Borders: &docxParagraphBorders{Left: &docxParagraphBorder{Value: "single", Size: "18", Space: "8", Color: "3B82F6"}}, Shading: &docxShading{Value: "clear", Fill: "EFF6FF"}, Indent: &docxIndent{Left: 240}, Spacing: &docxSpacing{Before: 120, After: 120}}},
		docxStyle{Type: "paragraph", ID: "Caption", Name: "Caption", BasedOn: "Normal", Next: "Normal", QFormat: docxToggleOn(), Paragraph: &docxParagraphProperties{Justification: &docxJustification{Value: "center"}, Spacing: &docxSpacing{Before: 60, After: 120}}, Run: &docxRunProperties{Color: &docxColor{Value: "6B7280"}, Size: &docxValue{Value: "18"}}},
		docxStyle{Type: "paragraph", ID: "CodeBlock", Name: "Code Block", BasedOn: "Normal", Next: "Normal", QFormat: docxToggleOn(), Paragraph: &docxParagraphProperties{Shading: &docxShading{Value: "clear", Fill: "F6F8FA"}, Spacing: &docxSpacing{Before: 0, After: 0, Line: 240, Rule: "auto"}, Indent: &docxIndent{Left: 240, Right: 240}}, Run: &docxRunProperties{Fonts: &docxFonts{ASCII: theme.MonoFont, HAnsi: theme.MonoFont, EastAsia: theme.EastAsiaFont}, Size: &docxValue{Value: "19"}}},
		docxStyle{Type: "paragraph", ID: "ListParagraph", Name: "List Paragraph", BasedOn: "Normal", QFormat: docxToggleOn(), Paragraph: &docxParagraphProperties{ContextSpacing: docxToggleOn()}},
		docxStyle{Type: "character", ID: "Hyperlink", Name: "Hyperlink", BasedOn: "DefaultParagraphFont", Run: &docxRunProperties{Color: &docxColor{Value: "0563C1"}, Underline: &docxUnderline{Value: "single"}}},
		docxStyle{Type: "table", ID: "TableGrid", Name: "Table Grid", Default: "1", Table: &docxTableProperties{Borders: &docxTableBorders{Top: &docxTableBorder{Value: "single", Size: "4", Color: "D0D7DE"}, Left: &docxTableBorder{Value: "single", Size: "4", Color: "D0D7DE"}, Bottom: &docxTableBorder{Value: "single", Size: "4", Color: "D0D7DE"}, Right: &docxTableBorder{Value: "single", Size: "4", Color: "D0D7DE"}, InsideH: &docxTableBorder{Value: "single", Size: "4", Color: "D0D7DE"}, InsideV: &docxTableBorder{Value: "single", Size: "4", Color: "D0D7DE"}}}},
	)
	return styles
}

func (s *docxRenderState) collectRenderStats(items []docxBodyItem) {
	s.stats["lists"] = len(s.listGroups)
	for _, item := range items {
		if item.Paragraph != nil {
			s.stats["paragraphs"]++
			continue
		}
		if item.Table == nil {
			continue
		}
		for _, row := range item.Table.Rows {
			for _, cell := range row.Cells {
				s.stats["paragraphs"] += len(cell.Paragraphs)
			}
		}
	}
}

func documentHasTOC(document *DocumentIR) bool {
	if document.Page.TOC {
		return true
	}
	for _, block := range document.Blocks {
		if block.Type == "toc" {
			return true
		}
	}
	return false
}

func (s *docxRenderState) finishTemplate(state *docxRenderState, items []docxBodyItem, headerID, headerPart, footerID, footerPart string) error {
	values := map[string]string{
		"title": s.request.Title, "author": s.document.Meta.Author, "date": s.document.Meta.Date, "subject": s.document.Meta.Subject,
	}
	if values["title"] == "" {
		values["title"] = s.document.Meta.Title
	}
	replaceTemplateScalars(state.template.Body, values)
	for name, data := range state.parts {
		if isTemplateHeaderFooter(name) {
			root, err := parseXMLNode(data)
			if err != nil {
				return err
			}
			replaceTemplateScalars(root, values)
			encoded, err := encodeXMLNode(root)
			if err != nil {
				return err
			}
			state.parts[name] = encoded
		}
	}
	if err := replaceTemplateBody(state.template, items); err != nil {
		return err
	}
	if state.template.Section == nil {
		state.template.Section = nodeFromSection(state.builtinSection(headerID, footerID))
		state.template.Body.Children = append(state.template.Body.Children, state.template.Section)
	} else {
		if headerID != "" {
			state.template.Section.Children = append([]*xmlNode{{Name: xml.Name{Local: "w:headerReference"}, Attrs: []xml.Attr{{Name: xml.Name{Local: "w:type"}, Value: "default"}, {Name: xml.Name{Local: "r:id"}, Value: headerID}}}}, state.template.Section.Children...)
		}
		if footerID != "" {
			index := 0
			for index < len(state.template.Section.Children) && state.template.Section.Children[index].is("headerReference") {
				index++
			}
			children := append([]*xmlNode(nil), state.template.Section.Children[:index]...)
			children = append(children, &xmlNode{Name: xml.Name{Local: "w:footerReference"}, Attrs: []xml.Attr{{Name: xml.Name{Local: "w:type"}, Value: "default"}, {Name: xml.Name{Local: "r:id"}, Value: footerID}}})
			state.template.Section.Children = append(children, state.template.Section.Children[index:]...)
		}
	}
	encoded, err := encodeXMLNode(state.template.Document)
	if err != nil {
		return err
	}
	state.parts["word/document.xml"] = encoded
	return nil
}

func nodeFromSection(section *docxSectionProperties) *xmlNode {
	data, _ := marshalOOXML(section)
	node, _ := parseXMLNode(data)
	return node
}

func (s *docxRenderState) applyTemplateGeometry() {
	section := s.template.Section
	if size := section.direct("pgSz"); size != nil {
		s.pageWidth = rawXMLInt(size, "w:w", 11906)
		s.pageHeight = rawXMLInt(size, "w:h", 16838)
	}
	if margins := section.direct("pgMar"); margins != nil {
		s.marginTop = rawXMLInt(margins, "w:top", cmToTwips(s.page.MarginsCm.Top))
		s.marginBottom = rawXMLInt(margins, "w:bottom", cmToTwips(s.page.MarginsCm.Bottom))
		s.marginLeft = rawXMLInt(margins, "w:left", cmToTwips(s.page.MarginsCm.Left))
		s.marginRight = rawXMLInt(margins, "w:right", cmToTwips(s.page.MarginsCm.Right))
	}
}

func rawXMLInt(node *xmlNode, name string, fallback int) int {
	for _, attr := range node.Attrs {
		if attr.Name.Local == name {
			value, err := strconv.Atoi(attr.Value)
			if err == nil {
				return value
			}
		}
	}
	return fallback
}

func (s *docxRenderState) mergeTemplatePage() error {
	page := s.document.Page
	explicit := page.Size != "" || page.Orientation != "" || page.MarginsCm.Top != 0 || page.MarginsCm.Bottom != 0 || page.MarginsCm.Left != 0 || page.MarginsCm.Right != 0
	if !explicit {
		return nil
	}
	section := s.template.Section
	if s.template.HasSectionRefs {
		if page.Size != "" || page.Orientation != "" || page.MarginsCm != (MarginsCm{}) {
			s.warnings = append(s.warnings, Issue{Path: "document.page", Code: "template_page_override", Message: "页面尺寸/边距沿用模板设置"})
		}
		return nil
	}
	width, height := s.pageWidth, s.pageHeight
	currentOrientation := "portrait"
	if size := section.direct("pgSz"); size != nil && rawXMLAttribute(size, "w:orient") == "landscape" {
		currentOrientation = "landscape"
	}
	orientation := currentOrientation
	if page.Orientation != "" {
		orientation = page.Orientation
	} else if page.Size != "" {
		orientation = "portrait"
	}
	if page.Size != "" {
		width, height = 11906, 16838
		if page.Size == "Letter" {
			width, height = 12240, 15840
		}
	}
	if orientation == "landscape" {
		width, height = height, width
	}
	s.pageWidth, s.pageHeight = width, height
	if page.Size != "" || page.Orientation != "" {
		size := section.direct("pgSz")
		if size == nil {
			size = &xmlNode{Name: xml.Name{Local: "w:pgSz"}}
			insertXMLChildrenBefore(section, "pgMar", size)
		}
		setRawXMLAttribute(size, "w:w", strconv.Itoa(s.pageWidth))
		setRawXMLAttribute(size, "w:h", strconv.Itoa(s.pageHeight))
		setRawXMLAttribute(size, "w:orient", orientation)
	}
	margins := section.direct("pgMar")
	if margins == nil {
		margins = &xmlNode{Name: xml.Name{Local: "w:pgMar"}}
		insertXMLChildrenBefore(section, "cols", margins)
	}
	if page.MarginsCm.Top != 0 {
		s.marginTop = cmToTwips(page.MarginsCm.Top)
		setRawXMLAttribute(margins, "w:top", strconv.Itoa(s.marginTop))
	}
	if page.MarginsCm.Right != 0 {
		s.marginRight = cmToTwips(page.MarginsCm.Right)
		setRawXMLAttribute(margins, "w:right", strconv.Itoa(s.marginRight))
	}
	if page.MarginsCm.Bottom != 0 {
		s.marginBottom = cmToTwips(page.MarginsCm.Bottom)
		setRawXMLAttribute(margins, "w:bottom", strconv.Itoa(s.marginBottom))
	}
	if page.MarginsCm.Left != 0 {
		s.marginLeft = cmToTwips(page.MarginsCm.Left)
		setRawXMLAttribute(margins, "w:left", strconv.Itoa(s.marginLeft))
	}
	return nil
}

func rawXMLAttribute(node *xmlNode, name string) string {
	for _, attr := range node.Attrs {
		if attr.Name.Local == name {
			return attr.Value
		}
	}
	return ""
}

func setRawXMLAttribute(node *xmlNode, name, value string) {
	for index := range node.Attrs {
		if node.Attrs[index].Name.Local == name {
			node.Attrs[index].Value = value
			return
		}
	}
	node.Attrs = append(node.Attrs, xml.Attr{Name: xml.Name{Local: name}, Value: value})
}
