package docgen

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

func TestXlsxSheetsCsvAndStyles(t *testing.T) {
	workbook := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{
		{
			Name: "Sheet1",
			Columns: []ColumnSpec{
				{Title: "文本"}, {Title: "日期", Format: "date"}, {Title: "整数", Format: "int"},
			},
			Rows: [][]Value{{{Kind: ValueString, Str: "第一行"}, {Kind: ValueString, Str: "2026-12-23"}, {Kind: ValueInt, Int: 42}}},
		},
		{
			Name: "宽表",
			Columns: []ColumnSpec{
				{Title: "一"}, {Title: "二"}, {Title: "三"}, {Title: "四"},
				{Title: "五"}, {Title: "六"}, {Title: "七"}, {Title: "八"},
			},
			Rows: [][]Value{},
		},
	}}
	output := renderXLSXForTest(t, workbook)
	f := openXLSXForTest(t, output.Bytes)
	defer func() { _ = f.Close() }()
	if got := f.GetSheetList(); !equalStrings(got, []string{"Sheet1", "宽表"}) {
		t.Fatalf("sheet order = %v", got)
	}
	if output.Report.Stats["rows"] != 1 || output.Report.Stats["sheets"] != 2 {
		t.Fatalf("stats = %#v", output.Report.Stats)
	}
	assertXLSXCell(t, f, "Sheet1", "A2", "第一行")
	assertXLSXFormulaEmpty(t, f, "Sheet1", "A2")
	assertXLSXCell(t, f, "Sheet1", "B2", xlsxSerialForTest(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)))
	assertXLSXCell(t, f, "Sheet1", "C2", "42")
	styleID, err := f.GetCellStyle("Sheet1", "B2")
	if err != nil {
		t.Fatal(err)
	}
	style, err := f.GetStyle(styleID)
	if err != nil {
		t.Fatal(err)
	}
	if style.CustomNumFmt == nil || *style.CustomNumFmt != "yyyy-mm-dd" {
		t.Fatalf("date style = %#v", style.CustomNumFmt)
	}
	page := readXLSXPageSetup(t, output.Bytes, "Sheet1")
	if page.PaperSize != "9" || page.Orientation != "portrait" {
		t.Fatalf("portrait page setup = %#v", page)
	}
	widePage := readXLSXPageSetup(t, output.Bytes, "宽表")
	if widePage.PaperSize != "9" || widePage.Orientation != "landscape" {
		t.Fatalf("landscape page setup = %#v", widePage)
	}
	if readXLSXAutoFilter(t, output.Bytes, "宽表") {
		t.Fatal("empty table has auto filter")
	}
	panes, err := f.GetPanes("Sheet1")
	if err != nil {
		t.Fatal(err)
	}
	if !panes.Freeze || panes.YSplit != 1 || panes.TopLeftCell != "A2" {
		t.Fatalf("panes = %#v", panes)
	}
}

func TestXlsxStylePoolUsesEachSheetColumns(t *testing.T) {
	workbook := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{
		{Name: "文本表", Columns: []ColumnSpec{{Title: "值"}}, Rows: [][]Value{{{Kind: ValueString, Str: "普通文本"}}}},
		{Name: "格式表", Columns: []ColumnSpec{{Title: "日期", Format: "date"}, {Title: "比例", Format: "percent"}}, Rows: [][]Value{{{Kind: ValueString, Str: "2026-12-23"}, {Kind: ValueFloat, Float: 0.125}}}},
	}}
	output := renderXLSXForTest(t, workbook)
	f := openXLSXForTest(t, output.Bytes)
	defer func() { _ = f.Close() }()
	dateID, err := f.GetCellStyle("格式表", "A2")
	if err != nil {
		t.Fatal(err)
	}
	dateStyle, err := f.GetStyle(dateID)
	if err != nil {
		t.Fatal(err)
	}
	if dateStyle.CustomNumFmt == nil || *dateStyle.CustomNumFmt != "yyyy-mm-dd" {
		t.Fatalf("second sheet date style = %#v", dateStyle.CustomNumFmt)
	}
	percentID, err := f.GetCellStyle("格式表", "B2")
	if err != nil {
		t.Fatal(err)
	}
	percentStyle, err := f.GetStyle(percentID)
	if err != nil {
		t.Fatal(err)
	}
	if percentStyle.CustomNumFmt == nil || *percentStyle.CustomNumFmt != "0.00%" {
		t.Fatalf("second sheet percent style = %#v", percentStyle.CustomNumFmt)
	}
}

