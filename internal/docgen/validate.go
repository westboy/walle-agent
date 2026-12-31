package docgen

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

var (
	cellReferencePattern   = regexp.MustCompile(`^\$?[A-Za-z]{1,3}\$?[1-9][0-9]*$`)
	columnReferencePattern = regexp.MustCompile(`^\$?[A-Za-z]{1,3}$`)
	windowsVolumePattern   = regexp.MustCompile(`^[A-Za-z]:`)
	colorPattern           = regexp.MustCompile(`^#?[0-9A-Fa-f]{6}$`)
	placeholderPattern     = regexp.MustCompile(`\{\{([a-zA-Z0-9_:-]+)\}\}`)
)

var allowedFormulaFunctions = map[string]struct{}{
	"SUM": {}, "AVERAGE": {}, "MIN": {}, "MAX": {}, "COUNT": {}, "COUNTA": {}, "COUNTBLANK": {},
	"PRODUCT": {}, "MEDIAN": {}, "LARGE": {}, "SMALL": {}, "ROUND": {}, "ROUNDUP": {}, "ROUNDDOWN": {},
	"ABS": {}, "INT": {}, "MOD": {}, "POWER": {}, "SQRT": {}, "IF": {}, "IFS": {}, "AND": {}, "OR": {},
	"NOT": {}, "IFERROR": {}, "ISBLANK": {}, "ISNUMBER": {}, "ISTEXT": {}, "ISERROR": {}, "TRUE": {},
	"FALSE": {}, "CONCATENATE": {}, "TEXTJOIN": {}, "LEFT": {}, "RIGHT": {}, "MID": {}, "LEN": {},
	"TRIM": {}, "UPPER": {}, "LOWER": {}, "SUBSTITUTE": {}, "REPLACE": {}, "FIND": {}, "SEARCH": {},
	"VALUE": {}, "TEXT": {}, "DATE": {}, "YEAR": {}, "MONTH": {}, "DAY": {}, "HOUR": {}, "MINUTE": {},
	"SECOND": {}, "TODAY": {}, "NOW": {}, "DATEVALUE": {}, "TIMEVALUE": {}, "EOMONTH": {}, "EDATE": {},
	"SUMIF": {}, "SUMIFS": {}, "COUNTIF": {}, "COUNTIFS": {}, "AVERAGEIF": {}, "AVERAGEIFS": {},
	"MAXIFS": {}, "MINIFS": {},
}

func decodeStrict(data []byte, target any, useNumber bool) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return errors.New("内容为空")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if useNumber {
		decoder.UseNumber()
	}
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("只允许一个 JSON 对象")
		}
		return err
	}
	return nil
}

func decodeDocument(data []byte) (*DocumentIR, error) {
	var document DocumentIR
	if err := decodeStrict(data, &document, false); err != nil {
		return nil, err
	}
	return &document, nil
}

func decodeWorkbook(data []byte) (*WorkbookIR, error) {
	var workbook WorkbookIR
	if err := decodeStrict(data, &workbook, true); err != nil {
		return nil, err
	}
	return &workbook, nil
}

