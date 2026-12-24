package docgen

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
)

const xlsxInlineStreamThreshold = 5000

type xlsxStylePool struct {
	header int
	data   map[string][][]int
}

type xlsxCSVRenderBudget struct {
	csvBudget
	seenBytes map[string]struct{}
}

type xlsxFormulaSample struct {
	cell    string
	formula string
}

type xlsxSampleCell struct {
	cell    string
	value   string
	formula string
}

type xlsxSheetInspection struct {
	dataRows       int
	samples        map[int][]xlsxSampleCell
	formulas       map[string]string
	formulaSamples []xlsxFormulaSample
}

func renderXLSX(ctx context.Context, req RenderRequest, workbook *WorkbookIR, theme Theme, assets map[string]Asset) (*Output, error) {
	if issues := validateXLSXForRender(workbook); len(issues) > 0 {
		return nil, validationError(issues...)
	}
	if err := validateXLSXAssets(ctx, workbook, assets); err != nil {
		return nil, err
	}
	// Engine 已做过同一层预算校验；renderer 再完整扫描快照，既保留独立防线，也提前取得各表行数供流式筛选使用。
	csvCounts, err := validateXLSXCSVForRender(ctx, workbook, assets)
	if err != nil {
		return nil, err
	}

	f := excelize.NewFile()
	closed := false
	defer func() {
		if !closed {
			_ = f.Close()
		}
	}()

	styles, err := newXLSXStylePool(f, theme, workbook)
	if err != nil {
		return nil, renderError("create XLSX styles", err)
	}
	if err := prepareXLSXSheets(f, workbook); err != nil {
		return nil, renderError("create XLSX sheets", err)
	}
	calcMode := "auto"
	fullCalc := true
	if err := f.SetCalcProps(&excelize.CalcPropsOptions{CalcMode: &calcMode, FullCalcOnLoad: &fullCalc}); err != nil {
		return nil, renderError("set XLSX calculation properties", err)
	}

	inspections := make([]xlsxSheetInspection, len(workbook.Sheets))
	stats := map[string]int{"sheets": len(workbook.Sheets), "styles": len(styles.headerIDs())}
	csvTotals := xlsxCSVRenderBudget{seenBytes: make(map[string]struct{})}
	for sheetIndex := range workbook.Sheets {
		if err := checkContext(ctx); err != nil {
			return nil, err
		}
		sheet := &workbook.Sheets[sheetIndex]
		inspection := xlsxSheetInspection{
			samples:  make(map[int][]xlsxSampleCell),
			formulas: make(map[string]string),
		}
		if sheet.CSVPath != "" {
			err = renderXLSXCSVSheet(ctx, f, sheet, styles, &inspection, assets, csvCounts[sheetIndex], &csvTotals)
		} else {
			err = renderXLSXInlineSheet(ctx, f, sheet, styles, &inspection)
		}
		if err != nil {
			return nil, err
		}
		inspections[sheetIndex] = inspection
		stats["rows"] += inspection.dataRows
		stats["cells"] += len(sheet.Columns) * (inspection.dataRows + 1)
		stats["formulas"] += len(inspection.formulas)
		if sheet.CSVPath != "" {
			stats["csvCells"] += inspection.dataRows * len(sheet.Columns)
		}
	}
	stats["csvBytes"] = csvTotals.Bytes

	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		return nil, renderError("serialize XLSX workbook", err)
	}
	if err := f.Close(); err != nil {
		return nil, renderError("close XLSX workbook", err)
	}
	closed = true
	if outputTooLarge(buf.Bytes()) {
		return nil, renderError("output exceeds 150 MiB", nil)
	}
	inspectedStats, err := inspectXLSX(ctx, buf.Bytes(), workbook, inspections)
	if err != nil {
		return nil, err
	}
	for key, value := range inspectedStats {
		stats[key] = value
	}
	return &Output{
		Bytes:  buf.Bytes(),
		Format: FormatXLSX,
		Report: Report{
			RequestedFormat: string(req.Format),
			ActualFormat:    string(FormatXLSX),
			Renderer:        "builtin-xlsx",
			Stats:           stats,
		},
	}, nil
}

