package docgen

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"html"
	"math"
	"sort"
	"strconv"
	"strings"
)

const textHTMLStyle = `
:root {
  color-scheme: light dark;
  --page: #f9f9f9;
  --surface-1: #ffffff;
  --text-primary: #191919;
  --text-secondary: #666666;
  --border: #d0d7de;
  --header-bg: #eef2f7;
  --stripe-bg: #f8fafc;
  --accent: #257de0;
  --grid: #e7e7e7;
  --axis: #c2c2c2;
  --series-1: #257de0;
  --series-2: #f47230;
  --series-3: #00b894;
  --series-4: #f2a600;
  --series-5: #ee7fac;
  --series-6: #008a17;
  --series-7: #6a4ce2;
  --series-8: #ec4647;
}
@media (prefers-color-scheme: dark) {
  :root {
    --page: #0b0b0b;
    --surface-1: #191919;
    --text-primary: #efefef;
    --text-secondary: #9c9c9c;
    --border: #474747;
    --header-bg: #303030;
    --stripe-bg: #232323;
    --accent: #338ced;
    --grid: #303030;
    --axis: #474747;
    --series-1: #338ced;
    --series-2: #e76624;
    --series-3: #00a888;
    --series-4: #d28e05;
    --series-5: #e24d8b;
    --series-6: #0aac23;
    --series-7: #9887ef;
    --series-8: #eb6263;
  }
}
* { box-sizing: border-box; }
body {
  margin: 0;
  padding: 32px 20px;
  background: var(--page);
  color: var(--text-primary);
  font-family: "Segoe UI", "Microsoft YaHei", "PingFang SC", "Noto Sans CJK SC", sans-serif;
  line-height: 1.65;
}
main {
  max-width: 860px;
  margin: 0 auto;
  padding: 40px 48px;
  background: var(--surface-1);
  border: 1px solid var(--border);
  border-radius: 8px;
}
h1, h2, h3, h4, h5, h6 { line-height: 1.3; margin: 1.5em 0 0.6em; }
h1 { font-size: 2em; } h2 { font-size: 1.5em; } h3 { font-size: 1.25em; }
p { margin: 0.8em 0; }
a { color: var(--accent); text-underline-offset: 2px; }
.subtitle { color: var(--text-secondary); font-size: 1.15em; }
.caption { color: var(--text-secondary); font-size: 0.9em; text-align: center; }
.callout { padding: 12px 16px; background: var(--header-bg); border-left: 4px solid var(--accent); }
.align-center { text-align: center; }
.align-right { text-align: right; }
.align-justify { text-align: justify; }
blockquote { margin: 1em 0; padding: 4px 16px; border-left: 4px solid var(--accent); color: var(--text-secondary); }
blockquote p { margin: 0.4em 0; }
ul, ol { padding-left: 1.6em; }
.list-level-1 { margin-left: 1.6em; }
.list-level-2 { margin-left: 3.2em; }
code { font-family: Consolas, Menlo, monospace; font-size: 0.92em; background: var(--header-bg); padding: 0.1em 0.3em; border-radius: 3px; }
pre { overflow-x: auto; padding: 16px; background: var(--header-bg); border: 1px solid var(--border); border-radius: 6px; }
pre code { padding: 0; background: transparent; border-radius: 0; }
figure { margin: 1.5em 0; }
figcaption { margin-bottom: 0.5em; color: var(--text-secondary); font-size: 0.9em; text-align: center; }
img { max-width: 100%; height: auto; }
.table-wrap { overflow-x: auto; }
table { width: 100%; border-collapse: collapse; margin: 1em 0; font-size: 0.95em; }
th, td { border: 1px solid var(--border); padding: 8px 10px; vertical-align: top; overflow-wrap: anywhere; }
th { background: var(--header-bg); text-align: left; }
tbody tr:nth-child(even) { background: var(--stripe-bg); }
.fixed-layout { table-layout: fixed; }
.cell-align-center { text-align: center; }
.cell-align-right { text-align: right; }
.toc { padding: 16px 20px; background: var(--stripe-bg); border: 1px solid var(--border); border-radius: 6px; }
.toc h2 { margin-top: 0; }
.toc ol { margin-bottom: 0; }
.page-break { break-after: page; height: 0; }
.chart { break-inside: avoid; }
.chart svg { display: block; width: 100%; height: auto; background: var(--surface-1); font-family: inherit; }
.chart .grid { stroke: var(--grid); stroke-width: 1; }
.chart .axis { stroke: var(--axis); stroke-width: 1; }
.chart text { fill: var(--text-secondary); font-size: 12px; }
.chart .value-label { fill: var(--text-primary); font-size: 12px; font-weight: 600; }
.chart .mark { fill: currentColor; }
.chart .mark:hover, .chart .mark:focus, .chart .pie-slice:hover, .chart .pie-slice:focus { opacity: 0.78; outline: none; }
.chart .line { fill: none; stroke: currentColor; stroke-width: 2; stroke-linecap: round; stroke-linejoin: round; }
.chart .line-marker { fill: currentColor; stroke: var(--surface-1); stroke-width: 2; }
.series-1 { color: var(--series-1); } .series-2 { color: var(--series-2); }
.series-3 { color: var(--series-3); } .series-4 { color: var(--series-4); }
.series-5 { color: var(--series-5); } .series-6 { color: var(--series-6); }
.series-7 { color: var(--series-7); } .series-8 { color: var(--series-8); }
.chart-legend { display: flex; flex-wrap: wrap; gap: 8px 20px; margin: 8px 0 0; padding: 0; list-style: none; font-size: 0.88em; color: var(--text-secondary); }
.legend-swatch { display: inline-block; width: 12px; height: 12px; margin-right: 6px; border-radius: 2px; vertical-align: -1px; }
.chart-series-title { margin: 12px 0 4px; font-size: 1em; color: var(--text-secondary); }
.chart-note { color: var(--text-secondary); font-size: 0.88em; }
@media (max-width: 640px) {
  body { padding: 0; }
  main { padding: 24px 18px; border: 0; border-radius: 0; }
}
@media print {
  :root {
    --page: #ffffff;
    --surface-1: #ffffff;
    --text-primary: #191919;
    --text-secondary: #555555;
    --border: #d0d7de;
    --header-bg: #eef2f7;
    --stripe-bg: #f8fafc;
    --accent: #257de0;
    --grid: #e7e7e7;
    --axis: #c2c2c2;
    --series-1: #257de0;
    --series-2: #f47230;
    --series-3: #00b894;
    --series-4: #f2a600;
    --series-5: #ee7fac;
    --series-6: #008a17;
    --series-7: #6a4ce2;
    --series-8: #ec4647;
  }
  body { padding: 0; background: #ffffff; color: #191919; }
  main { max-width: none; padding: 0; border: 0; border-radius: 0; }
  thead { display: table-header-group; }
  tr { break-inside: avoid; }
  figure, pre { break-inside: avoid; }
  a { color: inherit; }
}
`

