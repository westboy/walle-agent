package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/tools"
)

const (
	companionEnabledSetting    = "ui.companion.enabled"
	companionMutedSetting      = "ui.companion.muted"
	companionPositionSetting   = "ui.companion.position"
	companionScaleSetting      = "ui.companion.scale"
	companionShortcutSetting   = "ui.companion.shortcut"
	companionRestingSetting    = "ui.companion.resting"
	companionQuietStartSetting = "ui.companion.quietStart"
	companionQuietEndSetting   = "ui.companion.quietEnd"

	defaultCompanionShortcut = "Ctrl+Shift+Space"
	companionShortcutOff     = "off"
	maxCompanionMessageRunes = 4000
)

var (
	errCompanionSettingsUnavailable = errors.New("伙伴设置存储未初始化")
	errCompanionWindowUnavailable   = errors.New("伙伴窗口尚未就绪")
	errCompanionChatUnavailable     = errors.New("伙伴对话服务尚未就绪")
	errCompanionConversationMissing = errors.New("请先在主窗口打开一个对话")
	errCompanionGenerating          = errors.New("当前对话正在执行，请稍后再发")
	errInvalidCompanionSettings     = errors.New("伙伴设置无效")
)

// CompanionPositionDTO 保存窗口相对指定屏幕工作区左上角的 DIP 坐标。
type CompanionPositionDTO struct {
	ScreenID string `json:"screenId"`
	X        int    `json:"x"`
	Y        int    `json:"y"`
}

// CompanionSettingsDTO 是桌面伙伴的持久化偏好；不包含会话正文或任务状态。
type CompanionSettingsDTO struct {
	Enabled    bool                 `json:"enabled"`
	Muted      bool                 `json:"muted"`
	Position   CompanionPositionDTO `json:"position"`
	Scale      float64              `json:"scale"`
	Shortcut   string               `json:"shortcut"`
	Resting    bool                 `json:"resting"`
	QuietStart string               `json:"quietStart"`
	QuietEnd   string               `json:"quietEnd"`
}

// CompanionSnapshotDTO 是伙伴窗口可安全展示的当前任务摘要，不包含消息正文或工具原始参数。
type CompanionSnapshotDTO struct {
	Status              string `json:"status"`
	ConversationID      string `json:"conversationId"`
	TaskID              string `json:"taskId"`
	RunID               string `json:"runId"`
	Title               string `json:"title"`
	Step                string `json:"step"`
	Waiting             bool   `json:"waiting"`
	NeedsReview         bool   `json:"needsReview"`
	Revision            int64  `json:"revision"`
	UpdatedAt           string `json:"updatedAt"`
	StartedAt           string `json:"startedAt"`
	WaitingSince        string `json:"waitingSince"`
	FailureCode         string `json:"failureCode"`
	ConsecutiveFailures int    `json:"consecutiveFailures"`
}

// CompanionSendResultDTO 同时返回会话与消息身份，便于主窗口在伙伴新建会话后完成定位。
type CompanionSendResultDTO struct {
	ConversationID     string `json:"conversationId"`
	UserMessageID      string `json:"userMessageId"`
	AssistantMessageID string `json:"assistantMessageId"`
	RunID              string `json:"runId"`
}

// CompanionSettingsStore 限定伙伴服务只访问既有设置入口，避免 Service 直接持有数据库。
type CompanionSettingsStore interface {
	GetSetting(string) (string, error)
	SetSetting(string, string) error
}

// CompanionChatService 限定伙伴只复用现有会话发送能力，不接触模型或工具实现。
type CompanionChatService interface {
	GetConversation(id string) (*ConversationDTO, error)
	CreateConversation(modelRef, presetID string) (*ConversationDTO, error)
	SendMessage(conversationID, content, modelRef, presetID, reasoningEffort string) (*SendResult, error)
	SendMessageWithApproval(conversationID, content, modelRef, presetID, reasoningEffort, approvalMode string) (*SendResult, error)
	IsGenerating(conversationID string) bool
	GetCompanionSnapshot(conversationID string) (CompanionSnapshotDTO, error)
}