func TestXlsxCSVTypesHeadersAndInjection(t *testing.T) {
	var csvData bytes.Buffer
	writer := csv.NewWriter(&csvData)
	records := [][]string{
		{"english", "amount", "ratio", "day"},
		{"=1+1", "42", "0.125", "2026-12-23"},
		{"+SUM(A1:A2)", "900719925474099", "12.5", "2024-02-29"},
		{"-1+2", "7", "0.5", "2026-01-01"},
		{"@cmd", "8", "0.25", "2026-01-02"},
	}
	for _, record := range records {
		if err := writer.Write(record); err != nil {
			t.Fatal(err)
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		t.Fatal(err)
	}
	workbook := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{
		{
			Name: "带头表", Columns: []ColumnSpec{{Title: "文本"}, {Title: "整数", Format: "int"}, {Title: "比例", Format: "percent"}, {Title: "日期", Format: "date"}},
			CSVPath: "data.csv", HasHeader: boolPtr(true),
		},
		{
			Name: "无头表", Columns: []ColumnSpec{{Title: "文本"}, {Title: "编号"}},
			CSVPath: "no-header.csv", HasHeader: boolPtr(false), StartRow: 4,
		},
	}}
	output := renderXLSXForTest(t, workbook, Asset{Path: "data.csv", Bytes: csvData.Bytes()}, Asset{Path: "no-header.csv", Bytes: append([]byte{0xEF, 0xBB, 0xBF}, []byte("=CSV,9007199254740993\nplain,12\n")...)})
	f := openXLSXForTest(t, output.Bytes)
	defer func() { _ = f.Close() }()
	assertXLSXCell(t, f, "带头表", "A2", "=1+1")
	assertXLSXCell(t, f, "带头表", "B2", "42")
	assertXLSXCell(t, f, "带头表", "C2", "0.125")
	assertXLSXCell(t, f, "带头表", "D2", xlsxSerialForTest(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)))
	assertXLSXCell(t, f, "带头表", "A3", "+SUM(A1:A2)")
	assertXLSXCell(t, f, "带头表", "A4", "-1+2")
	assertXLSXCell(t, f, "带头表", "A5", "@cmd")
	assertXLSXCell(t, f, "无头表", "A4", "=CSV")
	assertXLSXCell(t, f, "无头表", "B4", "9007199254740993")
	for _, cell := range []string{"A2", "A3", "A4", "A5"} {
		assertXLSXFormulaEmpty(t, f, "带头表", cell)
	}
	assertXLSXFormulaEmpty(t, f, "无头表", "A4")
	if output.Report.Stats["rows"] != 6 {
		t.Fatalf("rows = %d", output.Report.Stats["rows"])
	}
}

func TestXlsxCSVErrorsIncludeRowAndColumn(t *testing.T) {
	workbook := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{{
		Name: "CSV", Columns: []ColumnSpec{{Title: "名称"}, {Title: "金额", Format: "currency"}}, CSVPath: "bad.csv",
	}}}
	_, err := renderXLSXDirectForTest(t, workbook, Asset{Path: "bad.csv", Bytes: []byte("a,1.5\nb,¥2\n")})
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "第 2 行第 2 列(金额)") {
		t.Fatalf("error = %v", err)
	}
	_, err = renderXLSXDirectForTest(t, workbook, Asset{Path: "bad.csv", Bytes: []byte("a,1.5\nb,2,3\n")})
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "第 2 行") {
		t.Fatalf("field count error = %v", err)
	}
	_, err = renderXLSXDirectForTest(t, workbook, Asset{Path: "bad.csv", Bytes: []byte{'a', ',', '1', '\n', 0xff}})
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "UTF-8") {
		t.Fatalf("invalid UTF-8 error = %v", err)
	}
}