func validateDocument(document *DocumentIR) []Issue {
	var issues []Issue
	add := func(path, code, message string) {
		issues = append(issues, Issue{Path: path, Code: code, Message: message})
	}
	if document == nil {
		return []Issue{{Path: "document", Code: "invalid_type", Message: "document 必须是对象"}}
	}
	if document.SchemaVersion != 1 {
		add("document.schemaVersion", "unsupported", "schemaVersion 只支持 1")
	}
	if document.Meta.Date != "" {
		if _, err := time.Parse("2006-01-02", document.Meta.Date); err != nil {
			add("document.meta.date", "invalid_value", "date 必须是合法的 YYYY-MM-DD 日期")
		}
	}
	page := document.Page.normalized()
	if page.Size != "A4" && page.Size != "Letter" {
		add("document.page.size", "invalid_value", "size 只支持 A4 或 Letter")
	}
	if page.Orientation != "portrait" && page.Orientation != "landscape" {
		add("document.page.orientation", "invalid_value", "orientation 只支持 portrait 或 landscape")
	}
	for _, margin := range []struct {
		name  string
		value float64
	}{
		{name: "top", value: page.MarginsCm.Top},
		{name: "bottom", value: page.MarginsCm.Bottom},
		{name: "left", value: page.MarginsCm.Left},
		{name: "right", value: page.MarginsCm.Right},
	} {
		if margin.value < 0.5 || margin.value > 10 {
			add("document.page.marginsCm."+margin.name, "out_of_range", "页边距必须在 0.5–10 cm 之间")
		}
	}
	if document.Blocks == nil {
		add("document.blocks", "missing_field", "blocks 必须是数组")
	}
	if len(document.Blocks) > MaxBlocks {
		add("document.blocks", "too_large", fmt.Sprintf("blocks 最多 %d 个", MaxBlocks))
	}
	hasTOCTag := false
	for index, block := range document.Blocks {
		base := fmt.Sprintf("document.blocks[%d]", index)
		switch block.Type {
		case "heading":
			if block.Level < 1 || block.Level > 6 {
				add(base+".level", "out_of_range", "标题 level 必须在 1–6 之间")
			}
			if block.Style != "" {
				add(base+".style", "unsupported", "标题请使用 level，不要设置 style")
			}
			validateTextBlock(block, base, add)
		case "paragraph", "quote":
			validateTextBlock(block, base, add)
			if block.Style != "" && !oneOf(block.Style, "normal", "subtitle", "caption", "callout") {
				add(base+".style", "invalid_value", "style 只支持 normal/subtitle/caption/callout")
			}
		case "code":
			if block.Text == "" {
				add(base+".text", "missing_field", "代码块不能为空")
			}
			if len(block.Runs) > 0 {
				add(base+".runs", "unsupported", "代码块请使用 text，不要使用 runs")
			}
		case "list":
			if block.Level < 0 || block.Level > 2 {
				add(base+".level", "out_of_range", "列表 level 必须在 0–2 之间")
			}
			if len(block.Items) == 0 {
				add(base+".items", "missing_field", "列表至少需要一项")
			}
			for itemIndex, item := range block.Items {
				itemPath := fmt.Sprintf("%s.items[%d]", base, itemIndex)
				if item.Text == "" && len(item.Runs) == 0 {
					add(itemPath+".text", "missing_field", "列表项不能为空")
				}
				if item.Text != "" && len(item.Runs) > 0 {
					add(itemPath, "invalid_value", "列表项 text 与 runs 只能二选一")
				}
				if item.Level < 0 || item.Level > 2 {
					add(itemPath+".level", "out_of_range", "列表项 level 必须在 0–2 之间")
				}
				if item.Ordered != nil && *item.Ordered != block.Ordered {
					add(itemPath+".ordered", "invalid_value", "列表项 ordered 必须与块级 ordered 一致")
				}
				validateRuns(item.Runs, itemPath+".runs", add)
			}
		case "table":
			validateTable(block, base, add)
		case "image":
			if err := validateRelativeAssetPath(block.Path); err != nil {
				add(base+".path", "invalid_path", "图片路径必须是工作区内相对路径，不支持 URL、绝对路径或反斜杠")
			} else if !oneOf(strings.ToLower(path.Ext(block.Path)), ".png", ".jpg", ".jpeg") {
				add(base+".path", "unsupported", "图片扩展名只支持 .png/.jpg/.jpeg")
			}
			if block.WidthCm != 0 && (block.WidthCm < 1 || block.WidthCm > 20) {
				add(base+".widthCm", "out_of_range", "图片宽度必须在 1–20 cm 之间")
			}
		case "chart":
			if block.Chart == nil {
				add(base+".chart", "missing_field", "chart 块缺少 chart 定义")
			} else {
				validateChart(block.Chart, base+".chart", add)
			}
		case "page_break":
			if block.Text != "" || len(block.Runs) > 0 {
				add(base, "unsupported", "page_break 块不接受文本")
			}
		case "toc":
			hasTOCTag = true
		default:
			add(base+".type", "unsupported", "不支持的块类型；可选 heading/paragraph/list/table/image/chart/code/quote/page_break/toc")
		}
		if block.Align != "" && !oneOf(block.Align, "left", "center", "right", "justify") {
			add(base+".align", "invalid_value", "align 只支持 left/center/right/justify")
		}
		if block.Align == "justify" && block.Type != "paragraph" {
			add(base+".align", "unsupported", "justify 仅用于 paragraph")
		}
	}
	if page.TOC && hasTOCTag {
		issues = append(issues, Issue{Path: "document.page.toc", Code: "duplicate", Message: "page.toc 与显式 toc 块只能二选一"})
	}
	return issues
}

func validateTextBlock(block Block, base string, add func(string, string, string)) {
	if block.Text != "" && len(block.Runs) > 0 {
		add(base, "invalid_value", "text 与 runs 只能二选一")
	}
	validateRuns(block.Runs, base+".runs", add)
}