func (p xlsxStylePool) headerIDs() []int {
	seen := map[int]struct{}{p.header: {}}
	ids := []int{p.header}
	for _, sheet := range p.data {
		for _, variants := range sheet {
			for _, id := range variants {
				if _, ok := seen[id]; ok {
					continue
				}
				seen[id] = struct{}{}
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func newXLSXStylePool(f *excelize.File, theme Theme, workbook *WorkbookIR) (xlsxStylePool, error) {
	pool := xlsxStylePool{data: make(map[string][][]int, len(workbook.Sheets))}
	fontSize := float64(theme.BodySizeHalf) / 2
	if fontSize == 0 {
		fontSize = 10.5
	}
	fontName := theme.BodyFont
	if fontName == "" {
		fontName = "Calibri"
	}
	newStyle := func(style excelize.Style) (int, error) {
		id, err := f.NewStyle(&style)
		if err != nil {
			return 0, err
		}
		return id, nil
	}
	headerColor := theme.HeadingColor
	if headerColor == "" {
		headerColor = "1F2937"
	}
	headerFill := theme.TableHeader
	if headerFill == "" {
		headerFill = "EEF2F7"
	}
	var err error
	pool.header, err = newStyle(xlsxBaseStyle(fontName, fontSize, headerColor, headerFill, true, ""))
	if err != nil {
		return pool, err
	}
	stripe := theme.TableStripe
	if stripe == "" {
		stripe = "F8FAFC"
	}
	formats := []string{"text", "int", "float", "currency", "percent", "date"}
	for _, sheet := range workbook.Sheets {
		pool.data[sheet.Name] = make([][]int, len(sheet.Columns))
		for columnIndex := range sheet.Columns {
			format := columnFormat(sheet.Columns, columnIndex)
			if !oneOf(format, formats...) {
				format = "text"
			}
			pool.data[sheet.Name][columnIndex] = make([]int, 2)
			for variant, fill := range []string{"", stripe} {
				pool.data[sheet.Name][columnIndex][variant], err = newStyle(xlsxBaseStyle(fontName, fontSize, "111827", fill, false, xlsxNumberFormat(format)))
				if err != nil {
					return pool, err
				}
			}
		}
	}
	return pool, nil
}

func xlsxBaseStyle(font string, size float64, color, fill string, header bool, numberFormat string) excelize.Style {
	style := excelize.Style{
		Font:      &excelize.Font{Family: font, Size: size, Bold: header, Color: color},
		Alignment: &excelize.Alignment{Vertical: "center", WrapText: header},
		Border:    []excelize.Border{{Type: "left", Color: "D1D5DB", Style: 1}, {Type: "right", Color: "D1D5DB", Style: 1}, {Type: "top", Color: "D1D5DB", Style: 1}, {Type: "bottom", Color: "D1D5DB", Style: 1}},
	}
	if fill != "" {
		style.Fill = excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{fill}}
	}
	if numberFormat != "" {
		style.CustomNumFmt = &numberFormat
	}
	return style
}

func xlsxNumberFormat(format string) string {
	switch format {
	case "int":
		return "#,##0"
	case "float", "currency":
		return "#,##0.00"
	case "percent":
		return "0.00%"
	case "date":
		return "yyyy-mm-dd"
	default:
		return ""
	}
}

func (p xlsxStylePool) styleID(sheet string, column, dataRow int) int {
	columns := p.data[sheet]
	if column < 0 || column >= len(columns) {
		return p.header
	}
	return columns[column][dataRow%2]
}

func prepareXLSXSheets(f *excelize.File, workbook *WorkbookIR) error {
	placeholder := "__walle_default__"
	for suffix := 1; ; suffix++ {
		collision := false
		for _, sheet := range workbook.Sheets {
			if strings.EqualFold(sheet.Name, placeholder) {
				collision = true
				break
			}
		}
		if !collision {
			break
		}
		placeholder = fmt.Sprintf("__walle_default_%d__", suffix)
	}
	renamed := false
	for _, sheet := range workbook.Sheets {
		if strings.EqualFold(sheet.Name, "Sheet1") {
			if err := f.SetSheetName("Sheet1", placeholder); err != nil {
				return err
			}
			renamed = true
			break
		}
	}
	for _, sheet := range workbook.Sheets {
		if _, err := f.NewSheet(sheet.Name); err != nil {
			return err
		}
	}
	if renamed {
		if err := f.DeleteSheet(placeholder); err != nil {
			return err
		}
	} else if err := f.DeleteSheet("Sheet1"); err != nil {
		return err
	}
	index, err := f.GetSheetIndex(workbook.Sheets[0].Name)
	if err != nil {
		return err
	}
	f.SetActiveSheet(index)
	return nil
}

func renderXLSXInlineSheet(ctx context.Context, f *excelize.File, sheet *SheetSpec, styles xlsxStylePool, inspection *xlsxSheetInspection) error {
	startRow := sheet.firstDataRow()
	if err := configureXLSXSheet(f, sheet, startRow); err != nil {
		return err
	}
	hasFormula := sheetHasFormula(sheet)
	cellCount := len(sheet.Rows) * len(sheet.Columns)
	streaming := !hasFormula && cellCount > xlsxInlineStreamThreshold
	if streaming {
		if err := finishXLSXSheet(f, sheet, startRow, len(sheet.Rows)); err != nil {
			return err
		}
		if err := writeXLSXInlineStream(ctx, f, sheet, styles, inspection, startRow); err != nil {
			return err
		}
	} else if err := writeXLSXInlineCells(ctx, f, sheet, styles, inspection, startRow); err != nil {
		return err
	}
	if !streaming {
		return finishXLSXSheet(f, sheet, startRow, inspection.dataRows)
	}
	return nil
}

func sheetHasFormula(sheet *SheetSpec) bool {
	for _, column := range sheet.Columns {
		if column.Formula != "" {
			return true
		}
	}
	for _, row := range sheet.Rows {
		for _, value := range row {
			if value.Kind == ValueFormula {
				return true
			}
		}
	}
	return false
}

func writeXLSXInlineCells(ctx context.Context, f *excelize.File, sheet *SheetSpec, styles xlsxStylePool, inspection *xlsxSheetInspection, startRow int) error {
	headerRow := startRow - 1
	for columnIndex, column := range sheet.Columns {
		cell, err := xlsxCellName(columnIndex, headerRow)
		if err != nil {
			return err
		}
		if err := f.SetCellStr(sheet.Name, cell, sanitizeXMLText(column.Title)); err != nil {
			return renderError("write XLSX header", err)
		}
		if err := f.SetCellStyle(sheet.Name, cell, cell, styles.header); err != nil {
			return renderError("style XLSX header", err)
		}
	}
	for rowIndex, row := range sheet.Rows {
		if err := checkContext(ctx); err != nil {
			return err
		}
		excelRow := startRow + rowIndex
		for columnIndex := range sheet.Columns {
			if (rowIndex*len(sheet.Columns)+columnIndex)%64 == 0 {
				if err := checkContext(ctx); err != nil {
					return err
				}
			}
			value := Value{Kind: ValueNull}
			if columnIndex < len(row) {
				value = row[columnIndex]
			}
			cell, err := xlsxCellName(columnIndex, excelRow)
			if err != nil {
				return err
			}
			styleID := styles.styleID(sheet.Name, columnIndex, rowIndex)
			formula := ""
			if sheet.Columns[columnIndex].Formula != "" {
				if value.Kind != ValueNull {
					return xlsxValidationError(sheet, rowIndex, columnIndex, "invalid_value", "公式列的数据位置必须写 null")
				}
				formula, err = normalizeXLSXFormula(sheet.Columns[columnIndex].Formula, excelRow, true)
			} else if value.Kind == ValueFormula {
				formula, err = normalizeXLSXFormula(value.Formula, excelRow, false)
			} else {
				var typed any
				typed, err = xlsxInlineTypedValue(value, columnFormat(sheet.Columns, columnIndex))
				if err != nil {
					return xlsxCellError(sheet, rowIndex, columnIndex, err)
				}
				if err := writeXLSXTypedCell(f, sheet.Name, cell, typed, styleID); err != nil {
					return renderError("write XLSX cell", err)
				}
				captureXLSXSample(inspection, rowIndex, len(sheet.Rows), cell, typed, "")
			}
			if err != nil {
				return xlsxCellError(sheet, rowIndex, columnIndex, err)
			}
			if formula != "" {
				if err := f.SetCellFormula(sheet.Name, cell, formula); err != nil {
					return renderError("write XLSX formula", err)
				}
				if err := f.SetCellStyle(sheet.Name, cell, cell, styleID); err != nil {
					return renderError("style XLSX formula", err)
				}
				recordXLSXFormula(inspection, cell, formula)
				captureXLSXSample(inspection, rowIndex, len(sheet.Rows), cell, nil, formula)
			}
		}
	}
	inspection.dataRows = len(sheet.Rows)
	return nil
}

func writeXLSXInlineStream(ctx context.Context, f *excelize.File, sheet *SheetSpec, styles xlsxStylePool, inspection *xlsxSheetInspection, startRow int) error {
	sw, err := f.NewStreamWriter(sheet.Name)
	if err != nil {
		return renderError("create XLSX stream writer", err)
	}
	header := make([]any, len(sheet.Columns))
	for columnIndex := range sheet.Columns {
		header[columnIndex] = excelize.Cell{StyleID: styles.header, Value: sanitizeXMLText(sheet.Columns[columnIndex].Title)}
	}
	if err := sw.SetRow(fmt.Sprintf("A%d", startRow-1), header); err != nil {
		return renderError("stream XLSX header", err)
	}
	for rowIndex, row := range sheet.Rows {
		if err := checkContext(ctx); err != nil {
			return err
		}
		values := make([]any, len(sheet.Columns))
		for columnIndex := range sheet.Columns {
			if (rowIndex*len(sheet.Columns)+columnIndex)%64 == 0 {
				if err := checkContext(ctx); err != nil {
					return err
				}
			}
			value := Value{Kind: ValueNull}
			if columnIndex < len(row) {
				value = row[columnIndex]
			}
			typed, err := xlsxInlineTypedValue(value, columnFormat(sheet.Columns, columnIndex))
			if err != nil {
				return xlsxCellError(sheet, rowIndex, columnIndex, err)
			}
			values[columnIndex] = excelize.Cell{StyleID: styles.styleID(sheet.Name, columnIndex, rowIndex), Value: typed}
			cell, err := xlsxCellName(columnIndex, startRow+rowIndex)
			if err != nil {
				return err
			}
			captureXLSXSample(inspection, rowIndex, len(sheet.Rows), cell, typed, "")
		}
		if err := sw.SetRow(fmt.Sprintf("A%d", startRow+rowIndex), values); err != nil {
			return renderError("stream XLSX row", err)
		}
	}
	if err := sw.Flush(); err != nil {
		return renderError("flush XLSX stream writer", err)
	}
	inspection.dataRows = len(sheet.Rows)
	return nil
}

func renderXLSXCSVSheet(ctx context.Context, f *excelize.File, sheet *SheetSpec, styles xlsxStylePool, inspection *xlsxSheetInspection, assets map[string]Asset, expectedRows int, totals *xlsxCSVRenderBudget) error {
	startRow := sheet.firstDataRow()
	if startRow-1 > excelize.TotalRows {
		return xlsxValidationError(sheet, 0, 0, "out_of_range", "startRow 超过 Excel 行数上限")
	}
	if err := configureXLSXSheet(f, sheet, startRow); err != nil {
		return err
	}
	if err := finishXLSXSheet(f, sheet, startRow, expectedRows); err != nil {
		return err
	}
	asset := assets[normalizeAssetPath(sheet.CSVPath)]
	sw, err := f.NewStreamWriter(sheet.Name)
	if err != nil {
		return renderError("create XLSX CSV stream writer", err)
	}
	header := make([]any, len(sheet.Columns))
	for columnIndex := range sheet.Columns {
		header[columnIndex] = excelize.Cell{StyleID: styles.header, Value: sanitizeXMLText(sheet.Columns[columnIndex].Title)}
	}
	if err := sw.SetRow(fmt.Sprintf("A%d", startRow-1), header); err != nil {
		return renderError("stream XLSX CSV header", err)
	}
	reader, err := newXLSXCSVReader(asset, *sheet)
	if err != nil {
		return validationError(Issue{Path: "workbook.csv", Code: "invalid_asset", Message: err.Error()})
	}
	rowNumber := 0
	for {
		if err := checkContext(ctx); err != nil {
			return err
		}
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return validationError(Issue{Path: "workbook.csv", Code: "invalid_asset", Message: fmt.Sprintf("csvPath %q 第 %d 行: %v", sheet.CSVPath, rowNumber+1, err)})
		}
		rowNumber++
		if sheet.headerEnabled() && rowNumber == 1 {
			continue
		}
		if inspection.dataRows >= excelize.TotalRows-(startRow-1) {
			return validationError(Issue{Path: "workbook.csv", Code: "too_large", Message: "CSV 超过 Excel 行数上限"})
		}
		values := make([]any, len(sheet.Columns))
		for columnIndex, raw := range record {
			typed, err := parseCSVValue(raw, columnFormat(sheet.Columns, columnIndex))
			if err != nil {
				return validationError(Issue{Path: "workbook.csv", Code: "invalid_asset", Message: fmt.Sprintf("csvPath %q 第 %d 行第 %d 列(%s): %v", sheet.CSVPath, rowNumber, columnIndex+1, sheet.Columns[columnIndex].Title, err)})
			}
			if text, ok := typed.(string); ok {
				typed = sanitizeXMLText(text)
			}
			values[columnIndex] = excelize.Cell{StyleID: styles.styleID(sheet.Name, columnIndex, inspection.dataRows), Value: typed}
			cell, err := xlsxCellName(columnIndex, startRow+inspection.dataRows)
			if err != nil {
				return err
			}
			captureXLSXSample(inspection, inspection.dataRows, -1, cell, typed, "")
		}
		if err := sw.SetRow(fmt.Sprintf("A%d", startRow+inspection.dataRows), values); err != nil {
			return renderError("stream XLSX CSV row", err)
		}
		inspection.dataRows++
		totals.Rows++
		totals.Cells += len(record)
		if inspection.dataRows > MaxCSVRows || totals.Rows > MaxCSVTotalRows || totals.Cells > MaxCSVTotalCells {
			return validationError(Issue{Path: "workbook.csv", Code: "too_large", Message: "工作簿 CSV 总行数或单元格数超过上限"})
		}
	}
	if err := sw.Flush(); err != nil {
		return renderError("flush XLSX CSV stream writer", err)
	}
	if inspection.dataRows != expectedRows {
		return renderError("CSV row count changed between validation and rendering", nil)
	}
	csvPath := normalizeAssetPath(sheet.CSVPath)
	if _, counted := totals.seenBytes[csvPath]; !counted {
		totals.Bytes += len(asset.Bytes)
		totals.seenBytes[csvPath] = struct{}{}
		if totals.Bytes > MaxCSVTotalBytes {
			return validationError(Issue{Path: "workbook.csv", Code: "too_large", Message: "工作簿 CSV 总字节超过上限"})
		}
	}
	return nil
}

func newXLSXCSVReader(asset Asset, sheet SheetSpec) (*csv.Reader, error) {
	if !utf8.Valid(asset.Bytes) {
		return nil, errors.New("CSV 必须是有效 UTF-8")
	}
	data := asset.Bytes
	if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		data = data[3:]
	}
	reader := csv.NewReader(bufio.NewReader(bytes.NewReader(data)))
	reader.FieldsPerRecord = len(sheet.Columns)
	reader.ReuseRecord = true
	return reader, nil
}

func validateXLSXCSVForRender(ctx context.Context, workbook *WorkbookIR, assets map[string]Asset) ([]int, error) {
	counts := make([]int, len(workbook.Sheets))
	total := csvBudget{}
	seenBytes := make(map[string]struct{})
	for sheetIndex, sheet := range workbook.Sheets {
		if sheet.CSVPath == "" {
			continue
		}
		asset := assets[normalizeAssetPath(sheet.CSVPath)]
		reader, err := newXLSXCSVReader(asset, sheet)
		if err != nil {
			return nil, validationError(Issue{Path: "workbook.csv", Code: "invalid_asset", Message: err.Error()})
		}
		rowNumber := 0
		for {
			if err := checkContext(ctx); err != nil {
				return nil, err
			}
			record, err := reader.Read()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, validationError(Issue{Path: "workbook.csv", Code: "invalid_asset", Message: fmt.Sprintf("csvPath %q 第 %d 行: %v", sheet.CSVPath, rowNumber+1, err)})
			}
			rowNumber++
			if sheet.headerEnabled() && rowNumber == 1 {
				continue
			}
			for columnIndex, raw := range record {
				if _, err := parseCSVValue(raw, columnFormat(sheet.Columns, columnIndex)); err != nil {
					return nil, validationError(Issue{Path: "workbook.csv", Code: "invalid_asset", Message: fmt.Sprintf("csvPath %q 第 %d 行第 %d 列(%s): %v", sheet.CSVPath, rowNumber, columnIndex+1, sheet.Columns[columnIndex].Title, err)})
				}
			}
			counts[sheetIndex]++
			if counts[sheetIndex] > MaxCSVRows {
				return nil, validationError(Issue{Path: "workbook.csv", Code: "too_large", Message: "CSV 超过 200,000 行上限"})
			}
			if counts[sheetIndex] > excelize.TotalRows-(sheet.firstDataRow()-1) {
				return nil, validationError(Issue{Path: "workbook.csv", Code: "too_large", Message: "CSV 超过 Excel 行数上限"})
			}
		}
		csvPath := normalizeAssetPath(sheet.CSVPath)
		if _, counted := seenBytes[csvPath]; !counted {
			total.Bytes += len(asset.Bytes)
			seenBytes[csvPath] = struct{}{}
		}
		total.Rows += counts[sheetIndex]
		total.Cells += counts[sheetIndex] * len(sheet.Columns)
		if total.Bytes > MaxCSVTotalBytes {
			return nil, validationError(Issue{Path: "workbook.csv", Code: "too_large", Message: "工作簿 CSV 总字节超过上限"})
		}
		if total.Rows > MaxCSVTotalRows {
			return nil, validationError(Issue{Path: "workbook.csv", Code: "too_large", Message: "工作簿 CSV 总行数超过上限"})
		}
		if total.Cells > MaxCSVTotalCells {
			return nil, validationError(Issue{Path: "workbook.csv", Code: "too_large", Message: "工作簿 CSV 总单元格数超过上限"})
		}
	}
	return counts, nil
}