func renderHTML(ctx context.Context, req RenderRequest, document *DocumentIR, assets map[string]Asset) (*Output, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if document == nil {
		return nil, renderError("nil document", nil)
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.TrimSpace(document.Meta.Title)
	}
	if title == "" {
		title = "文档"
	}
	headings := textDocumentHeadings(document)
	var builder strings.Builder
	builder.WriteString("<!DOCTYPE html>\n<html lang=\"zh-CN\">\n<head>\n<meta charset=\"utf-8\">\n")
	builder.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	builder.WriteString("<meta http-equiv=\"Content-Security-Policy\" content=\"default-src 'none'; script-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; img-src data:; style-src 'unsafe-inline'; connect-src 'none'\">\n")
	builder.WriteString("<title>")
	builder.WriteString(html.EscapeString(textSanitize(title)))
	builder.WriteString("</title>\n")
	if author := strings.TrimSpace(document.Meta.Author); author != "" {
		builder.WriteString("<meta name=\"author\" content=\"")
		builder.WriteString(html.EscapeString(textSanitize(author)))
		builder.WriteString("\">\n")
	}
	if subject := strings.TrimSpace(document.Meta.Subject); subject != "" {
		builder.WriteString("<meta name=\"description\" content=\"")
		builder.WriteString(html.EscapeString(textSanitize(subject)))
		builder.WriteString("\">\n")
	}
	if len(document.Meta.Keywords) > 0 {
		builder.WriteString("<meta name=\"keywords\" content=\"")
		builder.WriteString(html.EscapeString(textSanitize(strings.Join(document.Meta.Keywords, ","))))
		builder.WriteString("\">\n")
	}
	builder.WriteString("<style>")
	builder.WriteString(textHTMLStyle)
	builder.WriteString("</style>\n</head>\n<body>\n<main>\n")
	if document.Page.TOC {
		writeHTMLTOC(&builder, headings)
	}
	headingIndex, chartIndex := 0, 0
	for _, block := range document.Blocks {
		if err := checkContext(ctx); err != nil {
			return nil, err
		}
		switch block.Type {
		case "heading":
			id := "section"
			if headingIndex < len(headings) {
				id = headings[headingIndex].ID
			}
			headingIndex++
			level := block.Level
			if level < 1 || level > 6 {
				level = 6
			}
			fmt.Fprintf(&builder, "<h%d id=\"%s\" class=\"%s\">%s</h%d>\n", level, id, textHTMLAlignClass(block.Align), textInlineHTML(block.Runs, block.Text), level)
		case "paragraph":
			fmt.Fprintf(&builder, "<p class=\"%s%s\">%s</p>\n", textHTMLStyleClass(block.Style), textHTMLAlignClass(block.Align), textInlineHTML(block.Runs, block.Text))
		case "quote":
			fmt.Fprintf(&builder, "<blockquote class=\"%s\"><p>%s</p></blockquote>\n", textHTMLStyleClass(block.Style), textInlineHTML(block.Runs, block.Text))
		case "list":
			writeHTMLList(&builder, block)
		case "table":
			if err := writeHTMLTable(ctx, &builder, block, true); err != nil {
				return nil, err
			}
		case "image":
			if err := writeHTMLImage(&builder, block, assets); err != nil {
				return nil, err
			}
		case "code":
			language := textSafeLanguage(block.Language)
			class := ""
			if language != "" {
				class = ` class="language-` + language + `"`
			}
			builder.WriteString("<pre><code")
			builder.WriteString(class)
			builder.WriteString(">")
			builder.WriteString(html.EscapeString(textSanitize(block.Text)))
			builder.WriteString("</code></pre>\n")
		case "toc":
			writeHTMLTOC(&builder, headings)
		case "page_break":
			builder.WriteString("<div class=\"page-break\" aria-hidden=\"true\"></div>\n")
		case "chart":
			if block.Chart == nil {
				return nil, renderError("chart block has no data", nil)
			}
			chartIndex++
			if err := writeHTMLChart(ctx, &builder, block, chartIndex); err != nil {
				return nil, err
			}
		}
	}
	builder.WriteString("</main>\n</body>\n</html>\n")
	return textOutput(ctx, FormatHTML, document, builder.String())
}

