package services

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"
	"walle-agent/internal/workspace"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

type undoCase struct {
	root, conv, other, run string
	db                     *storage.DB
	service                *RunResultService
}

func (c *undoCase) undo(conversationID, runID string, paths []string) error {
	issue, err := c.service.UndoRunFiles(conversationID, runID, paths)
	if issue != nil {
		return errors.New(issue.Message)
	}
	return err
}

func (c *undoCase) open(t *testing.T) {
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	c.db = db
	c.service = NewRunResultService(storage.NewRunRepo(db, testTaskPolicy()), storage.NewRunResultRepo(db), storage.NewArtifactRepo(db), storage.NewMessageRepo(db), nil, nil, nil)
	c.service.resolver = workspace.NewResolver(storage.NewConversationRepo(db), c.root)
}

func newUndoCase(t *testing.T) *undoCase {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	root, _, err := workspace.CanonicalizeDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := &undoCase{root: root}
	c.open(t)
	t.Cleanup(func() { c.db.Close() })
	for _, id := range []*string{&c.conv, &c.other} {
		conversation := &storage.Conversation{Title: "撤销测试", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: root}
		if err := storage.NewConversationRepo(c.db).Create(t.Context(), conversation); err != nil {
			t.Fatal(err)
		}
		*id = conversation.ID
	}
	for _, name := range []string{"a.md", "b.md", "empty.txt", ".env"} {
		text := "before\r\n"
		if name == "empty.txt" {
			text = ""
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	identity, err := agent.TaskWorkspaceIdentity(root)
	if err != nil {
		t.Fatal(err)
	}
	runs := c.service.runRepo
	record, err := runs.Prepare(t.Context(), storage.PrepareRunInput{ConversationID: c.conv, Content: "测试", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: root, WorkspaceIdentity: identity})
	if err != nil {
		t.Fatal(err)
	}
	c.run = record.Run.ID
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{RunID: c.run, ConversationID: c.conv, Workspace: root, WorkspaceBound: true})
	writer, err := builtin.NewFileWriteWithRecorder(root, c.service.resultRepo.AddFile, c.service.resultRepo.SaveOriginal)
	if err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{
		`{"path":"a.md","content":"intermediate"}`, `{"path":"a.md","oldText":"intermediate","content":"after"}`,
		`{"path":"b.md","content":"append","append":true}`, `{"path":"empty.txt","content":"was empty"}`,
		`{"path":"folder/new.md","content":"new"}`, `{"path":"folder/new.md","content":" text","append":true}`,
		`{"path":".env","content":"excluded"}`,
	} {
		if _, err := writer.InvokableRun(ctx, arg); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.undo(c.conv, c.run, []string{"a.md"}); err == nil {
		t.Fatal("active run accepted")
	}
	if err := runs.Finish(t.Context(), storage.FinishRunInput{RunID: c.run, ConversationID: c.conv, AssistantMessageID: record.AssistantMessage.ID, MessageStatus: storage.StatusDone}); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c *undoCase) expect(t *testing.T, name, want string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(c.root, name))
	if err != nil || string(b) != want {
		t.Fatalf("%s = %q, %v", name, b, err)
	}
}

func TestUndoRunFilesWithoutGitAfterRestart(t *testing.T) {
	c := newUndoCase(t)
	entries, err := os.ReadDir(filepath.Join(c.db.DataDir(), "snapshots"))
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected two unique baselines, got %v, %v", entries, err)
	}
	if err := c.db.Close(); err != nil {
		t.Fatal(err)
	}
	c.open(t)
	if err := c.undo(c.conv, c.run, []string{"a.md"}); err != nil {
		t.Fatal(err)
	}
	c.expect(t, "a.md", "before\r\n")
	c.expect(t, "b.md", "before\r\nappend")
	c.expect(t, "folder/new.md", "new text")
	if err := c.undo(c.conv, c.run, []string{"a.md"}); err == nil {
		t.Fatal("repeat undo accepted")
	}
	if err := c.service.resultRepo.PruneFileSnapshots(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := c.undo(c.conv, c.run, []string{"b.md", "folder/new.md", "empty.txt"}); err != nil {
		t.Fatal(err)
	}
	c.expect(t, "b.md", "before\r\n")
	c.expect(t, "empty.txt", "")
	c.expect(t, ".env", "excluded")
	if _, err := os.Stat(filepath.Join(c.root, "folder", "new.md")); !os.IsNotExist(err) {
		t.Fatal("new file not removed", err)
	}
	out, err := c.service.GetRunOutputs(c.conv, c.run)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range out.Files {
		if file.RelativePath == ".env" && file.UndoState != "" || file.RelativePath != ".env" && file.UndoState != "undone" {
			t.Fatal(file)
		}
	}
	diff, err := c.service.ReadRunDiff(c.conv, c.run, "a.md", 1, 500)
	if err != nil || !strings.Contains(diff.Content, "+after") {
		t.Fatalf("lost original diff %+v %v", diff, err)
	}
}

func TestUndoConflictsLeaveWholeSelectionIntact(t *testing.T) {
	c := newUndoCase(t)
	for _, invalid := range [][]string{nil, {"../a.md"}, {".env"}, {"a.md", "a.md"}, {"missing.txt"}} {
		if err := c.undo(c.conv, c.run, invalid); err == nil {
			t.Fatal("invalid undo", invalid)
		}
	}
	if err := c.undo(c.other, c.run, []string{"a.md"}); err == nil {
		t.Fatal("foreign undo")
	}
	if err := os.WriteFile(filepath.Join(c.root, "folder", "new.md"), []byte("user changes"), 0600); err != nil {
		t.Fatal(err)
	}
	core, logs := observer.New(zap.DebugLevel)
	c.service.logger = zap.New(core)
	issue, err := c.service.UndoRunFiles(c.conv, c.run, []string{"a.md", "folder/new.md"})
	if err != nil || issue == nil || issue.Code != "conflict" || !strings.Contains(issue.Message, "folder/new.md") {
		t.Fatalf("expected business conflict, got issue=%+v error=%v", issue, err)
	}
	if logs.Len() != 1 || logs.All()[0].Level != zap.InfoLevel || logs.All()[0].Message != "snapshot.undo_blocked" ||
		logs.All()[0].ContextMap()["run_id"] != c.run || len(logs.All()[0].ContextMap()) != 3 {
		t.Fatalf("unexpected conflict logs: %+v", logs.All())
	}
	c.expect(t, "a.md", "after")
	c.expect(t, "folder/new.md", "user changes")
	if err := c.undo(c.conv, c.run, []string{"a.md"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.root, "b.md"), []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.undo(c.conv, c.run, []string{"b.md"}); err == nil {
		t.Fatal("edited file overwritten")
	}
	c.expect(t, "b.md", "edited")
}

func TestUndoProjectionDetectsOlderMixedWritesWithoutChangingSnapshot(t *testing.T) {
	c := newUndoCase(t)
	if err := os.WriteFile(filepath.Join(c.root, "a.md"), []byte("unattributed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(c.root, "empty.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(c.root, "b.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(c.root, "b.md"), 0700); err != nil {
		t.Fatal(err)
	}
	result, err := c.service.GetRunOutputs(c.conv, c.run)
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, file := range result.Files {
		states[file.RelativePath] = file.UndoState
	}
	if states["a.md"] != "conflict" || states["empty.txt"] != "missing" || states["b.md"] != "unverified" || states["folder/new.md"] != "available" {
		t.Fatal(states)
	}
	diff, err := c.service.ReadRunDiff(c.conv, c.run, "a.md", 1, 100)
	if err != nil || !strings.Contains(diff.Content, "+after") || strings.Contains(diff.Content, "unattributed") {
		t.Fatalf("%+v %v", diff, err)
	}
}

func TestUndoExpiredSnapshotsKeepDiff(t *testing.T) {
	c := newUndoCase(t)
	if err := c.service.resultRepo.PruneFileSnapshots(t.Context(), time.Now().Add(31*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(c.db.DataDir(), "snapshots"))
	if err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	if err := c.undo(c.conv, c.run, []string{"folder/new.md"}); err == nil {
		t.Fatal("expired deletion")
	}
	out, err := c.service.GetRunOutputs(c.conv, c.run)
	if err != nil || out.Files[0].UndoState != "expired" {
		t.Fatal(out, err)
	}
	if _, err := c.service.ReadRunDiff(c.conv, c.run, "a.md", 1, 500); err != nil {
		t.Fatal(err)
	}
}

func TestUndoRefusesCorruptBackup(t *testing.T) {
	c := newUndoCase(t)
	dir := filepath.Join(c.db.DataDir(), "snapshots")
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f.Name()), []byte("corrupt"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.undo(c.conv, c.run, []string{"folder/new.md", "b.md"}); err == nil {
		t.Fatal("corrupt original accepted")
	}
	c.expect(t, "folder/new.md", "new text")
	c.expect(t, "b.md", "before\r\nappend")
}

func TestUndoSerializesConcurrentRequests(t *testing.T) {
	c := newUndoCase(t)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Go(func() { results <- c.undo(c.conv, c.run, []string{"a.md"}) })
	}
	wg.Wait()
	if (<-results == nil) == (<-results == nil) {
		t.Fatal("expected exactly one successful undo")
	}
	c.expect(t, "a.md", "before\r\n")
}

func TestUndoRejectsBusyAndReplacedWorkspace(t *testing.T) {
	c := newUndoCase(t)
	ctx := t.Context()
	runs := c.service.runRepo
	p, err := runs.Prepare(ctx, storage.PrepareRunInput{ConversationID: c.other, Content: "another", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: c.root})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.undo(c.conv, c.run, []string{"a.md"}); err == nil {
		t.Fatal("other run active")
	}
	if err := runs.Finish(ctx, storage.FinishRunInput{RunID: p.Run.ID, ConversationID: c.other, AssistantMessageID: p.AssistantMessage.ID, MessageStatus: storage.StatusDone}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(c.root, c.root+"-old"); err != nil {
		t.Fatal(err)
	}
	defer os.Rename(c.root+"-old", c.root)
	if err := os.Mkdir(c.root, 0700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(c.root)
	path := filepath.Join(c.root, "a.md")
	if err := os.WriteFile(path, []byte("after"), 0600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	if err := c.undo(c.conv, c.run, []string{"a.md"}); err == nil {
		t.Fatal("replaced workspace accepted")
	}
	c.expect(t, "a.md", "after")
}
