package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	workspacepkg "walle-agent/internal/workspace"
)

func TestAdditionalRootResolverOnlyForOrdinaryChat(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := storage.NewConversationRepo(db)
	primary := t.TempDir()
	conversation := &storage.Conversation{Title: "附加根", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: primary}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	resolver := workspacepkg.NewResolver(conversations, primary, storage.NewWorkspaceRootRepo(db))
	engine := NewEngine(EngineDeps{Resolver: resolver, ToolReg: tools.NewRegistry()})
	for _, tc := range []struct {
		source     string
		fullAccess bool
		want       bool
	}{
		{source: "", want: true},
		{source: storage.RunSourceChat, want: true},
		{source: storage.RunSourceChat, fullAccess: true, want: false},
		{source: storage.RunSourceGoal, want: false},
		{source: storage.RunSourcePlanGeneration, want: false},
		{source: storage.RunSourceSubagent, want: false},
	} {
		options := RunOptions{Source: tc.source, Workspace: primary, WorkspaceBound: true, WorkspaceMode: storage.WorkspaceBound}
		if tc.fullAccess {
			options.fullAccess = &fullAccessExecution{grant: &tools.FullAccessGrant{}}
		}
		run, err := engine.buildRunTools(conversation.ID, "message", "run", &Preset{ID: "test"}, options)
		if err != nil {
			t.Fatal(err)
		}
		if got := run.context.AdditionalRoots != nil; got != tc.want {
			t.Fatalf("source %q additional roots = %v, want %v", tc.source, got, tc.want)
		}
	}
}

func TestAdditionalRootToolEventOmission(t *testing.T) {
	sensitive := make(map[string]bool)
	call := map[string]any{"toolCallId": "call", "name": "file_read", "input": json.RawMessage(`{"path":"F:\\shared\\x"}`)}
	if !omitToolDiagnostics(events.EventToolCall, call, true, sensitive) {
		t.Fatal("additional-root tool call was not omitted")
	}
	result := map[string]any{"toolCallId": "call", "name": "file_read", "output": "secret-marker"}
	if !omitToolDiagnostics(events.EventToolResult, result, true, sensitive) {
		t.Fatal("additional-root tool result was not omitted")
	}
}

func TestAdditionalRootToolDiagnosticsRemainSensitiveAfterRevoke(t *testing.T) {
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
	resolver := workspacepkg.NewResolver(conversations, primary, storage.NewWorkspaceRootRepo(db))
	root, err := resolver.AddRoot(context.Background(), conversation.ID, additional, "")
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{Resolver: resolver})
	omission := engine.newRunToolDiagnosticOmission(context.Background(), conversation.ID, RunOptions{Source: storage.RunSourceChat})
	if !omission.hasAdditionalRoots {
		t.Fatal("additional roots were not detected at run start")
	}
	if err := resolver.RevokeRoot(context.Background(), conversation.ID, root.ID); err != nil {
		t.Fatal(err)
	}
	omission.observe(engine.hasAdditionalRoots(context.Background(), conversation.ID))
	if !omission.hasAdditionalRoots {
		t.Fatal("run-level diagnostic sensitivity was reset after revocation")
	}
	primaryCall := map[string]any{
		"toolCallId": "primary-call",
		"name":       "file_read",
		"input":      json.RawMessage(`{"path":"primary/x"}`),
	}
	if !omission.omit(events.EventToolCall, primaryCall) {
		t.Fatal("file tool diagnostics were not omitted after additional-root revocation")
	}
	primaryResult := map[string]any{"toolCallId": "primary-call", "name": "file_read", "output": "primary-marker"}
	if !omission.omit(events.EventToolResult, primaryResult) {
		t.Fatal("file tool result diagnostics were not omitted after additional-root revocation")
	}
}

func TestAdditionalRootsInstructionListsAuthorizedPaths(t *testing.T) {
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
	resolver := workspacepkg.NewResolver(conversations, primary, storage.NewWorkspaceRootRepo(db))
	if _, err := resolver.AddRoot(context.Background(), conversation.ID, additional, ""); err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{Resolver: resolver, ToolReg: tools.NewRegistry()})
	instruction := engine.additionalRootsInstruction(context.Background(), conversation.ID)
	if !strings.Contains(instruction, additional) || !strings.Contains(instruction, "只读") {
		t.Fatalf("additional root instruction = %q", instruction)
	}
}