func TestXlsxCSVFormulaAndTotalBudgetRejected(t *testing.T) {
	workbook := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{{
		Name: "CSV", Columns: []ColumnSpec{{Title: "金额", Formula: "=A{row}*2"}}, CSVPath: "data.csv",
	}}}
	if err := NewEngine(Config{}).ValidateInput(context.Background(), xlsxRequestForTest(workbook)); !errors.Is(err, ErrValidation) {
		t.Fatalf("CSV formula error = %v", err)
	}
	large := bytes.Repeat([]byte("a"), (17<<20)+1)
	budgetWorkbook := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{
		{Name: "一", Columns: []ColumnSpec{{Title: "文本"}}, CSVPath: "large1.csv"},
		{Name: "二", Columns: []ColumnSpec{{Title: "文本"}}, CSVPath: "large2.csv"},
		{Name: "三", Columns: []ColumnSpec{{Title: "文本"}}, CSVPath: "large3.csv"},
		{Name: "四", Columns: []ColumnSpec{{Title: "文本"}}, CSVPath: "large4.csv"},
	}}
	assets := []Asset{
		{Path: "large1.csv", Bytes: large}, {Path: "large2.csv", Bytes: large},
		{Path: "large3.csv", Bytes: large}, {Path: "large4.csv", Bytes: large},
	}
	_, err := NewEngine(Config{}).Render(context.Background(), xlsxRequestForTest(budgetWorkbook), assets)
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "总字节") {
		t.Fatalf("total budget error = %v", err)
	}
}

func TestXlsxCSVReusedPathCountsBytesOnce(t *testing.T) {
	data := []byte("a,1\nb,2\n")
	workbook := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{
		{Name: "一", Columns: []ColumnSpec{{Title: "文本"}, {Title: "整数", Format: "int"}}, CSVPath: "shared.csv"},
		{Name: "二", Columns: []ColumnSpec{{Title: "文本"}, {Title: "整数", Format: "int"}}, CSVPath: "shared.csv"},
	}}
	output := renderXLSXForTest(t, workbook, Asset{Path: "shared.csv", Bytes: data})
	if output.Report.Stats["csvBytes"] != len(data) || output.Report.Stats["rows"] != 2 {
		t.Fatalf("reused CSV stats = %#v", output.Report.Stats)
	}
}

func TestXlsxCSVWorkbookRowAndCellBudgets(t *testing.T) {
	noHeader := false
	rowWorkbook := WorkbookIR{SchemaVersion: 1}
	for index := 0; index < 6; index++ {
		rowWorkbook.Sheets = append(rowWorkbook.Sheets, SheetSpec{Name: fmt.Sprintf("行%d", index), Columns: []ColumnSpec{{Title: "值"}}, CSVPath: "rows.csv", HasHeader: &noHeader})
	}
	rowAsset := map[string]Asset{"rows.csv": {Path: "rows.csv", Bytes: []byte(strings.Repeat("x\n", MaxCSVRows))}}
	if _, err := validateXLSXCSVForRender(context.Background(), &rowWorkbook, rowAsset); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "总行数") {
		t.Fatalf("row budget error = %v", err)
	}

	cellWorkbook := WorkbookIR{SchemaVersion: 1}
	for index := 0; index < 5; index++ {
		cellWorkbook.Sheets = append(cellWorkbook.Sheets, SheetSpec{Name: fmt.Sprintf("格%d", index), Columns: []ColumnSpec{{Title: "一"}, {Title: "二"}, {Title: "三"}, {Title: "四"}, {Title: "五"}, {Title: "六"}}, CSVPath: "cells.csv", HasHeader: &noHeader})
	}
	cellAsset := map[string]Asset{"cells.csv": {Path: "cells.csv", Bytes: []byte(strings.Repeat("x,x,x,x,x,x\n", MaxCSVRows))}}
	if _, err := validateXLSXCSVForRender(context.Background(), &cellWorkbook, cellAsset); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "总单元格数") {
		t.Fatalf("cell budget error = %v", err)
	}
}