func configureXLSXSheet(f *excelize.File, sheet *SheetSpec, startRow int) error {
	for columnIndex, column := range sheet.Columns {
		width := column.Width
		if width == 0 {
			width = 16
		}
		letter, err := excelize.ColumnNumberToName(columnIndex + 1)
		if err != nil {
			return err
		}
		if err := f.SetColWidth(sheet.Name, letter, letter, width); err != nil {
			return renderError("set XLSX column width", err)
		}
	}
	paperSize := 9
	orientation := "portrait"
	if len(sheet.Columns) >= 8 {
		orientation = "landscape"
	}
	if err := f.SetPageLayout(sheet.Name, &excelize.PageLayoutOptions{Size: &paperSize, Orientation: &orientation}); err != nil {
		return renderError("set XLSX page layout", err)
	}
	if sheet.freezeEnabled() && startRow-1 <= excelize.TotalRows {
		if err := f.SetPanes(sheet.Name, &excelize.Panes{Freeze: true, Split: false, YSplit: startRow - 1, TopLeftCell: fmt.Sprintf("A%d", startRow), ActivePane: "bottomLeft"}); err != nil {
			return renderError("freeze XLSX header", err)
		}
	}
	return nil
}

func finishXLSXSheet(f *excelize.File, sheet *SheetSpec, startRow, dataRows int) error {
	if dataRows == 0 || !sheet.filterEnabled() {
		return nil
	}
	lastColumn, err := excelize.ColumnNumberToName(len(sheet.Columns))
	if err != nil {
		return err
	}
	rangeRef := fmt.Sprintf("A%d:%s%d", startRow-1, lastColumn, startRow+dataRows-1)
	if err := f.AutoFilter(sheet.Name, rangeRef, nil); err != nil {
		return renderError("set XLSX auto filter", err)
	}
	return nil
}