func textHTMLStyleClass(style string) string {
	switch style {
	case "subtitle", "caption", "callout":
		return style
	default:
		return ""
	}
}

func textHTMLAlignClass(align string) string {
	switch align {
	case "center", "right", "justify":
		return " align-" + align
	default:
		return ""
	}
}

func textHTMLCellClass(cell TableCell) string {
	switch cell.Align {
	case "center", "right":
		return " class=\"cell-align-" + cell.Align + "\""
	default:
		return ""
	}
}

func textHTMLCellText(value string) string {
	value = strings.ReplaceAll(strings.ReplaceAll(textSanitize(value), "\r\n", "\n"), "\r", "\n")
	return strings.ReplaceAll(html.EscapeString(value), "\n", "<br>")
}

func writeHTMLTOC(builder *strings.Builder, headings []textHeading) {
	builder.WriteString("<nav class=\"toc\" aria-label=\"目录\"><h2>目录</h2><ol>\n")
	for _, heading := range headings {
		if heading.Level > 3 {
			continue
		}
		fmt.Fprintf(builder, "<li class=\"toc-level-%d\"><a href=\"#%s\">%s</a></li>\n", heading.Level, heading.ID, html.EscapeString(textMarkdownSingleLine(heading.Text)))
	}
	builder.WriteString("</ol></nav>\n")
}

func writeHTMLList(builder *strings.Builder, block Block) {
	tag := "ul"
	if block.Ordered {
		tag = "ol"
	}
	fmt.Fprintf(builder, "<%s>\n", tag)
	for _, item := range block.Items {
		level := item.Level
		if level == 0 {
			level = block.Level
		}
		fmt.Fprintf(builder, "<li class=\"list-level-%d\">%s</li>\n", level, textInlineHTML(item.Runs, item.Text))
	}
	fmt.Fprintf(builder, "</%s>\n", tag)
}