func TestXlsxInlineLargeTableUsesBoundedStylesAndRows(t *testing.T) {
	rows := make([][]Value, 1000)
	for rowIndex := range rows {
		rows[rowIndex] = make([]Value, 10)
		for columnIndex := range rows[rowIndex] {
			rows[rowIndex][columnIndex] = Value{Kind: ValueInt, Int: int64(rowIndex*10 + columnIndex)}
		}
	}
	workbook := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{{Name: "大表", Columns: []ColumnSpec{
		{Title: "一", Format: "int"}, {Title: "二", Format: "int"}, {Title: "三", Format: "int"}, {Title: "四", Format: "int"}, {Title: "五", Format: "int"},
		{Title: "六", Format: "int"}, {Title: "七", Format: "int"}, {Title: "八", Format: "int"}, {Title: "九", Format: "int"}, {Title: "十", Format: "int"},
	}, Rows: rows}}}
	output := renderXLSXForTest(t, workbook)
	if output.Report.Stats["rows"] != 1000 || output.Report.Stats["cells"] != 10010 {
		t.Fatalf("stats = %#v", output.Report.Stats)
	}
	if output.Report.Stats["styles"] > 20 {
		t.Fatalf("style pool exploded: %d", output.Report.Stats["styles"])
	}
	f := openXLSXForTest(t, output.Bytes)
	defer func() { _ = f.Close() }()
	rowsReader, err := f.Rows("大表")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for rowsReader.Next() {
		count++
	}
	if err := rowsReader.Error(); err != nil {
		t.Fatal(err)
	}
	if err := rowsReader.Close(); err != nil {
		t.Fatal(err)
	}
	if count != 1001 {
		t.Fatalf("row iterator count = %d", count)
	}
	assertXLSXCell(t, f, "大表", "A2", "0")
	assertXLSXCell(t, f, "大表", "J1001", "9999")
}

func TestXlsxFormulaInjectionAndNumbers(t *testing.T) {
	formulaWorkbook := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{{
		Name:    "公式",
		Columns: []ColumnSpec{{Title: "单价", Format: "currency"}, {Title: "数量", Format: "int"}, {Title: "总额", Format: "currency", Formula: "=A{row}*B{row}"}, {Title: "汇总"}},
		Rows: [][]Value{
			{{Kind: ValueInt, Int: 2}, {Kind: ValueInt, Int: 3}, {Kind: ValueNull}, {Kind: ValueFormula, Formula: "=SUM(B2:B10)"}},
			{{Kind: ValueInt, Int: 4}, {Kind: ValueInt, Int: 5}, {Kind: ValueNull}, {Kind: ValueString, Str: "=1+1"}},
		},
	}}}
	output := renderXLSXForTest(t, formulaWorkbook)
	f := openXLSXForTest(t, output.Bytes)
	defer func() { _ = f.Close() }()
	assertXLSXFormula(t, f, "公式", "C2", "A2*B2")
	assertXLSXFormula(t, f, "公式", "C3", "A3*B3")
	assertXLSXFormula(t, f, "公式", "D2", "SUM(B2:B10)")
	assertXLSXFormulaEmpty(t, f, "公式", "D3")
	assertXLSXCell(t, f, "公式", "D3", "=1+1")
	if output.Report.Stats["formulas"] != 3 {
		t.Fatalf("formulas = %d", output.Report.Stats["formulas"])
	}
	calc := readXLSXCalcProps(t, output.Bytes)
	if calc.CalcPr.CalcMode != "auto" || (calc.CalcPr.FullCalcOnLoad != "1" && calc.CalcPr.FullCalcOnLoad != "true") {
		t.Fatalf("calc props = %#v", calc)
	}

	for _, formula := range []string{"=WEBSERVICE(\"https://example.invalid\")", "=HYPERLINK(\"https://example.invalid\")", "=[external.xlsx]Sheet1!A1", "=cmd|' /c calc'!A1", "=" + strings.Repeat("1", MaxFormulaUnits+1)} {
		bad := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{{Name: "公式", Columns: []ColumnSpec{{Title: "值"}}, Rows: [][]Value{{{Kind: ValueFormula, Formula: formula}}}}}}
		if _, err := renderXLSXDirectForTest(t, bad); !errors.Is(err, ErrValidation) {
			t.Fatalf("formula %q should fail, got %v", formula[:min(len(formula), 30)], err)
		}
	}
	allowed := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{{Name: "公式", Columns: []ColumnSpec{{Title: "值"}}, Rows: [][]Value{{{Kind: ValueFormula, Formula: "=SUMIF(A1:A2,\">0\")"}}}}}}
	renderXLSXDirectForTest(t, allowed)

	longID := "9007199254740993"
	numberWorkbook := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{{Name: "数字", Columns: []ColumnSpec{{Title: "编号"}}, Rows: [][]Value{{{Kind: ValueString, Str: longID}}}}}}
	numberOutput := renderXLSXForTest(t, numberWorkbook)
	numberFile := openXLSXForTest(t, numberOutput.Bytes)
	assertXLSXCell(t, numberFile, "数字", "A2", longID)
	_ = numberFile.Close()
	tooPrecise := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{{Name: "数字", Columns: []ColumnSpec{{Title: "编号"}}, Rows: [][]Value{{{Kind: ValueInt, Int: 9007199254740993}}}}}}
	if _, err := renderXLSXDirectForTest(t, tooPrecise); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "长编号请写为字符串") {
		t.Fatalf("precision error = %v", err)
	}
}