func validateRuns(runs []InlineRun, base string, add func(string, string, string)) {
	for index, run := range runs {
		runPath := fmt.Sprintf("%s[%d]", base, index)
		if run.Text == "" {
			add(runPath+".text", "missing_field", "行内片段 text 不能为空")
		}
		if run.Color != "" && !colorPattern.MatchString(run.Color) {
			add(runPath+".color", "invalid_value", "color 必须是六位十六进制颜色")
		}
		if run.Link != "" && !validLinkScheme(run.Link) {
			add(runPath+".link", "invalid_value", "link 只允许 http/https/mailto")
		}
	}
}

func validateTable(block Block, base string, add func(string, string, string)) {
	if len(block.Header) == 0 {
		add(base+".header", "missing_field", "table.header 至少需要一列")
	}
	if len(block.Header) > MaxTableColumns {
		add(base+".header", "too_large", fmt.Sprintf("表格最多 %d 列", MaxTableColumns))
	}
	if len(block.Rows) > MaxTableRows {
		add(base+".rows", "too_large", fmt.Sprintf("表格最多 %d 行", MaxTableRows))
	}
	if len(block.Rows)*len(block.Header) > MaxTableCells {
		add(base+".rows", "too_large", fmt.Sprintf("表格总单元格最多 %d", MaxTableCells))
	}
	if len(block.Widths) > 0 && len(block.Widths) != len(block.Header) {
		add(base+".widths", "invalid_value", "widths 长度必须等于表头列数")
	}
	for _, width := range block.Widths {
		if width <= 0 || math.IsNaN(width) || math.IsInf(width, 0) {
			add(base+".widths", "invalid_value", "列宽权重必须为正数")
		}
	}
	for rowIndex, row := range block.Rows {
		rowPath := fmt.Sprintf("%s.rows[%d]", base, rowIndex)
		if len(row) != len(block.Header) {
			add(rowPath, "invalid_value", fmt.Sprintf("表格行列数不一致：当前 %d 列，表头 %d 列", len(row), len(block.Header)))
		}
		for cellIndex, cell := range row {
			if cell.Align != "" && !oneOf(cell.Align, "left", "center", "right") {
				add(fmt.Sprintf("%s[%d].align", rowPath, cellIndex), "invalid_value", "单元格 align 只支持 left/center/right")
			}
		}
	}
}

func validateChart(chart *ChartSpec, base string, add func(string, string, string)) {
	if !oneOf(chart.Kind, "bar", "line", "pie") {
		add(base+".kind", "invalid_value", "图表 kind 只支持 bar/line/pie")
	}
	if len(chart.Categories) < 1 || len(chart.Categories) > 50 {
		add(base+".categories", "out_of_range", "图表分类数量必须在 1–50 之间")
	}
	if len(chart.Series) < 1 || len(chart.Series) > 8 {
		add(base+".series", "out_of_range", "图表数据系列数量必须在 1–8 之间")
	}
	for seriesIndex, series := range chart.Series {
		seriesPath := fmt.Sprintf("%s.series[%d]", base, seriesIndex)
		if len(series.Values) != len(chart.Categories) {
			add(seriesPath+".values", "invalid_value", "图表 values 长度必须等于 categories")
		}
		for valueIndex, value := range series.Values {
			if math.IsNaN(value) || math.IsInf(value, 0) {
				add(fmt.Sprintf("%s.values[%d]", seriesPath, valueIndex), "invalid_value", "图表数值必须有限")
			}
		}
	}
	low, high := math.Inf(1), math.Inf(-1)
	for _, series := range chart.Series {
		for _, value := range series.Values {
			if math.IsNaN(value) || math.IsInf(value, 0) {
				continue
			}
			if value < low {
				low = value
			}
			if value > high {
				high = value
			}
		}
	}
	if chart.Kind != "pie" && !math.IsInf(low, 0) && !math.IsInf(high, 0) {
		span := high - low
		// 跨度与绝对量级都必须给 ReportLab 笛卡尔坐标计算留出头 room：
		// 脚本会扩大 6% 边距并按像素尺寸缩放坐标，
		// 超出下列上限时中间结果可能溢出为 Inf。
		// 饼图不受此限制：两个渲染器都按最大值归一化比例，可安全渲染极大有限值。
		if math.IsInf(span, 0) || math.IsNaN(span) ||
			span > maxChartValueSpan ||
			math.Abs(low) > maxChartValueMagnitude || math.Abs(high) > maxChartValueMagnitude {
			add(base+".series", "invalid_value", "图表数值范围过大，无法安全渲染")
		}
	}
}

