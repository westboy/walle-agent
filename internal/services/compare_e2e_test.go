package services

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
)

const compareWorkspaceNote = "local compare test workspace note"

// compareFakeModel 按模型 ID 返回固定回答的假模型；
// fail 为真时返回错误（模拟单模型故障）；onEnter 在 Generate 入口调用（并行性屏障）。
type compareFakeModel struct {
	modelID     string
	fail        bool
	usage       bool
	rejectTools bool
	onEnter     func()
	onGenerate  func(context.Context, []*schema.Message) error
}

func (m *compareFakeModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	if m.onEnter != nil {
		m.onEnter()
	}
	if m.onGenerate != nil {
		if err := m.onGenerate(ctx, in); err != nil {
			return nil, err
		}
	}
	if m.fail {
		return nil, fmt.Errorf("模型 %s 模拟故障", m.modelID)
	}
	msg := &schema.Message{Role: schema.Assistant, Content: "来自 " + m.modelID + " 的回答"}
	if m.usage {
		msg.ResponseMeta = &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: 11, CompletionTokens: 22}}
	}
	return msg, nil
}

func (m *compareFakeModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *compareFakeModel) WithTools(toolInfos []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	if m.rejectTools && len(toolInfos) > 0 {
		return nil, fmt.Errorf("对比不能向模型绑定工具")
	}
	return m, nil
}

// setupCompare 搭建对比服务最小装配：DB + bus + engine（ModelFactory 注入 fake 模型）。
func setupCompare(t *testing.T, factory func(providerID, modelID string) (model.ToolCallingChatModel, error)) (*CompareService, *storage.ConversationRepo, *storage.MessageRepo) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	bus := eventbus.New(256)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	// 注册回显工具：满足 plan 等内置预设白名单（假模型不会真正调用工具）
	echo, err := utils.InferTool("echo", "回显", func(ctx context.Context, in struct {
		Text string `json:"text"`
	}) (string, error) {
		return in.Text, nil
	})
	if err != nil {
		t.Fatalf("build echo tool: %v", err)
	}
	toolReg := tools.NewRegistry()
	for _, e := range []tools.Entry{
		{Name: "file_read", Risk: tools.RiskLow, Tool: echo},
		{Name: "dir_list", Risk: tools.RiskLow, Tool: echo},
		{Name: "grep", Risk: tools.RiskLow, Tool: echo},
		{Name: "web_fetch", Risk: tools.RiskMedium, Tool: echo},
	} {
		if err := toolReg.Register(e); err != nil {
			t.Fatalf("register %s: %v", e.Name, err)
		}
	}
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "AGENTS.md"), []byte(compareWorkspaceNote), 0o600); err != nil {
		t.Fatalf("write workspace note: %v", err)
	}
	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo,
		ToolReg:      toolReg,
		Approval:     tools.NewApprovalManager(bus),
		ModelFactory: factory,
		Workspace:    workspace,
	})
	return NewCompareService(engine, convRepo, msgRepo), convRepo, msgRepo
}