func TestXlsxUTF16FormulaColumnAndDateErrors(t *testing.T) {
	maxText := "a" + strings.Repeat("😀", (MaxCellTextUnits-1)/2)
	workbook := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{{Name: "边界", Columns: []ColumnSpec{{Title: "文本"}}, Rows: [][]Value{{{Kind: ValueString, Str: maxText}}}}}}
	output := renderXLSXForTest(t, workbook)
	f := openXLSXForTest(t, output.Bytes)
	assertXLSXCell(t, f, "边界", "A2", maxText)
	_ = f.Close()
	tooLong := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{{Name: "边界", Columns: []ColumnSpec{{Title: "文本"}}, Rows: [][]Value{{{Kind: ValueString, Str: maxText + "😀"}}}}}}
	if _, err := renderXLSXDirectForTest(t, tooLong); !errors.Is(err, ErrValidation) {
		t.Fatalf("UTF-16 overflow error = %v", err)
	}
	nonNullFormula := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{{Name: "公式", Columns: []ColumnSpec{{Title: "值", Formula: "=1+1"}}, Rows: [][]Value{{{Kind: ValueInt, Int: 2}}}}}}
	if _, err := renderXLSXDirectForTest(t, nonNullFormula); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "公式列") {
		t.Fatalf("formula column error = %v", err)
	}
	badDate := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{{Name: "日期", Columns: []ColumnSpec{{Title: "日期", Format: "date"}}, Rows: [][]Value{{{Kind: ValueString, Str: "2026-02-30"}}}}}}
	if _, err := renderXLSXDirectForTest(t, badDate); !errors.Is(err, ErrValidation) {
		t.Fatalf("date error = %v", err)
	} else {
		var validation *ValidationError
		if !errors.As(err, &validation) || len(validation.Issues) == 0 || !strings.Contains(validation.Issues[0].Path, "rows[0][0]") {
			t.Fatalf("date issue = %#v", validation)
		}
	}
}

func TestXlsxInspectionRejectsFormulaCountDrift(t *testing.T) {
	workbook := WorkbookIR{SchemaVersion: 1, Sheets: []SheetSpec{{Name: "公式", Columns: []ColumnSpec{{Title: "值"}}, Rows: [][]Value{{{Kind: ValueFormula, Formula: "=1+1"}}}}}}
	output := renderXLSXForTest(t, workbook)
	_, err := inspectXLSX(context.Background(), output.Bytes, &workbook, []xlsxSheetInspection{{dataRows: 1, formulas: map[string]string{}}})
	if !errors.Is(err, ErrRenderFailed) || !strings.Contains(err.Error(), "formula count") {
		t.Fatalf("inspection error = %v", err)
	}
}

