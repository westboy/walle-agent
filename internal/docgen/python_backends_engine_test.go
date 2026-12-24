package docgen

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type engineIRPDFBackend struct {
	available   bool
	availableFn func(context.Context) bool
	convertIR   func(context.Context, RenderRequest, *DocumentIR, map[string]Asset, string) (string, []Issue, error)
}

func (b *engineIRPDFBackend) ID() string { return "test-ir" }

func (b *engineIRPDFBackend) Available(ctx context.Context) bool {
	if b.availableFn != nil {
		return b.availableFn(ctx)
	}
	return b.available
}

func (b *engineIRPDFBackend) ConvertIR(ctx context.Context, req RenderRequest, document *DocumentIR, assets map[string]Asset, outDir string) (string, []Issue, error) {
	return b.convertIR(ctx, req, document, assets, outDir)
}

type enginePPTXBackend struct {
	available   bool
	availableFn func(context.Context) bool
	convert     func(context.Context, RenderRequest, *DeckIR, map[string]Asset, string) (string, []Issue, error)
}

func (b *enginePPTXBackend) ID() string { return "test-pptx" }

func (b *enginePPTXBackend) Available(ctx context.Context) bool {
	if b.availableFn != nil {
		return b.availableFn(ctx)
	}
	return b.available
}

func (b *enginePPTXBackend) Convert(ctx context.Context, req RenderRequest, deck *DeckIR, assets map[string]Asset, outDir string) (string, []Issue, error) {
	return b.convert(ctx, req, deck, assets, outDir)
}

func TestEnginePDFPrefersFileBackendOverIRBackend(t *testing.T) {
	fileBackend := &pdfStubBackend{id: "file-first", available: true, supports: true, convert: func(_ context.Context, _, out string) (string, error) {
		path := filepath.Join(out, "input.pdf")
		return path, os.WriteFile(path, testPDFBytes(1), 0o600)
	}}
	irBackend := &engineIRPDFBackend{availableFn: func(context.Context) bool {
		t.Fatal("IR backend should not be probed when a file backend is available")
		return true
	}}
	engine := NewEngine(Config{PDFBackends: []PDFBackend{fileBackend}, IRPDFBackends: []IRPDFBackend{irBackend}})
	output, err := engine.Render(context.Background(), pdfTestRequest(t, ""), nil)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if output.Report.BackendUsed != "file-first" || output.Report.Renderer != "file-first-pdf" {
		t.Fatalf("unexpected report: %+v", output.Report)
	}
}

func TestEnginePDFUsesIRBackendAndSelfVerifies(t *testing.T) {
	backend := &engineIRPDFBackend{available: true, convertIR: func(_ context.Context, req RenderRequest, document *DocumentIR, assets map[string]Asset, outDir string) (string, []Issue, error) {
		if req.Format != FormatPDF || document == nil {
			t.Fatalf("unexpected IR input: format=%s document=%v", req.Format, document)
		}
		path := filepath.Join(outDir, "output.pdf")
		if err := os.WriteFile(path, testPDFBytes(2), 0o600); err != nil {
			t.Fatalf("write PDF: %v", err)
		}
		return path, []Issue{{Path: "format", Code: "test_warning", Message: "test"}}, nil
	}}
	engine := NewEngine(Config{PDFBackends: []PDFBackend{}, IRPDFBackends: []IRPDFBackend{backend}})
	if err := engine.ValidateInput(context.Background(), pdfTestRequest(t, "")); err != nil {
		t.Fatalf("ValidateInput: %v", err)
	}
	output, err := engine.Render(context.Background(), pdfTestRequest(t, ""), nil)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if output.Format != FormatPDF || output.Report.BackendUsed != "test-ir" || output.Report.Renderer != "test-ir-pdf" {
		t.Fatalf("unexpected output/report: format=%s report=%+v", output.Format, output.Report)
	}
	if output.Report.Stats["pages"] != 2 || len(output.Report.Warnings) != 1 {
		t.Fatalf("unexpected stats/warnings: %+v", output.Report)
	}
}

