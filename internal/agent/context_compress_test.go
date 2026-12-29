package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// compressScriptModel 摘要假模型：命中固定摘要 prompt 时返回压缩标记，其余返回普通回复。
type compressScriptModel struct {
	mu           sync.Mutex
	summarizeHit int
}

func (m *compressScriptModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	for _, msg := range in {
		if strings.Contains(msg.Content, contextSummaryPrompt) {
			m.mu.Lock()
			m.summarizeHit++
			m.mu.Unlock()
			return &schema.Message{Role: schema.Assistant, Content: "【摘要】关键决策X与状态Y"}, nil
		}
	}
	return &schema.Message{Role: schema.Assistant, Content: "普通回复"}, nil
}

func (m *compressScriptModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *compressScriptModel) WithTools(tls []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *compressScriptModel) hits() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.summarizeHit
}

// addTextMessage 落一条带文本片的历史消息。
func addTextMessage(t *testing.T, msgRepo *storage.MessageRepo, convID, role, content string) {
	t.Helper()
	m := &storage.Message{ConversationID: convID, Role: role, Status: storage.StatusDone}
	if err := msgRepo.Create(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if err := msgRepo.AppendPart(context.Background(), &storage.MessagePart{MessageID: m.ID, Type: storage.PartText, Content: content}); err != nil {
		t.Fatal(err)
	}
}

// newCompressTestEngine 构造带 settings 与摘要模型的引擎。
func newCompressTestEngine(t *testing.T, set map[string]string, sumModel model.ToolCallingChatModel) (*Engine, *storage.ConversationRepo, *storage.MessageRepo) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	settings := storage.NewSettingsRepo(db)
	for k, v := range set {
		if err := settings.Set(context.Background(), k, v); err != nil {
			t.Fatal(err)
		}
	}
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	e := NewEngine(EngineDeps{
		ConvRepo: convRepo, MsgRepo: msgRepo, Settings: settings,
		ModelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) {
			return sumModel, nil
		},
	})
	return e, convRepo, msgRepo
}

// longHistoryConv 造 6 轮超长历史（每轮 user+assistant 各 500 runes）。
func longHistoryConv(t *testing.T, convRepo *storage.ConversationRepo, msgRepo *storage.MessageRepo) *storage.Conversation {
	t.Helper()
	conv := &storage.Conversation{Title: "t", ModelID: MakeModelRef("p", "m"), SystemPrompt: "sys"}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		marker := string(rune('a' + i))
		addTextMessage(t, msgRepo, conv.ID, storage.RoleUser, strings.Repeat(marker, 500))
		addTextMessage(t, msgRepo, conv.ID, storage.RoleAssistant, strings.Repeat(marker, 500))
	}
	return conv
}

