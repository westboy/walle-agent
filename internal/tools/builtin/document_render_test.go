package builtin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/docgen"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestDocumentRenderWritesFileEvidenceAndPreview(t *testing.T) {
	workspace := t.TempDir()
	engine := docgen.NewEngine(docgen.Config{})
	var recorded *storage.RunFile
	var artifactType, artifactTitle, artifactContent string
	renderTool, err := NewDocumentRender(workspace, engine, func(_ context.Context, file *storage.RunFile) error {
		copy := *file
		recorded = &copy
		return nil
	}, func(_ context.Context, _, _, typ, title, content string) (string, error) {
		artifactType, artifactTitle, artifactContent = typ, title, content
		return "artifact-1", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	journal := &taskEffectReceiptJournal{}
	document := json.RawMessage(`{"schemaVersion":1,"meta":{"title":"季度报告"},"blocks":[{"type":"heading","level":1,"text":"标题"},{"type":"paragraph","text":"正文"}]}`)
	out, err := executeDocumentRender(t, workspace, engine, renderTool, journal, documentArgs(t, "out/nested/report.html", "html", document, "", ""), true)
	if err != nil {
		t.Fatalf("ExecuteGuarded: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(workspace, "out", "nested", "report.html"))
	if err != nil || !strings.Contains(string(data), "<html") {
		t.Fatalf("HTML file missing: %v", err)
	}
	if recorded == nil || recorded.Source != "document_render" || recorded.DiffState != "excluded" || recorded.UndoState != "" || recorded.RelativePath != "out/nested/report.html" || recorded.Added != 0 || recorded.Removed != 0 || recorded.Diff != "" {
		t.Fatalf("unexpected run file evidence: %+v", recorded)
	}
	digest := sha256.Sum256(data)
	if recorded.AfterHash != hex.EncodeToString(digest[:]) {
		t.Fatalf("recorded hash does not match file: %+v", recorded)
	}
	if journal.result.Status != storage.TaskOperationSucceeded {
		t.Fatalf("journal status = %s, evidence=%s", journal.result.Status, journal.result.Evidence)
	}
	var receipt tools.EffectEvidence
	if err := json.Unmarshal([]byte(journal.result.Evidence), &receipt); err != nil || receipt.Path != "out/nested/report.html" || receipt.SHA256 != recorded.AfterHash {
		t.Fatalf("unexpected effect receipt: %+v / %v", receipt, err)
	}
	if artifactType != "html" || artifactTitle != "季度报告" || artifactContent != string(data) || !strings.Contains(out, "artifactId=artifact-1") {
		t.Fatalf("preview sync mismatch: type=%q title=%q content=%d output=%q", artifactType, artifactTitle, len(artifactContent), out)
	}
	if strings.Contains(out, workspace) {
		t.Fatalf("tool output leaked host path: %q", out)
	}
}

func TestDocumentRenderPDFFallbackUsesDOCXPathBeforeExistenceCheck(t *testing.T) {
	workspace := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workspace, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	original := []byte("original docx placeholder")
	if err := os.WriteFile(filepath.Join(workspace, "out", "report.docx"), original, 0o600); err != nil {
		t.Fatal(err)
	}
	engine := docgen.NewEngine(docgen.Config{PDFBackends: []docgen.PDFBackend{}})
	var recorded *storage.RunFile
	renderTool, err := NewDocumentRender(workspace, engine, func(_ context.Context, file *storage.RunFile) error {
		copy := *file
		recorded = &copy
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	document := json.RawMessage(`{"schemaVersion":1,"blocks":[{"type":"paragraph","text":"正文"}]}`)
	journal := &taskEffectReceiptJournal{}
	out, err := executeDocumentRender(t, workspace, engine, renderTool, journal, documentArgs(t, "out/report.pdf", "pdf", document, "", "docx"), true)
	if err != nil {
		t.Fatalf("ExecuteGuarded: %v", err)
	}
	if !strings.Contains(out, "目标文件已存在") || journal.result.Status != storage.TaskOperationFailed || !journal.result.NotStarted {
		t.Fatalf("fallback target existence was not checked: output=%q journal=%+v", out, journal.result)
	}
	var receipt tools.EffectEvidence
	if err := json.Unmarshal([]byte(journal.result.Evidence), &receipt); err != nil || receipt.Path != "out/report.docx" || receipt.Reason != "target_exists" {
		t.Fatalf("unexpected fallback rejection receipt: %+v / %v", receipt, err)
	}
	if current, err := os.ReadFile(filepath.Join(workspace, "out", "report.docx")); err != nil || string(current) != string(original) {
		t.Fatalf("existing fallback target changed: %q %v", current, err)
	}

	journal = &taskEffectReceiptJournal{}
	recorded = nil
	out, err = executeDocumentRender(t, workspace, engine, renderTool, journal, documentArgs(t, "out/report-v2.pdf", "pdf", document, "", "docx"), true)
	if err != nil {
		t.Fatalf("ExecuteGuarded fallback: %v", err)
	}
	if recorded == nil || recorded.RelativePath != "out/report-v2.docx" || journal.result.Status != storage.TaskOperationSucceeded {
		t.Fatalf("fallback did not record actual DOCX path: file=%+v journal=%+v", recorded, journal.result)
	}
	if !strings.Contains(out, "未生成 PDF") || !strings.Contains(out, "out/report-v2.docx") {
		t.Fatalf("fallback output is not explicit: %q", out)
	}
	if _, err := os.Stat(filepath.Join(workspace, "out", "report-v2.pdf")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("PDF-named file was created for DOCX bytes: %v", err)
	}
}

func TestDocumentRenderInvalidAssetFailsBeforeTargetWrite(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "broken.png"), []byte("not a png"), 0o600); err != nil {
		t.Fatal(err)
	}
	engine := docgen.NewEngine(docgen.Config{})
	renderTool, err := NewDocumentRender(workspace, engine, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	journal := &taskEffectReceiptJournal{}
	document := json.RawMessage(`{"schemaVersion":1,"blocks":[{"type":"image","path":"broken.png"}]}`)
	out, err := executeDocumentRender(t, workspace, engine, renderTool, journal, documentArgs(t, "out/report.docx", "docx", document, "", ""), true)
	if err != nil {
		t.Fatalf("invalid asset should remain a model-visible result: %v", err)
	}
	if !strings.Contains(out, "生成失败") || journal.result.Status != storage.TaskOperationFailed || !journal.result.NotStarted {
		t.Fatalf("unexpected invalid asset result: output=%q journal=%+v", out, journal.result)
	}
	var receipt tools.EffectEvidence
	if err := json.Unmarshal([]byte(journal.result.Evidence), &receipt); err != nil || receipt.Reason != "invalid_asset" {
		t.Fatalf("unexpected invalid asset receipt: %+v / %v", receipt, err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "out", "report.docx")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("target was written before asset validation: %v", err)
	}
}

func TestDocumentRenderRecordFailureDegradesWithoutBlockingDelivery(t *testing.T) {
	workspace := t.TempDir()
	engine := docgen.NewEngine(docgen.Config{})
	recordCause := errors.New("record database unavailable")
	renderTool, err := NewDocumentRender(workspace, engine, func(context.Context, *storage.RunFile) error { return recordCause }, nil)
	if err != nil {
		t.Fatal(err)
	}
	journal := &taskEffectReceiptJournal{}
	document := json.RawMessage(`{"schemaVersion":1,"blocks":[{"type":"paragraph","text":"正文"}]}`)
	out, err := executeDocumentRender(t, workspace, engine, renderTool, journal, documentArgs(t, "out/report.md", "md", document, "", ""), true)
	// run_files 变更清单只是展示记录：写失败只降级为警告，不回 operation_evidence 反杀已生成的文档（§5.7）。
	if err != nil || !strings.Contains(out, "变更记录同步暂不可用") || journal.result.Status != storage.TaskOperationSucceeded {
		t.Fatalf("record failure must degrade: out=%s err=%v receipt=%+v", out, err, journal.result)
	}
	if _, err := os.Stat(filepath.Join(workspace, "out", "report.md")); err != nil {
		t.Fatalf("file should already be committed before record failure: %v", err)
	}
}

func TestDocumentRenderPreviewFailureDoesNotFailFileDelivery(t *testing.T) {
	workspace := t.TempDir()
	engine := docgen.NewEngine(docgen.Config{})
	renderTool, err := NewDocumentRender(workspace, engine, nil, func(context.Context, string, string, string, string, string) (string, error) {
		return "", errors.New("artifact database unavailable")
	})
	if err != nil {
		t.Fatal(err)
	}
	journal := &taskEffectReceiptJournal{}
	document := json.RawMessage(`{"schemaVersion":1,"blocks":[{"type":"paragraph","text":"正文"}]}`)
	out, err := executeDocumentRender(t, workspace, engine, renderTool, journal, documentArgs(t, "out/nested/report.html", "html", document, "", ""), true)
	if err != nil {
		t.Fatalf("preview failure should not fail file delivery: %v", err)
	}
	if journal.result.Status != storage.TaskOperationSucceeded || !strings.Contains(out, "同步到产物面板失败") {
		t.Fatalf("preview failure changed file result: output=%q journal=%+v", out, journal.result)
	}
	if _, err := os.Stat(filepath.Join(workspace, "out", "nested", "report.html")); err != nil {
		t.Fatalf("HTML file missing: %v", err)
	}
}

func TestDocumentRenderAdmissionRejectionCreatesNoJournal(t *testing.T) {
	workspace := t.TempDir()
	engine := docgen.NewEngine(docgen.Config{})
	renderTool, err := NewDocumentRender(workspace, engine, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	document := json.RawMessage(`{"schemaVersion":1,"blocks":[]}`)
	for _, args := range []string{
		documentArgs(t, "report.docx", "md", document, "", ""),
		documentArgs(t, filepath.Join(workspace, "report.docx"), "docx", document, "", ""),
	} {
		journal := &taskEffectReceiptJournal{}
		out, err := executeDocumentRender(t, workspace, engine, renderTool, journal, args, true)
		if err != nil {
			t.Fatalf("admission rejection escaped guard: %v", err)
		}
		if journal.began || !strings.Contains(out, "工具调用已拒绝") {
			t.Fatalf("admission rejection created journal or wrong output: began=%v output=%q", journal.began, out)
		}
	}
	if _, err := os.Stat(filepath.Join(workspace, "report.docx")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected call wrote target: %v", err)
	}
}

func TestDocumentRenderOverwriteRecordsBeforeAndAfterHash(t *testing.T) {
	workspace := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workspace, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	original := []byte("old markdown")
	if err := os.WriteFile(filepath.Join(workspace, "out", "report.md"), original, 0o600); err != nil {
		t.Fatal(err)
	}
	oldDigest := sha256.Sum256(original)
	engine := docgen.NewEngine(docgen.Config{})
	var recorded *storage.RunFile
	renderTool, err := NewDocumentRender(workspace, engine, func(_ context.Context, file *storage.RunFile) error {
		copy := *file
		recorded = &copy
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	journal := &taskEffectReceiptJournal{}
	document := json.RawMessage(`{"schemaVersion":1,"blocks":[{"type":"paragraph","text":"new markdown"}]}`)
	args := documentArgs(t, "out/report.md", "md", document, "", "")
	var input map[string]any
	if err := json.Unmarshal([]byte(args), &input); err != nil {
		t.Fatal(err)
	}
	input["overwrite"] = true
	argsBytes, _ := json.Marshal(input)
	out, err := executeDocumentRender(t, workspace, engine, renderTool, journal, string(argsBytes), true)
	if err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	if journal.result.Status != storage.TaskOperationSucceeded || recorded == nil || recorded.BeforeHash != hex.EncodeToString(oldDigest[:]) || recorded.AfterHash == recorded.BeforeHash {
		t.Fatalf("overwrite evidence mismatch: output=%q file=%+v journal=%+v", out, recorded, journal.result)
	}
}

type documentTimeoutRunner struct{}

func (documentTimeoutRunner) Run(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
	return "", "", 0, context.DeadlineExceeded
}

func TestDocumentRenderPDFTimeoutIsModelVisibleAndNotStarted(t *testing.T) {
	workspace := t.TempDir()
	executable := filepath.Join(workspace, "soffice.exe")
	if err := os.WriteFile(executable, []byte("fake"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(executable, 0o700); err != nil {
		t.Fatal(err)
	}
	engine := docgen.NewEngine(docgen.Config{LibreOfficePath: executable, Runner: documentTimeoutRunner{}})
	renderTool, err := NewDocumentRender(workspace, engine, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	journal := &taskEffectReceiptJournal{}
	core, observed := observer.New(zap.WarnLevel)
	document := json.RawMessage(`{"schemaVersion":1,"blocks":[{"type":"paragraph","text":"正文"}]}`)
	out, err := executeDocumentRender(t, workspace, engine, renderTool, journal, documentArgs(t, "out/report.pdf", "pdf", document, "", ""), true, zap.New(core))
	if err != nil {
		t.Fatalf("PDF timeout should not escape as fatal: %v", err)
	}
	if !strings.Contains(out, "PDF 转换超时") || journal.result.Status != storage.TaskOperationFailed || !journal.result.NotStarted {
		t.Fatalf("unexpected timeout result: output=%q journal=%+v", out, journal.result)
	}
	var receipt tools.EffectEvidence
	if err := json.Unmarshal([]byte(journal.result.Evidence), &receipt); err != nil || receipt.Reason != "pdf_timeout" {
		t.Fatalf("unexpected timeout receipt: %+v / %v", receipt, err)
	}
	logs := observed.FilterMessage("document.render_failed").All()
	if len(logs) != 1 {
		t.Fatalf("diagnostic log count = %d, want 1", len(logs))
	}
	fields := logs[0].ContextMap()
	if fields["cause_kind"] != "pdf_timeout" || !strings.Contains(fmt.Sprint(fields["root_cause"]), "context deadline exceeded") || strings.Contains(fmt.Sprint(fields["root_cause"]), workspace) {
		t.Fatalf("unsafe or incomplete diagnostic fields: %+v", fields)
	}
	if _, err := os.Stat(filepath.Join(workspace, "out", "report.pdf")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("timeout wrote target: %v", err)
	}
}

func executeDocumentRender(t *testing.T, workspace string, engine *docgen.Engine, renderTool tool.InvokableTool, journal *taskEffectReceiptJournal, args string, validate bool, loggers ...*zap.Logger) (string, error) {
	t.Helper()
	runContext := &tools.RunContext{
		PermissionMode: tools.PermAuto, RunID: "run-doc", ConversationID: "conversation-doc", MessageID: "message-doc",
		Workspace: workspace, WorkspaceMode: storage.WorkspaceBound, WorkspaceBound: true, OperationJournal: journal,
	}
	if len(loggers) > 0 {
		runContext.Logger = loggers[0]
	}
	ctx := tools.WithRunContext(context.Background(), runContext)
	entry := tools.Entry{
		Name: "document_render", Identity: "document_render", Version: "1", Risk: tools.RiskMedium,
		Effect: tools.EffectReported, PostExecutionReview: tools.PostExecutionReviewNever, Tool: renderTool,
	}
	if validate {
		entry.ValidateInput = NewDocumentRenderValidator(workspace, engine).ValidateInput
	}
	return tools.ExecuteGuarded(ctx, entry, args, nil)
}
