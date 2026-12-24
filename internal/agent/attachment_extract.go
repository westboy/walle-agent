package agent

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Office 文档（docx/xlsx/pptx）本质是 ZIP+XML，可在不引入外部依赖的前提下抽取正文。
// 用户上传文件一律视为不可信输入：只按固定部件名从内存 zip.Reader 读取，从不落盘解压，
// 对条目数、单部件解压量、累计解压量做硬上限；同时输出文本在解析过程中按流式字节预算截断，
// 防止共享字符串/共享内容流被大量引用时发生解压后文本放大。
const (
	maxExtractZipEntries   = 200
	maxExtractPartBytes    = 8 << 20
	maxExtractTotalBytes   = 32 << 20
	maxExtractSheetColumns = 100
	maxSharedStrings       = 200000
	maxParagraphDepth      = 64
	attachmentTruncateNote = "\n…（正文已截断，完整内容请打开原文件）"
	extractBodyBudget      = maxTextBytes - len(attachmentTruncateNote)
)

var errExtractLimit = errors.New("文档内部结构超出安全读取上限")

type extractBudget struct {
	remaining int64
}

func (b *extractBudget) readPart(zr *zip.Reader, name string) ([]byte, error) {
	want := strings.TrimPrefix(name, "/")
	for _, f := range zr.File {
		candidate := strings.TrimPrefix(strings.ReplaceAll(f.Name, `\`, "/"), "/")
		if candidate != want {
			continue
		}
		if f.UncompressedSize64 > maxExtractPartBytes || f.UncompressedSize64 > uint64(b.remaining) {
			return nil, errExtractLimit
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		limit := int64(maxExtractPartBytes)
		if b.remaining < limit {
			limit = b.remaining
		}
		data, err := io.ReadAll(io.LimitReader(rc, limit+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > limit {
			return nil, errExtractLimit
		}
		b.remaining -= int64(len(data))
		return data, nil
	}
	return nil, errors.New("文档缺少必要部件")
}

// extractWriter 边解析边按字节预算写入；预算满时置 truncated 并停止接收新内容，
// 后续解析循环检测到 truncated 立即退出，不再构造额外切片或字符串副本。
type extractWriter struct {
	buf       strings.Builder
	max       int
	truncated bool
}

func (w *extractWriter) remaining() int {
	rem := w.max - w.buf.Len()
	if rem < 0 {
		return 0
	}
	return rem
}

func (w *extractWriter) writeString(s string) {
	if w.truncated || s == "" {
		return
	}
	rem := w.remaining()
	if rem <= 0 {
		w.truncated = true
		return
	}
	if len(s) <= rem {
		w.buf.WriteString(s)
		return
	}
	cut := rem
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if cut > 0 {
		w.buf.WriteString(s[:cut])
	}
	w.truncated = true
}

func (w *extractWriter) writeByte(b byte) {
	if w.truncated {
		return
	}
	if w.remaining() <= 0 {
		w.truncated = true
		return
	}
	w.buf.WriteByte(b)
}

func (w *extractWriter) String() string { return w.buf.String() }

// extractDocumentText 尝试抽取 Office 文档纯文本；失败或正文为空返回 ok=false，由调用方决定回退策略。
func extractDocumentText(ext string, data []byte) (string, bool) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(zr.File) > maxExtractZipEntries {
		return "", false
	}
	budget := &extractBudget{remaining: maxExtractTotalBytes}
	w := &extractWriter{max: extractBodyBudget}
	switch strings.ToLower(ext) {
	case ".docx":
		err = extractDocxText(zr, budget, w)
	case ".xlsx":
		err = extractXlsxText(zr, budget, w)
	case ".pptx":
		err = extractPptxText(zr, budget, w)
	default:
		return "", false
	}
	if err != nil {
		return "", false
	}
	text := sanitizeExtractedText(w.String())
	if text == "" {
		return "", false
	}
	if w.truncated {
		text = truncateAttachmentText(text + attachmentTruncateNote)
	}
	return text, true
}

func sanitizeExtractedText(text string) string {
	text = strings.ReplaceAll(text, "\x00", "")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	for strings.Contains(text, "\n\n\n") {
		text = strings.ReplaceAll(text, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(text)
}

func truncateAttachmentText(text string) string {
	if len(text) <= maxTextBytes {
		return text
	}
	cut := maxTextBytes - len(attachmentTruncateNote)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + attachmentTruncateNote
}

// writeBoundedString 向段落缓冲写文本，同时受输出预算余量约束，避免单段落缓冲无限增长。
func writeBoundedString(b *strings.Builder, s string, limit int) {
	if limit <= 0 {
		return
	}
	if b.Len()+len(s) <= limit {
		b.WriteString(s)
		return
	}
	rem := limit - b.Len()
	cut := rem
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if cut > 0 {
		b.WriteString(s[:cut])
	}
}

// collectParagraphText 按段落标签流式聚合文本并写入 w。
// - 嵌套段落（如 docx 文本框 txbxContent 内的 w:p）压栈处理，内外层文字不会粘连；
// - pptx 的 mc:AlternateContent 只取 mc:Choice 分支，跳过 mc:Fallback 防止文本重复。
func collectParagraphText(data []byte, paraLocal, textLocal string, w *extractWriter) error {
	dec := xml.NewDecoder(bytes.NewReader(data))
	stack := []*strings.Builder{new(strings.Builder)}
	drain := func(b *strings.Builder) {
		line := strings.TrimSpace(b.String())
		b.Reset()
		if line != "" {
			if w.buf.Len() > 0 {
				w.writeByte('\n')
			}
			w.writeString(line)
		}
	}
	flushTop := func() {
		b := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		drain(b)
	}

	inTextDepth := 0
	altContentDepth := 0
	fallbackSkip := 0
	remainingLimit := func() int { return w.remaining() }

	for !w.truncated {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if fallbackSkip > 0 {
			switch tok.(type) {
			case xml.StartElement:
				fallbackSkip++
			case xml.EndElement:
				fallbackSkip--
			}
			continue
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "AlternateContent" {
				altContentDepth++
			} else if t.Name.Local == "Fallback" && altContentDepth > 0 {
				fallbackSkip = 1
				continue
			}
			if t.Name.Local == paraLocal {
				// 嵌套段落（如文本框内的 w:p）开始前先把外层已积累文字落成一行，避免跨段粘连。
				drain(stack[len(stack)-1])
				if len(stack) < maxParagraphDepth {
					stack = append(stack, new(strings.Builder))
				}
			} else if t.Name.Local == textLocal {
				inTextDepth++
			}
			cur := stack[len(stack)-1]
			switch t.Name.Local {
			case "tab":
				writeBoundedString(cur, "\t", remainingLimit())
			case "br":
				writeBoundedString(cur, "\n", remainingLimit())
			}
		case xml.CharData:
			if inTextDepth > 0 {
				writeBoundedString(stack[len(stack)-1], string(t), remainingLimit())
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "AlternateContent":
				if altContentDepth > 0 {
					altContentDepth--
				}
			case textLocal:
				if inTextDepth > 0 {
					inTextDepth--
				}
			case paraLocal:
				if len(stack) > 1 {
					flushTop()
				}
			}
		}
	}
	// EOF 或未配对标签收尾：先冲内层栈，再冲根缓冲。
	for len(stack) > 0 {
		flushTop()
	}
	return nil
}

func extractDocxText(zr *zip.Reader, budget *extractBudget, w *extractWriter) error {
	data, err := budget.readPart(zr, "word/document.xml")
	if err != nil {
		return err
	}
	return collectParagraphText(data, "p", "t", w)
}

type xlsxSheetRef struct {
	name  string
	relID string
}

func extractXlsxText(zr *zip.Reader, budget *extractBudget, w *extractWriter) error {
	shared, err := readXlsxSharedStrings(zr, budget)
	if err != nil {
		return err
	}
	targets := map[string]string{}
	if relData, err := budget.readPart(zr, "xl/_rels/workbook.xml.rels"); err == nil {
		if parsed, err := parseRelsTargets(relData); err == nil {
			targets = parsed
		}
	}
	var sheets []xlsxSheetRef
	if wbData, err := budget.readPart(zr, "xl/workbook.xml"); err == nil {
		sheets, err = parseWorkbookSheets(wbData)
		if err != nil {
			return err
		}
	}
	var paths []string
	for _, s := range sheets {
		paths = append(paths, targets[s.relID])
	}
	if len(paths) == 0 || allStringsEmpty(paths) {
		type namedPart struct {
			n    int
			name string
		}
		var parts []namedPart
		for _, f := range zr.File {
			name := strings.TrimPrefix(strings.ReplaceAll(f.Name, `\`, "/"), "/")
			if n, ok := numericPartSuffix(name, "xl/worksheets/sheet", ".xml"); ok {
				parts = append(parts, namedPart{n: n, name: name})
			}
		}
		sort.Slice(parts, func(i, j int) bool { return parts[i].n < parts[j].n })
		paths = nil
		for _, part := range parts {
			paths = append(paths, part.name)
		}
	}

	for i, sheetPath := range paths {
		if sheetPath == "" || w.truncated {
			if w.truncated {
				break
			}
			continue
		}
		data, err := budget.readPart(zr, sheetPath)
		if err != nil {
			return err
		}
		sub := &extractWriter{max: w.remaining()}
		if err := readXlsxSheetRows(data, shared, sub); err != nil {
			return err
		}
		body := strings.TrimSpace(sub.String())
		if body == "" {
			continue
		}
		label := strconv.Itoa(i + 1)
		if i < len(sheets) && strings.TrimSpace(sheets[i].name) != "" {
			label = strings.TrimSpace(sheets[i].name)
		}
		if w.buf.Len() > 0 {
			w.writeString("\n\n")
		}
		w.writeString("【Sheet: " + label + "】\n")
		w.writeString(body)
		if sub.truncated {
			w.truncated = true
		}
	}
	return nil
}

func allStringsEmpty(items []string) bool {
	for _, item := range items {
		if item != "" {
			return false
		}
	}
	return true
}

func numericPartSuffix(name, prefix, suffix string) (int, bool) {
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
		return 0, false
	}
	numStr := strings.TrimSuffix(strings.TrimPrefix(name, prefix), suffix)
	if numStr == "" {
		return 0, false
	}
	for _, r := range numStr {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(numStr)
	return n, err == nil && n > 0
}

func readXlsxSharedStrings(zr *zip.Reader, budget *extractBudget) ([]string, error) {
	data, err := budget.readPart(zr, "xl/sharedStrings.xml")
	if err != nil {
		// 没有共享字符串表是合法 xlsx（如全部使用 inlineStr）。
		return nil, nil
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	var shared []string
	var current strings.Builder
	inSI, tDepth, rPhDepth := false, 0, 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inSI = true
				tDepth, rPhDepth = 0, 0
				current.Reset()
			case "rPh":
				if inSI {
					rPhDepth++
				}
			case "t":
				if inSI && rPhDepth == 0 {
					tDepth++
				}
			}
		case xml.CharData:
			if tDepth > 0 {
				current.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "rPh":
				if rPhDepth > 0 {
					rPhDepth--
				}
			case "t":
				if tDepth > 0 {
					tDepth--
				}
			case "si":
				if len(shared) >= maxSharedStrings {
					return nil, errExtractLimit
				}
				shared = append(shared, current.String())
				inSI = false
			}
		}
	}
	return shared, nil
}

func parseRelsTargets(data []byte) (map[string]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	out := map[string]string{}
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "Relationship" {
			continue
		}
		id, target := "", ""
		for _, attr := range start.Attr {
			if attr.Name.Local == "Id" {
				id = attr.Value
			} else if attr.Name.Local == "Target" {
				target = attr.Value
			}
		}
		if id == "" || target == "" {
			continue
		}
		target = strings.TrimPrefix(strings.ReplaceAll(target, `\`, "/"), "/")
		if strings.HasPrefix(target, "xl/") {
			target = path.Clean(target)
		} else {
			target = path.Clean("xl/" + target)
		}
		if strings.HasPrefix(target, "../") {
			continue
		}
		out[id] = target
	}
	return out, nil
}

func parseWorkbookSheets(data []byte) ([]xlsxSheetRef, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var sheets []xlsxSheetRef
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "sheet" {
			continue
		}
		var sheet xlsxSheetRef
		for _, attr := range start.Attr {
			if attr.Name.Local == "name" {
				sheet.name = attr.Value
			} else if attr.Name.Local == "id" {
				sheet.relID = attr.Value
			}
		}
		sheets = append(sheets, sheet)
	}
	return sheets, nil
}

func xlsxCellColumnIndex(ref string) int {
	col := 0
letterLoop:
	for _, r := range ref {
		switch {
		case r >= 'A' && r <= 'Z':
			col = col*26 + int(r-'A'+1)
		case r >= 'a' && r <= 'z':
			col = col*26 + int(r-'a'+1)
		default:
			// 单元格引用形如 C12，遇到行号数字即结束列字母解析。
			break letterLoop
		}
		if col > maxExtractSheetColumns {
			return -1
		}
	}
	if col == 0 {
		return -1
	}
	return col - 1
}

func readXlsxSheetRows(data []byte, shared []string, w *extractWriter) error {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var cells []string
	var cellBuf strings.Builder
	cellType, cellCol := "", -1
	inCell, inIs, vDepth, tDepth, rPhDepth := false, false, 0, 0, 0

	for !w.truncated {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				cells = cells[:0]
			case "c":
				inCell, inIs = true, false
				vDepth, tDepth, rPhDepth = 0, 0, 0
				cellBuf.Reset()
				cellType, cellCol = "", -1
				for _, attr := range t.Attr {
					switch attr.Name.Local {
					case "t":
						cellType = attr.Value
					case "r":
						cellCol = xlsxCellColumnIndex(attr.Value)
					}
				}
			case "is":
				if inCell {
					inIs = true
				}
			case "rPh":
				if inCell {
					rPhDepth++
				}
			case "v":
				if inCell && cellType != "inlineStr" {
					vDepth++
				}
			case "t":
				if inCell && cellType == "inlineStr" && inIs && rPhDepth == 0 {
					tDepth++
				}
			}
		case xml.CharData:
			if inCell && (vDepth > 0 || tDepth > 0) {
				writeBoundedString(&cellBuf, string(t), w.remaining())
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				if vDepth > 0 {
					vDepth--
				}
			case "t":
				if tDepth > 0 {
					tDepth--
				}
			case "is":
				inIs = false
			case "rPh":
				if rPhDepth > 0 {
					rPhDepth--
				}
			case "c":
				if inCell {
					val := resolveXlsxCell(cellType, cellBuf.String(), shared)
					if cellCol >= 0 && cellCol < maxExtractSheetColumns {
						cells = padSheetCells(cells, cellCol)
					}
					if len(cells) < maxExtractSheetColumns {
						cells = append(cells, val)
					}
				}
				inCell, inIs = false, false
			case "row":
				writeXlsxRow(cells, w)
				cells = nil
			}
		}
	}
	return nil
}

func writeXlsxRow(cells []string, w *extractWriter) {
	// 去掉尾部空单元格。
	end := len(cells)
	for end > 0 && strings.TrimSpace(cells[end-1]) == "" {
		end--
	}
	if end == 0 {
		return
	}
	for i := 0; i < end; i++ {
		if i > 0 {
			w.writeByte('\t')
		}
		w.writeString(cells[i])
	}
	w.writeByte('\n')
}

func padSheetCells(cells []string, colIndex int) []string {
	if colIndex < 0 || colIndex >= maxExtractSheetColumns || colIndex <= len(cells) {
		return cells
	}
	return append(cells, make([]string, colIndex-len(cells))...)
}

func resolveXlsxCell(cellType, value string, shared []string) string {
	if cellType == "s" {
		idx, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || idx < 0 || idx >= len(shared) {
			return ""
		}
		return strings.TrimSpace(shared[idx])
	}
	return strings.TrimSpace(value)
}

func extractPptxText(zr *zip.Reader, budget *extractBudget, w *extractWriter) error {
	type slidePart struct {
		n    int
		name string
	}
	var slides []slidePart
	for _, f := range zr.File {
		name := strings.TrimPrefix(strings.ReplaceAll(f.Name, `\`, "/"), "/")
		if n, ok := numericPartSuffix(name, "ppt/slides/slide", ".xml"); ok {
			slides = append(slides, slidePart{n: n, name: name})
		}
	}
	sort.Slice(slides, func(i, j int) bool { return slides[i].n < slides[j].n })
	for _, slide := range slides {
		if w.truncated {
			break
		}
		data, err := budget.readPart(zr, slide.name)
		if err != nil {
			return err
		}
		sub := &extractWriter{max: w.remaining()}
		if err := collectParagraphText(data, "p", "t", sub); err != nil {
			return err
		}
		body := strings.TrimSpace(sub.String())
		if body == "" {
			continue
		}
		if w.buf.Len() > 0 {
			w.writeString("\n\n")
		}
		w.writeString("【第 " + strconv.Itoa(slide.n) + " 页】\n")
		w.writeString(body)
		if sub.truncated {
			w.truncated = true
		}
	}
	return nil
}