func prepareHistory(t *testing.T, e *Engine, conv *storage.Conversation) []*schema.Message {
	t.Helper()
	ctx := t.Context()
	messages, err := e.buildMessages(ctx, conv, "exclude")
	if err != nil {
		t.Fatal(err)
	}
	cm, err := e.chatModel(ctx, "p", "m")
	if err != nil {
		t.Fatal(err)
	}
	handlers, err := e.contextHandlers(ctx, conv.ModelID, cm, modelLimits{}, RunOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	state := &adk.ChatModelAgentState{Messages: messages}
	for _, h := range handlers {
		ctx, state, err = h.BeforeModelRewriteState(ctx, state, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	return state.Messages
}

// TestBuildMessagesCompression 覆盖 M6 T8：超窗 → 中间历史摘要压缩，system + 最近 N 轮保留。
func TestBuildMessagesCompression(t *testing.T) {
	sum := &compressScriptModel{}
	e, convRepo, msgRepo := newCompressTestEngine(t, map[string]string{
		settingContextMaxTokens:      "2000",
		settingContextKeepTurns:      "2",
		settingContextSummarizeModel: "p::sum",
	}, sum)
	conv := longHistoryConv(t, convRepo, msgRepo)

	msgs := prepareHistory(t, e, conv)
	// 1 system + 1 摘要 user + 4 最近消息（keepTurns=2）
	if len(msgs) != 6 {
		t.Fatalf("expected 6 messages after compression, got %d", len(msgs))
	}
	if msgs[0].Role != schema.System {
		t.Fatalf("first message should be system, got %s", msgs[0].Role)
	}
	if !strings.Contains(msgs[1].Content, "【上下文压缩摘要】") || !strings.Contains(msgs[1].Content, "关键决策X") {
		t.Fatalf("summary message missing: %q", msgs[1].Content)
	}
	// 最近两轮原文保留（f/f 结尾的两轮在历史最末）
	tail := msgs[2].Content + msgs[3].Content + msgs[4].Content + msgs[5].Content
	if !strings.Contains(tail, strings.Repeat("e", 500)) || !strings.Contains(tail, strings.Repeat("f", 500)) {
		t.Fatal("recent turns should be preserved verbatim")
	}
	if strings.Contains(tail, strings.Repeat("a", 500)) {
		t.Fatal("oldest turn should have been compressed away")
	}
	if sum.hits() != 1 {
		t.Fatalf("summarize model should be called once, got %d", sum.hits())
	}
}

// TestBuildMessagesCompressionDisabledAndBelowThreshold 覆盖：关闭开关与未超窗时行为不变。
func TestBuildMessagesCompressionDisabledAndBelowThreshold(t *testing.T) {
	// 关闭：超长历史原样返回
	off := &compressScriptModel{}
	e, convRepo, msgRepo := newCompressTestEngine(t, map[string]string{
		settingContextMaxTokens:       "2000",
		settingContextCompressEnabled: "0",
		settingContextSummarizeModel:  "p::sum",
	}, off)
	conv := longHistoryConv(t, convRepo, msgRepo)
	msgs := prepareHistory(t, e, conv)
	if len(msgs) != 13 { // 1 system + 12 历史
		t.Fatalf("disabled compression should keep all messages, got %d", len(msgs))
	}
	if off.hits() != 0 {
		t.Fatal("summarize model must not be called when disabled")
	}

	// 未超窗：原样返回
	on := &compressScriptModel{}
	e2, convRepo2, msgRepo2 := newCompressTestEngine(t, map[string]string{
		settingContextMaxTokens:      "999999",
		settingContextSummarizeModel: "p::sum",
	}, on)
	conv2 := &storage.Conversation{Title: "t", ModelID: MakeModelRef("p", "m")}
	if err := convRepo2.Create(context.Background(), conv2); err != nil {
		t.Fatal(err)
	}
	addTextMessage(t, msgRepo2, conv2.ID, storage.RoleUser, "短消息")
	msgs2 := prepareHistory(t, e2, conv2)
	if len(msgs2) != 1 || on.hits() != 0 {
		t.Fatalf("below threshold should pass through: len=%d hits=%d", len(msgs2), on.hits())
	}
}

// errCompressModel 摘要必失败的假模型（降级路径）。
type errCompressModel struct{}

func (errCompressModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	return nil, errors.New("summarize unavailable")
}

func (errCompressModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("summarize unavailable")
}

func (errCompressModel) WithTools(tls []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return errCompressModel{}, nil
}

// TestBuildMessagesCompressionFallback 覆盖：摘要失败时保持原样（不静默丢历史）。
func TestBuildMessagesCompressionFallback(t *testing.T) {
	e, convRepo, msgRepo := newCompressTestEngine(t, map[string]string{
		settingContextMaxTokens:      "2000",
		settingContextKeepTurns:      "2",
		settingContextSummarizeModel: "p::sum",
	}, errCompressModel{})
	conv := longHistoryConv(t, convRepo, msgRepo)

	msgs := prepareHistory(t, e, conv)
	if len(msgs) != 13 {
		t.Fatalf("summarize failure should keep all messages, got %d", len(msgs))
	}
}

// TestCompressSettingsDefaults 覆盖缺省值契约：缺省开启、keepTurns=4、未知模型阈值 32000*80%。
func TestCompressSettingsDefaults(t *testing.T) {
	e := NewEngine(EngineDeps{})
	cfg := e.loadCompressSettings(context.Background())
	if !cfg.Enabled || cfg.KeepTurns != defaultKeepTurns || cfg.MaxTokens != 0 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if got := (modelLimits{}).threshold(cfg.MaxTokens); got != defaultContextWindow*8/10 {
		t.Fatalf("default threshold = %d, want %d", got, defaultContextWindow*8/10)
	}
	if got := (modelLimits{}).threshold(123); got != 123 {
		t.Fatalf("explicit threshold should win, got %d", got)
	}
}

// TestEstimateTokens 覆盖中英文、工具参数和消息开销。
func TestEstimateTokens(t *testing.T) {
	msgs := []*schema.Message{
		schema.UserMessage("你好"),           // 2 tokens
		schema.AssistantMessage("ok", nil), // 1 token
		{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{ID: "1", Function: schema.FunctionCall{Name: "t", Arguments: "{}"}}}}, // name 1 + args 1
	}
	if got := estimateTokens(msgs); got != 17 {
		t.Fatalf("estimateTokens = %d, want 17", got)
	}
}

func TestHistoryRangeDoesNotSummarizeMultimodalAttachments(t *testing.T) {
	encoded := "c2VjcmV0LWltYWdlLWJ5dGVz"
	multimodal := &schema.Message{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		{Type: schema.ChatMessagePartTypeText, Text: "查看附件"},
		{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png", Base64Data: &encoded}}},
	}}
	msgs := []*schema.Message{
		schema.SystemMessage("system"),
		multimodal,
		schema.AssistantMessage("new answer", nil),
		schema.UserMessage("continue"),
	}
	if plainHistory(multimodal) {
		t.Fatal("multimodal attachment history was classified as plain text")
	}
	start, end := historyRange(msgs, 4, 10000)
	if start != 1 || end != 1 {
		t.Fatalf("summary range = [%d,%d), want empty range before multimodal history", start, end)
	}
}

func TestFullAccessCompressionUsesConfirmedEndpoint(t *testing.T) {
	sum := &compressScriptModel{}
	e, convRepo, msgRepo := newCompressTestEngine(t, map[string]string{
		settingContextMaxTokens:      "2000",
		settingContextKeepTurns:      "2",
		settingContextSummarizeModel: "p::sum",
	}, sum)
	conv := longHistoryConv(t, convRepo, msgRepo)
	ctx := t.Context()
	messages, err := e.buildMessages(ctx, conv, "exclude")
	if err != nil {
		t.Fatal(err)
	}
	cm, err := e.chatModel(ctx, "p", "m")
	if err != nil {
		t.Fatal(err)
	}
	handlers, err := e.contextHandlers(ctx, conv.ModelID, cm, modelLimits{}, RunOptions{PinModel: true, fullAccess: &fullAccessExecution{}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(handlers) == 0 {
		t.Fatal("full access disabled context compression")
	}
	state := &adk.ChatModelAgentState{Messages: messages}
	for _, handler := range handlers {
		ctx, state, err = handler.BeforeModelRewriteState(ctx, state, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	if sum.hits() != 1 {
		t.Fatalf("confirmed-endpoint summary calls = %d, want 1", sum.hits())
	}
}