func writeXLSXTypedCell(f *excelize.File, sheet, cell string, value any, styleID int) error {
	var err error
	switch typed := value.(type) {
	case string:
		err = f.SetCellStr(sheet, cell, sanitizeXMLText(typed))
	case int64:
		// v2.11.1 的整数入口是 SetCellInt，避免经过字符串自动判型。
		err = f.SetCellInt(sheet, cell, typed)
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return errors.New("数值必须有限")
		}
		err = f.SetCellFloat(sheet, cell, typed, -1, 64)
	case bool:
		err = f.SetCellBool(sheet, cell, typed)
	case time.Time:
		// v2.11.1 的 SetCellDefault 只接受字符串；time.Time 分支显式走 SetCellValue 的日期序列写入。
		err = f.SetCellValue(sheet, cell, typed)
	case nil:
		// 显式写空串以保留末尾 null 数据行，供回读迭代器核对逻辑行数。
		err = f.SetCellStr(sheet, cell, "")
	default:
		return fmt.Errorf("不支持的单元格值类型 %T", value)
	}
	if err != nil {
		return err
	}
	return f.SetCellStyle(sheet, cell, cell, styleID)
}

func xlsxInlineTypedValue(value Value, format string) (any, error) {
	switch value.Kind {
	case ValueNull:
		return nil, nil
	case ValueString:
		if format == "date" {
			parsed, err := time.Parse("2006-01-02", value.Str)
			if err != nil {
				return nil, errors.New("日期必须是 YYYY-MM-DD")
			}
			return parsed, nil
		}
		return sanitizeXMLText(value.Str), nil
	case ValueInt:
		return value.Int, nil
	case ValueFloat:
		if math.IsNaN(value.Float) || math.IsInf(value.Float, 0) {
			return nil, errors.New("数值必须有限")
		}
		return value.Float, nil
	case ValueBool:
		return value.Bool, nil
	default:
		return nil, errors.New("公式必须经过显式公式入口写入")
	}
}

