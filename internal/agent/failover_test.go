package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// errFakeModel429 模拟上游限流错误（供 failover 与 batch 测试共用）。
var errFakeModel429 = errors.New("model request failed: 429 Too Many Requests")

// TestParseFailoverChain 覆盖转移链解析契约：空值、合法数组、非法 JSON、脏数据跳过。
func TestParseFailoverChain(t *testing.T) {
	if chain, err := parseFailoverChain(""); err != nil || chain != nil {
		t.Fatalf("empty should yield nil chain: %v %v", chain, err)
	}
	chain, err := parseFailoverChain(`["p1::m1", " p2::m2 "]`)
	if err != nil {
		t.Fatal(err)
	}
	if len(chain) != 2 || chain[0] != "p1::m1" || chain[1] != "p2::m2" {
		t.Fatalf("unexpected chain: %v", chain)
	}
	// 非法项跳过，不污染合法项
	chain, err = parseFailoverChain(`["bad-ref", "", "p3::m3"]`)
	if err != nil || len(chain) != 1 || chain[0] != "p3::m3" {
		t.Fatalf("invalid entries should be skipped: %v %v", chain, err)
	}
	if _, err := parseFailoverChain("{not-json}"); err == nil {
		t.Fatal("expected error for malformed JSON")
	}
}

// TestShouldFailoverPolicy 覆盖 D4 触发策略：取消/中断/部分输出不转移；网络与 4xx/5xx 分类。
func TestShouldFailoverPolicy(t *testing.T) {
	if shouldFailover(context.Background(), nil, nil) {
		t.Fatal("nil error should not failover")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if shouldFailover(cancelled, nil, errFakeModel429) {
		t.Fatal("cancelled context should not failover")
	}
	if shouldFailover(context.Background(), schema.AssistantMessage("partial", nil), errFakeModel429) {
		t.Fatal("partial output should not failover")
	}
	if shouldFailover(context.Background(), &schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{ID: "t"}}}, errFakeModel429) {
		t.Fatal("partial tool calls should not failover")
	}
	for _, err := range []error{
		errFakeModel429,
		errors.New("http 500 internal"),
		errors.New("connection refused"),
		errors.New("401 Unauthorized"),
		errors.New("insufficient balance (402)"),
		errors.New("context deadline exceeded while waiting"),
	} {
		if !shouldFailover(context.Background(), nil, err) {
			t.Fatalf("expected failover for: %v", err)
		}
	}
	// 确定性错误（请求本身有问题）不转移
	for _, err := range []error{
		errors.New("400 bad request: invalid parameter"),
		errors.New("404 model not found"),
	} {
		if shouldFailover(context.Background(), nil, err) {
			t.Fatalf("deterministic error should not failover: %v", err)
		}
	}
}

// TestFailoverReason 覆盖原因码归类（事件负载用）。
func TestFailoverReason(t *testing.T) {
	cases := map[string]string{
		"429 rate":            "rate_limited",
		"HTTP 401":            "unauthorized",
		"402 payment":         "insufficient_balance",
		"i/o timeout":         "timeout",
		"dial tcp connection": "network",
		"503 unavailable":     "server_error",
		"weird":               "unknown",
	}
	for msg, want := range cases {
		if got := failoverReason(errors.New(msg)); got != want {
			t.Fatalf("failoverReason(%q) = %s, want %s", msg, got, want)
		}
	}
	if failoverReason(nil) != "" {
		t.Fatal("nil error should have empty reason")
	}
}

// failoverTestModel 记录被调用次数的假模型（E2E 用）。
type failoverTestModel struct {
	name string
	err  error
	mu   sync.Mutex
	call int
}

func (m *failoverTestModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	m.mu.Lock()
	m.call++
	m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	return &schema.Message{Role: schema.Assistant, Content: m.name + " answer"}, nil
}

func (m *failoverTestModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *failoverTestModel) WithTools(tls []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *failoverTestModel) calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.call
}

