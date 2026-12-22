package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/plan"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workitem"
	"walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"

	"go.uber.org/zap"
)

func testTaskPolicy() storage.TaskPolicy {
	return storage.TaskPolicy{Terminal: workitem.DecideTaskTerminal, Operation: workitem.DecideTaskOperation, Settlement: workitem.DecideTaskSettlement, Review: workitem.DecideTaskOperationReview, Reconciliation: workitem.DecideTaskWorkspaceReconciliation}
}

const validPlanJSON = `{
	"goal":"交付测试功能",
	"dependencies":["a.txt"],
	"writePaths":["b.txt"],
	"steps":[{"title":"实现","description":"完成代码"}],
	"validations":[{"id":"v1","name":"测试","action":"go test ./...","expected":"通过"}],
	"questions":[]
}`

type planServiceModel struct {
	respond               func(context.Context, []*schema.Message) (*schema.Message, error)
	mu                    sync.Mutex
	calls                 int
	planText              string
	planStarted           chan struct{}
	planStartedOnce       sync.Once
	blockPlan             chan struct{}
	implementationStarted chan struct{}
	implementationOnce    sync.Once
	blockImplementation   chan struct{}
	implementationTool    string
}

func (m *planServiceModel) Generate(ctx context.Context, in []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.mu.Lock()
	m.calls++
	m.mu.Unlock()
	if m.respond != nil {
		return m.respond(ctx, in)
	}
	isPlan := false
	for _, message := range in {
		if message.Role == schema.System && strings.Contains(message.Content, "结构化计划输出") {
			isPlan = true
			break
		}
	}
	if isPlan {
		if m.planStarted != nil {
			m.planStartedOnce.Do(func() { close(m.planStarted) })
		}
		if m.blockPlan != nil {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-m.blockPlan:
			}
		}
		return &schema.Message{Role: schema.Assistant, Content: m.planText}, nil
	}
	if m.implementationStarted != nil {
		m.implementationOnce.Do(func() { close(m.implementationStarted) })
	}
	if m.blockImplementation != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-m.blockImplementation:
		}
	}
	if m.implementationTool != "" {
		hasResult := false
		for _, message := range in {
			if message.Role == schema.Tool {
				hasResult = true
				break
			}
		}
		if !hasResult {
			return &schema.Message{
				Role: schema.Assistant,
				ToolCalls: []schema.ToolCall{{
					ID: "approval-probe-1", Type: "function",
					Function: schema.FunctionCall{Name: m.implementationTool, Arguments: `{}`},
				}},
			}, nil
		}
	}
	return &schema.Message{Role: schema.Assistant, Content: "implementation done"}, nil
}

func (m *planServiceModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	message, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{message}), nil
}

func (m *planServiceModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *planServiceModel) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

type planServiceFixture struct {
	service      *PlanService
	engine       *agent.Engine
	db           *storage.DB
	planRepo     *storage.PlanRepo
	runRepo      *storage.RunRepo
	msgRepo      *storage.MessageRepo
	bus          *eventbus.Bus
	model        *planServiceModel
	workspace    string
	conversation *storage.Conversation
	resolver     *workspace.Resolver
	toolReg      *tools.Registry
	providerRepo *storage.ProviderRepo
}

