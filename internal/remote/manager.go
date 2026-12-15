package remote

import (
	"context"
	"crypto/subtle"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
	"walle-agent/internal/task"

	"go.uber.org/zap"
)

// maxIMConcurrent 单个 open_id 的并发 IM 任务上限（设计 §3.6 防滥用）。
const maxIMConcurrent = 3

// imConversationTitle IM 下发任务的隐藏会话标题；会话置归档，不进用户对话列表。
const imConversationTitle = "IM 远程任务"

// settingsModelKey IM 任务使用的模型引用设置项（settings 命名空间 im.*）。
const settingsModelKey = "im.modelRef"

// maxPushSummaryRunes 回推摘要的最大长度（rune），与 task.Manager 的摘要截断口径一致。
const maxPushSummaryRunes = 500

// TaskDispatcher 下发与取消后台任务；*task.Manager 即满足该接口。
type TaskDispatcher interface {
	RunBackground(ctx context.Context, conversationID, prompt, modelRef, presetID string) (*storage.Task, error)
	Cancel(ctx context.Context, taskID string) error
}

// Deps 是 Manager 的依赖注入（测试可替换 Dispatcher / NewListener）。
type Deps struct {
	Channels   *storage.IMChannelRepo
	Bindings   *storage.IMBindingRepo
	ConvRepo   *storage.ConversationRepo
	TaskRepo   *storage.TaskRepo
	Settings   *storage.SettingsRepo
	Dispatcher TaskDispatcher
	Bus        *eventbus.Bus
	// NewListener 飞书长连接工厂；缺省用官方 SDK 实现。
	NewListener func(deps ListenerDeps) FeishuListener
	// NewCode 生成 6 位配对码；缺省随机数字。
	NewCode func() string
	// Logger 只记录受控元数据，省略外部地址、消息和用户标识。
	Logger *zap.Logger
}

// imTask 一次 IM 下发的任务记录（结果回推路由与 status/list/cancel 用）。
type imTask struct {
	TaskID    string
	ChannelID string
	OpenID    string
	Prompt    string
	CreatedAt time.Time
}

// Manager IM 远程控制核心：持有 inbound 长连接生命周期，执行指令白名单，
// 把任务完成事件回推到全部启用的 outbound Webhook。
type Manager struct {
	deps        Deps
	outbound    *Outbound
	mu          sync.Mutex
	listeners   map[string]FeishuListener
	tasks       map[string]*imTask
	openRunning map[string]int
	busUnsub    func()
	stopOnce    sync.Once
	stopCh      chan struct{}
	appCtx      context.Context
	cancel      context.CancelFunc
	workers     sync.WaitGroup
	stopped     bool
}

// New 创建 Manager（未启动；Start 后才开始监听与回推）。
func New(deps Deps) *Manager {
	if deps.NewListener == nil {
		deps.NewListener = newFeishuListener
	}
	if deps.NewCode == nil {
		deps.NewCode = NewBindCode
	}
	if deps.Logger == nil {
		deps.Logger = zap.NewNop()
	}
	return &Manager{
		deps:        deps,
		outbound:    NewOutbound(),
		listeners:   map[string]FeishuListener{},
		tasks:       map[string]*imTask{},
		openRunning: map[string]int{},
	}
}

// Start 订阅任务完成事件并启动全部启用的 inbound 渠道长连接。
func (m *Manager) Start(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	m.appCtx = runCtx
	m.cancel = cancel
	ch, unsub := m.deps.Bus.Subscribe("chat:event")
	m.busUnsub = unsub
	m.stopCh = make(chan struct{})
	m.workers.Add(1)
	go func() {
		defer m.workers.Done()
		m.forwardTaskNotify(ch)
	}()
	return m.Reload(ctx)
}

// Stop 停止全部长连接并退订事件（应用退出时调用）。
func (m *Manager) Stop() {
	_ = m.StopContext(context.Background())
}

