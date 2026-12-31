package services

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workitem"
	"walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func TestChatQueueWorkspaceAttachmentDeliversOnlyWhenMaterialized(t *testing.T) {
	m := &chatQueueTestModel{}
	startedFirst := make(chan struct{})
	releaseFirst := make(chan struct{})
	m.handler = func(ctx context.Context, call queueModelCall) (*schema.Message, error) {
		if call.index == 1 {
			close(startedFirst)
			select {
			case <-releaseFirst:
				return &schema.Message{Role: schema.Assistant, Content: "first finished"}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return &schema.Message{Role: schema.Assistant, Content: "attachment received"}, nil
	}

	f := newChatQueueFixture(t, m)
	providers := storage.NewProviderRepo(f.db)
	prov := &storage.Provider{Name: "Mock", BaseURL: "http://127.0.0.1:1/v1", ModelsJSON: `[{"id":"m"}]`, Enabled: true}
	if err := providers.Create(t.Context(), prov); err != nil {
		t.Fatal(err)
	}
	registry, err := provider.NewRegistry(providers)
	if err != nil {
		t.Fatal(err)
	}
	// 重挂带 Registry 的引擎，验证真实 prepareAttachmentTurn 与工作区交付路径。
	policy := testTaskPolicy()
	runRepo := storage.NewRunRepo(f.db, policy)
	workItems := storage.NewWorkItemRepo(f.db, policy)
	taskRepo := storage.NewConversationTaskRepo(f.db, policy)
	convRepo := storage.NewConversationRepo(f.db)
	msgRepo := storage.NewMessageRepo(f.db)
	planRepo := storage.NewPlanRepo(f.db, policy)
	goalRepo := storage.NewGoalRepo(f.db)
	bus := eventbus.New(128)
	life := lifecycle.New()
	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, Registry: registry, ConvRepo: convRepo, MsgRepo: msgRepo, RunRepo: runRepo,
		UsageRepo: storage.NewUsageRepo(f.db), ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(bus),
		WorkTasks: workitem.NewManager(workItems, bus), TaskRepo: taskRepo, Lifecycle: life,
		Workspace: f.root, Resolver: workspace.NewResolver(convRepo, f.root),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return m, nil },
	})
	chat := NewChatServiceWithPlanGuard(engine, convRepo, msgRepo, workspace.NewResolver(convRepo, f.root), planRepo, life)
	ConfigureDesktopChatRunner(chat, agent.NewDesktopChatRunner(engine))
	ConfigureConversationTasks(chat, taskRepo, bus, runRepo)
	queueRepo := storage.NewChatInputQueueRepo(f.db, msgRepo)
	queueManager := ConfigureChatQueueService(chat, queueRepo, runRepo, planRepo, goalRepo, life, bus)
	t.Cleanup(func() {
		queueManager.BeginStop(context.Background())
		life.BeginStop(context.Background())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = life.Wait(ctx)
	})

	content := []byte{0x00, 0x01, 0x02, 0x7f, 0xff}
	staged, err := msgRepo.StageAttachment(t.Context(), f.conv.ID, storage.AttachmentInfo{
		Name: "payload.bin", MediaType: "application/octet-stream", Delivery: storage.AttachmentDeliveryWorkspace,
	}, content)
	if err != nil {
		t.Fatal(err)
	}

	modelRef := agent.MakeModelRef(prov.ID, "m")
	a, err := chat.SubmitChatInput(ChatInputSubmitInput{ConversationID: f.conv.ID, RequestID: "att-a", Content: "A", ModelRef: modelRef})
	if err != nil || a.Disposition != "started" {
		t.Fatalf("submit A: %+v %v", a, err)
	}
	<-startedFirst
	b, err := chat.SubmitChatInput(ChatInputSubmitInput{
		ConversationID: f.conv.ID, RequestID: "att-b", Content: "带附件的排队消息", ModelRef: modelRef, AttachmentIDs: []string{staged.ID},
	})
	if err != nil || b.Disposition != "queued" {
		t.Fatalf("queue B with attachment: %+v %v", b, err)
	}

	// 排队期间：队列卡片有附件计数，文件不交付到工作区，附件行不绑定正式消息。
	queueDTO, err := chat.GetChatQueue(f.conv.ID)
	if err != nil || len(queueDTO.Items) != 1 || queueDTO.Items[0].AttachmentCount != 1 {
		t.Fatalf("queue attachment count missing: %+v %v", queueDTO, err)
	}
	if file, err := msgRepo.Attachment(t.Context(), f.conv.ID, staged.ID); err != nil || file.MessageID != "" {
		t.Fatalf("queued attachment must remain unclaimed: %+v %v", file, err)
	}
	entries, _ := os.ReadDir(filepath.Join(f.conv.WorkspacePath, ".walle", "attachments"))
	if len(entries) != 0 {
		t.Fatalf("queued attachment must not be delivered to workspace early: %v", entries)
	}

	close(releaseFirst)
	waitQueueCondition(t, 10*time.Second, "B materialized and delivered attachment", func() bool {
		row, err := msgRepo.Attachment(context.Background(), f.conv.ID, staged.ID)
		return err == nil && row.MessageID != ""
	})
	entries, err = os.ReadDir(filepath.Join(f.conv.WorkspacePath, ".walle", "attachments"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected exactly one delivered attachment file: %v %v", entries, err)
	}
	delivered, err := os.ReadFile(filepath.Join(f.root, ".walle", "attachments", entries[0].Name()))
	if err != nil || string(delivered) != string(content) {
		t.Fatalf("delivered attachment bytes mismatch: %q %v", delivered, err)
	}
}

func TestChatQueueWaitsForActivePlanAndContinuesAfterPlanEnds(t *testing.T) {
	m := &chatQueueTestModel{}
	f := newChatQueueFixture(t, m)
	plan := &storage.Plan{ConversationID: f.conv.ID, Status: storage.PlanDraft}
	if err := f.planRepo.Create(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	res, err := f.chat.SubmitChatInput(ChatInputSubmitInput{ConversationID: f.conv.ID, RequestID: "plan-wait-1", Content: "计划后执行", ModelRef: f.conv.ModelID})
	if err != nil || !res.OK || res.Disposition != "queued" {
		t.Fatalf("expected queued while plan active: %+v %v", res, err)
	}
	time.Sleep(250 * time.Millisecond)
	if len(m.snapshotCalls()) != 0 {
		t.Fatal("queue must not run model while Plan is active")
	}

	if err := f.planRepo.UpdateStatus(t.Context(), plan.ID, storage.PlanDone); err != nil {
		t.Fatal(err)
	}
	f.manager.Wake(f.conv.ID)
	waitQueueCondition(t, 5*time.Second, "queued item executes after plan finished", func() bool { return len(m.snapshotCalls()) == 1 })
	if m.snapshotCalls()[0].lastUser != "计划后执行" {
		t.Fatalf("unexpected model prompt: %+v", m.snapshotCalls())
	}
}