func newPlanServiceFixture(t *testing.T, fakeModel *planServiceModel) *planServiceFixture {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	t.Setenv("WALLE_INSECURE_MEM_KEYRING", "1")
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	bus := eventbus.New(512)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	planRepo := storage.NewPlanRepo(db, testTaskPolicy())
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	providerRepo := storage.NewProviderRepo(db)
	workspaceDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspaceDir, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	conversation := &storage.Conversation{
		Title: "计划会话", ModelID: agent.MakeModelRef("p", "m"), PresetID: "standard",
		WorkspaceMode: storage.WorkspaceBound, WorkspacePath: workspaceDir,
	}
	if err := convRepo.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	if err := providerRepo.Create(context.Background(), &storage.Provider{
		ID: "p", Type: "openai-compatible", Name: "Mock", BaseURL: "http://example.invalid/v1", ModelsJSON: `[]`, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	toolReg := tools.NewRegistry()
	for _, name := range []string{"file_read", "dir_list", "grep", "file_write", "shell_exec"} {
		tool, err := utils.InferTool(name, "test tool", func(context.Context, struct {
			Text string `json:"text"`
		}) (string, error) {
			return "ok", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := toolReg.Register(tools.Entry{Name: name, Tool: tool}); err != nil {
			t.Fatal(err)
		}
	}
	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo, RunRepo: runRepo,
		ToolReg: toolReg, Approval: tools.NewApprovalManager(bus),
		Resolver:     workspace.NewResolver(convRepo, t.TempDir()),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return fakeModel, nil },
	})
	service := NewPlanService(engine, planRepo, runRepo, convRepo, workspace.NewResolver(convRepo, t.TempDir()), toolReg, providerRepo, bus, zap.NewNop())
	return &planServiceFixture{service: service, engine: engine, db: db, planRepo: planRepo, runRepo: runRepo, msgRepo: msgRepo, bus: bus, model: fakeModel, workspace: workspaceDir, conversation: conversation, resolver: workspace.NewResolver(convRepo, t.TempDir()), toolReg: toolReg, providerRepo: providerRepo}
}

func TestPlanServiceGenerateConfirmAndRepeat(t *testing.T) {
	model := &planServiceModel{planText: validPlanJSON}
	fixture := newPlanServiceFixture(t, model)
	eventCh, unsubscribe := fixture.bus.Subscribe("chat:event")
	defer unsubscribe()
	generated, err := fixture.service.GeneratePlan(fixture.conversation.ID, "生成计划", agent.MakeModelRef("p", "m"), "standard")
	if err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)
	assertPlanChangedEvent(t, eventCh, generated.ID)

	if _, err := fixture.service.CancelPlan(generated.ID, 0); !errors.Is(err, ErrPlanConflict) {
		t.Fatalf("stale draft cancellation error = %v", err)
	}
	confirmed, err := fixture.service.ConfirmPlan(generated.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanDone)
	implementationID := onlyImplementationRun(t, fixture.service, generated.ID).ID
	repeated, err := fixture.service.ConfirmPlan(generated.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := onlyImplementationRun(t, fixture.service, repeated.ID).ID; got != implementationID {
		t.Fatalf("repeat confirm run = %s, want %s", got, implementationID)
	}
	if model.callCount() != 2 {
		t.Fatalf("model calls = %d, want generation + one implementation", model.callCount())
	}
	messages, err := fixture.msgRepo.ListByConversation(context.Background(), fixture.conversation.ID)
	if err != nil || len(messages) != 4 {
		t.Fatalf("messages = %+v, %v", messages, err)
	}
	if confirmed.Status != storage.PlanConfirmed && confirmed.Status != storage.PlanDone {
		t.Fatalf("confirm returned status %q", confirmed.Status)
	}
}

func TestPlanMessageDisplayUsesRunOwnership(t *testing.T) {
	f := newPlanServiceFixture(t, &planServiceModel{planText: validPlanJSON})
	// 真实输入可与系统生成的指令同名，不能按文本判断消息用途。
	const request = "请按已确认的计划实施：\n\n## 目标"
	p, err := f.service.GeneratePlan(f.conversation.ID, request, f.conversation.ModelID, "standard")
	if err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, f.service, p.ID, storage.PlanAwaiting)
	if _, err = f.service.RefinePlan(p.ID, 1, "补充测试", f.conversation.ModelID, "standard"); err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, f.service, p.ID, storage.PlanAwaiting)
	if _, err = f.service.ConfirmPlan(p.ID, 2); err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, f.service, p.ID, storage.PlanDone)
	chat := NewChatService(f.engine, storage.NewConversationRepo(f.db), f.msgRepo)
	messages, err := chat.ListMessages(f.conversation.ID)
	if err != nil || len(messages) != 6 {
		t.Fatalf("messages = %d, err = %v", len(messages), err)
	}
	for i, m := range messages {
		if (i == 1 || i == 3) != (m.PlanGenerationID == p.ID) ||
			(i == 4) != (m.PlanImplementationVersion == 2) {
			t.Fatalf("message %d: plan = %q, confirmed version = %d", i, m.PlanGenerationID, m.PlanImplementationVersion)
		}
	}
	if messages[0].Parts[0].Content != request || !strings.Contains(messages[4].Parts[0].Content, "## 目标") ||
		messages[5].Parts[0].Content != "implementation done" {
		t.Fatal("display metadata must preserve the original request, implementation instructions and result")
	}
}