// CompanionCallbacks 由应用层注入窗口与导航能力，Service 不持有 Wails 窗口对象。
type CompanionCallbacks struct {
	ApplySettings             func(CompanionSettingsDTO) error
	ShowMainWindow            func(string) error
	HideCompanion             func() error
	OpenSettings              func() error
	ShortcutError             func() string
	ConversationChanged       func(string)
	ActiveConversationChanged func(string)
}

// CompanionService 管理桌面伙伴偏好、当前会话上下文与窗口动作；窗口对象由应用层回调注入。
type CompanionService struct {
	settings  CompanionSettingsStore
	lifecycle *lifecycle.Manager
	desktop   companionDesktopRuntime

	mu                     sync.RWMutex
	activeConversationID   string
	activeApprovalMode     string
	activityConversationID string
	activityRunID          string
	activityKind           string
	chat                   CompanionChatService
	defaultModelRef        func() (string, error)
	callbacks              CompanionCallbacks
}

// NewCompanionService 创建伙伴服务，设置读写复用 ConfigService。
func NewCompanionService(settings CompanionSettingsStore, managers ...*lifecycle.Manager) *CompanionService {
	service := &CompanionService{settings: settings}
	if len(managers) > 0 {
		service.lifecycle = managers[0]
	}
	return service
}

// ConfigureCompanion 由应用装配入口注入窗口回调，不向 Wails 暴露函数签名。
//
//wails:ignore
func (s *CompanionService) ConfigureCompanion(callbacks CompanionCallbacks) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.callbacks = callbacks
}

// ConfigureCompanionChat 注入现有会话服务与默认模型解析器，避免伙伴复制会话或选型规则。
//
//wails:ignore
func (s *CompanionService) ConfigureCompanionChat(chat CompanionChatService, defaultModelRef func() (string, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chat = chat
	s.defaultModelRef = defaultModelRef
}

// GetSettings 读取伙伴偏好；缺失或损坏的值回退到默认设置。
func (s *CompanionService) GetSettings() (CompanionSettingsDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return CompanionSettingsDTO{}, err
	}
	defer op.Done()
	if s.settings == nil {
		return CompanionSettingsDTO{}, errCompanionSettingsUnavailable
	}

	settings := defaultCompanionSettings()
	values := make(map[string]string, 8)
	for _, key := range []string{
		companionEnabledSetting, companionMutedSetting, companionPositionSetting,
		companionScaleSetting, companionShortcutSetting, companionRestingSetting,
		companionQuietStartSetting, companionQuietEndSetting,
	} {
		value, err := s.settings.GetSetting(key)
		if err != nil {
			return CompanionSettingsDTO{}, fmt.Errorf("读取伙伴设置 %s: %w", key, err)
		}
		values[key] = value
	}
	settings.Enabled = parseCompanionBool(values[companionEnabledSetting])
	settings.Muted = parseCompanionBool(values[companionMutedSetting])
	settings.Resting = parseCompanionBool(values[companionRestingSetting])
	if quietStart, quietEnd, err := normalizeCompanionQuietHours(values[companionQuietStartSetting], values[companionQuietEndSetting]); err == nil {
		settings.QuietStart, settings.QuietEnd = quietStart, quietEnd
	}
	if scale, err := strconv.ParseFloat(strings.TrimSpace(values[companionScaleSetting]), 64); err == nil {
		if normalized, ok := normalizeCompanionScale(scale); ok {
			settings.Scale = normalized
		}
	}
	if shortcut, err := normalizeCompanionShortcut(values[companionShortcutSetting]); err == nil {
		settings.Shortcut = shortcut
	}
	if raw := strings.TrimSpace(values[companionPositionSetting]); raw != "" {
		var position CompanionPositionDTO
		if err := json.Unmarshal([]byte(raw), &position); err == nil {
			position.ScreenID = strings.TrimSpace(position.ScreenID)
			if len([]rune(position.ScreenID)) <= 128 && position.X >= 0 && position.Y >= 0 {
				if position.ScreenID == "" {
					position.X, position.Y = 0, 0
				}
				settings.Position = position
			}
		}
	}
	return settings, nil
}

