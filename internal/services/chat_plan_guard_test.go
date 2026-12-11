package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
)

func TestChatServiceRejectsOrdinarySendWhilePlanActive(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	bus := eventbus.New(64)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	planRepo := storage.NewPlanRepo(db, testTaskPolicy())
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	conversation := &storage.Conversation{Title: "计划保护", ModelID: agent.MakeModelRef("p", "m"), PresetID: "standard", WorkspaceMode: storage.WorkspaceUnbound}
	if err := convRepo.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	chain := &storage.Plan{ConversationID: conversation.ID, Status: storage.PlanDraft}
	if err := planRepo.Create(context.Background(), chain); err != nil {
		t.Fatal(err)
	}
	fakeModel := &planServiceModel{planText: "done"}
	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo, RunRepo: runRepo,
		ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return fakeModel, nil },
	})
	chat := NewChatServiceWithPlanGuard(engine, convRepo, msgRepo, nil, planRepo)
	_, err = chat.SendMessage(conversation.ID, "普通消息", conversation.ModelID, "standard", "")
	var activeErr *ActivePlanError
	if !errors.As(err, &activeErr) || activeErr.PlanID != chain.ID {
		t.Fatalf("send error = %v, want ActivePlanError for %s", err, chain.ID)
	}
	_, err = chat.SendMessageWithApproval(conversation.ID, "普通消息", conversation.ModelID, "standard", "", string(tools.PermAuto))
	if !errors.As(err, &activeErr) || activeErr.PlanID != chain.ID {
		t.Fatalf("send with approval error = %v, want ActivePlanError for %s", err, chain.ID)
	}
	if fakeModel.callCount() != 0 {
		t.Fatalf("model calls after blocked send = %d", fakeModel.callCount())
	}
	if messages, err := msgRepo.ListByConversation(context.Background(), conversation.ID); err != nil || len(messages) != 0 {
		t.Fatalf("blocked send created messages: %+v, %v", messages, err)
	}

	if err := planRepo.UpdateStatus(context.Background(), chain.ID, storage.PlanCancelled); err != nil {
		t.Fatal(err)
	}
	result, err := chat.SendMessage(conversation.ID, "普通消息", conversation.ModelID, "standard", "")
	if err != nil {
		t.Fatalf("send after cancel: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		run, err := runRepo.Get(context.Background(), result.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if run.Status == storage.RunDone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run did not finish: %+v", run)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if fakeModel.callCount() != 1 {
		t.Fatalf("model calls after allowed send = %d", fakeModel.callCount())
	}
}