func TestPlanServiceRefineCreatesNewImmutableVersion(t *testing.T) {
	model := &planServiceModel{planText: validPlanJSON}
	fixture := newPlanServiceFixture(t, model)
	generated, err := fixture.service.GeneratePlan(fixture.conversation.ID, "生成计划", agent.MakeModelRef("p", "m"), "standard")
	if err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)
	if _, err := fixture.service.RefinePlan(generated.ID, 1, "补充条件", agent.MakeModelRef("p", "m"), "standard"); err != nil {
		t.Fatal(err)
	}
	refined := waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)
	if refined.CurrentVersion != 2 || len(refined.Versions) != 2 {
		t.Fatalf("refined plan = %+v", refined)
	}
	if _, err := fixture.service.ConfirmPlan(generated.ID, 1); !errors.Is(err, ErrPlanConflict) {
		t.Fatalf("old version confirm error = %v", err)
	}
	confirmed, err := fixture.service.ConfirmPlan(generated.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanDone)
	if confirmed.CurrentVersion != 2 || len(confirmed.Versions) != 2 {
		t.Fatalf("confirmed refined plan = %+v", confirmed)
	}
	if got := onlyImplementationRun(t, fixture.service, generated.ID).PlanVersion; got != 2 {
		t.Fatalf("implementation version = %d, want 2", got)
	}
	if model.callCount() != 3 {
		t.Fatalf("model calls = %d, want two generations + one implementation", model.callCount())
	}
}

func TestPlanServiceApprovalIsImmutableAcrossRefinements(t *testing.T) {
	ctx := context.Background()
	fixture := newPlanServiceFixture(t, &planServiceModel{planText: validPlanJSON})
	modelRef := agent.MakeModelRef("p", "m")
	generated, err := fixture.service.GeneratePlan(fixture.conversation.ID, "生成计划", modelRef, "standard")
	if err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)

	if _, err := fixture.service.RefinePlanWithApproval(generated.ID, 1, "选择自动审批", modelRef, "standard", "auto"); err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)
	if _, err := fixture.service.RefinePlan(generated.ID, 2, "旧入口继续细化", modelRef, "standard"); err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)
	if _, err := fixture.service.RefinePlanWithApproval(generated.ID, 3, "沿用预设默认", modelRef, "standard", ""); err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)

	versions, err := fixture.planRepo.ListVersions(ctx, generated.ID)
	if err != nil || len(versions) != 4 {
		t.Fatalf("versions = %+v, %v", versions, err)
	}
	wantEffective := map[int]string{1: "balanced", 2: "auto", 3: "auto", 4: "balanced"}
	wantOverride := map[int]string{2: "auto", 3: "auto"}
	for _, version := range versions {
		var config plan.ConfigSnapshot
		if err := json.Unmarshal([]byte(version.ConfigJSON), &config); err != nil {
			t.Fatal(err)
		}
		if config.PresetID != "standard" || config.PermissionMode != wantEffective[version.Version] || config.ApprovalMode != wantOverride[version.Version] {
			t.Fatalf("version %d approval config = %+v", version.Version, config)
		}
	}
	if _, err := fixture.service.ConfirmPlan(generated.ID, 2); !errors.Is(err, ErrPlanConflict) {
		t.Fatalf("stale approval version confirmation = %v", err)
	}
}