// SaveSettings 校验并保存伙伴偏好，然后通知应用层应用窗口显隐、尺寸与快捷键。
func (s *CompanionService) SaveSettings(input CompanionSettingsDTO) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	if s.settings == nil {
		return errCompanionSettingsUnavailable
	}
	settings, err := normalizeCompanionSettings(input)
	if err != nil {
		return err
	}
	position, err := json.Marshal(settings.Position)
	if err != nil {
		return fmt.Errorf("编码伙伴位置: %w", err)
	}
	updates := []struct {
		key   string
		value string
	}{
		{companionEnabledSetting, strconv.FormatBool(settings.Enabled)},
		{companionMutedSetting, strconv.FormatBool(settings.Muted)},
		{companionPositionSetting, string(position)},
		{companionScaleSetting, strconv.FormatFloat(settings.Scale, 'f', -1, 64)},
		{companionShortcutSetting, settings.Shortcut},
		{companionRestingSetting, strconv.FormatBool(settings.Resting)},
		{companionQuietStartSetting, settings.QuietStart},
		{companionQuietEndSetting, settings.QuietEnd},
	}
	for _, update := range updates {
		if err := s.settings.SetSetting(update.key, update.value); err != nil {
			return fmt.Errorf("保存伙伴设置 %s: %w", update.key, err)
		}
	}

	s.mu.RLock()
	apply := s.callbacks.ApplySettings
	s.mu.RUnlock()
	if apply != nil {
		if err := apply(settings); err != nil {
			return fmt.Errorf("应用伙伴设置: %w", err)
		}
	}
	return nil
}

// SetActiveConversation 记录主窗口当前会话；空值表示主窗口尚未打开会话。
func (s *CompanionService) SetActiveConversation(conversationID string) error {
	return s.SetActiveConversationContext(conversationID, "")
}

// SetActiveConversationContext 同步当前会话与本轮审批覆盖，确保伙伴发送不会静默放宽主窗口权限。
func (s *CompanionService) SetActiveConversationContext(conversationID, approvalMode string) error {
	conversationID = strings.TrimSpace(conversationID)
	approvalMode = strings.TrimSpace(approvalMode)
	if len([]rune(conversationID)) > 128 {
		return fmt.Errorf("%w: 会话标识过长", errInvalidCompanionSettings)
	}
	if err := tools.ValidateApprovalMode(tools.PermissionMode(approvalMode)); err != nil {
		return fmt.Errorf("%w: 审批档位无效", errInvalidCompanionSettings)
	}
	s.mu.Lock()
	changed := s.activeConversationID != conversationID
	s.activeConversationID = conversationID
	s.activeApprovalMode = approvalMode
	activeChanged := s.callbacks.ActiveConversationChanged
	s.mu.Unlock()
	if changed && activeChanged != nil {
		activeChanged(conversationID)
	}
	return nil
}

// ActiveConversationID 返回应用层最近收到的当前会话，仅用于窗口编排。
//
//wails:ignore
func (s *CompanionService) ActiveConversationID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.activeConversationID
}

// GetSnapshot 返回当前会话的持久任务摘要；实时事件只用于补充活动类型，不替代持久状态。
func (s *CompanionService) GetSnapshot() (CompanionSnapshotDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return CompanionSnapshotDTO{}, err
	}
	defer op.Done()
	s.mu.RLock()
	chat := s.chat
	conversationID := s.activeConversationID
	activityConversationID := s.activityConversationID
	activityRunID := s.activityRunID
	activityKind := s.activityKind
	s.mu.RUnlock()
	if conversationID == "" {
		return CompanionSnapshotDTO{Status: "idle"}, nil
	}
	if chat == nil {
		return CompanionSnapshotDTO{}, errCompanionChatUnavailable
	}
	snapshot, err := chat.GetCompanionSnapshot(conversationID)
	if err != nil {
		return CompanionSnapshotDTO{}, err
	}
	if snapshot.ConversationID == "" {
		snapshot.ConversationID = conversationID
	}
	if snapshot.Status == "" {
		snapshot.Status = "idle"
	}
	if snapshot.Status == "thinking" && activityConversationID == conversationID && activityRunID == snapshot.RunID {
		switch activityKind {
		case "working":
			snapshot.Status = "working"
		case "thinking":
			snapshot.Status = "thinking"
		}
	}
	return snapshot, nil
}