func TestEnginePDFIRFailureFallbackAndCancellation(t *testing.T) {
	t.Run("fallback to real DOCX", func(t *testing.T) {
		backend := &engineIRPDFBackend{available: true, convertIR: func(context.Context, RenderRequest, *DocumentIR, map[string]Asset, string) (string, []Issue, error) {
			return "", nil, errors.New("secret conversion detail")
		}}
		engine := NewEngine(Config{PDFBackends: []PDFBackend{}, IRPDFBackends: []IRPDFBackend{backend}})
		req := pdfTestRequest(t, "docx")
		output, err := engine.Render(context.Background(), req, nil)
		if err != nil {
			t.Fatalf("Render: %v", err)
		}
		assertPDFFallback(t, output, "PDF 转换失败")
	})

	t.Run("no fallback preserves sanitized error", func(t *testing.T) {
		backend := &engineIRPDFBackend{available: true, convertIR: func(context.Context, RenderRequest, *DocumentIR, map[string]Asset, string) (string, []Issue, error) {
			return "", nil, newReportLabPDFError(ErrRenderFailed, "conversion failed", errors.New("secret conversion detail"))
		}}
		engine := NewEngine(Config{PDFBackends: []PDFBackend{}, IRPDFBackends: []IRPDFBackend{backend}})
		_, err := engine.Render(context.Background(), pdfTestRequest(t, ""), nil)
		if err == nil || !errors.Is(err, ErrRenderFailed) {
			t.Fatalf("Render error = %v, want render failure", err)
		}
		if err.Error() != "document render failed: conversion failed" {
			t.Fatalf("IR backend error was not sanitized: %v", err)
		}
	})

	t.Run("cancelled availability", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		backend := &engineIRPDFBackend{availableFn: func(context.Context) bool {
			cancel()
			return true
		}}
		engine := NewEngine(Config{PDFBackends: []PDFBackend{}, IRPDFBackends: []IRPDFBackend{backend}})
		if err := engine.ValidateInput(ctx, pdfTestRequest(t, "")); !errors.Is(err, context.Canceled) {
			t.Fatalf("ValidateInput error = %v, want context.Canceled", err)
		}
	})
}

func TestEnginePPTXRendersAndReportsBackend(t *testing.T) {
	imageBytes := testPPTXPNG(t)
	deck := DeckIR{SchemaVersion: 1, Size: "16:9", Theme: "party-history", Slides: []DeckSlide{
		{Layout: "title", Title: "标题"},
		{Layout: "blank", Placeholders: map[string]DeckPlaceholder{"image": {ImagePath: "images/pixel.png"}}},
	}}
	raw, err := json.Marshal(deck)
	if err != nil {
		t.Fatalf("marshal deck: %v", err)
	}
	backend := &enginePPTXBackend{available: true, convert: func(_ context.Context, req RenderRequest, got *DeckIR, assets map[string]Asset, outDir string) (string, []Issue, error) {
		if req.Format != FormatPPTX || !reflect.DeepEqual(got, &deck) {
			t.Fatalf("unexpected deck input: format=%s deck=%+v", req.Format, got)
		}
		if len(assets["images/pixel.png"].Bytes) == 0 {
			t.Fatal("deck image asset was not staged")
		}
		path := filepath.Join(outDir, "output.pptx")
		if err := os.WriteFile(path, testPPTXBytes(t, validPPTXParts(len(deck.Slides))), 0o600); err != nil {
			t.Fatalf("write PPTX: %v", err)
		}
		return path, []Issue{{Path: "format", Code: "test_warning", Message: "test"}}, nil
	}}
	engine := NewEngine(Config{PPTXBackends: []PPTXBackend{backend}})
	req := RenderRequest{Format: FormatPPTX, RawDeck: raw}
	if err := engine.ValidateInput(context.Background(), req); err != nil {
		t.Fatalf("ValidateInput: %v", err)
	}
	output, err := engine.Render(context.Background(), req, []Asset{{Path: "images/pixel.png", Bytes: imageBytes}})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if output.Format != FormatPPTX || output.Report.BackendUsed != "test-pptx" || output.Report.Renderer != "test-pptx-pptx" {
		t.Fatalf("unexpected output/report: format=%s report=%+v", output.Format, output.Report)
	}
	if output.Report.Stats["slides"] != 2 || len(output.Report.Warnings) != 1 {
		t.Fatalf("unexpected stats/warnings: %+v", output.Report)
	}
	if err := inspectPPTX(output.Bytes, 2); err != nil {
		t.Fatalf("returned PPTX failed self-verification: %v", err)
	}
}