func TestPlanServiceExplicitAutoReachesImplementationWithoutChangingPreset(t *testing.T) {
	const toolName = "approval_probe"
	fixture := newPlanServiceFixture(t, &planServiceModel{planText: validPlanJSON, implementationTool: toolName})
	calls := make(chan tools.PermissionMode, 1)
	probe, err := utils.InferTool(toolName, "record effective approval mode", func(ctx context.Context, _ struct{}) (string, error) {
		rc, ok := tools.RunContextFrom(ctx)
		if !ok {
			return "", errors.New("tool has no Run context")
		}
		calls <- rc.PermissionMode
		return "called", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.service.toolReg.Register(tools.Entry{Name: toolName, Risk: tools.RiskMedium, Tool: probe}); err != nil {
		t.Fatal(err)
	}
	generated, err := fixture.service.GeneratePlanWithApproval(fixture.conversation.ID, "生成计划", agent.MakeModelRef("p", "m"), "standard", "auto")
	if err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)
	if _, err := fixture.service.ConfirmPlan(generated.ID, 1); err != nil {
		t.Fatal(err)
	}
	implementation := onlyImplementationRun(t, fixture.service, generated.ID)
	t.Cleanup(func() { fixture.engine.Cancel(implementation.ID) })
	select {
	case mode := <-calls:
		if mode != tools.PermAuto {
			t.Fatalf("tool approval mode = %q", mode)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("explicit auto was replaced by preset approval; medium-risk probe did not execute")
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanDone)
	run, err := fixture.runRepo.Get(context.Background(), implementation.ID)
	if err != nil || run.PresetID != "standard" {
		t.Fatalf("implementation run = %+v, %v", run, err)
	}
}

func TestPlanServiceInvalidApprovalDoesNotChangePlanState(t *testing.T) {
	ctx := context.Background()
	fixture := newPlanServiceFixture(t, &planServiceModel{planText: validPlanJSON})
	modelRef := agent.MakeModelRef("p", "m")
	if _, err := fixture.service.GeneratePlanWithApproval(fixture.conversation.ID, "生成计划", modelRef, "standard", "follow"); err == nil {
		t.Fatal("unexpected success with invalid approval")
	}
	chains, err := fixture.planRepo.ListByConversation(ctx, fixture.conversation.ID)
	if err != nil || len(chains) != 0 {
		t.Fatalf("invalid approval created an active plan: %+v, %v", chains, err)
	}
	generated, err := fixture.service.GeneratePlan(fixture.conversation.ID, "生成计划", modelRef, "standard")
	if err != nil {
		t.Fatal(err)
	}
	awaiting := waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)
	if _, err := fixture.service.RefinePlanWithApproval(generated.ID, 1, "细化", modelRef, "standard", "follow"); err == nil {
		t.Fatal("unexpected refinement with invalid approval")
	}
	current, err := fixture.planRepo.Get(ctx, generated.ID)
	if err != nil || current.Status != storage.PlanAwaiting || current.CurrentVersion != 1 || current.Revision != awaiting.Revision {
		t.Fatalf("invalid approval changed a confirmed candidate: %+v, %v", current, err)
	}
}

func TestPlanServiceConcurrentConfirmCreatesOneImplementation(t *testing.T) {
	model := &planServiceModel{planText: validPlanJSON}
	fixture := newPlanServiceFixture(t, model)
	generated, err := fixture.service.GeneratePlan(fixture.conversation.ID, "生成计划", agent.MakeModelRef("p", "m"), "standard")
	if err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)
	const confirmations = 8
	errCh := make(chan error, confirmations)
	var wg sync.WaitGroup
	for i := 0; i < confirmations; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := fixture.service.ConfirmPlan(generated.ID, 1)
			errCh <- err
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent confirm: %v", err)
		}
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanDone)
	planDTO, err := fixture.service.GetPlan(generated.ID)
	if err != nil {
		t.Fatal(err)
	}
	implementationRuns := 0
	for _, run := range planDTO.Runs {
		if run.Source == storage.RunSourcePlanImplementation {
			implementationRuns++
		}
	}
	if implementationRuns != 1 || model.callCount() != 2 {
		t.Fatalf("implementation runs = %d, model calls = %d", implementationRuns, model.callCount())
	}
}

func TestPlanServiceBaselineChangePreventsImplementation(t *testing.T) {
	model := &planServiceModel{planText: validPlanJSON}
	fixture := newPlanServiceFixture(t, model)
	generated, err := fixture.service.GeneratePlan(fixture.conversation.ID, "生成计划", agent.MakeModelRef("p", "m"), "standard")
	if err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)
	if err := os.WriteFile(filepath.Join(fixture.workspace, "a.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.service.ConfirmPlan(generated.ID, 1); err == nil {
		t.Fatal("baseline change must block confirmation")
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanNeedsUpdate)
	planDTO, err := fixture.service.GetPlan(generated.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range planDTO.Runs {
		if run.Source == storage.RunSourcePlanImplementation {
			t.Fatalf("implementation run created after baseline change: %+v", run)
		}
	}
	if model.callCount() != 1 {
		t.Fatalf("model calls = %d, want only generation", model.callCount())
	}
}

func TestPlanServiceRejectsDependencyChangedDuringGeneration(t *testing.T) {
	model := &planServiceModel{planText: validPlanJSON, planStarted: make(chan struct{}), blockPlan: make(chan struct{})}
	fixture := newPlanServiceFixture(t, model)
	modelRef := agent.MakeModelRef("p", "m")
	generated, err := fixture.service.GeneratePlan(fixture.conversation.ID, "读取依赖后生成计划", modelRef, "standard")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-model.planStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("plan model did not start")
	}
	if err := os.WriteFile(filepath.Join(fixture.workspace, "a.txt"), []byte("content changed during planning"), 0o644); err != nil {
		t.Fatal(err)
	}
	close(model.blockPlan)
	rejected := waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanNeedsUpdate)
	if len(rejected.Versions) != 0 {
		t.Fatalf("stale plan published a version: %+v", rejected.Versions)
	}
	if _, err := fixture.service.ConfirmPlan(generated.ID, 1); !errors.Is(err, ErrPlanConflict) {
		t.Fatalf("confirm stale plan error = %v", err)
	}
	if model.callCount() != 1 {
		t.Fatalf("model calls = %d, want only planning", model.callCount())
	}
}

