package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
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
