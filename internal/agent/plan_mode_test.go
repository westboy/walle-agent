package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/hooks"
	"walle-agent/internal/plan"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
)

type planCaptureModel struct {
	toolNames []string
	system    string
}

func (m *planCaptureModel) Generate(_ context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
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

func (m *planCaptureModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	message, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{message}), nil
}

func (m *planCaptureModel) WithTools(infos []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	for _, info := range infos {
		m.toolNames = append(m.toolNames, info.Name)
	}
	return m, nil
}

func TestEnginePlanModeUsesFixedReadOnlyWhitelist(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	workspaceDir := t.TempDir()
	conversation := &storage.Conversation{
		Title: "计划", ModelID: MakeModelRef("p", "m"), PresetID: "standard",
		WorkspaceMode: storage.WorkspaceBound, WorkspacePath: workspaceDir,
	}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	for _, name := range []string{"file_read", "dir_list", "grep", "project_map", "web_fetch", "file_write", "shell_exec", "run_program"} {
		tool, err := utils.InferTool(name, "test tool", func(context.Context, struct {
			Text string `json:"text"`
		}) (string, error) {
			return "ok", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.Register(tools.Entry{Name: name, Tool: tool}); err != nil {
			t.Fatal(err)
		}
	}
	capture := &planCaptureModel{}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages, RunRepo: runs,
		ToolReg: registry, Approval: tools.NewApprovalManager(bus),
		Resolver: workspace.NewResolver(conversations, t.TempDir()),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			return capture, nil
		},
	})
	preset := &Preset{ID: "custom", Tools: []string{"*"}, PermissionMode: tools.PermBalanced}
	_, assistant, done, err := engine.RunWithPresetAndOptions(context.Background(), conversation.ID, "make a plan", MakeModelRef("p", "m"), preset, RunOptions{PlanMode: true, ApprovalMode: tools.PermAuto, maxIterations: 1})
	if err != nil {
		t.Fatal(err)
	}
	if result := <-done; result.Err != nil {
		t.Fatal(result.Err)
	}
	if got := sortedUnique(capture.toolNames); !reflect.DeepEqual(got, []string{"dir_list", "file_read", "grep", "project_map"}) {
		t.Fatalf("plan tools = %v", got)
	}
	if !strings.Contains(capture.system, plan.StructuredOutputInstruction) {
		t.Fatal("structured plan instruction missing")
	}
	run, err := runs.Get(context.Background(), assistant.RunID)
	if err != nil || run.Source != storage.RunSourcePlanGeneration || !strings.Contains(run.ConfigJSON, `"planMode":true`) || !strings.Contains(run.ConfigJSON, `"permissionMode":"strict"`) {
		t.Fatalf("plan run = %+v, %v", run, err)
	}
}

func TestEnginePlanModeRejectsUnboundWorkspaceBeforePreparation(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	conversation := &storage.Conversation{Title: "未绑定", ModelID: MakeModelRef("p", "m"), WorkspaceMode: storage.WorkspaceUnbound}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	var modelCalls atomic.Int32
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages, RunRepo: runs,
		ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(bus),
		Resolver: workspace.NewResolver(conversations, t.TempDir()),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			modelCalls.Add(1)
			return &planCaptureModel{}, nil
		},
	})
	preset := &Preset{ID: "custom", Tools: []string{"*"}, PermissionMode: tools.PermAuto}
	if _, _, _, err := engine.RunWithPresetAndOptions(context.Background(), conversation.ID, "plan", MakeModelRef("p", "m"), preset, RunOptions{PlanMode: true, maxIterations: 1}); err == nil {
		t.Fatal("unbound plan mode must be rejected")
	}
	if modelCalls.Load() != 0 {
		t.Fatalf("model calls = %d", modelCalls.Load())
	}
	allMessages, err := messages.ListByConversation(context.Background(), conversation.ID)
	if err != nil || len(allMessages) != 0 {
		t.Fatalf("messages after rejected plan = %+v, %v", allMessages, err)
	}
}