func TestXlsxSheet1NamingScenarios(t *testing.T) {
	for _, sheets := range [][]SheetSpec{
		{{Name: "Sheet1", Columns: []ColumnSpec{{Title: "A"}}, Rows: [][]Value{}}},
		{{Name: "Other", Columns: []ColumnSpec{{Title: "A"}}, Rows: [][]Value{}}, {Name: "Sheet1", Columns: []ColumnSpec{{Title: "B"}}, Rows: [][]Value{}}},
		{{Name: "__walle_default__", Columns: []ColumnSpec{{Title: "A"}}, Rows: [][]Value{}}, {Name: "Sheet1", Columns: []ColumnSpec{{Title: "B"}}, Rows: [][]Value{}}},
	} {
		output := renderXLSXForTest(t, WorkbookIR{SchemaVersion: 1, Sheets: sheets})
		f := openXLSXForTest(t, output.Bytes)
		names := f.GetSheetList()
		_ = f.Close()
		if len(names) != len(sheets) {
			t.Fatalf("sheet names = %v", names)
		}
		for index, sheet := range sheets {
			if names[index] != sheet.Name {
				t.Fatalf("sheet names = %v, want %v", names, sheets)
			}
		}
	}
}

func renderXLSXForTest(t *testing.T, workbook WorkbookIR, assets ...Asset) *Output {
	t.Helper()
	output, err := NewEngine(Config{}).Render(context.Background(), xlsxRequestForTest(workbook), assets)
	if err != nil {
		t.Fatalf("render XLSX: %v", err)
	}
	return output
}

func renderXLSXDirectForTest(t *testing.T, workbook WorkbookIR, assets ...Asset) (*Output, error) {
	t.Helper()
	values := make(map[string]Asset, len(assets))
	for _, asset := range assets {
		values[normalizeAssetPath(asset.Path)] = asset
	}
	theme, _ := builtinTheme("default")
	return renderXLSX(context.Background(), RenderRequest{Format: FormatXLSX}, &workbook, theme, values)
}

func xlsxRequestForTest(workbook WorkbookIR) RenderRequest {
	sheets := make([]map[string]any, len(workbook.Sheets))
	for sheetIndex, sheet := range workbook.Sheets {
		columns := make([]map[string]any, len(sheet.Columns))
		for columnIndex, column := range sheet.Columns {
			columns[columnIndex] = map[string]any{"title": column.Title}
			if column.Width != 0 {
				columns[columnIndex]["width"] = column.Width
			}
			if column.Format != "" {
				columns[columnIndex]["format"] = column.Format
			}
			if column.Formula != "" {
				columns[columnIndex]["formula"] = column.Formula
			}
		}
		item := map[string]any{"name": sheet.Name, "columns": columns}
		if sheet.CSVPath != "" {
			item["csvPath"] = sheet.CSVPath
		} else {
			rows := make([][]any, len(sheet.Rows))
			for rowIndex, row := range sheet.Rows {
				rows[rowIndex] = make([]any, len(row))
				for columnIndex, value := range row {
					rows[rowIndex][columnIndex] = xlsxJSONValueForTest(value)
				}
			}
			item["rows"] = rows
		}
		if sheet.HasHeader != nil {
			item["hasHeader"] = *sheet.HasHeader
		}
		if sheet.StartRow != 0 {
			item["startRow"] = sheet.StartRow
		}
		if sheet.FreezeHeader != nil {
			item["freezeHeader"] = *sheet.FreezeHeader
		}
		if sheet.AutoFilter != nil {
			item["autoFilter"] = *sheet.AutoFilter
		}
		sheets[sheetIndex] = item
	}
	raw, _ := json.Marshal(map[string]any{"schemaVersion": workbook.SchemaVersion, "sheets": sheets})
	return RenderRequest{Format: FormatXLSX, RawWorkbook: raw}
}

func xlsxJSONValueForTest(value Value) any {
	switch value.Kind {
	case ValueNull:
		return nil
	case ValueString:
		return value.Str
	case ValueInt:
		return value.Int
	case ValueFloat:
		return value.Float
	case ValueBool:
		return value.Bool
	case ValueFormula:
		return map[string]any{"formula": value.Formula}
	default:
		return nil
	}
}

