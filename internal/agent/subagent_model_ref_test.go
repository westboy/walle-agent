package agent

import (
	"context"
	"strings"
	"sync"
	"testing"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type staticSubagentTextModel struct {
	text string
}

func (m *staticSubagentTextModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return schema.AssistantMessage(m.text, nil), nil
}

func (m *staticSubagentTextModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *staticSubagentTextModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

// TestSubagentInheritsParentRunModelRefOverStaleConversationModel 验证子任务继承父 Run 实际使用的模型，
// 而不是创建会话时写入后再未更新的 conversations.model_id（可能指向已停用供应商路由）。
func TestSubagentInheritsParentRunModelRefOverStaleConversationModel(t *testing.T) {
	run := func(t *testing.T, persistParentRun bool) {
		t.Setenv("WALLE_DATA_DIR", t.TempDir())
		db, err := storage.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		bus := eventbus.New(256)
		convRepo := storage.NewConversationRepo(db)
		msgRepo := storage.NewMessageRepo(db)
		runRepo := storage.NewRunRepo(db, testTaskPolicy())
		toolReg := tools.NewRegistry()
		echo, err := newEchoToolForTest()
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"file_read", "file_write", "shell_exec"} {
			if err := toolReg.Register(tools.Entry{Name: name, Tool: echo}); err != nil {
				t.Fatal(err)
			}
		}

		const staleRef = "p-stale::step-5"
		const activeRef = "p-active::step-5"
		var mu sync.Mutex
		var factoryRefs [][2]string
		engine := NewEngine(EngineDeps{
			Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo, RunRepo: runRepo, ToolReg: toolReg,
			Approval: tools.NewApprovalManager(bus),
			ModelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) {
				mu.Lock()
				factoryRefs = append(factoryRefs, [2]string{providerID, modelID})
				mu.Unlock()
				return &staticSubagentTextModel{text: "子任务模型核对完成"}, nil
			},
		})
		spawner := NewSubagentSpawner(engine, convRepo, msgRepo, bus)
		taskTool, err := spawner.TaskTool()
		if err != nil {
			t.Fatal(err)
		}

		workspace := t.TempDir()
		parent := &storage.Conversation{Title: "parent", ModelID: staleRef, WorkspaceMode: storage.WorkspaceBound, WorkspacePath: workspace}
		if err := convRepo.Create(context.Background(), parent); err != nil {
			t.Fatal(err)
		}

		parentRunID := "missing-parent-run"
		if persistParentRun {
			prepared, err := runRepo.Prepare(context.Background(), storage.PrepareRunInput{
				ConversationID: parent.ID, ModelRef: activeRef, Content: "父任务输入",
				WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound,
			})
			if err != nil {
				t.Fatal(err)
			}
			parentRunID = prepared.Run.ID
		}

		ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
			ConversationID: parent.ID, RunID: parentRunID, MessageID: "parent-message",
			Workspace: workspace, WorkspaceBound: true, PermissionMode: tools.PermAuto,
		})
		out, err := taskTool.InvokableRun(ctx, `{"brief":"核对子任务使用的模型"}`)
		if err != nil || !strings.Contains(out, "子任务模型核对完成") {
			t.Fatalf("subagent run failed: out=%q err=%v", out, err)
		}

		wantRef := staleRef
		wantProvider := "p-stale"
		if persistParentRun {
			wantRef = activeRef
			wantProvider = "p-active"
		}
		// 父会话自身的静态 model_id 保持原样（本修复不暗改会话记录），但子会话与子 Run 必须继承解析出的 modelRef。
		reloadedParent, err := convRepo.Get(context.Background(), parent.ID)
		if err != nil || reloadedParent.ModelID != staleRef {
			t.Fatalf("parent conversation model changed unexpectedly: %+v err=%v", reloadedParent, err)
		}
		mu.Lock()
		refs := append([][2]string(nil), factoryRefs...)
		mu.Unlock()
		if len(refs) == 0 {
			t.Fatal("subagent model factory was never called")
		}
		for _, pair := range refs {
			if pair[0] != wantProvider || MakeModelRef(pair[0], pair[1]) != wantRef {
				t.Fatalf("subagent model factory called with %v, want %s", refs, wantRef)
			}
		}

		var childID string
		if err := db.SQL.QueryRowContext(context.Background(), `SELECT id FROM conversations WHERE archived = 1 ORDER BY created_at LIMIT 1`).Scan(&childID); err != nil {
			t.Fatal(err)
		}
		childConv, err := convRepo.Get(context.Background(), childID)
		if err != nil || childConv.ModelID != wantRef {
			t.Fatalf("child conversation ModelID = %q, want %q (err=%v)", childConv.ModelID, wantRef, err)
		}
		childRuns, err := runRepo.ListByConversation(context.Background(), childID)
		if err != nil || len(childRuns) != 1 {
			t.Fatalf("child runs = %+v, err = %v", childRuns, err)
		}
		if childRuns[0].ModelRef != wantRef || childRuns[0].Status != storage.RunDone || childRuns[0].ParentRunID != parentRunID {
			t.Fatalf("child run model_ref/status/parent = %s/%s/%s, want %s/%s/%s",
				childRuns[0].ModelRef, childRuns[0].Status, childRuns[0].ParentRunID, wantRef, storage.RunDone, parentRunID)
		}
	}

	t.Run("inherits_active_parent_run_model_ref", func(t *testing.T) { run(t, true) })
	t.Run("falls_back_to_conversation_model_when_parent_run_missing", func(t *testing.T) { run(t, false) })
}
