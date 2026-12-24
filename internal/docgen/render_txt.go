package docgen

import (
	"context"
	"fmt"
	"strings"
	"unicode"
)

func renderTXT(ctx context.Context, req RenderRequest, document *DocumentIR) (*Output, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if document == nil {
		return nil, renderError("nil document", nil)
	}
	headings := textDocumentHeadings(document)
	var builder strings.Builder
	writeTOC := func() {
		builder.WriteString(textTXTTOC(headings))
	}
	if document.Page.TOC {
		writeTOC()
	}
	for _, block := range document.Blocks {
		if err := checkContext(ctx); err != nil {
			return nil, err
		}
		if builder.Len() > 0 {
			builder.WriteString("\n\n")
		}
		switch block.Type {
		case "heading":
			builder.WriteString(textMarkdownSingleLine(textBlockText(block)))
		case "paragraph":
			builder.WriteString(textInlineTXT(block.Runs, block.Text))
		case "quote":
			builder.WriteString(textInlineTXT(block.Runs, block.Text))
		case "list":
			writeTXTList(&builder, block)
		case "table":
			if err := writeTXTTable(ctx, &builder, block); err != nil {
				return nil, err
			}
		case "image":
			caption := strings.TrimSpace(block.Caption)
			if caption == "" {
				caption = normalizeAssetPath(block.Path)
			}
			builder.WriteString("[图片：")
			builder.WriteString(textSanitize(caption))
			builder.WriteByte(']')
		case "code":
			builder.WriteString(textSanitize(block.Text))
		case "toc":
			writeTOC()
		case "page_break":
			// TXT 没有分页语义，用块间空行分隔即可。
		case "chart":
			if block.Chart == nil {
				return nil, renderError("chart block has no data", nil)
			}
			caption := strings.TrimSpace(block.Caption)
			if caption == "" {
				caption = strings.TrimSpace(block.Chart.Title)
			}
			if caption == "" {
				caption = "图表"
			}
			builder.WriteString("[图表：")
			builder.WriteString(textSanitize(caption))
			builder.WriteString("]\n\n")
			if err := writeTXTTable(ctx, &builder, textChartTable(block.Chart)); err != nil {
				return nil, err
			}
		}
	}
	content := strings.Trim(builder.String(), "\n")
	if content == "" {
		content = "\n"
	} else {
		content += "\n"
	}
	return textOutput(ctx, FormatTXT, document, content)
}

func textTXTTOC(headings []textHeading) string {
	var builder strings.Builder
	builder.WriteString("目录\n\n")
	for _, heading := range headings {
		if heading.Level > 3 {
			continue
		}
		builder.WriteString(strings.Repeat("  ", heading.Level-1))
		builder.WriteString("• ")
		builder.WriteString(textMarkdownSingleLine(heading.Text))
		builder.WriteByte('\n')
	}
	return strings.TrimSuffix(builder.String(), "\n")
}

func writeTXTList(builder *strings.Builder, block Block) {
	counters := make(map[int]int)
	for _, item := range block.Items {
		level := item.Level
		if level == 0 {
			level = block.Level
		}
		builder.WriteString(strings.Repeat("  ", level))
		if block.Ordered {
			counters[level]++
			for deeper := range counters {
				if deeper > level {
					delete(counters, deeper)
				}
			}
			fmt.Fprintf(builder, "(%d) ", counters[level])
		} else {
			builder.WriteString("• ")
		}
		builder.WriteString(textMarkdownSingleLine(textInlineTXT(item.Runs, item.Text)))
		builder.WriteByte('\n')
	}
}

func writeTXTTable(ctx Context, builder *strings.Builder, block Block) error {
	if block.Caption != "" {
		builder.WriteString(textSanitize(block.Caption))
		builder.WriteString("\n\n")
	}
	widths := make([]int, len(block.Header))
	for index, header := range block.Header {
		widths[index] = textDisplayWidth(textMarkdownSingleLine(header))
	}
	for rowIndex, row := range block.Rows {
		if err := checkContext(ctx); err != nil {
			return err
		}
		for index := range block.Header {
			value := ""
			if index < len(row) {
				value = row[index].Text
			}
			if width := textDisplayWidth(textMarkdownSingleLine(value)); width > widths[index] {
				widths[index] = width
			}
		}
		_ = rowIndex
	}
	writeTXTTableRow(builder, block.Header, nil, widths, false)
	separators := make([]string, len(widths))
	for index, width := range widths {
		if width < 3 {
			width = 3
		}
		separators[index] = strings.Repeat("-", width)
	}
	builder.WriteString(strings.Join(separators, "-+-"))
	builder.WriteByte('\n')
	for _, row := range block.Rows {
		if err := checkContext(ctx); err != nil {
			return err
		}
		writeTXTTableRow(builder, block.Header, row, widths, true)
	}
	return nil
}

func writeTXTTableRow(builder *strings.Builder, header []string, row []TableCell, widths []int, data bool) {
	cells := make([]string, len(header))
	for index := range header {
		value := header[index]
		align := "left"
		if data && index < len(row) {
			value = row[index].Text
			align = row[index].Align
		}
		value = textMarkdownSingleLine(value)
		padding := widths[index] - textDisplayWidth(value)
		if padding < 0 {
			padding = 0
		}
		switch align {
		case "right":
			cells[index] = strings.Repeat(" ", padding) + value
		case "center":
			cells[index] = strings.Repeat(" ", padding/2) + value + strings.Repeat(" ", padding-padding/2)
		default:
			cells[index] = value + strings.Repeat(" ", padding)
		}
	}
	builder.WriteString(strings.TrimRight(strings.Join(cells, " | "), " "))
	builder.WriteByte('\n')
}

func textDisplayWidth(value string) int {
	width := 0
	for _, r := range value {
		switch {
		case unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r):
		case r >= 0x1100 && (r <= 0x115f || r == 0x2329 || r == 0x232a ||
			(r >= 0x2e80 && r <= 0xa4cf && r != 0x303f) ||
			(r >= 0xac00 && r <= 0xd7a3) || (r >= 0xf900 && r <= 0xfaff) ||
			(r >= 0xfe10 && r <= 0xfe19) || (r >= 0xfe30 && r <= 0xfe6f) ||
			(r >= 0xff00 && r <= 0xff60) || (r >= 0xffe0 && r <= 0xffe6) ||
			(r >= 0x1f300 && r <= 0x1faff) || (r >= 0x20000 && r <= 0x3fffd)):
			width += 2
		default:
			width++
		}
	}
	return width
}