func openXLSXForTest(t *testing.T, data []byte) *excelize.File {
	t.Helper()
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func assertXLSXCell(t *testing.T, f *excelize.File, sheet, cell, want string) {
	t.Helper()
	got, err := f.GetCellValue(sheet, cell, excelize.Options{RawCellValue: true})
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("%s!%s = %q, want %q", sheet, cell, got, want)
	}
}

func assertXLSXFormulaEmpty(t *testing.T, f *excelize.File, sheet, cell string) {
	t.Helper()
	formula, err := f.GetCellFormula(sheet, cell)
	if err != nil {
		t.Fatal(err)
	}
	if formula != "" {
		t.Fatalf("%s!%s formula = %q", sheet, cell, formula)
	}
}

func assertXLSXFormula(t *testing.T, f *excelize.File, sheet, cell, want string) {
	t.Helper()
	formula, err := f.GetCellFormula(sheet, cell)
	if err != nil {
		t.Fatal(err)
	}
	if formula != want {
		t.Fatalf("%s!%s formula = %q, want %q", sheet, cell, formula, want)
	}
}

func xlsxSerialForTest(value time.Time) string {
	epoch := time.Date(1899, time.December, 30, 0, 0, 0, 0, time.UTC)
	return strconv.FormatFloat(value.Sub(epoch).Hours()/24, 'f', -1, 64)
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func boolPtr(value bool) *bool { return &value }

type xlsxPageSetupForTest struct {
	PaperSize   string `xml:"paperSize,attr"`
	Orientation string `xml:"orientation,attr"`
}

func readXLSXPageSetup(t *testing.T, data []byte, sheet string) xlsxPageSetupForTest {
	t.Helper()
	part := xlsxWorksheetPartForTest(t, data, sheet)
	file := readXLSXPartForTest(t, data, part)
	defer func() { _ = file.Close() }()
	var worksheet struct {
		PageSetup xlsxPageSetupForTest `xml:"pageSetup"`
	}
	if err := xml.NewDecoder(file).Decode(&worksheet); err != nil {
		t.Fatal(err)
	}
	return worksheet.PageSetup
}

func readXLSXAutoFilter(t *testing.T, data []byte, sheet string) bool {
	t.Helper()
	part := xlsxWorksheetPartForTest(t, data, sheet)
	file := readXLSXPartForTest(t, data, part)
	defer func() { _ = file.Close() }()
	var worksheet struct {
		AutoFilter *struct{} `xml:"autoFilter"`
	}
	if err := xml.NewDecoder(file).Decode(&worksheet); err != nil {
		t.Fatal(err)
	}
	return worksheet.AutoFilter != nil
}

func xlsxWorksheetPartForTest(t *testing.T, data []byte, sheet string) string {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var workbook xlsxWorkbookInspection
	if err := decodeXLSXPart(reader, "xl/workbook.xml", &workbook); err != nil {
		t.Fatal(err)
	}
	var relationships xlsxRelationshipsInspection
	if err := decodeXLSXPart(reader, "xl/_rels/workbook.xml.rels", &relationships); err != nil {
		t.Fatal(err)
	}
	for _, item := range workbook.Sheets {
		if item.Name != sheet {
			continue
		}
		for _, relationship := range relationships.Relationships {
			if relationship.ID == item.RelID {
				return "xl/" + strings.TrimPrefix(relationship.Target, "/")
			}
		}
	}
	t.Fatalf("worksheet relationship not found for %s", sheet)
	return ""
}

func readXLSXPartForTest(t *testing.T, data []byte, name string) io.ReadCloser {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range reader.File {
		if entry.Name == name {
			file, err := entry.Open()
			if err != nil {
				t.Fatal(err)
			}
			return file
		}
	}
	t.Fatalf("XLSX part not found: %s", name)
	return nil
}

func readXLSXCalcProps(t *testing.T, data []byte) xlsxWorkbookInspection {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var workbook xlsxWorkbookInspection
	if err := decodeXLSXPart(reader, "xl/workbook.xml", &workbook); err != nil {
		t.Fatal(err)
	}
	return workbook
}