// StopContext 停止接入并等待远程监听与通知回推收尾。
func (m *Manager) StopContext(ctx context.Context) error {
	m.stopOnce.Do(func() {
		m.mu.Lock()
		m.stopped = true
		if m.stopCh != nil {
			close(m.stopCh)
		}
		if m.cancel != nil {
			m.cancel()
		}
		unsub := m.busUnsub
		listeners := m.listeners
		m.listeners = map[string]FeishuListener{}
		m.mu.Unlock()
		if unsub != nil {
			unsub()
		}
		for _, l := range listeners {
			l.Stop()
		}
	})
	done := make(chan struct{})
	go func() {
		m.workers.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Reload 按数据库中的启用渠道同步长连接：新增启动、停用/删除的断开。
func (m *Manager) Reload(ctx context.Context) error {
	channels, err := m.deps.Channels.ListEnabledInbound(ctx)
	if err != nil {
		return fmt.Errorf("list inbound channels: %w", err)
	}
	var unavailable int
	defer func() {
		if unavailable > 0 {
			m.deps.Logger.Warn("remote.channel_config_unavailable", zap.Int("count", unavailable))
		}
	}()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return nil
	}
	active := make(map[string]bool, len(channels))
	for i := range channels {
		ch := channels[i]
		active[ch.ID] = true
		if _, ok := m.listeners[ch.ID]; ok {
			continue
		}
		value, err := secret.GetIMSecret(ch.ID)
		if err != nil {
			unavailable++
			value = ""
		}
		listener := m.deps.NewListener(ListenerDeps{
			Logger:    m.deps.Logger,
			ChannelID: ch.ID,
			AppID:     ch.AppID,
			AppSecret: value,
			OnMessage: func(openID, text string) string {
				return m.HandleInbound(ch.ID, openID, text)
			},
		})
		m.listeners[ch.ID] = listener
		m.workers.Add(1)
		go func() {
			defer m.workers.Done()
			m.runListener(listener, ch.ID)
		}()
	}
	for id, l := range m.listeners {
		if !active[id] {
			l.Stop()
			delete(m.listeners, id)
		}
	}
	return nil
}

// StopListener 断开指定渠道的长连接（渠道停用/删除时由 Service 调用）。
func (m *Manager) StopListener(channelID string) {
	m.mu.Lock()
	l, ok := m.listeners[channelID]
	if ok {
		delete(m.listeners, channelID)
	}
	m.mu.Unlock()
	if ok {
		l.Stop()
	}
}

// runListener 后台运行长连接；失败时摘除监听器（下次 Reload 重试）。
func (m *Manager) runListener(listener FeishuListener, channelID string) {
	ctx := m.appCtx
	if ctx == nil {
		ctx = context.Background()
	}
	if err := listener.Start(ctx); err != nil {
		if ctx.Err() == nil {
			m.deps.Logger.Warn("remote.listener_stopped", zap.String("channel_id", channelID), zap.String("error_type", fmt.Sprintf("%T", err)))
		}
		m.mu.Lock()
		if cur, ok := m.listeners[channelID]; ok && cur == listener {
			delete(m.listeners, channelID)
		}
		m.mu.Unlock()
	}
}

// HandleInbound 处理一条 inbound 指令并返回回复文本；空串表示静默忽略
// （非指令文本、未绑定 open_id 的指令均走此路径，防探测）。
func (m *Manager) HandleInbound(channelID, openID, text string) string {
	ctx := context.Background()
	cmd := ParseCommand(text)
	if cmd == nil {
		return ""
	}
	if cmd.Kind == CmdHelp {
		return HelpText
	}
	ch, err := m.deps.Channels.Get(ctx, channelID)
	if err != nil {
		return "渠道不存在或已删除"
	}

	if cmd.Kind == CmdBind {
		return m.cmdBind(ctx, ch, openID, cmd.Code)
	}

	// 指令白名单的其余指令必须来自已绑定 open_id。
	bound, err := m.deps.Bindings.IsBound(ctx, channelID, openID)
	if err != nil || !bound {
		return ""
	}
	switch cmd.Kind {
	case CmdRun:
		return m.cmdRun(ctx, ch, openID, cmd.Prompt)
	case CmdStatus:
		return m.cmdStatus(ctx, openID, cmd.TaskID)
	case CmdList:
		return m.cmdList(ctx, openID)
	case CmdCancel:
		return m.cmdCancel(ctx, openID, cmd.TaskID)
	}
	return ""
}

// cmdBind 配对码绑定（一次性；常量时间比较防时序侧信道）。
func (m *Manager) cmdBind(ctx context.Context, ch *storage.IMChannel, openID, code string) string {
	if code == "" {
		return "用法：bind <配对码>"
	}
	if ch.BindCode == "" || subtle.ConstantTimeCompare([]byte(code), []byte(ch.BindCode)) != 1 {
		return "配对码无效，请检查 walle 设置页显示的配对码"
	}
	if err := m.deps.Bindings.Bind(ctx, ch.ID, openID); err != nil {
		m.deps.Logger.Warn("remote.bind_failed", zap.String("channel_id", ch.ID), zap.String("error_type", fmt.Sprintf("%T", err)))
		return "绑定失败，请稍后重试"
	}
	return "绑定成功，可以下发任务了。发送 help 查看指令。"
}

// cmdRun 下发后台任务：建隐藏会话 → TaskManager.RunBackground → 登记回推路由。
func (m *Manager) cmdRun(ctx context.Context, ch *storage.IMChannel, openID, prompt string) string {
	if strings.TrimSpace(prompt) == "" {
		return "用法：run <任务描述>"
	}
	m.mu.Lock()
	running := m.openRunning[openID]
	m.mu.Unlock()
	if running >= maxIMConcurrent {
		return fmt.Sprintf("并发任务已达上限（%d），请等待已有任务完成", maxIMConcurrent)
	}

	modelRef, err := m.resolveModelRef(ctx)
	if err != nil || modelRef == "" {
		return "尚未配置可用模型：请先在 walle 设置中选定模型后重试"
	}
	conv := &storage.Conversation{
		Title:    imConversationTitle,
		ModelID:  modelRef,
		Archived: true,
	}
	if err := m.deps.ConvRepo.Create(ctx, conv); err != nil {
		m.deps.Logger.Warn("remote.conversation_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
		return "任务创建失败：无法建立任务对话"
	}
	t, err := m.deps.Dispatcher.RunBackground(ctx, conv.ID, prompt, modelRef, "")
	if err != nil {
		m.deps.Logger.Warn("remote.dispatch_failed", zap.String("conversation_id", conv.ID), zap.String("error_type", fmt.Sprintf("%T", err)))
		return "任务创建失败，请稍后重试"
	}

	m.mu.Lock()
	m.tasks[t.ID] = &imTask{
		TaskID:    t.ID,
		ChannelID: ch.ID,
		OpenID:    openID,
		Prompt:    prompt,
		CreatedAt: time.Now(),
	}
	m.openRunning[openID]++
	m.mu.Unlock()

	return fmt.Sprintf("已创建任务 %s，完成后回推结果。status %s 可查询进度。", shortID(t.ID), shortID(t.ID))
}

// cmdStatus 查询任务状态；ID 可只给唯一前缀，缺省查最近一个任务。
func (m *Manager) cmdStatus(ctx context.Context, openID, idOrPrefix string) string {
	if idOrPrefix == "" {
		m.mu.Lock()
		latest := m.latestTaskLocked(openID)
		m.mu.Unlock()
		if latest == nil {
			return "你还没有下发过任务"
		}
		idOrPrefix = latest.TaskID
	}
	taskID, err := m.findTaskID(openID, idOrPrefix)
	if err != nil {
		return err.Error()
	}
	t, err := m.deps.TaskRepo.Get(ctx, taskID)
	if err != nil {
		return "任务不存在或已被清理"
	}
	reply := fmt.Sprintf("任务 %s：%s", shortID(t.ID), statusLabelCN(t.Status))
	if t.ResultSummary != "" {
		reply += "\n" + truncateRunes(t.ResultSummary, maxPushSummaryRunes)
	}
	return reply
}

// cmdList 列出该 open_id 最近下发的任务（最多 10 条）。
func (m *Manager) cmdList(ctx context.Context, openID string) string {
	m.mu.Lock()
	mine := make([]*imTask, 0, len(m.tasks))
	for _, it := range m.tasks {
		if it.OpenID == openID {
			mine = append(mine, it)
		}
	}
	m.mu.Unlock()
	if len(mine) == 0 {
		return "你还没有下发过任务"
	}
	sortByCreatedDesc(mine)
	if len(mine) > 10 {
		mine = mine[:10]
	}
	var sb strings.Builder
	sb.WriteString("最近任务：")
	for _, it := range mine {
		status := "未知"
		if t, err := m.deps.TaskRepo.Get(ctx, it.TaskID); err == nil {
			status = statusLabelCN(t.Status)
		}
		sb.WriteString(fmt.Sprintf("\n%s %s %s", shortID(it.TaskID), status, truncateRunes(it.Prompt, 30)))
	}
	return sb.String()
}

// cmdCancel 取消进行中的任务（仅限本人下发的 IM 任务）。
func (m *Manager) cmdCancel(ctx context.Context, openID, idOrPrefix string) string {
	if idOrPrefix == "" {
		return "用法：cancel <任务ID>"
	}
	taskID, err := m.findTaskID(openID, idOrPrefix)
	if err != nil {
		return err.Error()
	}
	t, err := m.deps.TaskRepo.Get(ctx, taskID)
	if err != nil {
		return "任务不存在或已被清理"
	}
	if t.Status != storage.TaskRunning && t.Status != storage.TaskPending {
		return fmt.Sprintf("任务 %s 已结束（%s），无需取消", shortID(t.ID), statusLabelCN(t.Status))
	}
	if err := m.deps.Dispatcher.Cancel(ctx, taskID); err != nil {
		m.deps.Logger.Warn("remote.cancel_failed", zap.String("task_id", taskID), zap.String("error_type", fmt.Sprintf("%T", err)))
		return "取消失败，请稍后重试"
	}
	return fmt.Sprintf("已取消任务 %s", shortID(t.ID))
}

// resolveModelRef 解析 IM 任务模型：优先设置项 im.modelRef，缺省取最近会话的模型。
func (m *Manager) resolveModelRef(ctx context.Context) (string, error) {
	if m.deps.Settings != nil {
		if v, err := m.deps.Settings.Get(ctx, settingsModelKey); err == nil && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), nil
		}
	}
	convs, err := m.deps.ConvRepo.List(ctx)
	if err != nil {
		return "", fmt.Errorf("list conversations: %w", err)
	}
	for i := range convs {
		if convs[i].ModelID != "" {
			return convs[i].ModelID, nil
		}
	}
	return "", nil
}