func writeHTMLTable(ctx Context, builder *strings.Builder, block Block, caption bool) error {
	if caption && block.Caption != "" {
		fmt.Fprintf(builder, "<p class=\"caption\">%s</p>\n", html.EscapeString(textSanitize(block.Caption)))
	}
	builder.WriteString("<div class=\"table-wrap\"><table")
	if len(block.Widths) == len(block.Header) && len(block.Header) > 0 {
		builder.WriteString(` class="fixed-layout"`)
	}
	builder.WriteString(">\n")
	if len(block.Widths) == len(block.Header) && len(block.Header) > 0 {
		fractions := tableWidthFractions(block.Widths)
		builder.WriteString("<colgroup>")
		for _, fraction := range fractions {
			fmt.Fprintf(builder, `<col style="width:%.4f%%">`, fraction*100)
		}
		builder.WriteString("</colgroup>\n")
	}
	builder.WriteString("<thead><tr>")
	for _, header := range block.Header {
		builder.WriteString(`<th scope="col">`)
		builder.WriteString(textHTMLCellText(header))
		builder.WriteString("</th>")
	}
	builder.WriteString("</tr></thead>\n<tbody>\n")
	for _, row := range block.Rows {
		if err := checkContext(ctx); err != nil {
			return err
		}
		builder.WriteString("<tr>")
		for index := range block.Header {
			cell := TableCell{}
			if index < len(row) {
				cell = row[index]
			}
			builder.WriteString("<td")
			builder.WriteString(textHTMLCellClass(cell))
			builder.WriteString(">")
			value := textHTMLCellText(cell.Text)
			if cell.Bold && cell.Text != "" {
				value = "<strong>" + value + "</strong>"
			}
			builder.WriteString(value)
			builder.WriteString("</td>")
		}
		builder.WriteString("</tr>\n")
	}
	builder.WriteString("</tbody></table></div>\n")
	return nil
}

func writeHTMLImage(builder *strings.Builder, block Block, assets map[string]Asset) error {
	asset, ok := assets[normalizeAssetPath(block.Path)]
	if !ok {
		return renderError("missing image asset", nil)
	}
	mime := ""
	switch {
	case bytes.HasPrefix(asset.Bytes, []byte("\x89PNG\r\n\x1a\n")):
		mime = "image/png"
	case bytes.HasPrefix(asset.Bytes, []byte("\xff\xd8\xff")):
		mime = "image/jpeg"
	default:
		return renderError("invalid image asset", nil)
	}
	alt := strings.TrimSpace(block.Caption)
	if alt == "" {
		alt = "图片"
	}
	builder.WriteString(`<figure class="`)
	builder.WriteString(strings.TrimSpace(textHTMLAlignClass(block.Align)))
	builder.WriteString(`"><img src="data:`)
	builder.WriteString(mime)
	builder.WriteString(";base64,")
	builder.WriteString(base64.StdEncoding.EncodeToString(asset.Bytes))
	builder.WriteString(`" alt="`)
	builder.WriteString(html.EscapeString(textSanitize(alt)))
	builder.WriteString(`" loading="lazy"`)
	if block.WidthCm > 0 {
		builder.WriteString(` style="width:`)
		builder.WriteString(strconv.FormatFloat(block.WidthCm, 'f', -1, 64))
		builder.WriteString(`cm;max-width:100%;height:auto"`)
	}
	builder.WriteString(">")
	if strings.TrimSpace(block.Caption) != "" {
		builder.WriteString("<figcaption>")
		builder.WriteString(html.EscapeString(textSanitize(block.Caption)))
		builder.WriteString("</figcaption>")
	}
	builder.WriteString("</figure>\n")
	return nil
}

