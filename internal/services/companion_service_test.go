package services

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"walle-agent/internal/events"
)

type fakeCompanionSettingsStore struct {
	values   map[string]string
	setErr   error
	setCalls int
}

func (s *fakeCompanionSettingsStore) GetSetting(key string) (string, error) {
	return s.values[key], nil
}

func (s *fakeCompanionSettingsStore) SetSetting(key, value string) error {
	s.setCalls++
	if s.setErr != nil {
		return s.setErr
	}
	if s.values == nil {
		s.values = make(map[string]string)
	}
	s.values[key] = value
	return nil
}

type fakeCompanionChat struct {
	conversation *ConversationDTO
	sendResult   *SendResult
	generating   bool
	getErr       error
	createErr    error
	sendErr      error
	snapshot     CompanionSnapshotDTO
	snapshotErr  error

	lastConversationID string
	lastContent        string
	lastModelRef       string
	lastPresetID       string
	lastApprovalMode   string
	snapshotCalls      int
	createCalls        int
	sendCalls          int
}

func (f *fakeCompanionChat) GetConversation(id string) (*ConversationDTO, error) {
	f.lastConversationID = id
	return f.conversation, f.getErr
}

func (f *fakeCompanionChat) CreateConversation(modelRef, presetID string) (*ConversationDTO, error) {
	f.createCalls++
	f.lastModelRef = modelRef
	f.lastPresetID = presetID
	return f.conversation, f.createErr
}

func (f *fakeCompanionChat) SendMessage(conversationID, content, modelRef, presetID, reasoningEffort string) (*SendResult, error) {
	f.sendCalls++
	f.lastConversationID = conversationID
	f.lastContent = content
	f.lastModelRef = modelRef
	f.lastPresetID = presetID
	f.lastApprovalMode = ""
	return f.sendResult, f.sendErr
}

func (f *fakeCompanionChat) SendMessageWithApproval(conversationID, content, modelRef, presetID, reasoningEffort, approvalMode string) (*SendResult, error) {
	f.sendCalls++
	f.lastConversationID = conversationID
	f.lastContent = content
	f.lastModelRef = modelRef
	f.lastPresetID = presetID
	f.lastApprovalMode = approvalMode
	return f.sendResult, f.sendErr
}

func (f *fakeCompanionChat) IsGenerating(conversationID string) bool {
	f.lastConversationID = conversationID
	return f.generating
}

func (f *fakeCompanionChat) GetCompanionSnapshot(conversationID string) (CompanionSnapshotDTO, error) {
	f.snapshotCalls++
	f.lastConversationID = conversationID
	return f.snapshot, f.snapshotErr
}

func TestCompanionSettingsDefaultAndNormalizeStoredValues(t *testing.T) {
	store := &fakeCompanionSettingsStore{values: map[string]string{
		companionEnabledSetting:  "true",
		companionMutedSetting:    "1",
		companionRestingSetting:  "false",
		companionScaleSetting:    "2",
		companionShortcutSetting: " Ctrl + Shift + Space ",
		companionPositionSetting: "{broken",
	}}
	service := NewCompanionService(store)

	settings, err := service.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if !settings.Enabled || !settings.Muted || settings.Resting {
		t.Fatalf("boolean settings = %+v", settings)
	}
	if settings.Scale != 1 || settings.Shortcut != "Ctrl+Shift+Space" {
		t.Fatalf("fallback settings = %+v", settings)
	}
	if settings.Position.ScreenID != "" || settings.Position.X != 0 || settings.Position.Y != 0 {
		t.Fatalf("invalid position was not discarded: %+v", settings.Position)
	}
}

func TestCompanionSaveSettingsPersistsAndApplies(t *testing.T) {
	store := &fakeCompanionSettingsStore{}
	service := NewCompanionService(store)
	var applied CompanionSettingsDTO
	service.ConfigureCompanion(CompanionCallbacks{ApplySettings: func(settings CompanionSettingsDTO) error {
		applied = settings
		return nil
	}})

	input := CompanionSettingsDTO{
		Enabled: true,
		Muted:   true,
		Position: CompanionPositionDTO{
			ScreenID: "screen-2",
			X:        120,
			Y:        80,
		},
		Scale:    1.25,
		Shortcut: "  Ctrl+Shift+Space  ",
		Resting:  true,
	}
	if err := service.SaveSettings(input); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	if store.setCalls != 8 {
		t.Fatalf("setting writes = %d, want 8", store.setCalls)
	}
	if store.values[companionEnabledSetting] != "true" || store.values[companionScaleSetting] != "1.25" {
		t.Fatalf("persisted values = %#v", store.values)
	}
	var position CompanionPositionDTO
	if err := json.Unmarshal([]byte(store.values[companionPositionSetting]), &position); err != nil {
		t.Fatalf("position json: %v", err)
	}
	if position != input.Position {
		t.Fatalf("position = %+v, want %+v", position, input.Position)
	}
	if applied.Scale != 1.25 || applied.Shortcut != defaultCompanionShortcut || !applied.Enabled {
		t.Fatalf("applied settings = %+v", applied)
	}

	reloadedService := NewCompanionService(store)
	reloaded, err := reloadedService.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings after save: %v", err)
	}
	if reloaded != applied {
		t.Fatalf("reloaded = %+v, applied = %+v", reloaded, applied)
	}
}