// TestBuildFailoverConfigChain 覆盖配置装配与链推进：开关、空链、无目标、推进与耗尽、回调负载。
func TestBuildFailoverConfigChain(t *testing.T) {
	primary := "p1::m1"
	chain := []string{"p1::m1", "p2::m2", "p3::m3"}

	// 关闭 / 空链 / 链上仅主模型 → 不装配
	if cfg := (&Engine{}).buildFailoverConfig(FailoverSettings{Enabled: false, Chain: chain}, primary, nil); cfg != nil {
		t.Fatal("disabled failover should yield nil config")
	}
	if cfg := (&Engine{}).buildFailoverConfig(FailoverSettings{Enabled: true}, primary, nil); cfg != nil {
		t.Fatal("empty chain should yield nil config")
	}
	if cfg := (&Engine{}).buildFailoverConfig(FailoverSettings{Enabled: true, Chain: []string{primary}}, primary, nil); cfg != nil {
		t.Fatal("chain without alternate target should yield nil config")
	}

	var events []modelFailoverPayload
	e := &Engine{modelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) {
		return &failoverTestModel{name: providerID + "::" + modelID}, nil
	}}
	cfg := e.buildFailoverConfig(FailoverSettings{Enabled: true, Chain: chain}, primary,
		func(fromRef, toRef string, attempt uint, reason string) {
			events = append(events, modelFailoverPayload{FromModel: fromRef, ToModel: toRef, Reason: reason, Attempt: attempt})
		})
	if cfg == nil {
		t.Fatal("expected failover config")
	}
	if cfg.MaxRetries != uint(len(chain)-1) {
		t.Fatalf("MaxRetries = %d, want %d", cfg.MaxRetries, len(chain)-1)
	}

	fctx := &adk.FailoverContext[*schema.Message]{FailoverAttempt: 1, LastErr: errFakeModel429}
	m2, _, err := cfg.GetFailoverModel(context.Background(), fctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := m2.(*failoverTestModel).name; got != "p2::m2" {
		t.Fatalf("first failover target = %s, want p2::m2", got)
	}
	m3, _, err := cfg.GetFailoverModel(context.Background(), fctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := m3.(*failoverTestModel).name; got != "p3::m3" {
		t.Fatalf("second failover target = %s, want p3::m3", got)
	}
	// 链耗尽返回可读错误
	if _, _, err := cfg.GetFailoverModel(context.Background(), fctx); err == nil ||
		!strings.Contains(err.Error(), "已耗尽") {
		t.Fatalf("expected chain-exhausted error, got %v", err)
	}
	// 回调记录 from/to/attempt/reason
	if len(events) != 2 {
		t.Fatalf("expected 2 failover events, got %d", len(events))
	}
	if events[0].FromModel != primary || events[0].ToModel != "p2::m2" ||
		events[0].Attempt != 1 || events[0].Reason != "rate_limited" {
		t.Fatalf("unexpected failover event: %+v", events[0])
	}
}

// TestFailoverE2ESwitchAndUsage 覆盖 M6 T6 验收：主模型 429 → 自动切换备用模型完成本轮，
// model_failover 事件与用量归属随实际模型切换。
func TestFailoverE2ESwitchAndUsage(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	bus := eventbus.New(512)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	settings := storage.NewSettingsRepo(db)
	if err := settings.Set(context.Background(), settingFailoverChain, `["p1::m1","p2::m2"]`); err != nil {
		t.Fatal(err)
	}

	primary := &failoverTestModel{name: "p1::m1", err: errFakeModel429}
	backup := &failoverTestModel{name: "p2::m2"}
	toolReg := tools.NewRegistry()
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo,
		ToolReg:  toolReg,
		Approval: tools.NewApprovalManager(bus),
		Settings: settings,
		ModelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) {
			if providerID == "p1" {
				return primary, nil
			}
			return backup, nil
		},
	})
	disableModelRetryBackoff(engine)

	conv := &storage.Conversation{Title: "t", ModelID: MakeModelRef("p1", "m1")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	_, assistantMsg, done, err := engine.Run(context.Background(), conv.ID, "你好", MakeModelRef("p1", "m1"), "")
	if err != nil {
		t.Fatal(err)
	}

	var sawFailover bool
	var finalText string
	deadline := time.After(15 * time.Second)
	for {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.MessageID != assistantMsg.ID {
				continue
			}
			switch ev.Type {
			case events.EventDelta:
				if p, ok := ev.Payload.(events.DeltaPayload); ok {
					finalText += p.Text
				}
			case events.EventModelFailover:
				sawFailover = true
				p, ok := ev.Payload.(modelFailoverPayload)
				if !ok {
					t.Fatalf("unexpected failover payload: %+v", ev.Payload)
				}
				if p.FromModel != "p1::m1" || p.ToModel != "p2::m2" {
					t.Fatalf("unexpected failover direction: %+v", p)
				}
			case events.EventDone:
				goto finished
			case events.EventError:
				t.Fatalf("unexpected error: %+v", ev.Payload)
			}
		case <-deadline:
			t.Fatal("timed out")
		}
	}
