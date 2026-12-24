package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walle-agent/internal/docgen"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

func TestDocumentRenderValidatorPathAndJSONRules(t *testing.T) {
	workspace := t.TempDir()
	engine := docgen.NewEngine(docgen.Config{})
	validator := NewDocumentRenderValidator(workspace, engine)
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{Workspace: workspace, WorkspaceBound: true, WorkspaceMode: storage.WorkspaceBound})
	validDocument := json.RawMessage(`{"schemaVersion":1,"blocks":[]}`)
	for _, test := range []struct {
		name string
		args string
		ok   bool
	}{
		{name: "valid markdown", args: documentArgs(t, "newdir/report.md", "md", validDocument, "", ""), ok: true},
		{name: "absolute path", args: documentArgs(t, filepath.Join(workspace, "report.docx"), "docx", validDocument, "", "")},
		{name: "parent escape", args: documentArgs(t, "../report.docx", "docx", validDocument, "", "")},
		{name: "extension mismatch", args: documentArgs(t, "report.docx", "md", validDocument, "", "")},
		{name: "long segment", args: documentArgs(t, strings.Repeat("a", 101)+".docx", "docx", validDocument, "", "")},
		{name: "unknown field", args: `{"path":"report.docx","format":"docx","document":{},"unknown":true}`},
		{name: "fallback on docx", args: documentArgs(t, "report.docx", "docx", validDocument, "", "docx")},
		{name: "preview on docx", args: `{"path":"report.docx","format":"docx","document":{},"previewInPanel":true}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := validator.ValidateInput(ctx, test.args)
			if test.ok && err != nil {
				t.Fatalf("ValidateInput = %v", err)
			}
			if !test.ok && err == nil {
				t.Fatal("expected validation failure")
			}
		})
	}
	if _, err := os.Stat(filepath.Join(workspace, "newdir")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("validator created target directory: %v", err)
	}
}

func TestDocumentRenderValidatorAssetsAndPDFAvailability(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "image.png"), []byte("not a real png"), 0o600); err != nil {
		t.Fatal(err)
	}
	engine := docgen.NewEngine(docgen.Config{PDFBackends: []docgen.PDFBackend{}})
	validator := NewDocumentRenderValidator(workspace, engine)
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{Workspace: workspace, WorkspaceBound: true, WorkspaceMode: storage.WorkspaceBound})
	imageDocument := json.RawMessage(`{"schemaVersion":1,"blocks":[{"type":"image","path":"image.png"}]}`)
	if err := validator.ValidateInput(ctx, documentArgs(t, "report.docx", "docx", imageDocument, "", "")); err != nil {
		t.Fatalf("lightweight asset check should not decode image: %v", err)
	}
	missingDocument := json.RawMessage(`{"schemaVersion":1,"blocks":[{"type":"image","path":"missing.png"}]}`)
	if err := validator.ValidateInput(ctx, documentArgs(t, "report.docx", "docx", missingDocument, "", "")); err == nil {
		t.Fatal("missing asset should fail admission")
	}
	validDocument := json.RawMessage(`{"schemaVersion":1,"blocks":[]}`)
	if err := validator.ValidateInput(ctx, documentArgs(t, "report.pdf", "pdf", validDocument, "", "")); !errors.Is(err, docgen.ErrBackendUnavailable) {
		t.Fatalf("PDF without backend = %v", err)
	}
	if err := validator.ValidateInput(ctx, documentArgs(t, "report.pdf", "pdf", validDocument, "", "docx")); err != nil {
		t.Fatalf("PDF fallback should pass admission: %v", err)
	}
}

func TestDocumentRenderValidatorAcceptsPPTXPath(t *testing.T) {
	if err := validateDocumentRenderPath(documentRenderInput{Path: "output/deck.pptx", Format: "pptx"}); err != nil {
		t.Fatalf("PPTX path rejected: %v", err)
	}
	if err := validateDocumentRenderPath(documentRenderInput{Path: "output/deck.docx", Format: "pptx"}); err == nil {
		t.Fatal("PPTX format accepted a DOCX extension")
	}
}

func TestDocumentRenderValidatorDeckRulesAndAvailability(t *testing.T) {
	workspace := t.TempDir()
	validator := NewDocumentRenderValidator(workspace, docgen.NewEngine(docgen.Config{}))
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{Workspace: workspace, WorkspaceBound: true, WorkspaceMode: storage.WorkspaceBound})
	validDeck := json.RawMessage(`{"schemaVersion":1,"size":"16:9","slides":[{"layout":"blank"}]}`)
	encode := func(args map[string]any) string {
		t.Helper()
		data, err := json.Marshal(args)
		if err != nil {
			t.Fatalf("marshal args: %v", err)
		}
		return string(data)
	}
	if err := validator.ValidateInput(ctx, encode(map[string]any{"path": "deck.pptx", "format": "pptx", "deck": validDeck})); !errors.Is(err, docgen.ErrBackendUnavailable) {
		t.Fatalf("PPTX without backend = %v", err)
	}
	for _, test := range []struct {
		name string
		args map[string]any
	}{
		{name: "deck and document", args: map[string]any{"path": "deck.pptx", "format": "pptx", "deck": validDeck, "document": json.RawMessage(`{}`)}},
		{name: "deck and workbook", args: map[string]any{"path": "deck.pptx", "format": "pptx", "deck": validDeck, "workbook": json.RawMessage(`{}`)}},
		{name: "fallback", args: map[string]any{"path": "deck.pptx", "format": "pptx", "deck": validDeck, "fallbackFormat": "docx"}},
		{name: "custom template", args: map[string]any{"path": "deck.pptx", "format": "pptx", "deck": validDeck, "template": "custom.pptx"}},
		{name: "unknown deck field", args: map[string]any{"path": "deck.pptx", "format": "pptx", "deck": json.RawMessage(`{"schemaVersion":1,"size":"16:9","slides":[{"layout":"blank"}],"extra":true}`)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := validator.ValidateInput(ctx, encode(test.args)); err == nil {
				t.Fatal("ValidateInput should reject invalid PPTX arguments")
			}
		})
	}
}

func documentArgs(t *testing.T, path, format string, document json.RawMessage, template, fallback string) string {
	t.Helper()
	args := map[string]any{"path": path, "format": format, "document": document}
	if template != "" {
		args["template"] = template
	}
	if fallback != "" {
		args["fallbackFormat"] = fallback
	}
	data, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal document args: %v", err)
	}
	return string(data)
}