func TestCompanionSaveSettingsRejectsInvalidInputBeforeWriting(t *testing.T) {
	store := &fakeCompanionSettingsStore{}
	service := NewCompanionService(store)
	called := false
	service.ConfigureCompanion(CompanionCallbacks{ApplySettings: func(CompanionSettingsDTO) error {
		called = true
		return nil
	}})

	for _, input := range []CompanionSettingsDTO{
		{Scale: 2},
		{Scale: 1, Position: CompanionPositionDTO{X: -1}},
		{Scale: 1, Shortcut: strings.Repeat("x", 65)},
		{Scale: 1, Shortcut: "Space"},
		{Scale: 1, Shortcut: "Ctrl+NotAKey"},
	} {
		if err := service.SaveSettings(input); !errors.Is(err, errInvalidCompanionSettings) {
			t.Fatalf("SaveSettings(%+v) error = %v, want errInvalidCompanionSettings", input, err)
		}
	}
	if store.setCalls != 0 || called {
		t.Fatalf("invalid input caused writes=%d callback=%v", store.setCalls, called)
	}
}

func TestCompanionShortcutCanBeDisabled(t *testing.T) {
	store := &fakeCompanionSettingsStore{}
	service := NewCompanionService(store)
	if err := service.SaveSettings(CompanionSettingsDTO{Scale: 1, Shortcut: "off"}); err != nil {
		t.Fatalf("SaveSettings off: %v", err)
	}
	settings, err := service.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if settings.Shortcut != companionShortcutOff {
		t.Fatalf("shortcut = %q, want off", settings.Shortcut)
	}
}

func TestCompanionWindowActionsUseActiveConversation(t *testing.T) {
	service := NewCompanionService(&fakeCompanionSettingsStore{})
	var shown string
	hidden := false
	settingsOpened := false
	service.ConfigureCompanion(CompanionCallbacks{
		ShowMainWindow: func(conversationID string) error {
			shown = conversationID
			return nil
		},
		HideCompanion: func() error {
			hidden = true
			return nil
		},
		OpenSettings: func() error {
			settingsOpened = true
			return nil
		},
		ShortcutError: func() string { return "快捷键冲突" },
	})

	if err := service.SetActiveConversationContext("conversation-1", "strict"); err != nil {
		t.Fatalf("SetActiveConversationContext: %v", err)
	}
	if err := service.ShowMainWindow(""); err != nil {
		t.Fatalf("ShowMainWindow: %v", err)
	}
	if shown != "conversation-1" {
		t.Fatalf("shown conversation = %q", shown)
	}
	if err := service.ShowMainWindow("conversation-2"); err != nil {
		t.Fatalf("ShowMainWindow explicit: %v", err)
	}
	if shown != "conversation-2" {
		t.Fatalf("explicit conversation = %q", shown)
	}
	if err := service.HideCompanion(); err != nil {
		t.Fatalf("HideCompanion: %v", err)
	}
	if !hidden {
		t.Fatal("hide callback was not invoked")
	}
	if err := service.OpenSettings(); err != nil || !settingsOpened {
		t.Fatalf("OpenSettings opened=%v err=%v", settingsOpened, err)
	}
	if message, err := service.GetShortcutError(); err != nil || message != "快捷键冲突" {
		t.Fatalf("GetShortcutError = %q, %v", message, err)
	}
}