func normalizeXLSXFormula(formula string, row int, template bool) (string, error) {
	normalized := strings.TrimSpace(formula)
	normalized = strings.TrimPrefix(normalized, "=")
	if strings.HasPrefix(normalized, "=") {
		return "", errors.New("公式只能包含一个前导 =")
	}
	if template {
		normalized = strings.ReplaceAll(normalized, "{row}", strconv.Itoa(row))
	}
	if normalized == "" {
		return "", errors.New("公式不能为空")
	}
	if utf16Units(normalized) > MaxFormulaUnits {
		return "", errors.New("公式超过 8,192 个 UTF-16 单元")
	}
	if err := validateFormula(normalized); err != nil {
		return "", err
	}
	return normalized, nil
}

func captureXLSXSample(inspection *xlsxSheetInspection, rowIndex, totalRows int, cell string, value any, formula string) {
	if totalRows < 0 {
		// CSV 总数预检已知但此处仍只保留首两行与当前末行，避免为自验累积二维样本。
		if rowIndex > 2 {
			delete(inspection.samples, rowIndex-1)
		}
	} else if rowIndex != 0 && rowIndex != totalRows-1 && rowIndex != totalRows/2 {
		return
	}
	inspection.samples[rowIndex] = append(inspection.samples[rowIndex], xlsxSampleCell{cell: cell, value: xlsxRawValue(value), formula: formula})
}