// findTaskID 在本人任务中按全量 ID 或唯一前缀定位任务 ID。
func (m *Manager) findTaskID(openID, idOrPrefix string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var matched string
	count := 0
	for id, it := range m.tasks {
		if it.OpenID != openID {
			continue
		}
		if id == idOrPrefix || strings.HasPrefix(id, idOrPrefix) {
			matched = id
			count++
		}
	}
	switch {
	case count == 0:
		return "", fmt.Errorf("未找到该任务（仅可操作你下发的任务）")
	case count > 1:
		return "", fmt.Errorf("任务 ID 前缀 %s 不唯一，请补全", idOrPrefix)
	default:
		return matched, nil
	}
}

// latestTaskLocked 返回该 open_id 最近下发的任务（调用方持锁）。
func (m *Manager) latestTaskLocked(openID string) *imTask {
	var latest *imTask
	for _, it := range m.tasks {
		if it.OpenID != openID {
			continue
		}
		if latest == nil || it.CreatedAt.After(latest.CreatedAt) {
			latest = it
		}
	}
	return latest
}

// forwardTaskNotify 转发任务完成事件：仅回推本机 IM 下发的任务。
func (m *Manager) forwardTaskNotify(ch <-chan any) {
	for {
		select {
		case <-m.stopCh:
			return
		case payload, ok := <-ch:
			if !ok {
				return
			}
			ev, ok := payload.(events.StreamEvent)
			if !ok || ev.Type != events.EventTaskNotify {
				continue
			}
			notify, ok := ev.Payload.(task.TaskNotify)
			if !ok {
				continue
			}
			m.pushResult(notify)
		}
	}
}