func writeHTMLChart(ctx Context, builder *strings.Builder, block Block, chartIndex int) error {
	chart := block.Chart
	title := strings.TrimSpace(block.Caption)
	if title == "" {
		title = strings.TrimSpace(chart.Title)
	}
	builder.WriteString(`<figure class="chart">`)
	if title != "" {
		builder.WriteString("<figcaption>")
		builder.WriteString(html.EscapeString(textSanitize(title)))
		builder.WriteString("</figcaption>")
	}
	if chart.Kind == "pie" {
		for seriesIndex, series := range chart.Series {
			if err := checkContext(ctx); err != nil {
				return err
			}
			if len(chart.Series) > 1 {
				builder.WriteString(`<h3 class="chart-series-title">`)
				builder.WriteString(html.EscapeString(textSanitize(series.Name)))
				builder.WriteString("</h3>")
			}
			writeHTMLPieSVG(builder, chart, seriesIndex, chartIndex)
			writeHTMLPieLegend(builder, chart, seriesIndex)
		}
	} else {
		if err := writeHTMLCartesianSVG(ctx, builder, chart, chartIndex); err != nil {
			return err
		}
		writeHTMLChartLegend(builder, chart)
	}
	table := textChartTable(chart)
	if err := writeHTMLTable(ctx, builder, table, false); err != nil {
		return err
	}
	builder.WriteString("</figure>\n")
	return nil
}

func writeHTMLChartLegend(builder *strings.Builder, chart *ChartSpec) {
	if len(chart.Series) < 2 {
		return
	}
	builder.WriteString(`<ul class="chart-legend" aria-label="图例">`)
	for index, series := range chart.Series {
		builder.WriteString("<li><span class=\"legend-swatch series-")
		builder.WriteString(strconv.Itoa(index + 1))
		builder.WriteString(`"></span>`)
		builder.WriteString(html.EscapeString(textSanitize(series.Name)))
		builder.WriteString("</li>")
	}
	builder.WriteString("</ul>")
}

type textCartesianScale struct {
	Min  float64
	Max  float64
	Step float64
}

func textNiceScale(minimum, maximum float64) textCartesianScale {
	if minimum > maximum {
		minimum, maximum = maximum, minimum
	}
	if minimum == maximum {
		if minimum == 0 {
			minimum, maximum = 0, 1
		} else {
			minimum, maximum = math.Min(0, minimum), math.Max(0, maximum)
		}
	}
	span := maximum - minimum
	divisor := 1.0
	if math.IsInf(span, 0) {
		span = maximum/2 - minimum/2
		divisor = 2
	}
	rawStep := span / (4 * divisor)
	if rawStep == 0 || math.IsNaN(rawStep) || math.IsInf(rawStep, 0) {
		step := span / (4 * divisor)
		if step == 0 || math.IsNaN(step) || math.IsInf(step, 0) {
			step = 1
		}
		return textCartesianScale{Min: minimum, Max: maximum, Step: step}
	}
	exponent := math.Floor(math.Log10(rawStep))
	power := math.Pow(10, exponent)
	fraction := rawStep / power
	niceFraction := 1.0
	switch {
	case fraction <= 1:
		niceFraction = 1
	case fraction <= 2:
		niceFraction = 2
	case fraction <= 2.5:
		niceFraction = 2.5
	case fraction <= 5:
		niceFraction = 5
	default:
		niceFraction = 10
	}
	step := niceFraction * power
	scaledMin := math.Floor(minimum/step) * step
	scaledMax := math.Ceil(maximum/step) * step
	if scaledMin == scaledMax || math.IsInf(scaledMin, 0) || math.IsInf(scaledMax, 0) {
		return textCartesianScale{Min: minimum, Max: maximum, Step: step}
	}
	return textCartesianScale{
		Min:  scaledMin,
		Max:  scaledMax,
		Step: step,
	}
}

func textChartBounds(chart *ChartSpec) textCartesianScale {
	minimum, maximum := 0.0, 0.0
	for _, series := range chart.Series {
		for _, value := range series.Values {
			if value < minimum {
				minimum = value
			}
			if value > maximum {
				maximum = value
			}
		}
	}
	return textNiceScale(minimum, maximum)
}

func textAxisNumber(value float64) string {
	absolute := math.Abs(value)
	switch {
	case absolute >= 1e12:
		return strconv.FormatFloat(value/1e12, 'g', 3, 64) + "T"
	case absolute >= 1e9:
		return strconv.FormatFloat(value/1e9, 'g', 3, 64) + "B"
	case absolute >= 1e6:
		return strconv.FormatFloat(value/1e6, 'g', 3, 64) + "M"
	case absolute >= 1e4:
		return strconv.FormatFloat(value/1e3, 'g', 3, 64) + "K"
	default:
		return strconv.FormatFloat(value, 'g', 5, 64)
	}
}

