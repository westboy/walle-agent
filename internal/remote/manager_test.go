package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/task"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// fakeListener 记录启停并暴露 OnMessage，供测试直连模拟飞书 inbound 消息。
type fakeListener struct {
	deps    ListenerDeps
	mu      sync.Mutex
	started bool
	stopped bool
}

func (f *fakeListener) Start(ctx context.Context) error {
	f.mu.Lock()
	f.started = true
	f.mu.Unlock()
	<-ctx.Done()
	return ctx.Err()
}

func (f *fakeListener) Stop() {
	f.mu.Lock()
	f.stopped = true
	f.mu.Unlock()
}

func (f *fakeListener) isStarted() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.started
}

// fakeDispatcher 记录下发调用并把任务落库（status/cancel 走真实 TaskRepo）。
type fakeDispatcher struct {
	taskRepo  *storage.TaskRepo
	mu        sync.Mutex
	calls     []string
	cancelled []string
	seq       int
}

func (d *fakeDispatcher) RunBackground(ctx context.Context, conversationID, prompt, modelRef, presetID string) (*storage.Task, error) {
	d.mu.Lock()
	d.seq++
	id := fmt.Sprintf("imtask%02d", d.seq)
	d.calls = append(d.calls, prompt)
	d.mu.Unlock()
	t := &storage.Task{
		ID: id, Type: storage.TaskBackground, Status: storage.TaskRunning,
		ConversationID: conversationID, Prompt: prompt,
	}
	if err := d.taskRepo.Create(ctx, t); err != nil {
		return nil, err
	}
	return t, nil
}

func (d *fakeDispatcher) Cancel(ctx context.Context, taskID string) error {
	d.mu.Lock()
	d.cancelled = append(d.cancelled, taskID)
	d.mu.Unlock()
	return d.taskRepo.Finish(ctx, taskID, storage.TaskCancelled, "已被用户取消")
}

// newTestManager 组装带真实 repo 的 Manager（临时数据目录）。
func newTestManager(t *testing.T) (*Manager, *fakeDispatcher, map[string]*fakeListener, *httptest.Server, map[string]any) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dir)
	db, err := storage.Open()
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	var (
		mu      sync.Mutex
		gotBody []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		gotBody = append(gotBody, body)
		mu.Unlock()
		w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	t.Cleanup(srv.Close)

	channels := storage.NewIMChannelRepo(db)
	bindings := storage.NewIMBindingRepo(db)
	convRepo := storage.NewConversationRepo(db)
	taskRepo := storage.NewTaskRepo(db)
	settings := storage.NewSettingsRepo(db)
	disp := &fakeDispatcher{taskRepo: taskRepo}
	bus := eventbus.New(64)

	listeners := map[string]*fakeListener{}
	m := New(Deps{
		Channels:   channels,
		Bindings:   bindings,
		ConvRepo:   convRepo,
		TaskRepo:   taskRepo,
		Settings:   settings,
		Dispatcher: disp,
		Bus:        bus,
		NewListener: func(deps ListenerDeps) FeishuListener {
			fl := &fakeListener{deps: deps}
			listeners[deps.ChannelID] = fl
			return fl
		},
		NewCode: func() string { return "654321" },
	})
	return m, disp, listeners, srv, map[string]any{
		"channels": channels, "bindings": bindings, "convRepo": convRepo,
		"taskRepo": taskRepo, "settings": settings, "bus": bus, "db": db,
		"bodies": &gotBody, "bodyMu": &mu,
	}
}

// seedChannel 直接建渠道（绕过 Service 校验，聚焦 remote 行为）。
func seedChannel(t *testing.T, m *Manager, deps map[string]any, platform, direction, webhook string) *storage.IMChannel {
	t.Helper()
	ch := &storage.IMChannel{
		ID: platform + "-" + direction, Platform: platform, Direction: direction,
		Name: platform + "-" + direction, Enabled: true, BindCode: "654321",
		WebhookURL: webhook, AppID: "cli_test",
	}
	if err := deps["channels"].(*storage.IMChannelRepo).Create(context.Background(), ch); err != nil {
		t.Fatalf("seed channel: %v", err)
	}
	return ch
}