// pushResult 把任务结果摘要回推到全部启用的 outbound 渠道，并清理路由记录。
func (m *Manager) pushResult(notify task.TaskNotify) {
	m.mu.Lock()
	it, ok := m.tasks[notify.TaskID]
	if ok {
		delete(m.tasks, notify.TaskID)
		if n := m.openRunning[it.OpenID]; n > 0 {
			m.openRunning[it.OpenID] = n - 1
		}
	}
	m.mu.Unlock()
	if !ok {
		return // 非 IM 下发的任务不回推
	}

	channels, err := m.deps.Channels.ListEnabledOutbound(context.Background())
	if err != nil {
		m.deps.Logger.Warn("remote.channels_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
		return
	}
	if len(channels) == 0 {
		return
	}
	text := fmt.Sprintf("任务 %s %s\n%s",
		shortID(notify.TaskID), statusLabelCN(notify.Status), truncateRunes(notify.Summary, maxPushSummaryRunes))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for i := range channels {
		ch := channels[i]
		if err := m.outbound.SendText(ctx, &ch, text); err != nil {
			// 日志只带渠道 ID，禁打印 Webhook 全串（§10.1）。
			m.deps.Logger.Warn("remote.push_failed", zap.String("channel_id", ch.ID), zap.String("task_id", notify.TaskID), zap.String("error_type", fmt.Sprintf("%T", err)))
		}
	}
}

// shortID 取任务 ID 前 8 位（IM 内展示用；输入仍接受全量 ID）。
func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// statusLabelCN 任务状态的中文转述（§4.2：用户可见错误必须人类可读）。
func statusLabelCN(status string) string {
	switch status {
	case storage.TaskPending:
		return "等待中"
	case storage.TaskRunning:
		return "进行中"
	case storage.TaskDone:
		return "已完成"
	case storage.TaskError:
		return "失败"
	case storage.TaskCancelled:
		return "已取消"
	default:
		return status
	}
}

// truncateRunes 按 rune 截断（中文安全）。
func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}

func sortByCreatedDesc(tasks []*imTask) {
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].CreatedAt.After(tasks[j].CreatedAt) })
}

// NewBindCode 生成 6 位随机数字配对码（Service 重置与新建时复用）。
func NewBindCode() string {
	return fmt.Sprintf("%06d", rand.Intn(1000000))
}
