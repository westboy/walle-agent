package docgen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"strings"
	"testing"
)

func TestValidateDocumentIRIssues(t *testing.T) {
	raw := json.RawMessage(`{
		"schemaVersion": 2,
		"meta": {"date": "2026-02-30"},
		"blocks": [
			{"type":"heading","level":0,"text":"标题"},
			{"type":"paragraph","text":"普通文本","runs":[{"text":"富文本"}]},
			{"type":"table","header":["A","B"],"rows":[["只有一个"]]},
			{"type":"image","path":"https://evil.example/x.png"},
			{"type":"paragraph","runs":[{"text":"链接","link":"javascript:alert(1)"}]}
		]
	}`)
	engine := NewEngine(Config{})
	err := engine.ValidateInput(context.Background(), RenderRequest{Format: FormatDOCX, RawDocument: raw})
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ValidateInput error = %v", err)
	}
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("error type = %T", err)
	}
	joined := issuePaths(validation.Issues)
	for _, want := range []string{
		"document.schemaVersion", "document.meta.date", "document.blocks[0].level",
		"document.blocks[1]", "document.blocks[2].rows[0]", "document.blocks[3].path", "document.blocks[4].runs[0].link",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("issues missing %q: %s", want, joined)
		}
	}
}

func TestValidateRelativeAssetPathCrossPlatform(t *testing.T) {
	for _, value := range []string{
		"https://example.com/a.png",
		"http://example.com/a.png",
		"data:image/png;base64,AAAA",
		`C:\a.png`,
		"dir:name/a.png",
		`images\a.png`,
		"../a.png",
		"/tmp/a.png",
	} {
		if err := validateRelativeAssetPath(value); err == nil {
			t.Errorf("validateRelativeAssetPath(%q) expected error, got nil", value)
		}
	}
	for _, value := range []string{"a.png", "images/a.png", "./images/a.png"} {
		if err := validateRelativeAssetPath(value); err != nil {
			t.Errorf("validateRelativeAssetPath(%q) = %v, want valid", value, err)
		}
	}
}

func TestValidateFormatRules(t *testing.T) {
	engine := NewEngine(Config{PDFBackends: []PDFBackend{}})
	validDocument := json.RawMessage(`{"schemaVersion":1,"blocks":[]}`)
	validWorkbook := json.RawMessage(`{"schemaVersion":1,"sheets":[{"name":"Sheet1","columns":[{"title":"A"}],"rows":[]}]}`)
	for _, test := range []struct {
		name string
		req  RenderRequest
		ok   bool
	}{
		{name: "docx", req: RenderRequest{Format: FormatDOCX, RawDocument: validDocument}, ok: true},
		{name: "xlsx", req: RenderRequest{Format: FormatXLSX, RawWorkbook: validWorkbook}, ok: true},
		{name: "xlsx rejects document", req: RenderRequest{Format: FormatXLSX, RawDocument: validDocument}},
		{name: "docx rejects workbook", req: RenderRequest{Format: FormatDOCX, RawWorkbook: validWorkbook}},
		{name: "fallback only pdf", req: RenderRequest{Format: FormatDOCX, RawDocument: validDocument, FallbackFormat: FormatDOCX}},
		{name: "pdf unavailable", req: RenderRequest{Format: FormatPDF, RawDocument: validDocument}},
		{name: "unknown format", req: RenderRequest{Format: "ppt", RawDocument: validDocument}},
		{name: "xlsx user template", req: RenderRequest{Format: FormatXLSX, RawWorkbook: validWorkbook, Template: "template.xlsx"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := engine.ValidateInput(context.Background(), test.req)
			if test.ok && err != nil {
				t.Fatalf("ValidateInput = %v", err)
			}
			if !test.ok && err == nil {
				t.Fatal("expected validation failure")
			}
		})
	}
}

func TestValidateLinkSchemes(t *testing.T) {
	for _, test := range []struct {
		link string
		ok   bool
	}{
		{link: "https://example.com/a?b=1&c=2", ok: true},
		{link: "http://example.com", ok: true},
		{link: "mailto:docs@example.com?subject=Report", ok: true},
		{link: "javascript:alert(1)"},
		{link: "file:///C:/secret.txt"},
		{link: "https://"},
		{link: "https:example.com"},
		{link: "mailto:"},
		{link: " https://example.com"},
		{link: "https://example.com\n"},
		{link: "https://example.com/%zz"},
	} {
		t.Run(test.link, func(t *testing.T) {
			if got := validLinkScheme(test.link); got != test.ok {
				t.Fatalf("validLinkScheme(%q) = %t, want %t", test.link, got, test.ok)
			}
		})
	}
}

