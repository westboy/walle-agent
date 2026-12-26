package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workspace"
)

func TestAdditionalRootReadToolsAndWriteBoundaries(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := storage.NewConversationRepo(db)
	primary := t.TempDir()
	additional := t.TempDir()
	conversation := &storage.Conversation{Title: "附加根", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: primary}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	resolver := workspace.NewResolver(conversations, primary, storage.NewWorkspaceRootRepo(db))
	if _, err := resolver.AddRoot(context.Background(), conversation.ID, additional, ""); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(additional, "nested", "shared.txt")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("shared-marker"), 0o600); err != nil {
		t.Fatal(err)
	}
	read, _ := NewFileRead(primary)
	list, _ := NewDirList(primary)
	grep, _ := NewGrep(primary)
	projectMap, _ := NewProjectMap(primary)
	write, _ := NewFileWrite(primary)
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{ConversationID: conversation.ID, Workspace: primary, WorkspaceBound: true, AdditionalRoots: resolver})
	if out, err := read.InvokableRun(ctx, `{"path":"`+filepath.ToSlash(target)+`"}`); err != nil || !strings.Contains(out, "shared-marker") {
		t.Fatalf("additional file_read = %q, %v", out, err)
	}
	if out, err := list.InvokableRun(ctx, `{"path":"`+filepath.ToSlash(additional)+`"}`); err != nil || !strings.Contains(out, "shared.txt") {
		t.Fatalf("additional dir_list = %q, %v", out, err)
	}
	if out, err := grep.InvokableRun(ctx, `{"path":"`+filepath.ToSlash(additional)+`","pattern":"shared-marker"}`); err != nil || !strings.Contains(out, "shared-marker") {
		t.Fatalf("additional grep = %q, %v", out, err)
	}
	projectMapArgs, err := json.Marshal(map[string]string{"path": additional})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := projectMap.InvokableRun(ctx, string(projectMapArgs)); err != nil || !strings.Contains(out, "additional://") || !strings.Contains(out, "shared.txt") || strings.Contains(out, additional) {
		t.Fatalf("additional project_map = %q, %v", out, err)
	}
	if _, err := write.InvokableRun(ctx, `{"path":"`+filepath.ToSlash(target)+`","content":"changed"}`); !errors.Is(err, tools.ErrToolRejected) || !errors.Is(err, workspace.ErrWorkspaceRootReadOnly) {
		t.Fatalf("additional file_write = %v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "shared-marker" {
		t.Fatalf("additional file changed: %q", got)
	}
	withoutRoots := tools.WithRunContext(context.Background(), &tools.RunContext{ConversationID: conversation.ID, Workspace: primary, WorkspaceBound: true})
	if _, err := read.InvokableRun(withoutRoots, `{"path":"`+filepath.ToSlash(target)+`"}`); err == nil {
		t.Fatal("additional root readable without resolver")
	}
	denied := tools.WithRunContext(context.Background(), &tools.RunContext{ConversationID: conversation.ID, Source: storage.RunSourceGoal, Workspace: primary, WorkspaceBound: true})
	if _, err := read.InvokableRun(denied, `{"path":"`+filepath.ToSlash(target)+`"}`); !errors.Is(err, workspace.ErrWorkspaceRootSourceDenied) {
		t.Fatalf("non-chat source error = %v", err)
	}
	if _, err := projectMap.InvokableRun(denied, string(projectMapArgs)); !errors.Is(err, workspace.ErrWorkspaceRootSourceDenied) {
		t.Fatalf("non-chat project_map error = %v", err)
	}
}

func TestAdditionalRootContainingPrimaryDoesNotBlockPrimaryWrite(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := storage.NewConversationRepo(db)
	additional := t.TempDir()
	primary := filepath.Join(additional, "primary")
	if err := os.MkdirAll(primary, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(primary, "x.txt")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	conversation := &storage.Conversation{Title: "重叠附加根", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: primary}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	resolver := workspace.NewResolver(conversations, primary, storage.NewWorkspaceRootRepo(db))
	if _, err := resolver.AddRoot(context.Background(), conversation.ID, additional, ""); err != nil {
		t.Fatal(err)
	}
	writer, err := NewFileWrite(primary)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.Register(tools.Entry{Name: "file_write", Identity: "builtin:file_write", Risk: tools.RiskHigh, Effect: tools.EffectReported, Tool: writer}); err != nil {
		t.Fatal(err)
	}
	guarded, err := registry.WrapWhitelist([]string{"file_write"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	bus := eventbus.New(8)
	approval := tools.NewApprovalManager(bus)
	interrupts, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		ConversationID: conversation.ID, RunID: "run", Workspace: primary, WorkspaceBound: true,
		WorkspaceMode: storage.WorkspaceBound, PermissionMode: tools.PermAuto,
		Approval: approval, AdditionalRoots: resolver,
	})
	args, err := json.Marshal(map[string]string{"path": target, "content": "new"})
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		out string
		err error
	}
	results := make(chan result, 1)
	go func() {
		out, err := guarded[0].(*tools.GuardedTool).InvokableRun(ctx, string(args))
		results <- result{out: out, err: err}
	}()
	select {
	case value := <-interrupts:
		event := value.(events.StreamEvent)
		if event.Type != events.EventInterrupt {
			t.Fatalf("unexpected event before approval: %s", event.Type)
		}
		request := event.Payload.(tools.ApprovalRequest)
		if err := approval.Resolve(request.ToolCallID, tools.ApprovalDecision{Allow: true}); err != nil {
			t.Fatal(err)
		}
		result := <-results
		if result.err != nil || !strings.Contains(result.out, "已写入") {
			t.Fatalf("primary file_write = %q, %v", result.out, result.err)
		}
	case result := <-results:
		t.Fatalf("primary write rejected before approval: %q, %v", result.out, result.err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for primary file_write approval")
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "new" {
		t.Fatalf("primary file = %q, %v", got, err)
	}
}