func TestPlanServiceKeepsUnstartedRunReceiptAfterReplanning(t *testing.T) {
	model := &planServiceModel{
		planText: validPlanJSON, implementationStarted: make(chan struct{}), blockImplementation: make(chan struct{}),
	}
	fixture := newPlanServiceFixture(t, model)
	modelRef := agent.MakeModelRef("p", "m")
	generated, err := fixture.service.GeneratePlan(fixture.conversation.ID, "生成计划", modelRef, "standard")
	if err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, _, done, err := fixture.engine.Run(ctx, fixture.conversation.ID, "另一条对话正在运行", modelRef, "standard")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-model.implementationStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("competing chat did not start")
	}
	if _, err := fixture.service.ConfirmPlan(generated.ID, 1); err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanNeedsUpdate)
	unstarted := onlyImplementationRun(t, fixture.service, generated.ID)
	if unstarted.Status != storage.RunFailed || unstarted.FailurePhase != "implementation_not_started" || unstarted.ClaimedAt != nil {
		t.Fatalf("unexpected unstarted Run: %+v", unstarted)
	}
	close(model.blockImplementation)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("competing chat did not finish")
	}
	if _, err := fixture.service.RefinePlan(generated.ID, 1, "重新规划", modelRef, "standard"); err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)
	receipt, err := fixture.service.ConfirmPlan(generated.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.CurrentVersion != 2 || receipt.Status != storage.PlanAwaiting {
		t.Fatalf("old confirmation changed the current plan: %+v", receipt)
	}
	if got := onlyImplementationRun(t, fixture.service, generated.ID); got.ID != unstarted.ID || got.Status != storage.RunFailed {
		t.Fatalf("old confirmation did not preserve Run %s: %+v", unstarted.ID, got)
	}
	if model.callCount() != 3 {
		t.Fatalf("model calls = %d, want two planning runs and the competing chat", model.callCount())
	}
}

func TestPlanServiceCancelRunningImplementation(t *testing.T) {
	model := &planServiceModel{planText: validPlanJSON, implementationStarted: make(chan struct{}), blockImplementation: make(chan struct{})}
	fixture := newPlanServiceFixture(t, model)
	generated, err := fixture.service.GeneratePlan(fixture.conversation.ID, "生成计划", agent.MakeModelRef("p", "m"), "standard")
	if err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)
	if _, err := fixture.service.ConfirmPlan(generated.ID, 1); err != nil {
		t.Fatal(err)
	}
	select {
	case <-model.implementationStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("implementation model did not start")
	}
	if _, err := fixture.service.CancelPlan(generated.ID, 1); err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanCancelled)
	if got := onlyImplementationRun(t, fixture.service, generated.ID).Status; got != storage.RunCancelled {
		t.Fatalf("implementation status = %q, want cancelled", got)
	}
}

func TestPlanServiceCancelGenerationRejectsLateResult(t *testing.T) {
	model := &planServiceModel{planText: validPlanJSON, planStarted: make(chan struct{}), blockPlan: make(chan struct{})}
	fixture := newPlanServiceFixture(t, model)
	generated, err := fixture.service.GeneratePlan(fixture.conversation.ID, "生成计划", agent.MakeModelRef("p", "m"), "standard")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-model.planStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("plan model did not start")
	}
	if _, err := fixture.service.CancelPlan(generated.ID, 0); err != nil {
		t.Fatal(err)
	}
	close(model.blockPlan)
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanCancelled)
	planDTO, err := fixture.service.GetPlan(generated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(planDTO.Versions) != 0 || planDTO.Status != storage.PlanCancelled {
		t.Fatalf("late generation result changed cancelled plan: %+v", planDTO)
	}
}