func TestValidateTemplateRules(t *testing.T) {
	engine := NewEngine(Config{})
	document := json.RawMessage(`{"schemaVersion":1,"blocks":[]}`)
	for _, test := range []struct {
		template string
		ok       bool
	}{
		{template: "default", ok: true},
		{template: "templates/report.docx", ok: true},
		{template: "../report.docx"},
		{template: `C:\templates\report.docx`},
		{template: "templates/report.docm"},
	} {
		err := engine.ValidateInput(context.Background(), RenderRequest{Format: FormatDOCX, RawDocument: document, Template: test.template})
		if test.ok && err != nil {
			t.Fatalf("template %q rejected: %v", test.template, err)
		}
		if !test.ok && err == nil {
			t.Fatalf("template %q should fail", test.template)
		}
	}
}

func TestValidateStrictJSONAndSize(t *testing.T) {
	engine := NewEngine(Config{})
	for _, raw := range []json.RawMessage{
		json.RawMessage(`{"schemaVersion":1,"blocks":[],"unknown":true}`),
		json.RawMessage(`{"schemaVersion":1,"blocks":[]} {}`),
		json.RawMessage(strings.Repeat(" ", MaxInlineJSONBytes+1)),
	} {
		if err := engine.ValidateInput(context.Background(), RenderRequest{Format: FormatDOCX, RawDocument: raw}); !errors.Is(err, ErrValidation) {
			t.Fatalf("expected rejection for %.40s, got %v", raw, err)
		}
	}
}

func TestValidateWorkbookRules(t *testing.T) {
	engine := NewEngine(Config{})
	raw := json.RawMessage(`{
		"schemaVersion":1,
		"sheets":[{
			"name":"bad/name",
			"columns":[{"title":"金额","format":"int"},{"title":"公式","formula":"=WEBSERVICE(\"https://evil\")"}],
			"rows":[[9007199254740993,null]]
		}]
	}`)
	err := engine.ValidateInput(context.Background(), RenderRequest{Format: FormatXLSX, RawWorkbook: raw})
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ValidateInput = %v", err)
	}
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("error type = %T", err)
	}
	joined := issuePaths(validation.Issues)
	for _, want := range []string{"workbook.sheets[0].name", "workbook.sheets[0].columns[1].formula", "workbook.sheets[0].rows[0][0]"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("issues missing %q: %s", want, joined)
		}
	}
}

func TestValidateWorkbookRejectsCSVFormulaAndNonNullFormulaCell(t *testing.T) {
	engine := NewEngine(Config{})
	for _, raw := range []json.RawMessage{
		json.RawMessage(`{"schemaVersion":1,"sheets":[{"name":"S","columns":[{"title":"A","formula":"=A{row}+1"}],"csvPath":"data.csv"}]}`),
		json.RawMessage(`{"schemaVersion":1,"sheets":[{"name":"S","columns":[{"title":"A","formula":"=A{row}+1"}],"rows":[[1]]}]}`),
		json.RawMessage(`{"schemaVersion":1,"sheets":[{"name":"S","columns":[{"title":"D","format":"date"}],"rows":[["bad-date"]]}]}`),
	} {
		if err := engine.ValidateInput(context.Background(), RenderRequest{Format: FormatXLSX, RawWorkbook: raw}); !errors.Is(err, ErrValidation) {
			t.Fatalf("expected rejection for %s, got %v", raw, err)
		}
	}
}

func TestValidateFormulaWhitelist(t *testing.T) {
	for _, formula := range []string{
		"=SUM(B2:B10)", "SUMIF(A:A,\">0\",B:B)", "IF(A1>0,\"ok\",\"no\")",
		"'My Sheet'!A1+Sheet2!B2", "ROUND(A1*0.125,2)", "=B{row}*C{row}",
	} {
		if err := validateFormula(formula); err != nil {
			t.Fatalf("validateFormula(%q) = %v", formula, err)
		}
	}
	for _, formula := range []string{
		"=WEBSERVICE(\"https://evil\")", "HYPERLINK(\"https://evil\",\"x\")", "[book.xlsx]Sheet1!A1", "'[book.xlsx]Sheet1'!A1",
		"INDIRECT(\"A1\")", "CMD|'/C calc'!A1", "==1", "SUM(A1",
	} {
		if err := validateFormula(formula); err == nil {
			t.Fatalf("validateFormula(%q) should fail", formula)
		}
	}
}