func validateWorkbook(workbook *WorkbookIR) []Issue {
	var issues []Issue
	add := func(path, code, message string) {
		issues = append(issues, Issue{Path: path, Code: code, Message: message})
	}
	if workbook == nil {
		return []Issue{{Path: "workbook", Code: "invalid_type", Message: "workbook 必须是对象"}}
	}
	if workbook.SchemaVersion != 1 {
		add("workbook.schemaVersion", "unsupported", "schemaVersion 只支持 1")
	}
	if len(workbook.Sheets) < 1 || len(workbook.Sheets) > MaxSheets {
		add("workbook.sheets", "out_of_range", fmt.Sprintf("sheets 数量必须在 1–%d 之间", MaxSheets))
	}
	names := make(map[string]struct{}, len(workbook.Sheets))
	inlineCells := 0
	for sheetIndex, sheet := range workbook.Sheets {
		base := fmt.Sprintf("workbook.sheets[%d]", sheetIndex)
		if sheet.Name == "" || utf16Units(sheet.Name) > 31 || strings.ContainsAny(sheet.Name, `\/?*[]:`) {
			add(base+".name", "invalid_value", "工作表名不能为空、不能超过 31 字符或包含禁用字符")
		}
		nameKey := strings.ToLower(sheet.Name)
		if _, exists := names[nameKey]; exists {
			add(base+".name", "duplicate", "工作表名不能重复（大小写不敏感）")
		}
		names[nameKey] = struct{}{}
		if len(sheet.Columns) < 1 || len(sheet.Columns) > MaxColumns {
			add(base+".columns", "out_of_range", fmt.Sprintf("columns 数量必须在 1–%d 之间", MaxColumns))
		}
		if sheet.CSVPath != "" && sheet.Rows != nil {
			add(base, "invalid_value", "csvPath 与 rows 只能二选一")
		}
		if sheet.CSVPath == "" && sheet.Rows == nil {
			add(base, "missing_field", "rows 或 csvPath 至少提供一个")
		}
		if sheet.StartRow != 0 && (sheet.StartRow < 2 || sheet.StartRow > 100) {
			add(base+".startRow", "out_of_range", "startRow 必须在 2–100 之间")
		}
		for columnIndex, column := range sheet.Columns {
			columnPath := fmt.Sprintf("%s.columns[%d]", base, columnIndex)
			if column.Title == "" {
				add(columnPath+".title", "missing_field", "列名不能为空")
			}
			if utf16Units(column.Title) > MaxCellTextUnits {
				add(columnPath+".title", "too_large", "列名超过 Excel 单元格文本上限")
			}
			if column.Width != 0 && (column.Width < 6 || column.Width > 80) {
				add(columnPath+".width", "out_of_range", "列宽必须在 6–80 之间")
			}
			if column.Format == "" {
				column.Format = "text"
			}
			if !oneOf(column.Format, "text", "int", "float", "currency", "percent", "date") {
				add(columnPath+".format", "invalid_value", "format 只支持 text/int/float/currency/percent/date")
			}
			if column.Formula != "" {
				if sheet.CSVPath != "" {
					add(columnPath+".formula", "unsupported", "CSV 模式暂不支持公式列")
				}
				if err := validateFormula(column.Formula); err != nil {
					add(columnPath+".formula", "invalid_formula", err.Error())
				}
			}
		}
		for rowIndex, row := range sheet.Rows {
			rowPath := fmt.Sprintf("%s.rows[%d]", base, rowIndex)
			if len(row) != len(sheet.Columns) {
				add(rowPath, "invalid_value", fmt.Sprintf("行列数不一致：当前 %d 列，定义 %d 列", len(row), len(sheet.Columns)))
			}
			inlineCells += len(row)
			for columnIndex, value := range row {
				valuePath := fmt.Sprintf("%s[%d]", rowPath, columnIndex)
				if err := validateValue(value, columnFormat(sheet.Columns, columnIndex), sheet.Columns, columnIndex); err != nil {
					add(valuePath, "invalid_value", err.Error())
				}
			}
		}
		if sheet.CSVPath != "" {
			if err := validateRelativeAssetPath(sheet.CSVPath); err != nil {
				add(base+".csvPath", "invalid_path", "csvPath 必须是工作区内相对路径，不支持 URL、绝对路径或反斜杠")
			} else if !strings.EqualFold(path.Ext(sheet.CSVPath), ".csv") {
				add(base+".csvPath", "unsupported", "csvPath 只支持 .csv 文件")
			}
		}
	}
	if inlineCells > MaxInlineCells {
		issues = append(issues, Issue{Path: "workbook.sheets", Code: "too_large", Message: fmt.Sprintf("内联单元格总数最多 %d", MaxInlineCells)})
	}
	return issues
}

func columnFormat(columns []ColumnSpec, index int) string {
	if index < 0 || index >= len(columns) || columns[index].Format == "" {
		return "text"
	}
	return columns[index].Format
}

