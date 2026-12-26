package services

import (
	"os"
	"path/filepath"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"
)

func TestRunResultServiceExcludesInternalArtifactFiles(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "内部临时文件"}
	if err := conversations.Create(t.Context(), conversation); err != nil {
		t.Fatal(err)
	}
	runs := storage.NewRunRepo(db, testTaskPolicy())
	prepared, err := runs.Prepare(t.Context(), storage.PrepareRunInput{ConversationID: conversation.ID, Content: "执行"})
	if err != nil {
		t.Fatal(err)
	}
	results := storage.NewRunResultRepo(db)
	for _, file := range []*storage.RunFile{
		{RunID: prepared.Run.ID, WorkspacePath: "/workspace", RelativePath: ".walle-stage.patch", Source: "file_write"},
		{RunID: prepared.Run.ID, WorkspacePath: "/workspace", RelativePath: "main.go", Source: "file_write"},
	} {
		if err := results.AddFile(t.Context(), file); err != nil {
			t.Fatal(err)
		}
	}
	service := NewRunResultService(runs, results, storage.NewArtifactRepo(db), storage.NewMessageRepo(db), nil, nil, nil)
	outputs, err := service.GetRunOutputs(conversation.ID, prepared.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(outputs.Files) != 1 || outputs.Files[0].RelativePath != "main.go" {
		t.Fatalf("outputs = %+v, want only main.go", outputs.Files)
	}
	detail, err := service.GetRunDetail(conversation.ID, prepared.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Files) != 1 || detail.Files[0].RelativePath != "main.go" {
		t.Fatalf("detail files = %+v, want only main.go", detail.Files)
	}
}

func TestUndoRunFilesRejectsInternalArtifact(t *testing.T) {
	c := newUndoCase(t)
	writer, err := builtin.NewFileWriteWithRecorder(c.root, c.service.resultRepo.AddFile, c.service.resultRepo.SaveOriginal)
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{RunID: c.run, ConversationID: c.conv, Workspace: c.root, WorkspaceBound: true})
	if _, err := writer.InvokableRun(ctx, `{"path":".walle-stage.patch","content":"staged"}`); err != nil {
		t.Fatal(err)
	}
	if err := c.undo(c.conv, c.run, []string{".walle-stage.patch"}); err == nil {
		t.Fatal("internal staging patch was undoable")
	}
	if _, err := os.Stat(filepath.Join(c.root, ".walle-stage.patch")); err != nil {
		t.Fatalf("internal staging patch changed after rejected undo: %v", err)
	}
}
