package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/provider"
	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
	"github.com/zalando/go-keyring"
)

type subagentPermissionModel struct {
	turn      int
	toolNames []string
}

func (m *subagentPermissionModel) Generate(_ context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	if m.turn == 0 {
		options := model.GetCommonOptions(nil, opts...)
		for _, info := range options.Tools {
			m.toolNames = append(m.toolNames, info.Name)
		}
	}
	m.turn++
	if m.turn == 1 {
		return &schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{
			ID: "child-file-read", Type: "function",
			Function: schema.FunctionCall{Name: "file_read", Arguments: `{}`},
		}}}, nil
	}
	return &schema.Message{Role: schema.Assistant, Content: "child done"}, nil
}

func (m *subagentPermissionModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	message, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{message}), nil
}

func (m *subagentPermissionModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func TestSubagentInheritsToolCeilingsAndPermissionMode(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	registry := tools.NewRegistry()
	for _, name := range []string{"file_read", "file_write", "shell_exec"} {
		tl, err := utils.InferTool(name, "permission test tool", func(context.Context, struct{}) (string, error) {
			return "ok", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.Register(tools.Entry{Name: name, Risk: tools.RiskHigh, Tool: tl}); err != nil {
			t.Fatal(err)
		}
	}
	fileRead, _ := registry.Get("file_read")
	ceilings := map[string]tools.ToolCeiling{
		"file_read": {Identity: fileRead.Identity, Version: fileRead.Version, Revision: fileRead.Revision, Risk: fileRead.Risk},
	}
	var models []*subagentPermissionModel
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages,
		ToolReg: registry, Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			capture := &subagentPermissionModel{}
			models = append(models, capture)
			return capture, nil
		},
	})
	spawner := NewSubagentSpawner(engine, conversations, messages, bus)
	parent := &storage.Conversation{Title: "parent", ModelID: MakeModelRef("p", "m")}
	if err := conversations.Create(context.Background(), parent); err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		ConversationID: parent.ID,
		Workspace:      t.TempDir(),
		PermissionMode: tools.PermStrict,
		ToolCeilings:   ceilings,
	})
	eventsCh, unsub := bus.Subscribe("chat:event")
	defer unsub()
	type childResult struct {
		result spawnResult
		err    error
	}
	resultCh := make(chan childResult, 1)
	go func() {
		result, err := spawner.spawnOne(ctx, taskInput{Brief: "child", PresetID: "auto"}, spawnOptions{})
		resultCh <- childResult{result: result, err: err}
	}()

	deadline := time.After(3 * time.Second)
	for {
		select {
		case value := <-eventsCh:
			event := value.(events.StreamEvent)
			if event.Type != events.EventInterrupt {
				continue
			}
			request := event.Payload.(tools.ApprovalRequest)
			if request.ToolName != "file_read" {
				t.Fatalf("approval tool = %s, want file_read", request.ToolName)
			}
			if err := engine.Approval().Resolve(request.ToolCallID, tools.ApprovalDecision{Allow: true}); err != nil {
				t.Fatal(err)
			}
			goto approved
		case <-deadline:
			t.Fatal("child run did not request approval under parent strict ceiling")
		}
	}
approved:
	select {
	case result := <-resultCh:
		if result.err != nil {
			t.Fatal(result.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("child run did not finish")
	}
	if len(models) != 1 {
		t.Fatalf("child model calls = %d, want 1", len(models))
	}
	if len(models[0].toolNames) != 1 || models[0].toolNames[0] != "file_read" {
		t.Fatalf("child tools = %v, want [file_read]", models[0].toolNames)
	}

	if _, err := spawner.spawnOne(ctx, taskInput{Brief: "bad preset", PresetID: "missing"}, spawnOptions{}); err == nil || !strings.Contains(err.Error(), "子任务预设无效") {
		t.Fatalf("unknown preset error = %v", err)
	}
	if len(models) != 1 {
		t.Fatal("unknown preset must not start a child run")
	}
}

func TestSubagentLegacyWildcardCannotRecursiveSpawn(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	registry := tools.NewRegistry()
	for _, name := range []string{"file_read", "task", "task_batch"} {
		tl, err := utils.InferTool(name, "permission test tool", func(context.Context, struct{}) (string, error) {
			return "ok", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.Register(tools.Entry{Name: name, Risk: tools.RiskLow, Tool: tl}); err != nil {
			t.Fatal(err)
		}
	}
	presets := storage.NewPresetRepo(db)
	if err := presets.Upsert(context.Background(), &storage.Preset{
		ID: "legacy-recursive", Name: "legacy-recursive", SystemPrompt: "test",
		ToolsJSON: `["task*","file_read"]`, PermissionMode: string(tools.PermAuto), MaxIterations: 3,
	}); err != nil {
		t.Fatal(err)
	}
	capture := &subagentPermissionModel{}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages, PresetRepo: presets,
		ToolReg: registry, Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return capture, nil },
	})
	spawner := NewSubagentSpawner(engine, conversations, messages, bus)
	parent := &storage.Conversation{Title: "parent", ModelID: MakeModelRef("p", "m")}
	if err := conversations.Create(context.Background(), parent); err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		ConversationID: parent.ID, RunID: "parent-run", Workspace: t.TempDir(), PermissionMode: tools.PermAuto,
	})
	result, err := spawner.spawnOne(ctx, taskInput{Brief: "child", PresetID: "legacy-recursive"}, spawnOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.err != nil {
		t.Fatal(result.err)
	}
	if len(capture.toolNames) != 1 || capture.toolNames[0] != "file_read" {
		t.Fatalf("legacy wildcard exposed recursive tools: %v", capture.toolNames)
	}
}

