package builtin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"walle-agent/internal/docgen"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

func TestFileWriteNotifiesOnlyAfterCommittedWrites(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var changes []tools.RunFileChange
	writer, err := NewFileWriteWithRecorder(workspace, func(context.Context, *storage.RunFile) error { return nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{
		ConversationID: "conversation", RunID: "run", MessageID: "message", Workspace: workspace,
		WorkspaceMode: storage.WorkspaceBound, WorkspaceBound: true,
		NotifyRunFileChanged: func(change tools.RunFileChange) { changes = append(changes, change) },
	})
	if _, err := writer.InvokableRun(ctx, `{"path":"a.txt","content":"after\n"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.InvokableRun(ctx, `{"path":"a.txt","content":"more\n","append":true}`); err != nil {
		t.Fatal(err)
	}
	if len(changes) != 2 {
		t.Fatalf("file changes = %+v", changes)
	}
	first, latest := changes[0], changes[1]
	if !first.Recorded || first.State != "modified" || first.Added != 1 || first.Removed != 1 {
		t.Fatalf("first change = %+v", first)
	}
	if !latest.Recorded || latest.State != "modified" || latest.Added != 2 || latest.Removed != 1 {
		t.Fatalf("latest change must be cumulative, got %+v", latest)
	}

	if _, err := writer.InvokableRun(ctx, `{"path":"../outside.txt","content":"blocked"}`); err == nil {
		t.Fatal("outside write must be rejected")
	}
	if len(changes) != 2 {
		t.Fatalf("rejected write emitted a change: %+v", changes)
	}
}

func TestFileWriteRecordFailureNotifiesUnrecordedWithoutFailingWrite(t *testing.T) {
	workspace := t.TempDir()
	var changes []tools.RunFileChange
	writer, err := NewFileWriteWithRecorder(workspace, func(context.Context, *storage.RunFile) error {
		return errors.New("record unavailable")
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{
		ConversationID: "conversation", RunID: "run", MessageID: "message", Workspace: workspace,
		WorkspaceMode: storage.WorkspaceBound, WorkspaceBound: true,
		NotifyRunFileChanged: func(change tools.RunFileChange) { changes = append(changes, change) },
	})
	out, err := writer.InvokableRun(ctx, `{"path":"a.txt","content":"written"}`)
	if err != nil {
		t.Fatalf("record failure must not fail the committed write: %v", err)
	}
	if len(changes) != 1 || changes[0].Recorded || changes[0].State != "unrecorded" || changes[0].Added != 0 || changes[0].Removed != 0 {
		t.Fatalf("unrecorded change = %+v", changes)
	}
	if _, err := os.Stat(filepath.Join(workspace, "a.txt")); err != nil {
		t.Fatal(err)
	}
	if out == "" {
		t.Fatal("missing degraded display notice")
	}
}

func TestDocumentRenderNotifiesGeneratedFile(t *testing.T) {
	workspace := t.TempDir()
	engine := docgen.NewEngine(docgen.Config{})
	var changes []tools.RunFileChange
	render, err := NewDocumentRender(workspace, engine, func(context.Context, *storage.RunFile) error { return nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{
		ConversationID: "conversation", RunID: "run", MessageID: "message", Workspace: workspace,
		WorkspaceMode: storage.WorkspaceBound, WorkspaceBound: true, PermissionMode: tools.PermAuto,
		NotifyRunFileChanged: func(change tools.RunFileChange) { changes = append(changes, change) },
	})
	args := `{"path":"out/report.md","format":"md","document":{"schemaVersion":1,"blocks":[{"type":"paragraph","text":"hello"}]}}`
	entry := tools.Entry{Name: "document_render", Tool: render, Risk: tools.RiskMedium, Effect: tools.EffectReported}
	if _, err := tools.ExecuteGuarded(ctx, entry, args, nil); err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Path != "out/report.md" || changes[0].Source != "document_render" || !changes[0].Recorded || changes[0].State != "excluded" {
		t.Fatalf("document change = %+v", changes)
	}
}
