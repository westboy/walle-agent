package docgen

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

type xlsxWorkbookInspection struct {
	Sheets []struct {
		Name  string `xml:"name,attr"`
		RelID string `xml:"id,attr"`
	} `xml:"sheets>sheet"`
	CalcPr struct {
		CalcMode       string `xml:"calcMode,attr"`
		FullCalcOnLoad string `xml:"fullCalcOnLoad,attr"`
	} `xml:"calcPr"`
}

type xlsxRelationshipsInspection struct {
	Relationships []struct {
		ID     string `xml:"Id,attr"`
		Target string `xml:"Target,attr"`
	} `xml:"Relationship"`
}

func inspectXLSX(ctx Context, data []byte, workbook *WorkbookIR, inspections []xlsxSheetInspection) (map[string]int, error) {
	if len(inspections) != len(workbook.Sheets) {
		return nil, renderError("XLSX inspection metadata does not match workbook", nil)
	}
	packageReader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, renderError("reopen XLSX package", err)
	}
	parts, calc, styleCount, err := inspectXLSXParts(packageReader, workbook)
	if err != nil {
		return nil, err
	}
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return nil, renderError("reopen XLSX workbook", err)
	}
	defer func() { _ = f.Close() }()
	sheetNames := f.GetSheetList()
	if len(sheetNames) != len(workbook.Sheets) {
		return nil, renderError("XLSX sheet count mismatch", nil)
	}
	stats := map[string]int{"styles": styleCount, "verifiedSheets": len(sheetNames)}
	for sheetIndex, sheet := range workbook.Sheets {
		if err := checkContext(ctx); err != nil {
			return nil, err
		}
		if sheetNames[sheetIndex] != sheet.Name {
			return nil, renderError("XLSX sheet order mismatch", nil)
		}
		formulaCount, err := countXLSXFormulas(ctx, packageReader, parts[sheet.Name])
		if err != nil {
			return nil, err
		}
		if formulaCount != len(inspections[sheetIndex].formulas) {
			return nil, renderError("XLSX formula count mismatch", nil)
		}
		headerCell, err := xlsxCellName(0, sheet.firstDataRow()-1)
		if err != nil {
			return nil, err
		}
		header, err := f.GetCellValue(sheet.Name, headerCell)
		if err != nil {
			return nil, renderError("read XLSX header", err)
		}
		if header != sanitizeXMLText(sheet.Columns[0].Title) {
			return nil, renderError("XLSX header value mismatch", nil)
		}
		for _, sample := range inspections[sheetIndex].formulaSamples {
			formula, err := f.GetCellFormula(sheet.Name, sample.cell)
			if err != nil {
				return nil, renderError("read sampled XLSX formula", err)
			}
			if formula != sample.formula {
				return nil, renderError("sampled XLSX formula mismatch", nil)
			}
		}
		for _, rowSamples := range inspections[sheetIndex].samples {
			for _, sample := range rowSamples {
				value, err := f.GetCellValue(sheet.Name, sample.cell, excelize.Options{RawCellValue: true})
				if err != nil {
					return nil, renderError("read sampled XLSX cell", err)
				}
				if sample.formula != "" {
					if value != "" {
						return nil, renderError("XLSX formula unexpectedly has a cached value", nil)
					}
					continue
				}
				if value != sample.value {
					return nil, renderError("sampled XLSX cell value mismatch", nil)
				}
			}
		}
		rows, err := f.Rows(sheet.Name)
		if err != nil {
			return nil, renderError("open XLSX row iterator", err)
		}
		rowCount := 0
		for rows.Next() {
			if err := checkContext(ctx); err != nil {
				_ = rows.Close()
				return nil, err
			}
			rowCount++
			if rowCount > excelize.TotalRows {
				_ = rows.Close()
				return nil, renderError("XLSX row iterator exceeds Excel limit", nil)
			}
		}
		if err := rows.Error(); err != nil {
			_ = rows.Close()
			return nil, renderError("iterate XLSX rows", err)
		}
		if err := rows.Close(); err != nil {
			return nil, renderError("close XLSX row iterator", err)
		}
		expectedRows := sheet.firstDataRow() - 1 + inspections[sheetIndex].dataRows
		if rowCount != expectedRows {
			return nil, renderError(fmt.Sprintf("XLSX row count mismatch: got %d, want %d", rowCount, expectedRows), nil)
		}
		stats["verifiedRows"] += rowCount
	}
	if calc.CalcPr.CalcMode != "auto" {
		return nil, renderError("XLSX calculation mode is not auto", nil)
	}
	fullCalc, err := strconv.ParseBool(calc.CalcPr.FullCalcOnLoad)
	if err != nil || !fullCalc {
		return nil, renderError("XLSX full calculation on load is not enabled", nil)
	}
	return stats, nil
}