// ObserveStreamEvent 记录当前会话最近一次活动类型；仅当持久查询仍为活动状态时才允许覆盖展示。
//
//wails:ignore
func (s *CompanionService) ObserveStreamEvent(event events.StreamEvent) {
	kind := ""
	switch event.Type {
	case events.EventToolCall, events.EventToolResult:
		kind = "working"
	case events.EventThinking, events.EventDelta, events.EventModelRetry:
		kind = "thinking"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if kind == "" {
		if event.Type == events.EventDone || event.Type == events.EventError || event.Type == events.EventConversationTaskChanged {
			if s.activityConversationID == event.ConversationID && (s.activityRunID == event.RunID || event.RunID == "") {
				s.activityConversationID, s.activityRunID, s.activityKind = "", "", ""
			}
		}
		return
	}
	if event.ConversationID == "" || event.RunID == "" {
		return
	}
	s.activityConversationID, s.activityRunID, s.activityKind = event.ConversationID, event.RunID, kind
}

// IsGenerating 返回当前会话是否正在执行，供伙伴输入条禁用发送。
func (s *CompanionService) IsGenerating() (bool, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return false, err
	}
	defer op.Done()
	s.mu.RLock()
	chat := s.chat
	conversationID := s.activeConversationID
	s.mu.RUnlock()
	if conversationID == "" {
		return false, nil
	}
	if chat == nil {
		return false, errCompanionChatUnavailable
	}
	return chat.IsGenerating(conversationID), nil
}

// SendMessage 复用当前会话发送；没有当前会话时按应用默认模型创建或复用空会话。
func (s *CompanionService) SendMessage(content string) (*CompanionSendResultDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	content = strings.TrimSpace(content)
	if content == "" {
		return nil, fmt.Errorf("%w: 请输入内容", errEmptyContent)
	}
	if len([]rune(content)) > maxCompanionMessageRunes {
		return nil, fmt.Errorf("%w: 单条消息不能超过 %d 个字符", errInvalidCompanionSettings, maxCompanionMessageRunes)
	}

	s.mu.RLock()
	chat := s.chat
	resolveModel := s.defaultModelRef
	conversationID := s.activeConversationID
	approvalMode := s.activeApprovalMode
	conversationChanged := s.callbacks.ConversationChanged
	s.mu.RUnlock()
	if chat == nil {
		return nil, errCompanionChatUnavailable
	}

	if conversationID == "" {
		if resolveModel == nil {
			return nil, errCompanionConversationMissing
		}
		modelRef, err := resolveModel()
		if err != nil {
			return nil, err
		}
		conversation, err := chat.CreateConversation(modelRef, "")
		if err != nil {
			return nil, err
		}
		if conversation == nil || strings.TrimSpace(conversation.ID) == "" {
			return nil, errors.New("创建对话失败，请重试")
		}
		conversationID = conversation.ID
		approvalMode = ""
		s.mu.Lock()
		s.activeConversationID = conversationID
		s.activeApprovalMode = ""
		s.mu.Unlock()
		if conversationChanged != nil {
			conversationChanged(conversationID)
		}
	}

	conversation, err := chat.GetConversation(conversationID)
	if err != nil {
		return nil, err
	}
	if conversation == nil || strings.TrimSpace(conversation.ModelRef) == "" {
		return nil, errors.New("当前对话未配置可用模型，请先在主窗口检查模型设置")
	}
	if chat.IsGenerating(conversationID) {
		return nil, errCompanionGenerating
	}

	var result *SendResult
	if approvalMode != "" {
		result, err = chat.SendMessageWithApproval(conversationID, content, conversation.ModelRef, conversation.PresetID, "", approvalMode)
	} else {
		result, err = chat.SendMessage(conversationID, content, conversation.ModelRef, conversation.PresetID, "")
	}
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.New("发送失败，未获取到运行信息")
	}
	return &CompanionSendResultDTO{
		ConversationID:     conversationID,
		UserMessageID:      result.UserMessageID,
		AssistantMessageID: result.AssistantMessageID,
		RunID:              result.RunID,
	}, nil
}