func TestSubagentInheritsFullAccessAndSkipsApproval(t *testing.T) {
	keyring.MockInit()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if requests.Load() == 1 {
			_, _ = fmt.Fprint(w, `data: {"id":"fixture","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"child-write","type":"function","function":{"name":"file_write","arguments":"{}"}}]},"finish_reason":null}]}`+"\n\n"+
				`data: {"id":"fixture","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`+"\n\ndata: [DONE]\n\n")
			return
		}
		_, _ = fmt.Fprint(w, `data: {"id":"fixture","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"child done"},"finish_reason":null}]}`+"\n\n"+
			`data: {"id":"fixture","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`+"\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	bus, db := newTestEnv(t)
	providers := storage.NewProviderRepo(db)
	if err := providers.Create(context.Background(), &storage.Provider{ID: "p", Name: "Mock", BaseURL: server.URL + "/v1", ModelsJSON: `[{"id":"m"}]`, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := secret.SetProviderKey("p", "fixture-key"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secret.DeleteProviderKey("p") })
	providerRegistry, err := provider.NewRegistry(providers)
	if err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	workspace := t.TempDir()
	parent := &storage.Conversation{Title: "parent", ModelID: MakeModelRef("p", "m"), WorkspaceMode: storage.WorkspaceBound, WorkspacePath: workspace}
	if err := conversations.Create(context.Background(), parent); err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	var writes atomic.Int32
	for _, name := range []string{"file_read", "file_write", "shell_exec"} {
		implementation, err := utils.InferTool(name, "full-access child fixture", func(context.Context, struct{}) (string, error) {
			if name == "file_write" {
				writes.Add(1)
			}
			return "ok", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.RegisterFullAccessBuiltin(tools.Entry{Name: name, Risk: tools.RiskHigh, Tool: implementation}); err != nil {
			t.Fatal(err)
		}
	}
	engine := NewEngine(EngineDeps{Bus: bus, Registry: providerRegistry, ConvRepo: conversations, MsgRepo: messages, ToolReg: registry, Approval: tools.NewApprovalManager(bus)})
	spawner := NewSubagentSpawner(engine, conversations, messages, bus)
	endpoint, err := providerRegistry.SnapshotFullAccessModel(context.Background(), "p", "m", "")
	if err != nil {
		t.Fatal(err)
	}
	ceilings := make(map[string]tools.ToolCeiling)
	for _, name := range []string{"file_read", "file_write", "shell_exec"} {
		entry, _ := registry.Get(name)
		ceilings[name] = tools.ToolCeiling{Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk, PostExecutionReview: entry.PostExecutionReview}
	}
	expires := time.Now().Add(time.Minute)
	grant, err := tools.NewFullAccessGrant(tools.FullAccessGrantSpec{ID: "parent", RunID: "parent-run", ConversationID: parent.ID, ProjectID: parent.ProjectID,
		Workspace: workspace, ExpiresAt: &expires, Tools: ceilings})
	if err != nil {
		t.Fatal(err)
	}
	defer grant.Revoke()
	eventCh, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	rc := &tools.RunContext{
		FullAccess: grant, RunID: "parent-run", ConversationID: parent.ID, ProjectID: parent.ProjectID,
		Workspace: workspace, WorkspaceBound: true, WorkspaceMode: storage.WorkspaceBound, PermissionMode: tools.PermStrict,
		ToolCeilings: ceilings, FullAccessModelRef: parent.ModelID, FullAccessEndpoint: endpoint.Endpoint,
		FullAccessModelRevision: endpoint.Revision, FullAccessReasoningEffort: endpoint.Effort,
	}
	ctx, cancel := context.WithTimeout(tools.WithRunContext(context.Background(), rc), 5*time.Second)
	defer cancel()
	result, err := spawner.spawnOne(ctx, taskInput{Brief: "child", PresetID: "minimal"}, spawnOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.err != nil {
		t.Fatalf("child run failed: %+v", result.err)
	}
	if writes.Load() != 1 || requests.Load() != 2 {
		t.Fatalf("child writes=%d model requests=%d", writes.Load(), requests.Load())
	}
	for {
		select {
		case raw := <-eventCh:
			event := raw.(events.StreamEvent)
			if event.Type == events.EventInterrupt {
				t.Fatalf("inherited full access requested approval: %+v", event.Payload)
			}
		default:
			return
		}
	}
}
