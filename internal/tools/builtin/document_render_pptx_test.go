package builtin

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walle-agent/internal/docgen"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

type documentPPTXBackend struct {
	available bool
	convert   func(context.Context, docgen.RenderRequest, *docgen.DeckIR, map[string]docgen.Asset, string) (string, []docgen.Issue, error)
}

func (b *documentPPTXBackend) ID() string { return "test-pptx" }

func (b *documentPPTXBackend) Available(context.Context) bool { return b.available }

func (b *documentPPTXBackend) Convert(ctx context.Context, req docgen.RenderRequest, deck *docgen.DeckIR, assets map[string]docgen.Asset, outDir string) (string, []docgen.Issue, error) {
	return b.convert(ctx, req, deck, assets, outDir)
}

func TestDocumentRenderPPTXWritesFileAndEvidence(t *testing.T) {
	workspace := t.TempDir()
	backend := &documentPPTXBackend{available: true, convert: func(_ context.Context, _ docgen.RenderRequest, deck *docgen.DeckIR, _ map[string]docgen.Asset, outDir string) (string, []docgen.Issue, error) {
		path := filepath.Join(outDir, "output.pptx")
		if err := os.WriteFile(path, documentTestPPTX(t, len(deck.Slides)), 0o600); err != nil {
			t.Fatalf("write PPTX: %v", err)
		}
		return path, nil, nil
	}}
	engine := docgen.NewEngine(docgen.Config{PPTXBackends: []docgen.PPTXBackend{backend}})
	var recorded *storage.RunFile
	renderTool, err := NewDocumentRender(workspace, engine, func(_ context.Context, file *storage.RunFile) error {
		copy := *file
		recorded = &copy
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(map[string]any{
		"path": "out/deck.pptx", "format": "pptx",
		"deck": json.RawMessage(`{"schemaVersion":1,"size":"16:9","slides":[{"layout":"title","title":"标题"},{"layout":"blank","placeholders":{"body":{"text":"正文"}}}]}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	journal := &taskEffectReceiptJournal{}
	out, err := executeDocumentRender(t, workspace, engine, renderTool, journal, string(args), true)
	if err != nil {
		t.Fatalf("ExecuteGuarded: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(workspace, "out", "deck.pptx"))
	if err != nil || !bytes.HasPrefix(data, []byte("PK")) {
		t.Fatalf("PPTX file missing or invalid: %v", err)
	}
	if recorded == nil || recorded.RelativePath != "out/deck.pptx" || recorded.Source != "document_render" {
		t.Fatalf("unexpected run file evidence: %+v", recorded)
	}
	if journal.result.Status != storage.TaskOperationSucceeded || !strings.Contains(out, "PowerPoint 演示文稿") || !strings.Contains(out, "2 页幻灯片") {
		t.Fatalf("unexpected PPTX result: output=%q journal=%+v", out, journal.result)
	}
	if strings.Contains(out, workspace) {
		t.Fatalf("tool output leaked host path: %q", out)
	}
}

func TestDocumentRenderPPTXTimeoutIsModelVisibleAndNotStarted(t *testing.T) {
	workspace := t.TempDir()
	backend := &documentPPTXBackend{available: true, convert: func(context.Context, docgen.RenderRequest, *docgen.DeckIR, map[string]docgen.Asset, string) (string, []docgen.Issue, error) {
		return "", nil, &docgen.PPTXBackendTimeoutError{Cause: context.DeadlineExceeded}
	}}
	engine := docgen.NewEngine(docgen.Config{PPTXBackends: []docgen.PPTXBackend{backend}})
	renderTool, err := NewDocumentRender(workspace, engine, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	args := `{"path":"out/deck.pptx","format":"pptx","deck":{"schemaVersion":1,"size":"16:9","slides":[{"layout":"blank"}]}}`
	journal := &taskEffectReceiptJournal{}
	out, err := executeDocumentRender(t, workspace, engine, renderTool, journal, args, true)
	if err != nil {
		t.Fatalf("PPTX timeout escaped as fatal: %v", err)
	}
	if !strings.Contains(out, "PPTX 转换超时") || journal.result.Status != storage.TaskOperationFailed || !journal.result.NotStarted {
		t.Fatalf("unexpected timeout result: output=%q journal=%+v", out, journal.result)
	}
	var receipt tools.EffectEvidence
	if err := json.Unmarshal([]byte(journal.result.Evidence), &receipt); err != nil || receipt.Reason != "pptx_timeout" {
		t.Fatalf("unexpected timeout receipt: %+v / %v", receipt, err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "out", "deck.pptx")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("timeout wrote target: %v", err)
	}
}

func documentTestPPTX(t *testing.T, slides int) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	var slideOverrides strings.Builder
	for index := 1; index <= slides; index++ {
		fmt.Fprintf(&slideOverrides, `<Override PartName="/ppt/slides/slide%d.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/>`, index)
	}
	parts := map[string]string{
		"[Content_Types].xml":                          fmt.Sprintf(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/><Override PartName="/ppt/slideMasters/slideMaster1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slideMaster+xml"/><Override PartName="/ppt/slideLayouts/slideLayout1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slideLayout+xml"/><Override PartName="/ppt/theme/theme1.xml" ContentType="application/vnd.openxmlformats-officedocument.theme+xml"/>%s</Types>`, slideOverrides.String()),
		"_rels/.rels":                                  `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`,
		"ppt/presentation.xml":                         fmt.Sprintf(`<p:presentation xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst><p:sldIdLst>%s</p:sldIdLst><p:sldSz cx="12192000" cy="6858000" type="screen16x9"/></p:presentation>`, documentSlideIDList(slides)),
		"ppt/_rels/presentation.xml.rels":              fmt.Sprintf(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideMaster" Target="slideMasters/slideMaster1.xml"/>%s</Relationships>`, documentSlideRelationships(slides)),
		"ppt/slideMasters/slideMaster1.xml":            `<p:sldMaster xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><p:cSld><p:spTree/></p:cSld><p:clrMap/><p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/></p:sldLayoutIdLst></p:sldMaster>`,
		"ppt/slideMasters/_rels/slideMaster1.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/slideLayout1.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/theme" Target="../theme/theme1.xml"/></Relationships>`,
		"ppt/slideLayouts/slideLayout1.xml":            `<p:sldLayout xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld><p:spTree/></p:cSld></p:sldLayout>`,
		"ppt/slideLayouts/_rels/slideLayout1.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideMaster" Target="../slideMasters/slideMaster1.xml"/></Relationships>`,
		"ppt/theme/theme1.xml":                         `<a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" name="Office Theme"><a:themeElements/></a:theme>`,
	}
	for index := 1; index <= slides; index++ {
		parts[fmt.Sprintf("ppt/slides/slide%d.xml", index)] = `<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld><p:spTree/></p:cSld></p:sld>`
		parts[fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", index)] = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/slideLayout1.xml"/></Relationships>`
	}
	names := make([]string, 0, len(parts))
	for name := range parts {
		names = append(names, name)
	}
	for index := 1; index < len(names); index++ {
		for current := index; current > 0 && names[current] < names[current-1]; current-- {
			names[current], names[current-1] = names[current-1], names[current]
		}
	}
	for _, name := range names {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatalf("create ZIP part: %v", err)
		}
		if _, err := entry.Write([]byte(parts[name])); err != nil {
			t.Fatalf("write ZIP part: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close ZIP: %v", err)
	}
	return buffer.Bytes()
}

func documentSlideIDList(slides int) string {
	var builder strings.Builder
	for index := 1; index <= slides; index++ {
		fmt.Fprintf(&builder, `<p:sldId id="%d" r:id="rId%d"/>`, index+255, index+1)
	}
	return builder.String()
}

func documentSlideRelationships(slides int) string {
	var builder strings.Builder
	for index := 1; index <= slides; index++ {
		fmt.Fprintf(&builder, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide%d.xml"/>`, index+1, index)
	}
	return builder.String()
}