func recordXLSXFormula(inspection *xlsxSheetInspection, cell, formula string) {
	inspection.formulas[cell] = formula
	if len(inspection.formulaSamples) < 8 {
		inspection.formulaSamples = append(inspection.formulaSamples, xlsxFormulaSample{cell: cell, formula: formula})
	}
}

func xlsxRawValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case bool:
		if typed {
			return "1"
		}
		return "0"
	case time.Time:
		return strconv.FormatFloat(xlsxExcelSerial(typed), 'f', -1, 64)
	default:
		return ""
	}
}

func xlsxExcelSerial(value time.Time) float64 {
	minimum := time.Date(1899, time.December, 31, 0, 0, 0, 0, time.UTC)
	if value.Before(minimum) {
		return 0
	}
	serial := value.Sub(minimum).Hours() / 24
	if value.After(time.Date(1900, time.March, 1, 0, 0, 0, 0, time.UTC).Add(-time.Nanosecond)) {
		serial++
	}
	return serial
}

func xlsxCellName(column, row int) (string, error) {
	cell, err := excelize.CoordinatesToCellName(column+1, row)
	if err != nil {
		return "", renderError("resolve XLSX cell coordinate", err)
	}
	return cell, nil
}

func validateXLSXForRender(workbook *WorkbookIR) []Issue {
	if workbook == nil {
		return []Issue{{Path: "workbook", Code: "invalid_type", Message: "workbook 必须是对象"}}
	}
	return validateWorkbook(workbook)
}