func TestCompanionSendMessageReusesConversationAndApprovalMode(t *testing.T) {
	chat := &fakeCompanionChat{
		conversation: &ConversationDTO{ID: "conversation-1", ModelRef: "provider::model", PresetID: "standard"},
		sendResult:   &SendResult{UserMessageID: "user-1", AssistantMessageID: "assistant-1", RunID: "run-1"},
	}
	service := NewCompanionService(&fakeCompanionSettingsStore{})
	service.ConfigureCompanionChat(chat, nil)
	if err := service.SetActiveConversationContext("conversation-1", "strict"); err != nil {
		t.Fatal(err)
	}

	result, err := service.SendMessage("  你好  ")
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if chat.createCalls != 0 || chat.sendCalls != 1 {
		t.Fatalf("create=%d send=%d", chat.createCalls, chat.sendCalls)
	}
	if chat.lastConversationID != "conversation-1" || chat.lastContent != "你好" || chat.lastModelRef != "provider::model" || chat.lastPresetID != "standard" || chat.lastApprovalMode != "strict" {
		t.Fatalf("send args = %+v", chat)
	}
	if result.ConversationID != "conversation-1" || result.RunID != "run-1" {
		t.Fatalf("result = %+v", result)
	}
}

func TestCompanionSendMessageCreatesConversationWithDefaultModel(t *testing.T) {
	chat := &fakeCompanionChat{
		conversation: &ConversationDTO{ID: "conversation-new", ModelRef: "provider::default", PresetID: "standard"},
		sendResult:   &SendResult{UserMessageID: "user-1", AssistantMessageID: "assistant-1", RunID: "run-1"},
	}
	service := NewCompanionService(&fakeCompanionSettingsStore{})
	service.ConfigureCompanionChat(chat, func() (string, error) { return "provider::default", nil })
	changed := ""
	service.ConfigureCompanion(CompanionCallbacks{ConversationChanged: func(id string) { changed = id }})

	result, err := service.SendMessage("你好")
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if chat.createCalls != 1 || chat.lastModelRef != "provider::default" || changed != "conversation-new" {
		t.Fatalf("create=%d model=%q changed=%q", chat.createCalls, chat.lastModelRef, changed)
	}
	if result.ConversationID != "conversation-new" || service.ActiveConversationID() != "conversation-new" {
		t.Fatalf("result=%+v active=%q", result, service.ActiveConversationID())
	}
}

func TestCompanionSendMessageRejectsBusyAndInvalidContent(t *testing.T) {
	chat := &fakeCompanionChat{
		conversation: &ConversationDTO{ID: "conversation-1", ModelRef: "provider::model", PresetID: "standard"},
		generating:   true,
	}
	service := NewCompanionService(&fakeCompanionSettingsStore{})
	service.ConfigureCompanionChat(chat, nil)
	if err := service.SetActiveConversation("conversation-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SendMessage("你好"); !errors.Is(err, errCompanionGenerating) {
		t.Fatalf("busy error = %v", err)
	}
	if _, err := service.SendMessage("   "); !errors.Is(err, errEmptyContent) {
		t.Fatalf("empty error = %v", err)
	}
	if _, err := service.SendMessage(strings.Repeat("字", maxCompanionMessageRunes+1)); !errors.Is(err, errInvalidCompanionSettings) {
		t.Fatalf("long error = %v", err)
	}
	if chat.sendCalls != 0 {
		t.Fatalf("invalid sends reached chat: %d", chat.sendCalls)
	}
}

func TestCompanionSaveSettingsSurfacesStoreFailure(t *testing.T) {
	storeErr := errors.New("disk full")
	service := NewCompanionService(&fakeCompanionSettingsStore{setErr: storeErr})
	if err := service.SaveSettings(CompanionSettingsDTO{Scale: 1}); !errors.Is(err, storeErr) {
		t.Fatalf("SaveSettings error = %v, want wrapped store error", err)
	}
}

func TestCompanionSnapshotReadsActiveConversationAndOverlaysActivityHint(t *testing.T) {
	chat := &fakeCompanionChat{snapshot: CompanionSnapshotDTO{
		Status: "thinking", ConversationID: "conversation-1", TaskID: "task-1", RunID: "run-1", Revision: 3,
	}}
	service := NewCompanionService(&fakeCompanionSettingsStore{})
	service.ConfigureCompanionChat(chat, nil)
	if err := service.SetActiveConversation("conversation-1"); err != nil {
		t.Fatal(err)
	}

	service.ObserveStreamEvent(events.StreamEvent{ConversationID: "conversation-1", RunID: "run-1", Type: events.EventToolCall})
	snapshot, err := service.GetSnapshot()
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}
	if snapshot.Status != "working" || snapshot.TaskID != "task-1" || snapshot.Revision != 3 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	if chat.snapshotCalls != 1 || chat.lastConversationID != "conversation-1" {
		t.Fatalf("snapshot source calls = %d, conversation = %q", chat.snapshotCalls, chat.lastConversationID)
	}

	service.ObserveStreamEvent(events.StreamEvent{ConversationID: "conversation-1", RunID: "run-1", Type: events.EventDelta})
	snapshot, err = service.GetSnapshot()
	if err != nil || snapshot.Status != "thinking" {
		t.Fatalf("thinking snapshot = %+v, err = %v", snapshot, err)
	}
}