// TestCompareFanout 验证并行 fan-out：N 个模型同时在场才放行（屏障），
// 影子会话 archived=1 且同组不出列表，主会话只落 user 消息，各槽位回答/token 齐全。
func TestCompareFanout(t *testing.T) {
	const arrivals = MaxCompareModels
	arrived := make(chan string, arrivals)
	release := make(chan struct{})
	svc, convRepo, msgRepo := setupCompare(t, func(providerID, modelID string) (model.ToolCallingChatModel, error) {
		return &compareFakeModel{
			modelID: modelID,
			usage:   true,
			onEnter: func() {
				arrived <- modelID
				<-release // 四路模型必须同时在飞，才算并行 fan-out
			},
		}, nil
	})

	conv := &storage.Conversation{Title: "对比主会话", ModelID: agent.MakeModelRef("p1", "m1"), PresetID: "plan", SystemPrompt: "对比测试系统提示"}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	refs := []string{
		agent.MakeModelRef("p1", "m1"), agent.MakeModelRef("p1", "m2"),
		agent.MakeModelRef("p2", "m3"), agent.MakeModelRef("p2", "m4"),
	}

	type outcome struct {
		slots []CompareSlot
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		slots, err := svc.CompareModels(conv.ID, "同一个问题", refs)
		done <- outcome{slots, err}
	}()

	// 屏障：收满四路模型到达才放行；非并行则超时失败
	got := make(map[string]bool, arrivals)
	timeout := time.After(10 * time.Second)
	for i := 0; i < arrivals; i++ {
		select {
		case m := <-arrived:
			got[m] = true
		case <-timeout:
			t.Fatalf("fan-out 未并行：仅等到 %v", got)
		}
	}
	close(release)

	out := <-done
	if out.err != nil {
		t.Fatalf("CompareModels: %v", out.err)
	}
	if len(out.slots) != arrivals {
		t.Fatalf("slots = %d, want %d", len(out.slots), arrivals)
	}

	// 槽位顺序与入参一致；各自回答/token 齐全
	wantModels := []string{"m1", "m2", "m3", "m4"}
	groupID := ""
	for i, slot := range out.slots {
		if slot.ModelName != wantModels[i] {
			t.Fatalf("slot %d model = %s, want %s", i, slot.ModelName, wantModels[i])
		}
		if slot.Status != storage.StatusDone {
			t.Fatalf("slot %d status = %s, err = %s", i, slot.Status, slot.Error)
		}
		if slot.Answer != "来自 "+wantModels[i]+" 的回答" {
			t.Fatalf("slot %d answer = %q", i, slot.Answer)
		}
		if slot.InputTokens != 11 || slot.OutputTokens != 22 {
			t.Fatalf("slot %d tokens = %d/%d, want 11/22", i, slot.InputTokens, slot.OutputTokens)
		}
		if slot.ConversationID == "" || slot.AssistantMessageID == "" || slot.RunID == "" {
			t.Fatalf("slot %d missing ids: %+v", i, slot)
		}

		shadow, err := convRepo.Get(context.Background(), slot.ConversationID)
		if err != nil {
			t.Fatalf("get shadow %d: %v", i, err)
		}
		if !shadow.Archived {
			t.Fatalf("shadow %d not archived", i)
		}
		if shadow.CompareGroupID == "" {
			t.Fatalf("shadow %d missing compare group", i)
		}
		if i == 0 {
			groupID = shadow.CompareGroupID
		} else if shadow.CompareGroupID != groupID {
			t.Fatalf("shadow %d group = %s, want %s", i, shadow.CompareGroupID, groupID)
		}
		if shadow.Title != "[对比] "+wantModels[i] {
			t.Fatalf("shadow %d title = %q", i, shadow.Title)
		}
		if shadow.PresetID != "plan" {
			t.Fatalf("shadow %d preset = %s, want plan", i, shadow.PresetID)
		}
		if shadow.SystemPrompt != "对比测试系统提示" {
			t.Fatalf("shadow %d system prompt = %q, want inherited", i, shadow.SystemPrompt)
		}
	}

	// 影子会话不出现在列表
	list, err := convRepo.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != conv.ID {
		t.Fatalf("shadow conversations leaked into list: %+v", list)
	}

	// 主会话只落 user 消息（回答待接力）
	mainMsgs, err := msgRepo.ListByConversation(context.Background(), conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(mainMsgs) != 1 || mainMsgs[0].Message.Role != storage.RoleUser {
		t.Fatalf("main conversation should hold only the compare prompt, got %d messages", len(mainMsgs))
	}
	var promptText string
	for _, p := range mainMsgs[0].Parts {
		if p.Type == storage.PartText {
			promptText += p.Content
		}
	}
	if promptText != "同一个问题" {
		t.Fatalf("main prompt = %q", promptText)
	}
}

// TestCompareSingleModelFailure 验证单模型失败不影响其余槽位。
func TestCompareSingleModelFailure(t *testing.T) {
	svc, convRepo, _ := setupCompare(t, func(providerID, modelID string) (model.ToolCallingChatModel, error) {
		return &compareFakeModel{modelID: modelID, fail: modelID == "m2"}, nil
	})

	conv := &storage.Conversation{Title: "主会话", ModelID: agent.MakeModelRef("p1", "m1")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	refs := []string{agent.MakeModelRef("p1", "m1"), agent.MakeModelRef("p1", "m2"), agent.MakeModelRef("p2", "m3")}

	slots, err := svc.CompareModels(conv.ID, "会失败吗", refs)
	if err != nil {
		t.Fatalf("CompareModels: %v", err)
	}
	if len(slots) != 3 {
		t.Fatalf("slots = %d, want 3", len(slots))
	}
	if slots[0].Status != storage.StatusDone || slots[0].Answer != "来自 m1 的回答" {
		t.Fatalf("slot 0 = %+v", slots[0])
	}
	if slots[1].Status != storage.StatusError {
		t.Fatalf("failing slot status = %s, want error", slots[1].Status)
	}
	if slots[1].ModelName != "m2" || slots[1].ModelRef != refs[1] {
		t.Fatalf("failing slot identity = %+v, want model m2 at index 1", slots[1])
	}
	if slots[1].Error == "" || strings.Contains(slots[1].Error, "::") || strings.Contains(slots[1].Error, "模拟故障") {
		t.Fatalf("failing slot error must be clean Chinese without ModelRef or raw error: %q", slots[1].Error)
	}
	if slots[1].Answer != "" {
		t.Fatalf("failing slot answer = %q, want empty", slots[1].Answer)
	}
	if slots[2].Status != storage.StatusDone || slots[2].Answer != "来自 m3 的回答" {
		t.Fatalf("slot 2 = %+v", slots[2])
	}
}

// TestCompareAdopt 验证接力：选中回答落入主会话（assistant + 原文 + 影子 RunID），
// 主会话模型切换为选中模型，影子会话保留为归档记录。
func TestCompareAdopt(t *testing.T) {
	svc, convRepo, msgRepo := setupCompare(t, func(providerID, modelID string) (model.ToolCallingChatModel, error) {
		return &compareFakeModel{modelID: modelID}, nil
	})

	conv := &storage.Conversation{Title: "主会话", ModelID: agent.MakeModelRef("p1", "m1")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	refs := []string{agent.MakeModelRef("p1", "m1"), agent.MakeModelRef("p2", "m2")}
	slots, err := svc.CompareModels(conv.ID, "选哪个", refs)
	if err != nil {
		t.Fatalf("CompareModels: %v", err)
	}
	picked := slots[1]
	other := &storage.Conversation{Title: "其他会话", ModelID: refs[0]}
	if err := convRepo.Create(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AdoptComparison(other.ID, picked.ConversationID); err == nil {
		t.Fatal("接力不应接受其他会话的影子回答")
	}

	res, err := svc.AdoptComparison(conv.ID, picked.ConversationID)
	if err != nil {
		t.Fatalf("AdoptComparison: %v", err)
	}
	if res.ModelRef != refs[1] || res.AssistantMessageID == "" {
		t.Fatalf("adopt result = %+v", res)
	}
	retry, err := svc.AdoptComparison(conv.ID, picked.ConversationID)
	if err != nil || retry.AssistantMessageID != res.AssistantMessageID {
		t.Fatalf("重复接力 = %+v, %v；应返回原结果 %+v", retry, err, res)
	}
	if _, err := svc.AdoptComparison(conv.ID, slots[0].ConversationID); !errors.Is(err, storage.ErrComparisonAlreadyAdopted) {
		t.Fatalf("接力同组第二个回答 = %v", err)
	}

	// 主会话：user + 接力的 assistant（原文、done、RunID 归属影子 Run）
	msgs, err := msgRepo.ListByConversation(context.Background(), conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("main messages = %d, want 2", len(msgs))
	}
	adopted := msgs[1]
	if adopted.Message.Role != storage.RoleAssistant || adopted.Message.Status != storage.StatusDone {
		t.Fatalf("adopted message = %+v", adopted.Message)
	}
	if adopted.Message.RunID != picked.RunID {
		t.Fatalf("adopted runID = %s, want %s", adopted.Message.RunID, picked.RunID)
	}
	var text string
	for _, p := range adopted.Parts {
		if p.Type == storage.PartText {
			text += p.Content
		}
	}
	if text != "来自 m2 的回答" {
		t.Fatalf("adopted text = %q", text)
	}

	// 主会话模型切换为选中模型
	main, err := convRepo.Get(context.Background(), conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if main.ModelID != refs[1] {
		t.Fatalf("main model = %s, want %s", main.ModelID, refs[1])
	}

	// 影子会话保留为归档记录（可审计）
	shadow, err := convRepo.Get(context.Background(), picked.ConversationID)
	if err != nil {
		t.Fatalf("get shadow: %v", err)
	}
	if !shadow.Archived || shadow.CompareGroupID == "" {
		t.Fatalf("shadow should remain archived with group: %+v", shadow)
	}
}

func TestCompareUsesSelectedPlanWithoutTools(t *testing.T) {
	ctx := context.Background()
	planPreset, ok := agent.FindBuiltinPreset("plan")
	if !ok {
		t.Fatal("未找到内置 plan 预设")
	}
	svc, convRepo, msgRepo := setupCompare(t, func(_, modelID string) (model.ToolCallingChatModel, error) {
		return &compareFakeModel{
			modelID: modelID, rejectTools: true,
			onGenerate: func(_ context.Context, input []*schema.Message) error {
				hasPlan := false
				for _, message := range input {
					if message.Role == schema.System && strings.Contains(message.Content, planPreset.SystemPrompt) {
						hasPlan = true
					}
					if strings.Contains(message.Content, compareWorkspaceNote) {
						return fmt.Errorf("对比不应发送隐式工作区说明")
					}
				}
				if !hasPlan {
					return fmt.Errorf("模型未收到选中预设的计划指令")
				}
				return nil
			},
		}, nil
	})
	main := &storage.Conversation{Title: "对比", ModelID: agent.MakeModelRef("p", "m"), PresetID: "auto"}
	if err := convRepo.Create(ctx, main); err != nil {
		t.Fatal(err)
	}

	group, err := svc.StartComparison(ctx, main.ID, "制定实施计划", []string{main.ModelID}, "plan")
	if err != nil {
		t.Fatal(err)
	}
	if len(group.Slots) != 1 || group.Slots[0].Status != "pending" || group.Slots[0].ConversationID == "" {
		t.Fatalf("未返回可提前订阅的对比槽位: %+v", group)
	}
	prompt, err := msgRepo.Get(ctx, group.GroupID)
	if err != nil || prompt.ConversationID != main.ID {
		t.Fatalf("对比分组未关联主会话提示词: %+v, %v", prompt, err)
	}
	shadow, err := convRepo.Get(ctx, group.Slots[0].ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	if shadow.PresetID != planPreset.ID {
		t.Fatalf("shadow preset = %q, want %q", shadow.PresetID, planPreset.ID)
	}
	shadowMessages, err := msgRepo.ListByConversation(ctx, shadow.ID)
	if err != nil || len(shadowMessages) != 0 {
		t.Fatalf("准备阶段不应触发影子会话: %v, %v", shadowMessages, err)
	}
	slots, err := svc.RunComparison(ctx, group.GroupID)
	if err != nil || slots[0].Status != storage.StatusDone || slots[0].Answer == "" {
		t.Fatalf("选中只读预设的对比未完成: %+v, %v", slots, err)
	}
}

func TestCompareCancelStopsRunningModel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	entered := make(chan struct{})
	svc, convRepo, _ := setupCompare(t, func(_, modelID string) (model.ToolCallingChatModel, error) {
		return &compareFakeModel{
			modelID: modelID,
			onGenerate: func(ctx context.Context, _ []*schema.Message) error {
				close(entered)
				<-ctx.Done()
				return ctx.Err()
			},
		}, nil
	})
	main := &storage.Conversation{Title: "对比取消", ModelID: agent.MakeModelRef("p", "m")}
	if err := convRepo.Create(ctx, main); err != nil {
		t.Fatal(err)
	}
	group, err := svc.StartComparison(ctx, main.ID, "可取消的对比", []string{main.ModelID}, "")
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		slots []CompareSlot
		err   error
	}
	done := make(chan result, 1)
	go func() {
		slots, err := svc.RunComparison(ctx, group.GroupID)
		done <- result{slots: slots, err: err}
	}()
	select {
	case <-entered:
		svc.CancelComparison(group.GroupID)
	case out := <-done:
		t.Fatalf("对比在进入模型前已结束: %+v", out)
	case <-ctx.Done():
		t.Fatal("模型没有开始对比")
	}
	select {
	case out := <-done:
		if out.err != nil || len(out.slots) != 1 || out.slots[0].Status != storage.StatusCancelled {
			t.Fatalf("停止没有取消模型: %+v", out)
		}
	case <-ctx.Done():
		t.Fatal("停止未通知正在执行的模型")
	}
}

// TestCompareValidation 验证入参与接力边界：空提示、模型数上下限、重复/无效引用、
// 会话不存在、非影子会话接力。
func TestCompareValidation(t *testing.T) {
	svc, convRepo, _ := setupCompare(t, func(providerID, modelID string) (model.ToolCallingChatModel, error) {
		return &compareFakeModel{modelID: modelID}, nil
	})
	conv := &storage.Conversation{Title: "主会话", ModelID: agent.MakeModelRef("p1", "m1")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	one := []string{agent.MakeModelRef("p1", "m1")}
	five := []string{
		agent.MakeModelRef("p1", "m1"), agent.MakeModelRef("p1", "m2"), agent.MakeModelRef("p1", "m3"),
		agent.MakeModelRef("p1", "m4"), agent.MakeModelRef("p1", "m5"),
	}

	if _, err := svc.CompareModels(conv.ID, "   ", one); !errors.Is(err, errEmptyContent) {
		t.Fatalf("empty prompt err = %v, want errEmptyContent", err)
	}
	if _, err := svc.CompareModels(conv.ID, "q", nil); err == nil {
		t.Fatal("zero models should fail")
	}
	if _, err := svc.CompareModels(conv.ID, "q", five); err == nil || !strings.Contains(err.Error(), "4") {
		t.Fatalf("five models err = %v, want max 4", err)
	}
	if _, err := svc.CompareModels(conv.ID, "q", []string{one[0], one[0]}); err == nil {
		t.Fatal("duplicate refs should fail")
	}
	if _, err := svc.CompareModels(conv.ID, "q", []string{"no-separator"}); err == nil {
		t.Fatal("invalid ref should fail")
	}
	if _, err := svc.CompareModels("no-such-conv", "q", one); err == nil {
		t.Fatal("missing conversation should fail")
	}

	// 校验失败不得污染主会话
	msgs, err := svc.msgRepo.ListByConversation(context.Background(), conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 {
		t.Fatalf("validation failures wrote %d messages", len(msgs))
	}

	// 接力边界：主会话自身与非影子会话不可接力；影子会话不存在报错
	if _, err := svc.AdoptComparison(conv.ID, conv.ID); err == nil {
		t.Fatal("adopting main conversation should fail")
	}
	if _, err := svc.AdoptComparison(conv.ID, "no-such-shadow"); err == nil {
		t.Fatal("adopting missing shadow should fail")
	}
}

func TestCompareLastAssistantAnswerReturnsReadError(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	service := &CompareService{msgRepo: storage.NewMessageRepo(db)}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.lastAssistantAnswer(context.Background(), "shadow"); err == nil {
		t.Fatal("comparison history read failure must be returned")
	}
}