func TestEnginePPTXBackendUnavailableAndCancellation(t *testing.T) {
	req := RenderRequest{Format: FormatPPTX, RawDeck: json.RawMessage(`{"schemaVersion":1,"size":"16:9","slides":[{"layout":"blank"}]}`)}
	engine := NewEngine(Config{PPTXBackends: []PPTXBackend{}})
	if err := engine.ValidateInput(context.Background(), req); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("ValidateInput error = %v, want backend unavailable", err)
	}
	if _, err := engine.Render(context.Background(), req, nil); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("Render error = %v, want backend unavailable", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancelled := NewEngine(Config{PPTXBackends: []PPTXBackend{&enginePPTXBackend{availableFn: func(context.Context) bool {
		cancel()
		return true
	}}}})
	if err := cancelled.ValidateInput(ctx, req); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled ValidateInput error = %v, want context.Canceled", err)
	}
}

func TestEnginePPTXInputSelectionAndRequiredAssets(t *testing.T) {
	engine := NewEngine(Config{})
	validDeck := json.RawMessage(`{"schemaVersion":1,"size":"16:9","slides":[{"layout":"blank"}]}`)
	for _, test := range []struct {
		name string
		req  RenderRequest
	}{
		{name: "deck and document", req: RenderRequest{Format: FormatPPTX, RawDeck: validDeck, RawDocument: json.RawMessage(`{}`)}},
		{name: "deck and workbook", req: RenderRequest{Format: FormatPPTX, RawDeck: validDeck, RawWorkbook: json.RawMessage(`{}`)}},
		{name: "document and deck", req: RenderRequest{Format: FormatDOCX, RawDocument: json.RawMessage(`{}`), RawDeck: validDeck}},
		{name: "unknown deck field", req: RenderRequest{Format: FormatPPTX, RawDeck: json.RawMessage(`{"schemaVersion":1,"size":"16:9","slides":[{"layout":"blank"}],"extra":true}`)}},
		{name: "custom template", req: RenderRequest{Format: FormatPPTX, RawDeck: validDeck, Template: "custom.pptx"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := engine.ValidateInput(context.Background(), test.req); !errors.Is(err, ErrValidation) {
				t.Fatalf("ValidateInput error = %v, want validation", err)
			}
		})
	}

	req := RenderRequest{Format: FormatPPTX, RawDeck: json.RawMessage(`{
		"schemaVersion":1,"size":"16:9","slides":[
			{"layout":"blank","placeholders":{"image":{"imagePath":"images/../images/a.png"}}},
			{"layout":"blank","placeholders":{"image":{"imagePath":"images/a.png"},"body":{"text":"x"}}},
			{"layout":"blank","placeholders":{"left":{"imagePath":"b.jpg"}}}
		]
	}`)}
	refs, err := engine.RequiredAssets(req)
	if err != nil {
		t.Fatalf("RequiredAssets: %v", err)
	}
	if want := []string{"b.jpg", "images/a.png"}; !reflect.DeepEqual(refs.ImagePaths, want) {
		t.Fatalf("ImagePaths = %#v, want %#v", refs.ImagePaths, want)
	}
}