func textSVGLabel(value string, limit int) string {
	runes := []rune(strings.Join(strings.Fields(textSanitize(value)), " "))
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return string(runes)
}

func writeHTMLCartesianSVG(ctx Context, builder *strings.Builder, chart *ChartSpec, chartIndex int) error {
	scale := textChartBounds(chart)
	left, top, width, height := 64.0, 28.0, 696.0, 240.0
	y := func(value float64) float64 {
		denominator := scale.Max - scale.Min
		numerator := scale.Max - value
		if math.IsInf(denominator, 0) {
			denominator = scale.Max/2 - scale.Min/2
			numerator = scale.Max/2 - value/2
		}
		if denominator == 0 {
			return top
		}
		return top + numerator/denominator*height
	}
	fmt.Fprintf(builder, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 800 360" role="img" aria-labelledby="chart-title-%d chart-desc-%d">`, chartIndex, chartIndex)
	fmt.Fprintf(builder, "<title id=\"chart-title-%d\">%s</title><desc id=\"chart-desc-%d\">%s；完整数据见下表。</desc>", chartIndex, html.EscapeString(textSanitize(chart.Title)), chartIndex, html.EscapeString(textSanitize(chart.Title)))
	for tickIndex := 0; tickIndex <= 16; tickIndex++ {
		tick := scale.Min + float64(tickIndex)*scale.Step
		if tick > scale.Max || math.IsInf(tick, 0) || math.IsNaN(tick) {
			break
		}
		tickY := y(tick)
		fmt.Fprintf(builder, `<line class="grid" x1="%.2f" y1="%.2f" x2="%.2f" y2="%.2f"/>`, left, tickY, left+width, tickY)
		fmt.Fprintf(builder, `<text x="%.2f" y="%.2f" text-anchor="end">%s</text>`, left-10, tickY+4, html.EscapeString(textAxisNumber(tick)))
	}
	zeroY := y(0)
	fmt.Fprintf(builder, `<line class="axis" x1="%.2f" y1="%.2f" x2="%.2f" y2="%.2f"/>`, left, zeroY, left+width, zeroY)
	categoryCount := len(chart.Categories)
	if categoryCount == 0 {
		builder.WriteString("</svg>")
		return nil
	}
	band := width / float64(categoryCount)
	labelEvery := 1
	if categoryCount > 8 {
		labelEvery = (categoryCount + 7) / 8
	}
	for index, category := range chart.Categories {
		if index%labelEvery != 0 && index != categoryCount-1 {
			continue
		}
		x := left + (float64(index)+0.5)*band
		labelLimit := int(band * float64(labelEvery) / 14)
		if labelLimit < 2 {
			labelLimit = 2
		}
		if labelLimit > 8 {
			labelLimit = 8
		}
		label := textSVGLabel(category, labelLimit)
		fmt.Fprintf(builder, `<text x="%.2f" y="%.2f" text-anchor="middle">%s</text>`, x, top+height+28, html.EscapeString(label))
	}
	maximumValue, maximumCategory := math.Inf(-1), 0
	if chart.Kind == "line" {
		for seriesIndex, series := range chart.Series {
			if err := checkContext(ctx); err != nil {
				return err
			}
			class := "series-" + strconv.Itoa(seriesIndex+1)
			points := make([]string, 0, len(series.Values))
			for index, value := range series.Values {
				if index >= categoryCount {
					break
				}
				x := left + (float64(index)+0.5)*band
				pointY := y(value)
				points = append(points, fmt.Sprintf("%.2f,%.2f", x, pointY))
				fmt.Fprintf(builder, `<circle class="line-marker %s" cx="%.2f" cy="%.2f" r="4" tabindex="0"><title>%s · %s: %s</title></circle>`, class, x, pointY, html.EscapeString(textSanitize(chart.Categories[index])), html.EscapeString(textSanitize(series.Name)), html.EscapeString(textFormatNumber(value)))
				if value > maximumValue {
					maximumValue, maximumCategory = value, index
				}
			}
			if len(points) > 1 {
				fmt.Fprintf(builder, `<polyline class="line %s" points="%s"/>`, class, strings.Join(points, " "))
			}
		}
	} else {
		groupWidth := band * 0.72
		barWidth := math.Min(20, groupWidth/float64(len(chart.Series))-2)
		if barWidth < 1 {
			barWidth = 1
		}
		for seriesIndex, series := range chart.Series {
			if err := checkContext(ctx); err != nil {
				return err
			}
			class := "series-" + strconv.Itoa(seriesIndex+1)
			for index, value := range series.Values {
				if index >= categoryCount {
					break
				}
				center := left + (float64(index)+0.5)*band - groupWidth/2 + (float64(seriesIndex)+0.5)*(groupWidth/float64(len(chart.Series)))
				x := center - barWidth/2
				valueY := y(value)
				barY, barHeight := math.Min(valueY, zeroY), math.Abs(valueY-zeroY)
				if barHeight > 0 {
					fmt.Fprintf(builder, `<path class="mark %s" d="%s" tabindex="0"><title>%s · %s: %s</title></path>`, class, textRoundedBarPath(x, barY, barWidth, barHeight, value >= 0), html.EscapeString(textSanitize(chart.Categories[index])), html.EscapeString(textSanitize(series.Name)), html.EscapeString(textFormatNumber(value)))
				}
				if value > maximumValue {
					maximumValue, maximumCategory = value, index
				}
			}
		}
	}
	if !math.IsInf(maximumValue, -1) && maximumCategory < categoryCount {
		x := left + (float64(maximumCategory)+0.5)*band
		labelY := y(maximumValue) - 8
		if labelY < 16 {
			labelY = y(maximumValue) + 16
		}
		fmt.Fprintf(builder, `<text class="value-label" x="%.2f" y="%.2f" text-anchor="middle">%s</text>`, x, labelY, html.EscapeString(textFormatNumber(maximumValue)))
	}
	builder.WriteString("</svg>")
	return nil
}

func textRoundedBarPath(x, y, width, height float64, positive bool) string {
	radius := math.Min(math.Min(4, width/2), height/2)
	if positive {
		return fmt.Sprintf("M%.2f,%.2f Q%.2f,%.2f %.2f,%.2f H%.2f Q%.2f,%.2f %.2f,%.2f V%.2f H%.2f Z", x, y+radius, x, y, x+radius, y, x+width-radius, x+width, y, x+width, y+radius, y+height, x)
	}
	return fmt.Sprintf("M%.2f,%.2f V%.2f Q%.2f,%.2f %.2f,%.2f H%.2f Q%.2f,%.2f %.2f,%.2f V%.2f Z", x, y, x+width, x+width, y+height, x+width-radius, y+height, x+radius, x, y+height, x, y+height-radius, y)
}

func writeHTMLPieSVG(builder *strings.Builder, chart *ChartSpec, seriesIndex, chartIndex int) {
	series := chart.Series[seriesIndex]
	colors := textPieColors(series.Values)
	fmt.Fprintf(builder, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 800 360" role="img" aria-labelledby="chart-title-%d-%d chart-desc-%d-%d">`, chartIndex, seriesIndex, chartIndex, seriesIndex)
	fmt.Fprintf(builder, "<title id=\"chart-title-%d-%d\">%s</title><desc id=\"chart-desc-%d-%d\">%s；完整数据见下表。</desc>", chartIndex, seriesIndex, html.EscapeString(textSanitize(series.Name)), chartIndex, seriesIndex, html.EscapeString(textSanitize(series.Name)))
	maximum := 0.0
	for _, value := range series.Values {
		if value > maximum {
			maximum = value
		}
	}
	if maximum <= 0 {
		builder.WriteString(`<text x="400" y="180" text-anchor="middle">无正值数据</text></svg>`)
		return
	}
	total := 0.0
	for _, value := range series.Values {
		if value > 0 {
			total += value / maximum
		}
	}
	const cx, cy, radius = 400.0, 164.0, 128.0
	start := -math.Pi / 2
	hasNegative := false
	for index, value := range series.Values {
		if value < 0 {
			hasNegative = true
		}
		if value <= 0 {
			continue
		}
		scaledValue := value / maximum
		angle := scaledValue / total * 2 * math.Pi
		end := start + angle
		gap := math.Min(angle/3, 2/radius)
		drawStart, drawEnd := start+gap/2, end-gap/2
		color := colors[index]
		label := html.EscapeString(textSVGLabel(chart.Categories[index], 30))
		title := label + ": " + html.EscapeString(textFormatNumber(value))
		if math.Abs(angle-2*math.Pi) < 1e-9 {
			fmt.Fprintf(builder, `<circle class="pie-slice" cx="%.2f" cy="%.2f" r="%.2f" fill="%s" tabindex="0"><title>%s</title></circle>`, cx, cy, radius, color, title)
		} else {
			fmt.Fprintf(builder, `<path class="pie-slice" d="%s" fill="%s" tabindex="0"><title>%s</title></path>`, textPieSlicePath(cx, cy, radius, drawStart, drawEnd), color, title)
		}
		if angle >= 0.35 {
			middle := start + angle/2
			labelX := cx + math.Cos(middle)*radius*0.62
			labelY := cy + math.Sin(middle)*radius*0.62
			class := ""
			if textColorLuminance(color) > 0.45 {
				class = ` fill="#0b0b0b"`
			} else {
				class = ` fill="#ffffff"`
			}
			fmt.Fprintf(builder, `<text x="%.2f" y="%.2f" text-anchor="middle" dominant-baseline="middle"%s>%.0f%%</text>`, labelX, labelY, class, scaledValue/total*100)
		}
		start = end
	}
	builder.WriteString("</svg>")
	if hasNegative {
		builder.WriteString(`<p class="chart-note">饼图仅展示正值；负值与完整比例见数据表。</p>`)
	}
}

func textPieSlicePath(cx, cy, radius, start, end float64) string {
	largeArc := 0
	if end-start > math.Pi {
		largeArc = 1
	}
	x1, y1 := cx+math.Cos(start)*radius, cy+math.Sin(start)*radius
	x2, y2 := cx+math.Cos(end)*radius, cy+math.Sin(end)*radius
	return fmt.Sprintf("M%.2f,%.2f L%.2f,%.2f A%.2f,%.2f 0 %d 1 %.2f,%.2f Z", cx, cy, x1, y1, radius, radius, largeArc, x2, y2)
}

func textPieColors(values []float64) []string {
	positive := make([]float64, 0, len(values))
	for _, value := range values {
		if value > 0 {
			positive = append(positive, value)
		}
	}
	sort.Float64s(positive)
	colors := make([]string, len(values))
	for index, value := range values {
		if value <= 0 {
			colors[index] = "#e7e7e7"
			continue
		}
		rank := sort.SearchFloat64s(positive, value)
		fraction := 0.45
		if len(positive) > 1 {
			fraction = 0.15 + 0.75*float64(rank)/float64(len(positive)-1)
		}
		colors[index] = textInterpolateColor("#cce3fd", "#0e3d7e", fraction)
	}
	return colors
}

func textInterpolateColor(from, to string, fraction float64) string {
	fromRGB := textHexRGB(from)
	toRGB := textHexRGB(to)
	mix := func(a, b int) int {
		return int(math.Round(float64(a) + (float64(b)-float64(a))*fraction))
	}
	return fmt.Sprintf("#%02x%02x%02x", mix(fromRGB[0], toRGB[0]), mix(fromRGB[1], toRGB[1]), mix(fromRGB[2], toRGB[2]))
}

func textHexRGB(value string) [3]int {
	var rgb [3]int
	for index := range rgb {
		parsed, _ := strconv.ParseUint(value[1+index*2:3+index*2], 16, 8)
		rgb[index] = int(parsed)
	}
	return rgb
}

func textColorLuminance(value string) float64 {
	rgb := textHexRGB(value)
	channels := [3]float64{}
	for index, channel := range rgb {
		normalized := float64(channel) / 255
		if normalized <= 0.04045 {
			channels[index] = normalized / 12.92
		} else {
			channels[index] = math.Pow((normalized+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*channels[0] + 0.7152*channels[1] + 0.0722*channels[2]
}

func writeHTMLPieLegend(builder *strings.Builder, chart *ChartSpec, seriesIndex int) {
	colors := textPieColors(chart.Series[seriesIndex].Values)
	builder.WriteString(`<ul class="chart-legend" aria-label="图例">`)
	for index, category := range chart.Categories {
		builder.WriteString(`<li><span class="legend-swatch" style="background:`)
		builder.WriteString(colors[index])
		builder.WriteString(`"></span>`)
		builder.WriteString(html.EscapeString(textSanitize(category)))
		builder.WriteString("</li>")
	}
	builder.WriteString("</ul>")
}
