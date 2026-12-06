package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
)

type workspaceCaptureModel struct {
	toolNames []string
	system    string
}

func (m *workspaceCaptureModel) Generate(_ context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	for _, message := range in {
		if message.Role == schema.System {
			m.system += message.Content
		}
	}
	options := model.GetCommonOptions(nil, opts...)
	for _, info := range options.Tools {
		m.toolNames = append(m.toolNames, info.Name)
	}
	return &schema.Message{Role: schema.Assistant, Content: "done"}, nil
}

func (m *workspaceCaptureModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	message, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{message}), nil
}

func (m *workspaceCaptureModel) WithTools(infos []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	for _, info := range infos {
		m.toolNames = append(m.toolNames, info.Name)
	}
	return m, nil
}

func TestEngineResolvesWorkspaceAndCapabilities(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	dirA := t.TempDir()
	dirB := t.TempDir()
	defaultRoot := t.TempDir()
	for path, content := range map[string]string{
		filepath.Join(dirA, "AGENTS.md"):        "AGENTS-A",
		filepath.Join(dirB, "AGENTS.md"):        "AGENTS-B",
		filepath.Join(defaultRoot, "AGENTS.md"): "AGENTS-DEFAULT",
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	boundA := &storage.Conversation{Title: "A", ModelID: MakeModelRef("p", "m"), WorkspaceMode: storage.WorkspaceBound, WorkspacePath: dirA}
	boundB := &storage.Conversation{Title: "B", ModelID: MakeModelRef("p", "m"), WorkspaceMode: storage.WorkspaceBound, WorkspacePath: dirB}
	unbound := &storage.Conversation{Title: "未绑定", ModelID: MakeModelRef("p", "m"), WorkspaceMode: storage.WorkspaceUnbound}
	legacy := &storage.Conversation{Title: "旧会话", ModelID: MakeModelRef("p", "m"), WorkspaceMode: storage.WorkspaceLegacy}
	for _, conversation := range []*storage.Conversation{boundA, boundB, unbound, legacy} {
		if err := conversations.Create(context.Background(), conversation); err != nil {
			t.Fatal(err)
		}
	}

	registry := tools.NewRegistry()
	for _, name := range []string{"web_fetch", "file_read", "shell_exec"} {
		echo, err := utils.InferTool(name, "test tool", func(context.Context, struct {
			Text string `json:"text"`
		}) (string, error) {
			return "ok", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.Register(tools.Entry{Name: name, Tool: echo}); err != nil {
			t.Fatal(err)
		}
	}
	var models []*workspaceCaptureModel
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages,
		ToolReg: registry, Approval: tools.NewApprovalManager(bus),
		Workspace: defaultRoot,
		Resolver:  workspace.NewResolver(conversations, defaultRoot),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			capture := &workspaceCaptureModel{}
			models = append(models, capture)
			return capture, nil
		},
	})
	preset := &Preset{ID: "workspace-test", Tools: []string{"*"}, PermissionMode: tools.PermAuto, MaxIterations: 1}

	run := func(conversationID string, options RunOptions) *workspaceCaptureModel {
		t.Helper()
		before := len(models)
		_, _, done, err := engine.RunWithPresetAndOptions(context.Background(), conversationID, "hello", MakeModelRef("p", "m"), preset, options)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case result := <-done:
			if result.Err != nil {
				t.Fatal(result.Err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("run did not finish")
		}
		if len(models) != before+1 {
			t.Fatalf("model calls = %d, want %d", len(models), before+1)
		}
		return models[before]
	}

	modelA := run(boundA.ID, RunOptions{})
	if !containsWorkspaceTool(modelA.toolNames, "file_read") || !strings.Contains(modelA.system, "AGENTS-A") || strings.Contains(modelA.system, "AGENTS-B") {
		t.Fatalf("bound A mismatch: tools=%v system=%q", modelA.toolNames, modelA.system)
	}
	modelB := run(boundB.ID, RunOptions{})
	if !containsWorkspaceTool(modelB.toolNames, "shell_exec") || !strings.Contains(modelB.system, "AGENTS-B") || strings.Contains(modelB.system, "AGENTS-A") {
		t.Fatalf("bound B mismatch: tools=%v system=%q", modelB.toolNames, modelB.system)
	}
	modelUnbound := run(unbound.ID, RunOptions{})
	if len(modelUnbound.toolNames) != 1 || modelUnbound.toolNames[0] != "web_fetch" || strings.Contains(modelUnbound.system, "AGENTS-DEFAULT") {
		t.Fatalf("unbound mismatch: tools=%v system=%q", modelUnbound.toolNames, modelUnbound.system)
	}
	modelLegacy := run(legacy.ID, RunOptions{})
	if !containsWorkspaceTool(modelLegacy.toolNames, "file_read") || !strings.Contains(modelLegacy.system, "AGENTS-DEFAULT") {
		t.Fatalf("legacy mismatch: tools=%v system=%q", modelLegacy.toolNames, modelLegacy.system)
	}
	modelOverride := run(boundA.ID, RunOptions{WorkspaceOverride: true})
	if len(modelOverride.toolNames) != 1 || modelOverride.toolNames[0] != "web_fetch" || strings.Contains(modelOverride.system, "AGENTS-A") {
		t.Fatalf("empty override mismatch: tools=%v system=%q", modelOverride.toolNames, modelOverride.system)
	}
}

func TestEngineConcurrentWorkspaceIsolation(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	dirA := t.TempDir()
	dirB := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirA, "AGENTS.md"), []byte("AGENTS-A"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "AGENTS.md"), []byte("AGENTS-B"), 0o644); err != nil {
		t.Fatal(err)
	}
	boundA := &storage.Conversation{Title: "A", ModelID: MakeModelRef("p", "m"), WorkspaceMode: storage.WorkspaceBound, WorkspacePath: dirA}
	boundB := &storage.Conversation{Title: "B", ModelID: MakeModelRef("p", "m"), WorkspaceMode: storage.WorkspaceBound, WorkspacePath: dirB}
	for _, conversation := range []*storage.Conversation{boundA, boundB} {
		if err := conversations.Create(context.Background(), conversation); err != nil {
			t.Fatal(err)
		}
	}
	modelCh := make(chan *workspaceCaptureModel, 2)
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages,
		ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(bus),
		Resolver: workspace.NewResolver(conversations, t.TempDir()),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			capture := &workspaceCaptureModel{}
			modelCh <- capture
			return capture, nil
		},
	})
	preset := &Preset{ID: "concurrent-workspace", PermissionMode: tools.PermAuto, MaxIterations: 1}
	errCh := make(chan error, 2)
	for _, conversation := range []*storage.Conversation{boundA, boundB} {
		go func(id string) {
			_, _, done, err := engine.RunWithPresetAndOptions(context.Background(), id, "hello", MakeModelRef("p", "m"), preset, RunOptions{})
			if err != nil {
				errCh <- err
				return
			}
			if result := <-done; result.Err != nil {
				errCh <- result.Err
				return
			}
			errCh <- nil
		}(conversation.ID)
	}
	for i := 0; i < 2; i++ {
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
	}
	first := <-modelCh
	second := <-modelCh
	firstIsA := strings.Contains(first.system, "AGENTS-A") && !strings.Contains(first.system, "AGENTS-B")
	secondIsB := strings.Contains(second.system, "AGENTS-B") && !strings.Contains(second.system, "AGENTS-A")
	if !((firstIsA && secondIsB) || (strings.Contains(first.system, "AGENTS-B") && !strings.Contains(first.system, "AGENTS-A") && strings.Contains(second.system, "AGENTS-A") && !strings.Contains(second.system, "AGENTS-B"))) {
		t.Fatalf("concurrent workspace systems = %q, %q", first.system, second.system)
	}
}

func containsWorkspaceTool(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}