// ShowMainWindow 唤起主窗口；会话为空时使用主窗口最近上报的会话。
func (s *CompanionService) ShowMainWindow(conversationID string) error {
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		conversationID = s.ActiveConversationID()
	}
	s.mu.RLock()
	show := s.callbacks.ShowMainWindow
	s.mu.RUnlock()
	if show == nil {
		return errCompanionWindowUnavailable
	}
	return show(conversationID)
}

// HideCompanion 隐藏伙伴窗口，不改变启用偏好。
func (s *CompanionService) HideCompanion() error {
	s.mu.RLock()
	hide := s.callbacks.HideCompanion
	s.mu.RUnlock()
	if hide == nil {
		return errCompanionWindowUnavailable
	}
	return hide()
}

// OpenSettings 唤起主窗口并打开桌面伙伴设置。
func (s *CompanionService) OpenSettings() error {
	s.mu.RLock()
	open := s.callbacks.OpenSettings
	s.mu.RUnlock()
	if open == nil {
		return errCompanionWindowUnavailable
	}
	return open()
}

// GetShortcutError 返回最近一次全局快捷键注册错误；空字符串表示未发现冲突。
func (s *CompanionService) GetShortcutError() (string, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return "", err
	}
	defer op.Done()
	s.mu.RLock()
	status := s.callbacks.ShortcutError
	s.mu.RUnlock()
	if status == nil {
		return "", nil
	}
	return status(), nil
}

func defaultCompanionSettings() CompanionSettingsDTO {
	return CompanionSettingsDTO{
		Scale:    1,
		Shortcut: defaultCompanionShortcut,
	}
}

func normalizeCompanionSettings(input CompanionSettingsDTO) (CompanionSettingsDTO, error) {
	settings := defaultCompanionSettings()
	settings.Enabled = input.Enabled
	settings.Muted = input.Muted
	settings.Resting = input.Resting
	scale, ok := normalizeCompanionScale(input.Scale)
	if !ok {
		return CompanionSettingsDTO{}, fmt.Errorf("%w: 缩放必须是 0.75、1、1.25 或 1.5", errInvalidCompanionSettings)
	}
	settings.Scale = scale
	shortcut, err := normalizeCompanionShortcut(input.Shortcut)
	if err != nil {
		return CompanionSettingsDTO{}, err
	}
	settings.Shortcut = shortcut
	quietStart, quietEnd, err := normalizeCompanionQuietHours(input.QuietStart, input.QuietEnd)
	if err != nil {
		return CompanionSettingsDTO{}, err
	}
	settings.QuietStart, settings.QuietEnd = quietStart, quietEnd
	settings.Position = input.Position
	settings.Position.ScreenID = strings.TrimSpace(settings.Position.ScreenID)
	if len([]rune(settings.Position.ScreenID)) > 128 || settings.Position.X < 0 || settings.Position.Y < 0 {
		return CompanionSettingsDTO{}, fmt.Errorf("%w: 窗口位置无效", errInvalidCompanionSettings)
	}
	return settings, nil
}

func normalizeCompanionQuietHours(start, end string) (string, string, error) {
	start = strings.TrimSpace(start)
	end = strings.TrimSpace(end)
	if start == "" && end == "" {
		return "", "", nil
	}
	if start == "" || end == "" {
		return "", "", fmt.Errorf("%w: 安静时段需要同时设置开始和结束时间", errInvalidCompanionSettings)
	}
	startTime, err := time.Parse("15:04", start)
	if err != nil || len(start) != 5 {
		return "", "", fmt.Errorf("%w: 安静时段开始时间无效", errInvalidCompanionSettings)
	}
	endTime, err := time.Parse("15:04", end)
	if err != nil || len(end) != 5 {
		return "", "", fmt.Errorf("%w: 安静时段结束时间无效", errInvalidCompanionSettings)
	}
	if start == end {
		return "", "", fmt.Errorf("%w: 安静时段开始和结束时间不能相同", errInvalidCompanionSettings)
	}
	return startTime.Format("15:04"), endTime.Format("15:04"), nil
}

