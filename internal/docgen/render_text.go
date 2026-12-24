package docgen

import (
	"fmt"
	"html"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type textHeading struct {
	Level int
	Text  string
	ID    string
}

var textMarkdownEscaper = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `_`, `\_`, `[`, `\[`, `]`, `\]`)

func textOutput(ctx Context, format Format, document *DocumentIR, content string) (*Output, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if content == "" {
		content = "\n"
	}
	if !utf8.ValidString(content) {
		return nil, renderError("text output is not UTF-8", nil)
	}
	renderer := "builtin-txt"
	artifactType := ""
	switch format {
	case FormatMarkdown:
		renderer = "builtin-md"
		artifactType = "markdown"
	case FormatHTML:
		renderer = "builtin-html"
		artifactType = "html"
	}
	preview := ""
	if format == FormatMarkdown || format == FormatHTML {
		preview = content
	}
	return &Output{
		Bytes:        []byte(content),
		Format:       format,
		PreviewText:  preview,
		ArtifactType: artifactType,
		Report: Report{
			RequestedFormat: string(format),
			ActualFormat:    string(format),
			Renderer:        renderer,
			Stats:           textStats(document),
		},
	}, nil
}

func textStats(document *DocumentIR) map[string]int {
	stats := map[string]int{
		"blocks":      0,
		"paragraphs":  0,
		"headings":    0,
		"quotes":      0,
		"lists":       0,
		"list_items":  0,
		"tables":      0,
		"rows":        0,
		"images":      0,
		"charts":      0,
		"code_blocks": 0,
		"toc_blocks":  0,
		"page_breaks": 0,
	}
	if document == nil {
		return stats
	}
	stats["blocks"] = len(document.Blocks)
	for _, block := range document.Blocks {
		switch block.Type {
		case "paragraph":
			stats["paragraphs"]++
		case "heading":
			stats["headings"]++
		case "quote":
			stats["quotes"]++
		case "list":
			stats["lists"]++
			stats["list_items"] += len(block.Items)
		case "table":
			stats["tables"]++
			stats["rows"] += len(block.Rows)
		case "image":
			stats["images"]++
		case "chart":
			stats["charts"]++
		case "code":
			stats["code_blocks"]++
		case "toc":
			stats["toc_blocks"]++
		case "page_break":
			stats["page_breaks"]++
		}
	}
	return stats
}

func textDocumentHeadings(document *DocumentIR) []textHeading {
	if document == nil {
		return nil
	}
	headings := make([]textHeading, 0)
	used := make(map[string]int)
	for _, block := range document.Blocks {
		if block.Type != "heading" || block.Level < 1 || block.Level > 6 {
			continue
		}
		base := textHeadingSlug(textBlockText(block))
		id := base
		for suffix := used[base]; ; suffix++ {
			candidate := base
			if suffix > 0 {
				candidate += "-" + strconv.Itoa(suffix)
			}
			if _, exists := used[candidate]; !exists {
				id = candidate
				used[base] = suffix + 1
				used[id] = 0
				break
			}
		}
		headings = append(headings, textHeading{Level: block.Level, Text: textBlockText(block), ID: id})
	}
	return headings
}

func textHeadingSlug(value string) string {
	var builder strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(textSanitize(value)) {
		switch {
		case unicode.IsSpace(r):
			if builder.Len() > 0 && !lastDash {
				builder.WriteByte('-')
				lastDash = true
			}
		case unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || r == '_':
			builder.WriteRune(r)
			lastDash = false
		case r == '-':
			if builder.Len() > 0 && !lastDash {
				builder.WriteRune('-')
				lastDash = true
			}
		}
	}
	slug := strings.Trim(builder.String(), "-")
	if slug == "" {
		return "section"
	}
	return slug
}

func tableWidthFractions(weights []float64) []float64 {
	if len(weights) == 0 {
		return nil
	}
	maximum := 0.0
	for _, weight := range weights {
		maximum = max(maximum, weight)
	}
	if maximum <= 0 || math.IsInf(maximum, 0) || math.IsNaN(maximum) {
		equal := 1 / float64(len(weights))
		fractions := make([]float64, len(weights))
		for index := range fractions {
			fractions[index] = equal
		}
		return fractions
	}
	total := 0.0
	for _, weight := range weights {
		total += weight / maximum
	}
	fractions := make([]float64, len(weights))
	for index, weight := range weights {
		fractions[index] = weight / maximum / total
	}
	return fractions
}

func textSanitize(value string) string {
	return strings.Map(func(r rune) rune {
		if r == 0 || (r >= 1 && r <= 8) || r == 11 || r == 12 || (r >= 14 && r <= 31) {
			return -1
		}
		return r
	}, value)
}

func textBlockText(block Block) string {
	if len(block.Runs) == 0 {
		return textSanitize(block.Text)
	}
	var builder strings.Builder
	for _, run := range block.Runs {
		builder.WriteString(textSanitize(run.Text))
	}
	return builder.String()
}

func textEscapeMarkdown(value string) string {
	escaped := html.EscapeString(textSanitize(value))
	return textMarkdownEscaper.Replace(escaped)
}

func textEscapeMarkdownCell(value string) string {
	escaped := textEscapeMarkdown(value)
	escaped = strings.ReplaceAll(escaped, "\r\n", "\n")
	escaped = strings.ReplaceAll(escaped, "\r", "\n")
	return strings.ReplaceAll(escaped, "|", `\|`)
}

func textMarkdownTableText(value string) string {
	return strings.ReplaceAll(textEscapeMarkdownCell(value), "\n", "<br>")
}

