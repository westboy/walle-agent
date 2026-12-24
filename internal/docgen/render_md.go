package docgen

import (
	"context"
	"fmt"
	"strings"
)

func renderMarkdown(ctx context.Context, req RenderRequest, document *DocumentIR) (*Output, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if document == nil {
		return nil, renderError("nil document", nil)
	}
	headings := textDocumentHeadings(document)
	var builder strings.Builder
	writeTOC := func() {
		builder.WriteString(textMarkdownTOC(headings))
	}
	if document.Page.TOC {
		writeTOC()
	}
	for index, block := range document.Blocks {
		if err := checkContext(ctx); err != nil {
			return nil, err
		}
		if builder.Len() > 0 {
			builder.WriteByte('\n')
		}
		switch block.Type {
		case "heading":
			text := textMarkdownSingleLine(textBlockText(block))
			builder.WriteString(strings.Repeat("#", block.Level))
			builder.WriteByte(' ')
			builder.WriteString(textEscapeMarkdown(text))
		case "paragraph":
			builder.WriteString(textInlineMarkdown(block.Runs, block.Text))
		case "quote":
			text := textInlineMarkdown(block.Runs, block.Text)
			text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
			lines := strings.Split(text, "\n")
			for lineIndex, line := range lines {
				if lineIndex > 0 {
					builder.WriteByte('\n')
				}
				builder.WriteString("> ")
				builder.WriteString(line)
			}
		case "list":
			writeMarkdownList(&builder, document, index, block)
		case "table":
			if err := writeMarkdownTable(ctx, &builder, block); err != nil {
				return nil, err
			}
		case "image":
			caption := textMarkdownSingleLine(block.Caption)
			destination := normalizeAssetPath(block.Path)
			if colon := strings.IndexByte(destination, ':'); colon > 0 && !strings.ContainsRune(destination[:colon], '/') {
				destination = "./" + destination
			}
			builder.WriteString("![")
			builder.WriteString(textEscapeMarkdown(caption))
			builder.WriteString("](<")
			builder.WriteString(textEscapeMarkdownImagePath(destination))
			builder.WriteString(">)")
			if caption != "" {
				builder.WriteString("\n\n")
				builder.WriteString(textEscapeMarkdown(caption))
			}
		case "code":
			language := textSafeLanguage(block.Language)
			fenceLength := textLongestBacktick(block.Text) + 1
			if fenceLength < 3 {
				fenceLength = 3
			}
			fence := strings.Repeat("`", fenceLength)
			builder.WriteString(fence)
			builder.WriteString(language)
			builder.WriteByte('\n')
			builder.WriteString(textSanitize(block.Text))
			if !strings.HasSuffix(block.Text, "\n") {
				builder.WriteByte('\n')
			}
			builder.WriteString(fence)
		case "toc":
			writeTOC()
		case "page_break":
			builder.WriteString("---")
		case "chart":
			if block.Chart == nil {
				return nil, renderError("chart block has no data", nil)
			}
			caption := textMarkdownSingleLine(block.Caption)
			if caption == "" {
				caption = textMarkdownSingleLine(block.Chart.Title)
			}
			if caption != "" {
				builder.WriteString(textEscapeMarkdown(caption))
				builder.WriteString("\n\n")
			}
			if err := writeMarkdownTable(ctx, &builder, textChartTable(block.Chart)); err != nil {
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
	return textOutput(ctx, FormatMarkdown, document, content)
}

func textMarkdownSingleLine(value string) string {
	value = strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\r", "\n")
	return strings.ReplaceAll(value, "\n", " ")
}

func textMarkdownTOC(headings []textHeading) string {
	var builder strings.Builder
	builder.WriteString("## 目录\n\n")
	for _, heading := range headings {
		if heading.Level > 3 {
			continue
		}
		builder.WriteString(strings.Repeat("  ", heading.Level-1))
		builder.WriteString("- [")
		builder.WriteString(textEscapeMarkdown(textMarkdownSingleLine(heading.Text)))
		builder.WriteString("](#")
		builder.WriteString(heading.ID)
		builder.WriteString(")\n")
	}
	return strings.TrimSuffix(builder.String(), "\n")
}

func writeMarkdownList(builder *strings.Builder, document *DocumentIR, blockIndex int, block Block) {
	counters := make(map[int]int)
	if blockIndex > 0 {
		previous := document.Blocks[blockIndex-1]
		if previous.Type == "list" && previous.Ordered == block.Ordered {
			for itemIndex := blockIndex - 1; itemIndex >= 0; itemIndex-- {
				previousBlock := document.Blocks[itemIndex]
				if previousBlock.Type != "list" || previousBlock.Ordered != block.Ordered {
					break
				}
				for _, item := range previousBlock.Items {
					level := item.Level
					if level == 0 {
						level = previousBlock.Level
					}
					if block.Ordered {
						counters[level]++
					}
				}
			}
		}
	}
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
			fmt.Fprintf(builder, "%d. ", counters[level])
		} else {
			for existing := range counters {
				if existing >= level {
					delete(counters, existing)
				}
			}
			builder.WriteString("- ")
		}
		builder.WriteString(textMarkdownSingleLine(textInlineMarkdown(item.Runs, item.Text)))
		builder.WriteByte('\n')
	}
}

func writeMarkdownTable(ctx Context, builder *strings.Builder, block Block) error {
	builder.WriteByte('|')
	for _, header := range block.Header {
		builder.WriteByte(' ')
		builder.WriteString(textMarkdownTableText(header))
		builder.WriteString(" |")
	}
	builder.WriteByte('\n')
	builder.WriteByte('|')
	for range block.Header {
		builder.WriteString(" --- |")
	}
	builder.WriteByte('\n')
	for _, row := range block.Rows {
		if err := checkContext(ctx); err != nil {
			return err
		}
		builder.WriteByte('|')
		for index := range block.Header {
			builder.WriteByte(' ')
			cell := TableCell{}
			if index < len(row) {
				cell = row[index]
			}
			value := textMarkdownTableText(cell.Text)
			if cell.Bold && cell.Text != "" {
				value = "**" + value + "**"
			}
			builder.WriteString(value)
			builder.WriteString(" |")
		}
		builder.WriteByte('\n')
	}
	return nil
}