func TestHandleInboundUnboundIgnored(t *testing.T) {
	m, _, _, _, deps := newTestManager(t)
	seedChannel(t, m, deps, storage.IMPlatformFeishu, storage.IMDirectionIn, "")

	// 未绑定 open_id 的全部指令一律静默忽略（防探测）。
	for _, text := range []string{"run 干活", "status", "list", "cancel x", "help2", "你好"} {
		if reply := m.HandleInbound("feishu-inbound", "ou_stranger", text); reply != "" {
			t.Fatalf("unbound %q should be ignored, got %q", text, reply)
		}
	}
}

func TestHandleInboundBindFlow(t *testing.T) {
	m, disp, _, _, deps := newTestManager(t)
	seedChannel(t, m, deps, storage.IMPlatformFeishu, storage.IMDirectionIn, "")
	ctx := context.Background()

	if reply := m.HandleInbound("feishu-inbound", "ou_a", "bind"); !strings.Contains(reply, "用法") {
		t.Fatalf("bind without code should show usage, got %q", reply)
	}
	if reply := m.HandleInbound("feishu-inbound", "ou_a", "bind 000000"); !strings.Contains(reply, "配对码无效") {
		t.Fatalf("wrong code should be rejected, got %q", reply)
	}
	if reply := m.HandleInbound("feishu-inbound", "ou_a", "bind 654321"); !strings.Contains(reply, "绑定成功") {
		t.Fatalf("expected bind success, got %q", reply)
	}
	// 重复绑定幂等。
	if reply := m.HandleInbound("feishu-inbound", "ou_a", "bind 654321"); !strings.Contains(reply, "绑定成功") {
		t.Fatalf("re-bind should stay successful, got %q", reply)
	}

	bound, err := deps["bindings"].(*storage.IMBindingRepo).IsBound(ctx, "feishu-inbound", "ou_a")
	if err != nil || !bound {
		t.Fatalf("expected ou_a bound, err=%v", err)
	}
	if stranger, _ := deps["bindings"].(*storage.IMBindingRepo).IsBound(ctx, "feishu-inbound", "ou_b"); stranger {
		t.Fatal("ou_b must not be bound")
	}

	// 未配置模型时 run 给出可读指引（而非裸错误）。
	if err := deps["settings"].(*storage.SettingsRepo).Set(ctx, settingsModelKey, "p1::m1"); err != nil {
		t.Fatalf("set model: %v", err)
	}
	reply := m.HandleInbound("feishu-inbound", "ou_a", "run 整理下载目录")
	if !strings.Contains(reply, "已创建任务") {
		t.Fatalf("expected task ack, got %q", reply)
	}
	disp.mu.Lock()
	if len(disp.calls) != 1 || disp.calls[0] != "整理下载目录" {
		t.Fatalf("dispatcher calls = %v", disp.calls)
	}
	disp.mu.Unlock()

	// 隐藏会话：归档 + 绑定解析出的模型（ConversationRepo.List 只返回未归档，
	// 故经任务行反查会话）。
	trow, err := deps["taskRepo"].(*storage.TaskRepo).Get(ctx, "imtask01")
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	imConv, err := deps["convRepo"].(*storage.ConversationRepo).Get(ctx, trow.ConversationID)
	if err != nil {
		t.Fatalf("get im conversation: %v", err)
	}
	if imConv.Title != imConversationTitle || !imConv.Archived || imConv.ModelID != "p1::m1" {
		t.Fatalf("unexpected im conversation: %+v", imConv)
	}
}