func inspectXLSXParts(packageReader *zip.Reader, workbook *WorkbookIR) (map[string]string, xlsxWorkbookInspection, int, error) {
	var workbookXML xlsxWorkbookInspection
	if err := decodeXLSXPart(packageReader, "xl/workbook.xml", &workbookXML); err != nil {
		return nil, workbookXML, 0, err
	}
	var relationships xlsxRelationshipsInspection
	if err := decodeXLSXPart(packageReader, "xl/_rels/workbook.xml.rels", &relationships); err != nil {
		return nil, workbookXML, 0, err
	}
	targets := make(map[string]string, len(relationships.Relationships))
	for _, relationship := range relationships.Relationships {
		target := relationship.Target
		if strings.HasPrefix(target, "/") {
			target = strings.TrimPrefix(target, "/")
		} else {
			target = path.Join("xl", target)
		}
		targets[relationship.ID] = path.Clean(target)
	}
	parts := make(map[string]string, len(workbook.Sheets))
	for index, sheet := range workbookXML.Sheets {
		if index >= len(workbook.Sheets) || sheet.Name != workbook.Sheets[index].Name {
			return nil, workbookXML, 0, renderError("XLSX workbook metadata sheet mismatch", nil)
		}
		target, ok := targets[sheet.RelID]
		if !ok || target == "" {
			return nil, workbookXML, 0, renderError("XLSX worksheet relationship missing", nil)
		}
		parts[sheet.Name] = target
	}
	if len(workbookXML.Sheets) != len(workbook.Sheets) {
		return nil, workbookXML, 0, renderError("XLSX workbook metadata sheet count mismatch", nil)
	}
	var styles struct {
		CellXfs struct {
			Count int `xml:"count,attr"`
		} `xml:"cellXfs"`
	}
	if err := decodeXLSXPart(packageReader, "xl/styles.xml", &styles); err != nil {
		return nil, workbookXML, 0, err
	}
	if styles.CellXfs.Count <= 0 {
		return nil, workbookXML, 0, renderError("XLSX styles are empty", nil)
	}
	return parts, workbookXML, styles.CellXfs.Count, nil
}

func decodeXLSXPart(packageReader *zip.Reader, name string, target any) error {
	var entry *zip.File
	for _, candidate := range packageReader.File {
		if candidate.Name == name {
			if entry != nil {
				return renderError("XLSX package contains duplicate parts", nil)
			}
			entry = candidate
		}
	}
	if entry == nil {
		return renderError("XLSX package part missing", nil)
	}
	reader, err := entry.Open()
	if err != nil {
		return renderError("open XLSX package part", err)
	}
	defer func() { _ = reader.Close() }()
	if err := xml.NewDecoder(reader).Decode(target); err != nil {
		return renderError("decode XLSX package part", err)
	}
	return nil
}

func countXLSXFormulas(ctx Context, packageReader *zip.Reader, name string) (int, error) {
	var entry *zip.File
	for _, candidate := range packageReader.File {
		if candidate.Name == name {
			if entry != nil {
				return 0, renderError("XLSX package contains duplicate worksheet parts", nil)
			}
			entry = candidate
		}
	}
	if entry == nil {
		return 0, renderError("XLSX worksheet part missing", nil)
	}
	reader, err := entry.Open()
	if err != nil {
		return 0, renderError("open XLSX worksheet part", err)
	}
	defer func() { _ = reader.Close() }()
	decoder := xml.NewDecoder(reader)
	count := 0
	for tokenIndex := 0; ; tokenIndex++ {
		if tokenIndex%4096 == 0 {
			if err := checkContext(ctx); err != nil {
				return 0, err
			}
		}
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, renderError("parse XLSX worksheet XML", err)
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == "f" {
			count++
		}
	}
	return count, nil
}