func normalizeCompanionScale(scale float64) (float64, bool) {
	if math.IsNaN(scale) || math.IsInf(scale, 0) {
		return 0, false
	}
	for _, allowed := range []float64{0.75, 1, 1.25, 1.5} {
		if math.Abs(scale-allowed) < 0.0001 {
			return allowed, true
		}
	}
	return 0, false
}

func normalizeCompanionShortcut(input string) (string, error) {
	shortcut := strings.TrimSpace(input)
	if shortcut == "" {
		return defaultCompanionShortcut, nil
	}
	if strings.EqualFold(shortcut, companionShortcutOff) {
		return companionShortcutOff, nil
	}
	if len([]rune(shortcut)) > 64 {
		return "", fmt.Errorf("%w: 快捷键过长", errInvalidCompanionSettings)
	}
	parts := strings.Split(shortcut, "+")
	if len(parts) < 2 {
		return "", fmt.Errorf("%w: 快捷键至少需要一个组合键", errInvalidCompanionSettings)
	}
	modifiers := make([]string, 0, len(parts)-1)
	seen := make(map[string]bool)
	for _, raw := range parts[:len(parts)-1] {
		part := strings.ToLower(strings.TrimSpace(raw))
		canonical := map[string]string{
			"ctrl": "Ctrl", "control": "Ctrl", "cmdorctrl": "CmdOrCtrl",
			"cmd": "Cmd", "command": "Cmd", "optionoralt": "OptionOrAlt",
			"alt": "Alt", "option": "Alt", "shift": "Shift", "super": "Super", "win": "Super",
		}[part]
		if canonical == "" || seen[canonical] {
			return "", fmt.Errorf("%w: 快捷键修饰键无效", errInvalidCompanionSettings)
		}
		seen[canonical] = true
		modifiers = append(modifiers, canonical)
	}
	key := strings.ToLower(strings.TrimSpace(parts[len(parts)-1]))
	if !validCompanionShortcutKey(key) {
		return "", fmt.Errorf("%w: 快捷键按键无效", errInvalidCompanionSettings)
	}
	return strings.Join(append(modifiers, canonicalCompanionShortcutKey(key)), "+"), nil
}

func canonicalCompanionShortcutKey(key string) string {
	if len(key) == 1 {
		return strings.ToUpper(key)
	}
	named := map[string]string{
		"backspace": "Backspace", "tab": "Tab", "return": "Return", "enter": "Enter",
		"escape": "Escape", "space": "Space", "page up": "Page Up", "page down": "Page Down",
		"end": "End", "home": "Home", "left": "Left", "up": "Up", "right": "Right",
		"down": "Down", "delete": "Delete", "numlock": "NumLock",
	}
	if value := named[key]; value != "" {
		return value
	}
	return strings.ToUpper(key)
}

func validCompanionShortcutKey(key string) bool {
	if len(key) == 1 && ((key[0] >= 'a' && key[0] <= 'z') || (key[0] >= '0' && key[0] <= '9')) {
		return true
	}
	switch key {
	case "backspace", "tab", "return", "enter", "escape", "space", "page up", "page down",
		"end", "home", "left", "up", "right", "down", "delete", "numlock",
		";", "=", ",", "-", ".", "/", "`", "[", "\\", "]", "'", "+":
		return true
	}
	if len(key) >= 2 && key[0] == 'f' {
		number, err := strconv.Atoi(key[1:])
		return err == nil && number >= 1 && number <= 24
	}
	return false
}

func parseCompanionBool(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true":
		return true
	default:
		return false
	}
}