finished:
	<-done

	// 主模型先按请求重试策略尝试 10 次，仍失败后切换到备用模型完成本轮。
	wantPrimaryCalls := modelMaxRetries + 1
	if primary.calls() != wantPrimaryCalls {
		t.Fatalf("primary calls = %d, want %d", primary.calls(), wantPrimaryCalls)
	}
	if backup.calls() < 1 {
		t.Fatalf("backup should have completed the turn, calls = %d", backup.calls())
	}
	if !sawFailover {
		t.Fatal("model_failover event not published")
	}
	if !strings.Contains(finalText, "p2::m2 answer") {
		t.Fatalf("final text should come from backup model: %q", finalText)
	}
}

// TestFailoverDisabledKeepsPrimary 覆盖 failover.enabled=0 时维持现状：主模型错误直接上浮，不切换。
func TestFailoverDisabledKeepsPrimary(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	bus := eventbus.New(512)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	settings := storage.NewSettingsRepo(db)
	if err := settings.Set(context.Background(), settingFailoverChain, `["p1::m1","p2::m2"]`); err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), settingFailoverEnabled, "0"); err != nil {
		t.Fatal(err)
	}

	primary := &failoverTestModel{name: "p1::m1", err: errors.New("HTTP 401 Unauthorized")}
	backup := &failoverTestModel{name: "p2::m2"}
	toolReg := tools.NewRegistry()
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo,
		ToolReg:  toolReg,
		Approval: tools.NewApprovalManager(bus),
		Settings: settings,
		ModelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) {
			if providerID == "p1" {
				return primary, nil
			}
			return backup, nil
		},
	})

	conv := &storage.Conversation{Title: "t", ModelID: MakeModelRef("p1", "m1")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	_, assistantMsg, done, err := engine.Run(context.Background(), conv.ID, "你好", MakeModelRef("p1", "m1"), "")
	if err != nil {
		t.Fatal(err)
	}

	sawFailover, sawError := false, false
	deadline := time.After(15 * time.Second)
	for {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.MessageID != assistantMsg.ID {
				continue
			}
			switch ev.Type {
			case events.EventModelFailover:
				sawFailover = true
			case events.EventError:
				sawError = true
				goto finished
			case events.EventDone:
				goto finished
			}
		case <-deadline:
			t.Fatal("timed out")
		}
	}
finished:
	<-done

	if sawFailover {
		t.Fatal("failover must not trigger when disabled")
	}
	if !sawError {
		t.Fatal("primary error should surface when failover disabled")
	}
	if backup.calls() != 0 {
		t.Fatalf("backup should never be called, calls = %d", backup.calls())
	}
}

func TestDesktopFailoverPolicyExcludesAuthQuotaAndRateLimit(t *testing.T) {
	for _, err := range []error{
		errors.New("HTTP 401 Unauthorized"),
		errors.New("HTTP 402 Payment Required"),
		errFakeModel429,
		errors.New("HTTP 400 invalid parameter"),
	} {
		if shouldDesktopFailover(context.Background(), nil, err) {
			t.Fatalf("desktop ordinary run must not fail over for %v", err)
		}
	}
	for _, err := range []error{
		errors.New("HTTP 503 Service Unavailable"),
		errors.New("connection reset by peer"),
		errors.New("request timeout"),
	} {
		if !shouldDesktopFailover(context.Background(), nil, err) {
			t.Fatalf("desktop ordinary run should fail over for %v", err)
		}
	}
}