func TestEnginePlanModeBlocksExecutableHooksBeforeModelAndHook(t *testing.T) {
	for _, event := range []string{hooks.EventPreToolUse, hooks.EventPostToolUse} {
		t.Run(event, func(t *testing.T) {
			bus, db := newTestEnv(t)
			conversations := storage.NewConversationRepo(db)
			messages := storage.NewMessageRepo(db)
			runs := storage.NewRunRepo(db, testTaskPolicy())
			workspaceDir := t.TempDir()
			hookDir := t.TempDir()
			marker := filepath.Join(t.TempDir(), "hook-ran")
			conversation := &storage.Conversation{
				Title: "计划 Hook", ModelID: MakeModelRef("p", "m"),
				WorkspaceMode: storage.WorkspaceBound, WorkspacePath: workspaceDir,
			}
			if err := conversations.Create(context.Background(), conversation); err != nil {
				t.Fatal(err)
			}
			hookConfig, err := json.Marshal(map[string]any{"hooks": []map[string]any{{
				"event": event, "matcher": "file_read", "command": "echo hooked > \"" + filepath.ToSlash(marker) + "\"",
			}}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(hookDir, "hooks.json"), hookConfig, 0o644); err != nil {
				t.Fatal(err)
			}
			hooksEngine, err := hooks.Load(hookDir)
			if err != nil {
				t.Fatal(err)
			}
			registry := tools.NewRegistry()
			tool, err := utils.InferTool("file_read", "test tool", func(context.Context, struct {
				Text string `json:"text"`
			}) (string, error) {
				return "ok", nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := registry.Register(tools.Entry{Name: "file_read", Tool: tool}); err != nil {
				t.Fatal(err)
			}
			var modelCalls atomic.Int32
			engine := NewEngine(EngineDeps{
				Bus: bus, ConvRepo: conversations, MsgRepo: messages, RunRepo: runs,
				ToolReg: registry, Approval: tools.NewApprovalManager(bus), Hooks: hooksEngine,
				Workspace: workspaceDir,
				ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
					modelCalls.Add(1)
					return &planCaptureModel{}, nil
				},
			})
			preset := &Preset{ID: "plan", Tools: []string{"file_read"}, PermissionMode: tools.PermStrict}
			_, assistant, done, err := engine.RunWithPresetAndOptions(context.Background(), conversation.ID, "plan", MakeModelRef("p", "m"), preset, RunOptions{PlanMode: true, maxIterations: 1})
			if err != nil {
				t.Fatal(err)
			}
			select {
			case result := <-done:
				if result.Err == nil || !strings.Contains(result.Err.Error(), "plan mode blocks executable") {
					t.Fatalf("plan result = %+v", result)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("plan run did not finish")
			}
			if modelCalls.Load() != 0 {
				t.Fatalf("model calls after hook block = %d", modelCalls.Load())
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("hook process ran despite plan boundary: %v", err)
			}
			run, err := runs.Get(context.Background(), assistant.RunID)
			if err != nil || run.Status != storage.RunFailed || run.FailurePhase != "plan.check" || run.FailureCode != string(storage.RunFailurePlanReadOnly) {
				t.Fatalf("blocked run = %+v, %v", run, err)
			}
		})
	}
}

func TestRunPreparedCannotBypassPlanMode(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	workspaceDir := t.TempDir()
	conversation := &storage.Conversation{Title: "预准备计划", ModelID: MakeModelRef("p", "m"), WorkspaceMode: storage.WorkspaceBound, WorkspacePath: workspaceDir}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	prepared, err := runs.Prepare(context.Background(), storage.PrepareRunInput{ConversationID: conversation.ID, Content: "plan"})
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	for _, name := range []string{"file_read", "dir_list", "grep", "project_map", "file_write", "shell_exec"} {
		tool, err := utils.InferTool(name, "test tool", func(context.Context, struct {
			Text string `json:"text"`
		}) (string, error) {
			return "ok", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.Register(tools.Entry{Name: name, Tool: tool}); err != nil {
			t.Fatal(err)
		}
	}
	capture := &planCaptureModel{}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages, RunRepo: runs,
		ToolReg: registry, Approval: tools.NewApprovalManager(bus), Workspace: workspaceDir,
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return capture, nil },
	})
	preset := &Preset{ID: "custom", Tools: []string{"*"}, PermissionMode: tools.PermBalanced}
	_, _, done, err := engine.RunPrepared(context.Background(), &PreparedRun{
		RunID: prepared.Run.ID, ModelRef: MakeModelRef("p", "m"), ProviderID: "p", ModelID: "m",
		Conversation: conversation, UserMessage: prepared.UserMessage, AssistantMessage: prepared.AssistantMessage,
		Preset: preset, Options: RunOptions{PlanMode: true, Workspace: workspaceDir, WorkspaceBound: true, WorkspaceMode: storage.WorkspaceBound, ApprovalMode: tools.PermAuto, maxIterations: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result := <-done; result.Err != nil {
		t.Fatal(result.Err)
	}
	if got := sortedUnique(capture.toolNames); !reflect.DeepEqual(got, []string{"dir_list", "file_read", "grep", "project_map"}) {
		t.Fatalf("RunPrepared plan tools = %v", got)
	}
}

func sortedUnique(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		seen[value] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for value := range seen {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