func TestHandleInboundRunUsageAndConcurrencyCap(t *testing.T) {
	m, disp, _, _, deps := newTestManager(t)
	seedChannel(t, m, deps, storage.IMPlatformFeishu, storage.IMDirectionIn, "")
	ctx := context.Background()
	if err := deps["bindings"].(*storage.IMBindingRepo).Bind(ctx, "feishu-inbound", "ou_a"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if err := deps["settings"].(*storage.SettingsRepo).Set(ctx, settingsModelKey, "p1::m1"); err != nil {
		t.Fatalf("set model: %v", err)
	}

	if reply := m.HandleInbound("feishu-inbound", "ou_a", "run"); !strings.Contains(reply, "用法") {
		t.Fatalf("run without prompt should show usage, got %q", reply)
	}
	for i := 0; i < maxIMConcurrent; i++ {
		if reply := m.HandleInbound("feishu-inbound", "ou_a", fmt.Sprintf("run 任务%d", i)); !strings.Contains(reply, "已创建任务") {
			t.Fatalf("task %d should be accepted, got %q", i, reply)
		}
	}
	reply := m.HandleInbound("feishu-inbound", "ou_a", "run 超额任务")
	if !strings.Contains(reply, "上限") {
		t.Fatalf("expected concurrency cap message, got %q", reply)
	}
	disp.mu.Lock()
	if len(disp.calls) != maxIMConcurrent {
		t.Fatalf("dispatcher should have %d calls, got %d", maxIMConcurrent, len(disp.calls))
	}
	disp.mu.Unlock()
}

func TestHandleInboundStatusListCancel(t *testing.T) {
	m, disp, _, _, deps := newTestManager(t)
	seedChannel(t, m, deps, storage.IMPlatformFeishu, storage.IMDirectionIn, "")
	ctx := context.Background()
	if err := deps["bindings"].(*storage.IMBindingRepo).Bind(ctx, "feishu-inbound", "ou_a"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if err := deps["settings"].(*storage.SettingsRepo).Set(ctx, settingsModelKey, "p1::m1"); err != nil {
		t.Fatalf("set model: %v", err)
	}

	ack := m.HandleInbound("feishu-inbound", "ou_a", "run 第一件事")
	if !strings.Contains(ack, "imtask01") {
		t.Fatalf("ack should carry task id, got %q", ack)
	}

	// status 支持唯一前缀。
	if reply := m.HandleInbound("feishu-inbound", "ou_a", "status imtask01"); !strings.Contains(reply, "进行中") {
		t.Fatalf("expected running status, got %q", reply)
	}
	// status 缺省查最近任务。
	if reply := m.HandleInbound("feishu-inbound", "ou_a", "status"); !strings.Contains(reply, "进行中") {
		t.Fatalf("default status should show latest, got %q", reply)
	}
	// 不存在的 ID 明确拒绝。
	if reply := m.HandleInbound("feishu-inbound", "ou_a", "status zzzz"); !strings.Contains(reply, "未找到") {
		t.Fatalf("unknown id should be rejected, got %q", reply)
	}

	// list 展示本人任务。
	if reply := m.HandleInbound("feishu-inbound", "ou_a", "list"); !strings.Contains(reply, "imtask01") || !strings.Contains(reply, "第一件事") {
		t.Fatalf("list should contain task, got %q", reply)
	}
	// 已绑定但无任务的用户视角 list 为空提示。
	if err := deps["bindings"].(*storage.IMBindingRepo).Bind(ctx, "feishu-inbound", "ou_b"); err != nil {
		t.Fatalf("bind ou_b: %v", err)
	}
	if reply := m.HandleInbound("feishu-inbound", "ou_b", "list"); !strings.Contains(reply, "还没有") {
		t.Fatalf("other user list should be empty, got %q", reply)
	}

	// cancel 只作用于本人任务。
	if reply := m.HandleInbound("feishu-inbound", "ou_a", "cancel imtask01"); !strings.Contains(reply, "已取消") {
		t.Fatalf("expected cancel ack, got %q", reply)
	}
	disp.mu.Lock()
	if len(disp.cancelled) != 1 || disp.cancelled[0] != "imtask01" {
		t.Fatalf("dispatcher cancelled = %v", disp.cancelled)
	}
	disp.mu.Unlock()
	// 已取消后再 cancel 应提示已结束。
	if reply := m.HandleInbound("feishu-inbound", "ou_a", "cancel imtask01"); !strings.Contains(reply, "已结束") {
		t.Fatalf("expected terminal hint, got %q", reply)
	}
}

func TestWebhookFailureLogOmitsExternalValues(t *testing.T) {
	m, _, _, _, deps := newTestManager(t)
	core, logs := observer.New(zap.DebugLevel)
	m.deps.Logger = zap.New(core)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"errcode":1,"errmsg":"private-response"}`)
	}))
	defer server.Close()
	channel := seedChannel(t, m, deps, storage.IMPlatformWecom, storage.IMDirectionOut, server.URL+"/private-path?token=private-token")
	m.tasks["t"] = &imTask{TaskID: "t", OpenID: "private-user", Prompt: "private-prompt"}
	m.pushResult(task.TaskNotify{TaskID: "t", Status: storage.TaskDone, Summary: "private-summary"})
	rows := logs.All()
	if len(rows) != 1 || rows[0].Message != "remote.push_failed" || rows[0].Level != zap.WarnLevel {
		t.Fatal(rows)
	}
	fields := rows[0].ContextMap()
	if len(fields) != 3 || fields["channel_id"] != channel.ID || fields["task_id"] != "t" || fields["error_type"] == nil ||
		strings.Contains(fmt.Sprint(fields), "private-") || strings.Contains(fmt.Sprint(fields), server.URL) {
		t.Fatal("unexpected webhook diagnostic fields")
	}
}

func TestPushResultToOutboundWebhook(t *testing.T) {
	m, _, _, srv, deps := newTestManager(t)
	seedChannel(t, m, deps, storage.IMPlatformFeishu, storage.IMDirectionIn, "")
	seedChannel(t, m, deps, storage.IMPlatformWecom, storage.IMDirectionOut, srv.URL)
	ctx := context.Background()
	if err := deps["bindings"].(*storage.IMBindingRepo).Bind(ctx, "feishu-inbound", "ou_a"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if err := deps["settings"].(*storage.SettingsRepo).Set(ctx, settingsModelKey, "p1::m1"); err != nil {
		t.Fatalf("set model: %v", err)
	}

	listenCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := m.Start(listenCtx); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer m.Stop()

	m.HandleInbound("feishu-inbound", "ou_a", "run 写周报")

	// 非 IM 下发的任务完成事件不得回推。
	de := deps["bus"].(*eventbus.Bus)
	de.Publish("chat:event", events.StreamEvent{Type: events.EventTaskNotify,
		Payload:   task.TaskNotify{TaskID: "other-task", Status: storage.TaskDone, Summary: "无关任务"},
		Timestamp: time.Now().UnixMilli()})
	waitNoBody(t, deps)

	// IM 下发的任务完成事件回推到 outbound 渠道。
	de.Publish("chat:event", events.StreamEvent{Type: events.EventTaskNotify,
		Payload:   task.TaskNotify{TaskID: "imtask01", Status: storage.TaskDone, Summary: "周报已完成"},
		Timestamp: time.Now().UnixMilli()})

	bodies := deps["bodies"].(*[]map[string]any)
	bodyMu := deps["bodyMu"].(*sync.Mutex)
	deadline := time.Now().Add(3 * time.Second)
	for {
		bodyMu.Lock()
		n := len(*bodies)
		bodyMu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("outbound webhook did not receive result push")
		}
		time.Sleep(10 * time.Millisecond)
	}
	bodyMu.Lock()
	text, _ := (*bodies)[0]["text"].(map[string]any)
	bodyMu.Unlock()
	content, _ := text["content"].(string)
	if !strings.Contains(content, "周报已完成") || !strings.Contains(content, "imtask01") {
		t.Fatalf("unexpected pushed text: %q", content)
	}

	// 回推后路由清理：并发计数释放，同 open_id 可再次下发。
	if reply := m.HandleInbound("feishu-inbound", "ou_a", "run 第二件事"); !strings.Contains(reply, "已创建任务") {
		t.Fatalf("expected slot freed after push, got %q", reply)
	}
}

func TestReloadStartsAndStopsListeners(t *testing.T) {
	m, _, listeners, _, deps := newTestManager(t)
	seedChannel(t, m, deps, storage.IMPlatformFeishu, storage.IMDirectionIn, "")
	ctx := context.Background()

	listenCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := m.Start(listenCtx); err != nil {
		t.Fatalf("start: %v", err)
	}
	fl, ok := listeners["feishu-inbound"]
	if !ok {
		t.Fatal("expected listener factory called for inbound channel")
	}
	deadline := time.Now().Add(2 * time.Second)
	for !fl.isStarted() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !fl.isStarted() {
		t.Fatal("listener should be started")
	}

	// 停用渠道 → Reload 后监听断开。
	if err := deps["channels"].(*storage.IMChannelRepo).SetEnabled(ctx, "feishu-inbound", false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if err := m.Reload(ctx); err != nil {
		t.Fatalf("reload: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for {
		fl.mu.Lock()
		stopped := fl.stopped
		fl.mu.Unlock()
		if stopped {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("listener should be stopped after disable")
		}
		time.Sleep(5 * time.Millisecond)
	}
	m.Stop()
}

// waitNoBody 断言一段时间内没有任何 Webhook 请求（非 IM 任务不回推）。
func waitNoBody(t *testing.T, deps map[string]any) {
	t.Helper()
	bodyMu := deps["bodyMu"].(*sync.Mutex)
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		bodyMu.Lock()
		n := len(*(deps["bodies"].(*[]map[string]any)))
		bodyMu.Unlock()
		if n > 0 {
			t.Fatal("non-IM task result should not be pushed")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