func TestPlanServiceInvalidStructureNeedsUpdate(t *testing.T) {
	model := &planServiceModel{planText: "not json"}
	fixture := newPlanServiceFixture(t, model)
	generated, err := fixture.service.GeneratePlan(fixture.conversation.ID, "生成计划", agent.MakeModelRef("p", "m"), "standard")
	if err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanNeedsUpdate)
	planDTO, err := fixture.service.GetPlan(generated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(planDTO.Versions) != 0 {
		t.Fatalf("invalid plan published versions: %+v", planDTO.Versions)
	}
}

func waitForPlanStatus(t *testing.T, service *PlanService, planID, status string) *PlanDTO {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		dto, err := service.GetPlan(planID)
		if err == nil && dto.Status == status {
			return dto
		}
		time.Sleep(10 * time.Millisecond)
	}
	dto, err := service.GetPlan(planID)
	t.Fatalf("plan status did not become %q: dto=%+v err=%v", status, dto, err)
	return nil
}

func onlyImplementationRun(t *testing.T, service *PlanService, planID string) PlanRunDTO {
	t.Helper()
	dto, err := service.GetPlan(planID)
	if err != nil {
		t.Fatal(err)
	}
	var found []PlanRunDTO
	for _, run := range dto.Runs {
		if run.Source == storage.RunSourcePlanImplementation {
			found = append(found, run)
		}
	}
	if len(found) != 1 {
		t.Fatalf("implementation runs = %+v, want exactly one", found)
	}
	return found[0]
}

func assertPlanChangedEvent(t *testing.T, ch <-chan any, planID string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case value := <-ch:
			event, ok := value.(events.StreamEvent)
			if !ok || event.Type != events.EventPlanChanged {
				continue
			}
			payload, ok := event.Payload.(events.PlanChangedPayload)
			if ok && payload.PlanID == planID {
				return
			}
		case <-deadline:
			t.Fatal(fmt.Sprintf("plan_changed event for %s not received", planID))
		}
	}
}

func nextPlanChangedPayload(t *testing.T, ch <-chan any, planID string) events.PlanChangedPayload {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case value := <-ch:
			event, ok := value.(events.StreamEvent)
			if !ok || event.Type != events.EventPlanChanged {
				continue
			}
			payload, ok := event.Payload.(events.PlanChangedPayload)
			if ok && payload.PlanID == planID {
				return payload
			}
		case <-deadline:
			t.Fatalf("plan_changed event for %s not received", planID)
		}
	}
}

func TestPlanServicePublishesConfirmationAndClaimRevisions(t *testing.T) {
	blockImplementation := make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(blockImplementation)
		}
	}()
	model := &planServiceModel{
		planText: validPlanJSON, blockImplementation: blockImplementation,
		implementationStarted: make(chan struct{}),
	}
	fixture := newPlanServiceFixture(t, model)
	generated, err := fixture.service.GeneratePlan(fixture.conversation.ID, "生成计划", agent.MakeModelRef("p", "m"), "standard")
	if err != nil {
		t.Fatal(err)
	}
	awaiting := waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)
	eventCh, unsubscribe := fixture.bus.Subscribe("chat:event")
	defer unsubscribe()
	if _, err := fixture.service.ConfirmPlan(generated.ID, 1); err != nil {
		t.Fatal(err)
	}
	confirmation := nextPlanChangedPayload(t, eventCh, generated.ID)
	if confirmation.Status != storage.PlanConfirmed || confirmation.Revision != awaiting.Revision+1 {
		t.Fatalf("confirmation event = %+v, awaiting revision = %d", confirmation, awaiting.Revision)
	}
	select {
	case <-model.implementationStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("implementation model did not start")
	}
	claim := nextPlanChangedPayload(t, eventCh, generated.ID)
	if claim.Status != storage.PlanConfirmed || claim.Revision != confirmation.Revision+1 || claim.RunID == "" {
		t.Fatalf("claim event = %+v, confirmation = %+v", claim, confirmation)
	}
	claimedPlan, err := fixture.planRepo.Get(context.Background(), generated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if claim.Revision != claimedPlan.Revision {
		t.Fatalf("claim event revision = %d, persisted plan revision = %d", claim.Revision, claimedPlan.Revision)
	}
	close(blockImplementation)
	released = true
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanDone)
}