func validateValue(value Value, format string, columns []ColumnSpec, columnIndex int) error {
	if columnIndex < len(columns) && columns[columnIndex].Formula != "" && value.Kind != ValueNull {
		return errors.New("公式列的数据位置必须写 null")
	}
	switch value.Kind {
	case ValueNull:
		if columnIndex < len(columns) && columns[columnIndex].Formula != "" {
			return nil
		}
		return nil
	case ValueString:
		if utf16Units(value.Str) > MaxCellTextUnits {
			return errors.New("单元格文本超过 32,767 个 UTF-16 单元")
		}
		if format == "date" {
			if _, err := time.Parse("2006-01-02", value.Str); err != nil {
				return errors.New("日期必须是 YYYY-MM-DD")
			}
		}
		if oneOf(format, "int", "float", "currency", "percent") {
			return errors.New("数值列请使用 JSON 数字，不要把数字写成字符串")
		}
		return nil
	case ValueInt:
		if significantDigits(strconv.FormatInt(value.Int, 10)) > 15 {
			return errors.New("Excel 数值只有 15 位有效数字；长编号请写为字符串")
		}
		return nil
	case ValueFloat:
		if math.IsNaN(value.Float) || math.IsInf(value.Float, 0) {
			return errors.New("数值必须有限")
		}
		if significantDigits(strconv.FormatFloat(value.Float, 'g', -1, 64)) > 15 {
			return errors.New("Excel 数值只有 15 位有效数字；请减少精度或写为字符串")
		}
		return nil
	case ValueBool:
		return nil
	case ValueFormula:
		if columnIndex < len(columns) && columns[columnIndex].Formula != "" {
			return errors.New("公式列的数据位置必须写 null，不能再写显式公式对象")
		}
		return validateFormula(value.Formula)
	default:
		return errors.New("不支持的单元格值类型")
	}
}

func validateFormula(formula string) error {
	formula = strings.TrimSpace(formula)
	formula = strings.TrimPrefix(formula, "=")
	if formula == "" || strings.HasPrefix(formula, "=") {
		return errors.New("公式不能为空或包含重复前导等号")
	}
	formula = strings.ReplaceAll(formula, "{row}", "2")
	if utf16Units(formula) > MaxFormulaUnits {
		return errors.New("公式超过 8,192 个 UTF-16 单元")
	}
	runes := []rune(formula)
	depth := 0
	for index := 0; index < len(runes); {
		r := runes[index]
		if unicodeSpace(r) {
			index++
			continue
		}
		if r == '"' {
			index++
			closed := false
			for index < len(runes) {
				if runes[index] == '"' {
					if index+1 < len(runes) && runes[index+1] == '"' {
						index += 2
						continue
					}
					index++
					closed = true
					break
				}
				index++
			}
			if !closed {
				return errors.New("公式字符串字面量未闭合")
			}
			continue
		}
		if r == '\'' {
			end := index + 1
			for end < len(runes) {
				if runes[end] == '\'' {
					if end+1 < len(runes) && runes[end+1] == '\'' {
						end += 2
						continue
					}
					break
				}
				end++
			}
			if end >= len(runes) || end+1 >= len(runes) || runes[end+1] != '!' {
				return errors.New("公式本地工作表引用格式错误")
			}
			if strings.ContainsAny(string(runes[index+1:end]), "[]") {
				return errors.New("公式不允许外部工作簿或结构化引用")
			}
			index = end + 2
			continue
		}
		if isDigit(r) || (r == '.' && index+1 < len(runes) && isDigit(runes[index+1])) {
			index++
			for index < len(runes) && (isDigit(runes[index]) || runes[index] == '.') {
				index++
			}
			if index < len(runes) && (runes[index] == 'e' || runes[index] == 'E') {
				index++
				if index < len(runes) && (runes[index] == '+' || runes[index] == '-') {
					index++
				}
				for index < len(runes) && isDigit(runes[index]) {
					index++
				}
			}
			continue
		}
		if isLetter(r) || r == '_' || r == '$' {
			start := index
			for index < len(runes) && (isLetter(runes[index]) || isDigit(runes[index]) || runes[index] == '_' || runes[index] == '.' || runes[index] == '$') {
				index++
			}
			identifier := strings.ToUpper(string(runes[start:index]))
			next := index
			for next < len(runes) && unicodeSpace(runes[next]) {
				next++
			}
			if next < len(runes) && runes[next] == '(' {
				if _, ok := allowedFormulaFunctions[identifier]; !ok {
					return fmt.Errorf("公式函数 %s 不在安全白名单", identifier)
				}
				index = next + 1
				depth++
				continue
			}
			if next < len(runes) && runes[next] == '!' {
				index = next + 1
				continue
			}
			if identifier == "TRUE" || identifier == "FALSE" || cellReferencePattern.MatchString(identifier) {
				continue
			}
			if columnReferencePattern.MatchString(identifier) {
				continue
			}
			return fmt.Errorf("公式包含不支持的名称 %s", identifier)
		}
		if r == '(' {
			depth++
			index++
			continue
		}
		if r == ')' {
			depth--
			if depth < 0 {
				return errors.New("公式括号不匹配")
			}
			index++
			continue
		}
		if strings.ContainsRune(`+-*/^&%=<>(),:!`, r) {
			index++
			continue
		}
		return fmt.Errorf("公式包含禁用字符 %q", r)
	}
	if depth != 0 {
		return errors.New("公式括号不匹配")
	}
	return nil
}

func unicodeSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r'
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }

func isLetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func significantDigits(value string) int {
	value = strings.TrimLeft(value, "+-")
	if index := strings.IndexAny(value, "eE"); index >= 0 {
		value = value[:index]
	}
	value = strings.ReplaceAll(value, ".", "")
	value = strings.TrimLeft(value, "0")
	if value == "" {
		return 1
	}
	return len(value)
}

func utf16Units(value string) int {
	return len(utf16.Encode([]rune(value)))
}

func oneOf(value string, values ...string) bool {
	for _, candidate := range values {
		if value == candidate {
			return true
		}
	}
	return false
}

func validLinkScheme(value string) bool {
	if value == "" || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\x00\r\n\t") {
		return false
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return false
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
		return parsed.Host != ""
	case "mailto":
		return parsed.Opaque != ""
	default:
		return false
	}
}

func validateRelativeAssetPath(value string) error {
	if strings.TrimSpace(value) == "" || strings.Contains(value, `\`) || strings.ContainsRune(value, ':') || strings.ContainsRune(value, 0) || path.IsAbs(value) || filepath.IsAbs(value) || windowsVolumePattern.MatchString(value) {
		return errors.New("invalid relative asset path")
	}
	if !filepath.IsLocal(filepath.FromSlash(value)) {
		return errors.New("invalid relative asset path")
	}
	return nil
}

func normalizeAssetPath(value string) string {
	return path.Clean(strings.TrimSpace(value))
}

func collectAssetRefs(request RenderRequest, document *DocumentIR, workbook *WorkbookIR, deck *DeckIR) AssetRefs {
	refs := AssetRefs{}
	if request.Template != "" && !isBuiltinTemplate(request.Template) {
		refs.TemplatePath = normalizeAssetPath(request.Template)
	}
	seenImages := make(map[string]struct{})
	seenCSV := make(map[string]struct{})
	if document != nil {
		for _, block := range document.Blocks {
			if block.Type == "image" {
				value := normalizeAssetPath(block.Path)
				if _, exists := seenImages[value]; !exists {
					seenImages[value] = struct{}{}
					refs.ImagePaths = append(refs.ImagePaths, value)
				}
			}
		}
	}
	if deck != nil {
		for _, value := range deckImageRefs(deck) {
			if _, exists := seenImages[value]; !exists {
				seenImages[value] = struct{}{}
				refs.ImagePaths = append(refs.ImagePaths, value)
			}
		}
	}
	if workbook != nil {
		for _, sheet := range workbook.Sheets {
			if sheet.CSVPath == "" {
				continue
			}
			value := normalizeAssetPath(sheet.CSVPath)
			if _, exists := seenCSV[value]; !exists {
				seenCSV[value] = struct{}{}
				refs.CSVPaths = append(refs.CSVPaths, value)
			}
		}
	}
	return refs
}

func assetMap(assets []Asset, refs AssetRefs) (map[string]Asset, []Issue) {
	values := make(map[string]Asset, len(assets))
	var issues []Issue
	for _, asset := range assets {
		key := normalizeAssetPath(asset.Path)
		if err := validateRelativeAssetPath(key); err != nil {
			issues = append(issues, Issue{Path: "assets." + key, Code: "invalid_path", Message: "素材路径必须是工作区内相对路径"})
			continue
		}
		if _, exists := values[key]; exists {
			issues = append(issues, Issue{Path: "assets." + key, Code: "duplicate", Message: "素材路径重复"})
			continue
		}
		values[key] = asset
	}
	for _, required := range append(append([]string{}, refs.ImagePaths...), refs.CSVPaths...) {
		if _, exists := values[required]; !exists {
			issues = append(issues, Issue{Path: "assets." + required, Code: "missing_field", Message: "缺少渲染所需素材"})
		}
	}
	return values, issues
}

type csvBudget struct {
	Bytes int
	Rows  int
	Cells int
}

func validateAssets(ctx Context, assets []Asset, refs AssetRefs, document *DocumentIR, workbook *WorkbookIR, deck *DeckIR) (map[string]Asset, []Issue, error) {
	values, issues := assetMap(assets, refs)
	if len(issues) > 0 {
		return values, issues, validationError(issues...)
	}
	if err := checkContext(ctx); err != nil {
		return values, nil, err
	}
	imageCount, imageBytes := 0, 0
	if document != nil {
		for blockIndex, block := range document.Blocks {
			if block.Type != "image" {
				continue
			}
			imageCount++
			imageBytes += len(values[normalizeAssetPath(block.Path)].Bytes)
			if imageCount > MaxImages || imageBytes > MaxImageTotalBytes {
				issues = append(issues, Issue{Path: fmt.Sprintf("document.blocks[%d].path", blockIndex), Code: "too_large", Message: "图片引用数量或嵌入总字节超过上限"})
			}
		}
	}
	if deck != nil {
		for _, slide := range deck.Slides {
			for _, placeholder := range slide.Placeholders {
				if placeholder.ImagePath == "" {
					continue
				}
				imageCount++
				imageBytes += len(values[normalizeAssetPath(placeholder.ImagePath)].Bytes)
				if imageCount > MaxImages || imageBytes > MaxImageTotalBytes {
					issues = append(issues, Issue{Path: "deck", Code: "too_large", Message: "图片引用数量或嵌入总字节超过上限"})
				}
			}
		}
	}
	if len(issues) > 0 {
		return values, issues, validationError(issues...)
	}
	decodedPixels := make(map[string]int, len(refs.ImagePaths))
	totalPixels := int64(0)
	for _, imagePath := range refs.ImagePaths {
		if err := checkContext(ctx); err != nil {
			return values, issues, err
		}
		asset := values[imagePath]
		if len(asset.Bytes) > MaxImageBytes {
			issues = append(issues, Issue{Path: "assets." + imagePath, Code: "too_large", Message: "单张图片超过 10 MiB"})
			continue
		}
		config, format, err := image.DecodeConfig(bytes.NewReader(asset.Bytes))
		if err != nil || (format != "png" && format != "jpeg") {
			issues = append(issues, Issue{Path: "assets." + imagePath, Code: "invalid_asset", Message: "图片必须是有效的 PNG/JPEG"})
			continue
		}
		configPixels := int64(config.Width) * int64(config.Height)
		if config.Width <= 0 || config.Height <= 0 || configPixels > MaxImagePixels {
			issues = append(issues, Issue{Path: "assets." + imagePath, Code: "too_large", Message: "图片像素超过 2,000 万上限"})
			continue
		}
		if totalPixels+configPixels > MaxImageTotalPixels {
			issues = append(issues, Issue{Path: "assets." + imagePath, Code: "too_large", Message: "图片解码总像素超过上限"})
			continue
		}
		decoded, _, err := image.Decode(bytes.NewReader(asset.Bytes))
		if err != nil {
			issues = append(issues, Issue{Path: "assets." + imagePath, Code: "invalid_asset", Message: "图片内容损坏或截断"})
			continue
		}
		decodedPixels[imagePath] = decoded.Bounds().Dx() * decoded.Bounds().Dy()
		totalPixels += configPixels
	}
	if document != nil {
		imagePixels := 0
		for blockIndex, block := range document.Blocks {
			if block.Type != "image" {
				continue
			}
			imagePixels += decodedPixels[normalizeAssetPath(block.Path)]
			if imagePixels > MaxImageTotalPixels {
				issues = append(issues, Issue{Path: fmt.Sprintf("document.blocks[%d].path", blockIndex), Code: "too_large", Message: "图片解码总像素超过上限"})
			}
		}
	}
	if deck != nil {
		imagePixels := 0
		for _, slide := range deck.Slides {
			for _, placeholder := range slide.Placeholders {
				if placeholder.ImagePath == "" {
					continue
				}
				imagePixels += decodedPixels[normalizeAssetPath(placeholder.ImagePath)]
				if imagePixels > MaxImageTotalPixels {
					issues = append(issues, Issue{Path: "deck", Code: "too_large", Message: "图片解码总像素超过上限"})
				}
			}
		}
	}
	if workbook != nil {
		for _, sheet := range workbook.Sheets {
			if sheet.CSVPath == "" {
				continue
			}
			asset := values[normalizeAssetPath(sheet.CSVPath)]
			if len(asset.Bytes) > MaxCSVFileBytes {
				issues = append(issues, Issue{Path: "workbook.csv." + sheet.CSVPath, Code: "too_large", Message: "单个 CSV 超过 20 MiB"})
			}
		}
	}
	if len(issues) > 0 {
		return values, issues, validationError(issues...)
	}
	return values, nil, nil
}

// Context 是 docgen 内部使用的最小取消接口，避免渲染器直接依赖运行时上下文实现。
type Context interface {
	Err() error
}

func parseCSVSnapshot(ctx Context, asset Asset, sheet SheetSpec) (csvBudget, error) {
	budget := csvBudget{Bytes: len(asset.Bytes)}
	if !utf8.Valid(asset.Bytes) {
		return budget, errors.New("CSV 必须是有效 UTF-8")
	}
	data := asset.Bytes
	if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		data = data[3:]
	}
	reader := csv.NewReader(bufio.NewReader(bytes.NewReader(data)))
	reader.FieldsPerRecord = len(sheet.Columns)
	reader.ReuseRecord = true
	startRow := sheet.firstDataRow()
	rowNumber := 0
	for {
		if err := checkContext(ctx); err != nil {
			return budget, err
		}
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return budget, fmt.Errorf("CSV 第 %d 行: %w", rowNumber+1, err)
		}
		rowNumber++
		if sheet.headerEnabled() && rowNumber == 1 {
			continue
		}
		for columnIndex, raw := range record {
			if _, err := parseCSVValue(raw, columnFormat(sheet.Columns, columnIndex)); err != nil {
				columnName := ""
				if columnIndex < len(sheet.Columns) {
					columnName = sheet.Columns[columnIndex].Title
				}
				return budget, fmt.Errorf("CSV 第 %d 行第 %d 列(%s): %w", rowNumber, columnIndex+1, columnName, err)
			}
		}
		budget.Rows++
		budget.Cells += len(record)
		if budget.Rows > MaxCSVRows {
			return budget, errors.New("CSV 超过 200,000 行上限")
		}
		if budget.Rows > 1048576-startRow+1 {
			return budget, errors.New("CSV 超过 Excel 行数上限")
		}
	}
	return budget, nil
}

func parseCSVValue(raw, format string) (any, error) {
	switch format {
	case "text":
		if utf16Units(raw) > MaxCellTextUnits {
			return nil, errors.New("单元格文本超过 32,767 个 UTF-16 单元")
		}
		return raw, nil
	case "int":
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return nil, errors.New("必须是十进制整数")
		}
		if significantDigits(strconv.FormatInt(value, 10)) > 15 {
			return nil, errors.New("Excel 数值只有 15 位有效数字；长编号请按文本列处理")
		}
		return value, nil
	case "float", "currency", "percent":
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, errors.New("必须是有限数字")
		}
		if significantDigits(strconv.FormatFloat(value, 'g', -1, 64)) > 15 {
			return nil, errors.New("Excel 数值只有 15 位有效数字")
		}
		return value, nil
	case "date":
		value, err := time.Parse("2006-01-02", raw)
		if err != nil {
			return nil, errors.New("日期必须是 YYYY-MM-DD")
		}
		return value, nil
	default:
		return nil, errors.New("不支持的列格式")
	}
}

func validateCSVBudgets(ctx Context, workbook *WorkbookIR, values map[string]Asset) (csvBudget, error) {
	total := csvBudget{}
	seenBytes := make(map[string]int)
	for _, sheet := range workbook.Sheets {
		if sheet.CSVPath == "" {
			continue
		}
		assetPath := normalizeAssetPath(sheet.CSVPath)
		asset := values[assetPath]
		budget, err := parseCSVSnapshot(ctx, asset, sheet)
		if err != nil {
			return total, fmt.Errorf("工作表 %s: %w", sheet.Name, err)
		}
		if _, seen := seenBytes[assetPath]; !seen {
			total.Bytes += budget.Bytes
			seenBytes[assetPath] = budget.Bytes
		}
		total.Rows += budget.Rows
		total.Cells += budget.Cells
		if total.Bytes > MaxCSVTotalBytes || total.Rows > MaxCSVTotalRows || total.Cells > MaxCSVTotalCells {
			return total, errors.New("工作簿 CSV 总字节、行数或单元格数超过上限")
		}
	}
	return total, nil
}

func sanitizeXMLText(value string) string {
	return strings.Map(func(r rune) rune {
		if r == 0 || (r >= 1 && r <= 8) || r == 11 || r == 12 || (r >= 14 && r <= 31) {
			return -1
		}
		return r
	}, value)
}

func outputTooLarge(data []byte) bool { return len(data) > MaxOutputBytes }