func TestCompanionSnapshotDurableWaitingOverridesActivity(t *testing.T) {
	chat := &fakeCompanionChat{snapshot: CompanionSnapshotDTO{
		Status: "waiting", ConversationID: "conversation-1", RunID: "run-1", Waiting: true,
	}}
	service := NewCompanionService(&fakeCompanionSettingsStore{})
	service.ConfigureCompanionChat(chat, nil)
	if err := service.SetActiveConversation("conversation-1"); err != nil {
		t.Fatal(err)
	}
	service.ObserveStreamEvent(events.StreamEvent{ConversationID: "conversation-1", RunID: "run-1", Type: events.EventToolResult})
	snapshot, err := service.GetSnapshot()
	if err != nil || snapshot.Status != "waiting" || !snapshot.Waiting {
		t.Fatalf("waiting snapshot = %+v, err = %v", snapshot, err)
	}
}

func TestCompanionSnapshotWithoutConversationIsIdleAndDoesNotQueryChat(t *testing.T) {
	chat := &fakeCompanionChat{}
	service := NewCompanionService(&fakeCompanionSettingsStore{})
	service.ConfigureCompanionChat(chat, nil)
	snapshot, err := service.GetSnapshot()
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}
	if snapshot.Status != "idle" || snapshot.ConversationID != "" || chat.snapshotCalls != 0 {
		t.Fatalf("empty snapshot = %+v, calls = %d", snapshot, chat.snapshotCalls)
	}
}

func TestCompanionSnapshotPropagatesSourceFailure(t *testing.T) {
	chat := &fakeCompanionChat{snapshotErr: errors.New("snapshot unavailable")}
	service := NewCompanionService(&fakeCompanionSettingsStore{})
	service.ConfigureCompanionChat(chat, nil)
	if err := service.SetActiveConversation("conversation-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.GetSnapshot(); !errors.Is(err, chat.snapshotErr) {
		t.Fatalf("GetSnapshot error = %v", err)
	}
}

func TestCompanionActiveConversationChangeNotifiesWindow(t *testing.T) {
	service := NewCompanionService(&fakeCompanionSettingsStore{})
	var changed []string
	service.ConfigureCompanion(CompanionCallbacks{ActiveConversationChanged: func(conversationID string) {
		changed = append(changed, conversationID)
	}})
	if err := service.SetActiveConversationContext("conversation-1", "balanced"); err != nil {
		t.Fatal(err)
	}
	if err := service.SetActiveConversationContext("conversation-1", "auto"); err != nil {
		t.Fatal(err)
	}
	if err := service.SetActiveConversationContext("conversation-2", "auto"); err != nil {
		t.Fatal(err)
	}
	if len(changed) != 2 || changed[0] != "conversation-1" || changed[1] != "conversation-2" {
		t.Fatalf("changed conversations = %#v", changed)
	}
}

func TestCompanionQuietHoursValidateAndRoundTrip(t *testing.T) {
	store := &fakeCompanionSettingsStore{}
	service := NewCompanionService(store)
	input := CompanionSettingsDTO{Scale: 1, Shortcut: "Ctrl+Shift+Space", QuietStart: "22:30", QuietEnd: "07:15"}
	if err := service.SaveSettings(input); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	settings, err := service.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if settings.QuietStart != input.QuietStart || settings.QuietEnd != input.QuietEnd {
		t.Fatalf("quiet hours = %+v", settings)
	}
	for _, invalid := range []CompanionSettingsDTO{
		{Scale: 1, Shortcut: "Ctrl+Shift+Space", QuietStart: "22:00"},
		{Scale: 1, Shortcut: "Ctrl+Shift+Space", QuietStart: "25:00", QuietEnd: "07:00"},
		{Scale: 1, Shortcut: "Ctrl+Shift+Space", QuietStart: "22:00", QuietEnd: "22:00"},
	} {
		if err := service.SaveSettings(invalid); !errors.Is(err, errInvalidCompanionSettings) {
			t.Fatalf("SaveSettings(%+v) error = %v", invalid, err)
		}
	}
}