func TestPlanImplementationFinalizeFailureIsObservableAndRecoverable(t *testing.T) {
	fixture := newPlanServiceFixture(t, &planServiceModel{planText: validPlanJSON})
	generated, err := fixture.service.GeneratePlan(fixture.conversation.ID, "生成计划", agent.MakeModelRef("p", "m"), "standard")
	if err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)
	eventCh, unsubscribe := fixture.bus.Subscribe("chat:event")
	defer unsubscribe()
	if _, err := fixture.db.SQL.ExecContext(context.Background(), `CREATE TRIGGER fail_plan_done BEFORE UPDATE ON plans
		WHEN NEW.status = 'done' BEGIN SELECT RAISE(ABORT, 'injected plan finalization failure'); END;`); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.service.ConfirmPlan(generated.ID, 1); err != nil {
		t.Fatal(err)
	}
	implementation := onlyImplementationRun(t, fixture.service, generated.ID)
	deadline := time.Now().Add(5 * time.Second)
	for {
		run, err := fixture.runRepo.Get(context.Background(), implementation.ID)
		if err != nil {
			t.Fatal(err)
		}
		if run.Status == storage.RunDone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("implementation did not finish: %+v", run)
		}
		time.Sleep(10 * time.Millisecond)
	}
	current, err := fixture.service.GetPlan(generated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Status != storage.PlanConfirmed {
		t.Fatalf("failed transition should leave plan confirmed, got %q", current.Status)
	}
	foundError := false
	eventDeadline := time.After(3 * time.Second)
	for !foundError {
		select {
		case value := <-eventCh:
			event := value.(events.StreamEvent)
			if event.Type == events.EventError {
				payload := event.Payload.(events.ErrorPayload)
				foundError = payload.Code == "plan_finalize_failed" && event.RunID == implementation.ID
			}
		case <-eventDeadline:
			t.Fatal("plan finalization failure was not reported")
		}
	}
	if _, err := fixture.db.SQL.ExecContext(context.Background(), `DROP TRIGGER fail_plan_done`); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.planRepo.RecoverConfirmedFromRuns(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanDone)
}

func TestPlanServiceRejectsDisabledEntryBeforeCreatingChain(t *testing.T) {
	model := &planServiceModel{planText: validPlanJSON}
	fixture := newPlanServiceFixture(t, model)
	if err := fixture.service.convRepo.SetPreset(context.Background(), fixture.conversation.ID, "chat"); err != nil {
		t.Fatal(err)
	}

	if _, err := fixture.service.GeneratePlan(fixture.conversation.ID, "生成计划", fixture.conversation.ModelID, ""); !errors.Is(err, ErrPlanEntryDisabled) {
		t.Fatalf("GeneratePlan error = %v, want ErrPlanEntryDisabled", err)
	}
	chains, err := fixture.planRepo.ListByConversation(context.Background(), fixture.conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(chains) != 0 || model.callCount() != 0 {
		t.Fatalf("disabled entry created %d plans and made %d model calls", len(chains), model.callCount())
	}
}

func TestPlanServiceRefineRejectsDisabledEntryBeforeTransition(t *testing.T) {
	model := &planServiceModel{planText: validPlanJSON}
	fixture := newPlanServiceFixture(t, model)
	generated, err := fixture.service.GeneratePlan(fixture.conversation.ID, "生成计划", fixture.conversation.ModelID, "standard")
	if err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, fixture.service, generated.ID, storage.PlanAwaiting)
	if err := fixture.service.convRepo.SetPreset(context.Background(), fixture.conversation.ID, "chat"); err != nil {
		t.Fatal(err)
	}

	if _, err := fixture.service.RefinePlan(generated.ID, 1, "补充条件", fixture.conversation.ModelID, ""); !errors.Is(err, ErrPlanEntryDisabled) {
		t.Fatalf("RefinePlan error = %v, want ErrPlanEntryDisabled", err)
	}
	current, err := fixture.service.GetPlan(generated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Status != storage.PlanAwaiting || current.CurrentVersion != 1 || len(current.Versions) != 1 {
		t.Fatalf("disabled refine changed plan state: %+v", current)
	}
}