func textEscapeMarkdownLink(value string) string {
	value = strings.TrimSpace(value)
	var builder strings.Builder
	for _, r := range value {
		switch r {
		case '\\':
			builder.WriteString(`\\`)
		case '(':
			builder.WriteString(`\(`)
		case ')':
			builder.WriteString(`\)`)
		case '<':
			builder.WriteString("%3C")
		case '>':
			builder.WriteString("%3E")
		case ' ', '\t', '\r', '\n':
			builder.WriteString(fmt.Sprintf("%%%02X", r))
		default:
			if r < 0x20 || r == 0x7f {
				builder.WriteString(fmt.Sprintf("%%%02X", r))
			} else {
				builder.WriteRune(r)
			}
		}
	}
	return builder.String()
}

func textEscapeMarkdownImagePath(value string) string {
	value = strings.ReplaceAll(strings.ReplaceAll(textSanitize(value), "\r\n", "\n"), "\r", "\n")
	var builder strings.Builder
	for _, r := range value {
		switch r {
		case '\\':
			builder.WriteString(`\\`)
		case '<':
			builder.WriteString(`\<`)
		case '>':
			builder.WriteString(`\>`)
		case '\n':
			builder.WriteString("%0A")
		default:
			builder.WriteRune(r)
		}
	}
	return builder.String()
}

func textLongestBacktick(value string) int {
	longest, current := 0, 0
	for _, r := range value {
		if r == '`' {
			current++
			if current > longest {
				longest = current
			}
		} else {
			current = 0
		}
	}
	return longest
}

func textCodeSpan(value string) string {
	value = strings.ReplaceAll(strings.ReplaceAll(textSanitize(value), "\r\n", "\n"), "\r", "\n")
	value = strings.ReplaceAll(value, "\n", " ")
	delimiter := strings.Repeat("`", textLongestBacktick(value)+1)
	padding := ""
	if strings.HasPrefix(value, "`") || strings.HasSuffix(value, "`") ||
		(strings.HasPrefix(value, " ") && strings.HasSuffix(value, " ")) {
		padding = " "
	}
	return delimiter + padding + value + padding + delimiter
}

func textInlineMarkdown(runs []InlineRun, fallback string) string {
	if len(runs) == 0 {
		return textEscapeMarkdown(fallback)
	}
	var builder strings.Builder
	for _, run := range runs {
		builder.WriteString(textMarkdownRun(run))
	}
	return builder.String()
}

func textMarkdownRun(run InlineRun) string {
	value := textEscapeMarkdown(run.Text)
	if run.Code {
		value = textCodeSpan(run.Text)
	}
	if run.Strike {
		value = "~~" + value + "~~"
	}
	if run.Italic {
		value = "*" + value + "*"
	}
	if run.Bold {
		value = "**" + value + "**"
	}
	if run.Underline {
		value = "<u>" + value + "</u>"
	}
	if colorPattern.MatchString(run.Color) {
		color := strings.TrimPrefix(run.Color, "#")
		value = `<span style="color:#` + color + `">` + value + `</span>`
	}
	if validLinkScheme(run.Link) {
		value = "[" + value + "](" + textEscapeMarkdownLink(run.Link) + ")"
	}
	return value
}

func textInlineHTML(runs []InlineRun, fallback string) string {
	if len(runs) == 0 {
		return html.EscapeString(textSanitize(fallback))
	}
	var builder strings.Builder
	for _, run := range runs {
		builder.WriteString(textHTMLRun(run))
	}
	return builder.String()
}

func textHTMLRun(run InlineRun) string {
	value := html.EscapeString(textSanitize(run.Text))
	if run.Code {
		value = "<code>" + value + "</code>"
	}
	if run.Strike {
		value = "<del>" + value + "</del>"
	}
	if run.Italic {
		value = "<em>" + value + "</em>"
	}
	if run.Bold {
		value = "<strong>" + value + "</strong>"
	}
	if run.Underline {
		value = "<u>" + value + "</u>"
	}
	if colorPattern.MatchString(run.Color) {
		value = `<span style="color:#` + strings.TrimPrefix(run.Color, "#") + `">` + value + `</span>`
	}
	if validLinkScheme(run.Link) {
		value = `<a href="` + html.EscapeString(strings.TrimSpace(run.Link)) + `" rel="noopener noreferrer">` + value + `</a>`
	}
	return value
}

func textInlineTXT(runs []InlineRun, fallback string) string {
	if len(runs) == 0 {
		return textSanitize(fallback)
	}
	var builder strings.Builder
	for _, run := range runs {
		builder.WriteString(textSanitize(run.Text))
		if validLinkScheme(run.Link) {
			builder.WriteString(" (")
			builder.WriteString(strings.TrimSpace(run.Link))
			builder.WriteByte(')')
		}
	}
	return builder.String()
}

func textSafeLanguage(value string) string {
	var builder strings.Builder
	for _, r := range strings.ToLower(value) {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '+' || r == '.') {
			break
		}
		builder.WriteRune(r)
		if builder.Len() >= 32 {
			break
		}
	}
	return builder.String()
}

func textChartTable(chart *ChartSpec) Block {
	table := Block{Type: "table", Header: []string{"分类"}}
	if chart == nil {
		return table
	}
	for _, series := range chart.Series {
		table.Header = append(table.Header, series.Name)
	}
	for index, category := range chart.Categories {
		row := []TableCell{{Text: category}}
		for _, series := range chart.Series {
			value := 0.0
			if index < len(series.Values) {
				value = series.Values[index]
			}
			row = append(row, TableCell{Text: textFormatNumber(value), Align: "right"})
		}
		table.Rows = append(table.Rows, row)
	}
	return table
}

func textFormatNumber(value float64) string {
	if value == 0 {
		return "0"
	}
	return strconv.FormatFloat(value, 'g', -1, 64)
}