func validateXLSXAssets(ctx context.Context, workbook *WorkbookIR, assets map[string]Asset) error {
	for _, sheet := range workbook.Sheets {
		if sheet.CSVPath == "" {
			continue
		}
		if err := validateRelativeAssetPath(sheet.CSVPath); err != nil {
			return validationError(Issue{Path: "workbook.csv", Code: "invalid_path", Message: "csvPath 必须是工作区内相对路径"})
		}
		asset, ok := assets[normalizeAssetPath(sheet.CSVPath)]
		if !ok {
			return validationError(Issue{Path: "workbook.csv", Code: "missing_field", Message: "缺少渲染所需 CSV 素材"})
		}
		if len(asset.Bytes) > MaxCSVFileBytes {
			return validationError(Issue{Path: "workbook.csv", Code: "too_large", Message: "单个 CSV 超过 20 MiB"})
		}
		for _, column := range sheet.Columns {
			if column.Formula != "" {
				return validationError(Issue{Path: "workbook.csv", Code: "unsupported", Message: "CSV 模式暂不支持公式列"})
			}
		}
		if err := checkContext(ctx); err != nil {
			return err
		}
	}
	return nil
}

func xlsxValidationError(sheet *SheetSpec, row, column int, code, message string) error {
	return validationError(Issue{Path: fmt.Sprintf("workbook.sheet(%s).rows[%d][%d]", sheet.Name, row, column), Code: code, Message: message})
}

func xlsxCellError(sheet *SheetSpec, row, column int, err error) error {
	if errors.Is(err, ErrValidation) {
		return err
	}
	return validationError(Issue{Path: fmt.Sprintf("workbook.sheet(%s).rows[%d][%d]", sheet.Name, row, column), Code: "invalid_value", Message: err.Error()})
}