func TestRequiredAssetsDeduplicates(t *testing.T) {
	engine := NewEngine(Config{})
	raw := json.RawMessage(`{"schemaVersion":1,"blocks":[{"type":"image","path":"assets/a.png"},{"type":"image","path":"assets/a.png"}]}`)
	refs, err := engine.RequiredAssets(RenderRequest{Format: FormatDOCX, RawDocument: raw})
	if err != nil {
		t.Fatal(err)
	}
	if len(refs.ImagePaths) != 1 || refs.ImagePaths[0] != "assets/a.png" {
		t.Fatalf("refs = %+v", refs)
	}
}

func TestValidateAssetsRejectsTruncatedImage(t *testing.T) {
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	data := buffer.Bytes()
	values, issues, err := validateAssets(context.Background(), []Asset{{Path: "assets/a.png", Bytes: data[:len(data)/2]}}, AssetRefs{ImagePaths: []string{"assets/a.png"}}, nil, nil, nil)
	if err == nil || len(issues) == 0 {
		t.Fatalf("truncated image accepted: values=%d issues=%v err=%v", len(values), issues, err)
	}
	if values["assets/a.png"].Bytes == nil {
		t.Fatal("asset snapshot not retained")
	}
}

func TestValidateAssetsCountsRepeatedImageUsage(t *testing.T) {
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	blocks := make([]map[string]any, MaxImages+1)
	for index := range blocks {
		blocks[index] = map[string]any{"type": "image", "path": "assets/a.png"}
	}
	raw, err := json.Marshal(map[string]any{"schemaVersion": 1, "blocks": blocks})
	if err != nil {
		t.Fatal(err)
	}
	document, err := decodeDocument(raw)
	if err != nil {
		t.Fatal(err)
	}
	_, issues, err := validateAssets(context.Background(), []Asset{{Path: "assets/a.png", Bytes: buffer.Bytes()}}, AssetRefs{ImagePaths: []string{"assets/a.png"}}, document, nil, nil)
	if err == nil || len(issues) == 0 {
		t.Fatalf("repeated image usage accepted: issues=%v err=%v", issues, err)
	}
}

func TestParseCSVValueAndBudget(t *testing.T) {
	if value, err := parseCSVValue("9007199254740993", "text"); err != nil || value != "9007199254740993" {
		t.Fatalf("text value = %v, %v", value, err)
	}
	if _, err := parseCSVValue("9007199254740993", "int"); err == nil {
		t.Fatal("long numeric id should be rejected")
	}
	if _, err := parseCSVValue("2026-12-23", "date"); err != nil {
		t.Fatal(err)
	}
	asset := Asset{Path: "data.csv", Bytes: []byte("name,amount\nA,=1+1\n")}
	sheet := SheetSpec{Columns: []ColumnSpec{{Title: "Name", Format: "text"}, {Title: "Amount", Format: "text"}}}
	budget, err := parseCSVSnapshot(context.Background(), asset, sheet)
	if err != nil || budget.Rows != 1 || budget.Cells != 2 {
		t.Fatalf("budget = %+v, %v", budget, err)
	}
	asset.Bytes = append([]byte{0xEF, 0xBB, 0xBF}, asset.Bytes...)
	if _, err := parseCSVSnapshot(context.Background(), asset, sheet); err != nil {
		t.Fatalf("BOM CSV rejected: %v", err)
	}
}

func TestValidateAssetsHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := validateAssets(ctx, nil, AssetRefs{}, nil, nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
}

func TestRenderHonorsCancellationBeforeDispatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	engine := NewEngine(Config{})
	_, err := engine.Render(ctx, RenderRequest{Format: FormatDOCX, RawDocument: json.RawMessage(`{"schemaVersion":1,"blocks":[]}`)}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
}

func issuePaths(issues []Issue) string {
	var builder strings.Builder
	for _, issue := range issues {
		builder.WriteString(issue.Path)
		builder.WriteByte('\n')
	}
	return builder.String()
}
