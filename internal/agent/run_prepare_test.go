package agent

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func TestEnginePreparesRunAndMessagesAtomically(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	conversation := &storage.Conversation{Title: "事务会话", ModelID: MakeModelRef("p", "m")}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages, RunRepo: runs,
		ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			return &fakeChatModel{chunks: []*schema.Message{{Role: schema.Assistant, Content: "done"}}}, nil
		},
	})
	preset := &Preset{ID: "prepare-test", PermissionMode: tools.PermAuto, MaxIterations: 1}
	userMessage, assistantMessage, done, err := engine.RunWithPresetAndOptions(context.Background(), conversation.ID, "初始正文", MakeModelRef("p", "m"), preset, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-done:
		if result.Err != nil || result.Status != storage.StatusDone {
			t.Fatalf("run result = %+v", result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not finish")
	}

	run, err := runs.Get(context.Background(), assistantMessage.RunID)
	if err != nil || run.Status != storage.RunDone || run.Source != storage.RunSourceChat {
		t.Fatalf("run = %+v, %v", run, err)
	}
	allMessages, err := messages.ListByConversation(context.Background(), conversation.ID)
	if err != nil || len(allMessages) != 2 {
		t.Fatalf("messages = %+v, %v", allMessages, err)
	}
	if allMessages[0].Message.ID != userMessage.ID || allMessages[1].Message.ID != assistantMessage.ID {
		t.Fatalf("unexpected message identities: %+v", allMessages)
	}
	if len(allMessages[0].Parts) != 1 || allMessages[0].Parts[0].Content != "初始正文" {
		t.Fatalf("initial message parts = %+v", allMessages[0].Parts)
	}
	if allMessages[1].Message.Status != storage.StatusDone {
		t.Fatalf("assistant status = %q", allMessages[1].Message.Status)
	}
}

func TestEnginePreparationFailureStartsNoModel(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	conversation := &storage.Conversation{Title: "失败会话", ModelID: MakeModelRef("p", "m")}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	var modelCalls atomic.Int32
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages, RunRepo: runs,
		ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			modelCalls.Add(1)
			return &fakeChatModel{}, nil
		},
	})
	preset := &Preset{ID: "prepare-failure", PermissionMode: tools.PermAuto, MaxIterations: 1}
	_, _, _, err := engine.RunWithPresetAndOptions(context.Background(), conversation.ID, "不会执行", MakeModelRef("p", "m"), preset, RunOptions{PlanID: "missing-plan"})
	if err == nil {
		t.Fatal("expected preparation foreign key failure")
	}
	if modelCalls.Load() != 0 {
		t.Fatalf("model calls after preparation failure = %d", modelCalls.Load())
	}
	allMessages, err := messages.ListByConversation(context.Background(), conversation.ID)
	if err != nil || len(allMessages) != 0 {
		t.Fatalf("messages after preparation failure = %+v, %v", allMessages, err)
	}
	allRuns, err := runs.ListByConversation(context.Background(), conversation.ID)
	if err != nil || len(allRuns) != 0 {
		t.Fatalf("runs after preparation failure = %+v, %v", allRuns, err)
	}
}

func TestRunPreparedUsesExistingRunWithoutCreatingMessages(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	conversation := &storage.Conversation{Title: "预准备会话", ModelID: MakeModelRef("p", "m")}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	prepared, err := runs.Prepare(context.Background(), storage.PrepareRunInput{
		RunID: "prepared-run", ConversationID: conversation.ID, Content: "已有正文", Status: storage.RunRunning,
		ConfigJSON: `{"presetId":"prepared-test"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages, RunRepo: runs,
		ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			return &fakeChatModel{chunks: []*schema.Message{{Role: schema.Assistant, Content: "done"}}}, nil
		},
	})
	preset := &Preset{ID: "prepared-test", PermissionMode: tools.PermAuto, MaxIterations: 1}
	_, assistantMessage, done, err := engine.RunPrepared(context.Background(), &PreparedRun{
		RunID: prepared.Run.ID, ModelRef: MakeModelRef("p", "m"), ProviderID: "p", ModelID: "m",
		Conversation: conversation, UserMessage: prepared.UserMessage, AssistantMessage: prepared.AssistantMessage,
		Preset: preset, Options: RunOptions{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if assistantMessage.ID != prepared.AssistantMessage.ID {
		t.Fatalf("assistant message = %s, want %s", assistantMessage.ID, prepared.AssistantMessage.ID)
	}
	select {
	case result := <-done:
		if result.Err != nil {
			t.Fatal(result.Err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("prepared run did not finish")
	}
	allMessages, err := messages.ListByConversation(context.Background(), conversation.ID)
	if err != nil || len(allMessages) != 2 {
		t.Fatalf("RunPrepared created extra messages: %+v, %v", allMessages, err)
	}
	run, err := runs.Get(context.Background(), prepared.Run.ID)
	if err != nil || run.Status != storage.RunDone || !strings.Contains(run.ConfigJSON, "prepared-test") {
		t.Fatalf("prepared run terminal record = %+v, %v", run, err)
	}
}
