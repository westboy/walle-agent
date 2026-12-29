package app

import (
	"encoding/json"
	"errors"
	"runtime"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
	wailsEvents "github.com/wailsapp/wails/v3/pkg/events"
	"go.uber.org/zap"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/services"
)

type fakeCompanionWindow struct {
	visible       bool
	showCalls     int
	hideCalls     int
	width         int
	height        int
	x             int
	y             int
	screen        *application.Screen
	setScreenCall int
	relativeX     int
	relativeY     int
	getScreenErr  error
	hooks         map[wailsEvents.WindowEventType]func(*application.WindowEvent)
	events        []struct {
		name string
		data []any
	}
}

func (w *fakeCompanionWindow) Show() application.Window {
	w.visible = true
	w.showCalls++
	return nil
}

func (w *fakeCompanionWindow) Hide() application.Window {
	w.visible = false
	w.hideCalls++
	return nil
}

func (w *fakeCompanionWindow) IsVisible() bool { return w.visible }

func (w *fakeCompanionWindow) SetSize(width, height int) application.Window {
	w.width, w.height = width, height
	return nil
}

func (w *fakeCompanionWindow) SetScreen(screen *application.Screen) application.Window {
	w.screen = screen
	w.setScreenCall++
	return nil
}

func (w *fakeCompanionWindow) SetRelativePosition(x, y int) application.Window {
	w.x, w.y = x, y
	return nil
}

func (w *fakeCompanionWindow) EmitEvent(name string, data ...any) bool {
	w.events = append(w.events, struct {
		name string
		data []any
	}{name: name, data: data})
	return true
}

func (w *fakeCompanionWindow) RegisterHook(eventType wailsEvents.WindowEventType, callback func(*application.WindowEvent)) func() {
	if w.hooks == nil {
		w.hooks = make(map[wailsEvents.WindowEventType]func(*application.WindowEvent))
	}
	w.hooks[eventType] = callback
	return func() { delete(w.hooks, eventType) }
}

func (w *fakeCompanionWindow) GetScreen() (*application.Screen, error) {
	return w.screen, w.getScreenErr
}

func (w *fakeCompanionWindow) RelativePosition() (int, int) {
	return w.relativeX, w.relativeY
}

func (w *fakeCompanionWindow) runtimeReady() {
	if callback := w.hooks[wailsEvents.Common.WindowRuntimeReady]; callback != nil {
		callback(application.NewWindowEvent())
	}
}

type fakeCompanionShortcuts struct {
	callbacks     map[string]func()
	registerErr   error
	unregistered  []string
	registerCalls int
}

func (s *fakeCompanionShortcuts) Register(shortcut string, callback func()) error {
	s.registerCalls++
	if s.registerErr != nil {
		return s.registerErr
	}
	if s.callbacks == nil {
		s.callbacks = make(map[string]func())
	}
	s.callbacks[shortcut] = callback
	return nil
}

func (s *fakeCompanionShortcuts) Unregister(shortcut string) error {
	delete(s.callbacks, shortcut)
	s.unregistered = append(s.unregistered, shortcut)
	return nil
}

type fakeCompanionSettings struct {
	values map[string]string
}

func (s *fakeCompanionSettings) GetSetting(key string) (string, error) {
	return s.values[key], nil
}

func (s *fakeCompanionSettings) SetSetting(key, value string) error {
	if s.values == nil {
		s.values = make(map[string]string)
	}
	s.values[key] = value
	return nil
}

func TestCompanionWindowOptionsUseTransparentSurfaceAndHideTaskbar(t *testing.T) {
	screen := &application.Screen{ID: "primary", WorkArea: application.Rect{Width: 1920, Height: 1040}}
	options := companionWindowOptions(screen, 240, 280, 120, 80)

	if options.Name != "companion" || options.URL != "/#/companion" {
		t.Fatalf("companion identity = %q %q", options.Name, options.URL)
	}
	if !options.Frameless || !options.AlwaysOnTop || !options.Hidden || !options.DisableResize {
		t.Fatalf("companion shell flags = frameless:%v topmost:%v hidden:%v resize:%v", options.Frameless, options.AlwaysOnTop, options.Hidden, options.DisableResize)
	}
	if options.X != 120 || options.Y != 80 || options.Screen != screen {
		t.Fatalf("companion placement = %d,%d %p", options.X, options.Y, options.Screen)
	}
	if runtime.GOOS == "linux" {
		if options.BackgroundType != application.BackgroundTypeSolid {
			t.Fatalf("linux fallback background = %v", options.BackgroundType)
		}
		return
	}
	if options.BackgroundType != application.BackgroundTypeTransparent || options.BackgroundColour.Alpha != 0 {
		t.Fatalf("companion background = %v %+v", options.BackgroundType, options.BackgroundColour)
	}
	if runtime.GOOS == "windows" {
		if !options.Windows.HiddenOnTaskbar {
			t.Fatal("companion window would appear in the taskbar")
		}
		if !options.Windows.WebView2CompositionHosting || !options.Windows.NonClientRegionSupport {
			t.Fatal("companion window lacks the WebView2 hosting required for transparency and dragging")
		}
		if !options.Windows.DisableFramelessWindowDecorations {
			t.Fatal("companion window retains opaque native frameless decorations")
		}
	}
}

func TestCompanionApplySettingsControlsVisibilityAndSize(t *testing.T) {
	window := &fakeCompanionWindow{visible: true}
	controller := &companionWindowController{window: window, logger: zap.NewNop()}

	if err := controller.applySettings(services.CompanionSettingsDTO{Enabled: false, Scale: 0.75}); err != nil {
		t.Fatalf("apply disabled: %v", err)
	}
	if window.visible || window.hideCalls != 1 {
		t.Fatalf("disabled window visible=%v hide=%d", window.visible, window.hideCalls)
	}
	if window.width != 180 || window.height != 210 {
		t.Fatalf("scaled size = %dx%d", window.width, window.height)
	}

	if err := controller.applySettings(services.CompanionSettingsDTO{Enabled: true, Scale: 1.5}); err != nil {
		t.Fatalf("apply enabled: %v", err)
	}
	if !window.visible || window.showCalls != 1 {
		t.Fatalf("enabled window visible=%v show=%d", window.visible, window.showCalls)
	}
	if window.width != 360 || window.height != 420 {
		t.Fatalf("scaled size = %dx%d", window.width, window.height)
	}
}

func TestCompanionToggleEnablesFromTrayThenHides(t *testing.T) {
	store := &fakeCompanionSettings{}
	service := services.NewCompanionService(store)
	window := &fakeCompanionWindow{}
	controller := &companionWindowController{window: window, service: service, logger: zap.NewNop()}
	service.ConfigureCompanion(services.CompanionCallbacks{ApplySettings: controller.applySettings, HideCompanion: controller.hide})

	controller.Toggle()
	if !window.visible {
		t.Fatal("first tray toggle did not enable and show companion")
	}
	controller.Toggle()
	if window.visible {
		t.Fatal("second tray toggle did not hide companion")
	}
}

func TestCompanionWindowPositionDefaultsAndClamps(t *testing.T) {
	screen := &application.Screen{ID: "primary", WorkArea: application.Rect{Width: 1920, Height: 1040}}
	selected, x, y := companionWindowPosition(screen, 240, 280, services.CompanionPositionDTO{})
	if selected != screen || x != 1656 || y != 736 {
		t.Fatalf("default position = %p %d,%d", selected, x, y)
	}

	selected, x, y = companionWindowPosition(screen, 240, 280, services.CompanionPositionDTO{ScreenID: "primary", X: 9999, Y: -5})
	if selected != screen || x != 1680 || y != 0 {
		t.Fatalf("clamped position = %p %d,%d", selected, x, y)
	}

	selected, x, y = companionWindowPosition(screen, 240, 280, services.CompanionPositionDTO{ScreenID: "missing", X: 10, Y: 20})
	if selected != screen || x != 1656 || y != 736 {
		t.Fatalf("missing screen fallback = %p %d,%d", selected, x, y)
	}

	tiny := &application.Screen{WorkArea: application.Rect{Width: 200, Height: 200}}
	_, x, y = companionWindowPosition(tiny, 240, 280, services.CompanionPositionDTO{})
	if x != 0 || y != 0 {
		t.Fatalf("tiny screen position = %d,%d", x, y)
	}
}

func TestCompanionOpenMainInvokesFocusCallback(t *testing.T) {
	calls := 0
	bus := eventbus.New(1)
	events, unsubscribe := bus.Subscribe("companion:open-main")
	defer unsubscribe()
	controller := &companionWindowController{bus: bus, showMain: func() { calls++ }}
	if err := controller.openMainWindow("conversation-1"); err != nil {
		t.Fatalf("openMainWindow: %v", err)
	}
	if calls != 1 {
		t.Fatalf("main focus calls = %d", calls)
	}
	if payload := <-events; payload != "conversation-1" {
		t.Fatalf("open-main payload = %#v", payload)
	}
}

func TestCompanionGlobalShortcutRegistersAfterRuntimeReady(t *testing.T) {
	window := &fakeCompanionWindow{}
	shortcuts := &fakeCompanionShortcuts{}
	controller := &companionWindowController{window: window, shortcuts: shortcuts, logger: zap.NewNop()}

	if err := controller.applySettings(services.CompanionSettingsDTO{Enabled: true, Scale: 1, Shortcut: "Ctrl+Shift+Space"}); err != nil {
		t.Fatal(err)
	}
	if shortcuts.registerCalls != 0 {
		t.Fatal("shortcut registered before webview runtime was ready")
	}
	controller.markShortcutReady()
	if shortcuts.registerCalls != 1 || shortcuts.callbacks["Ctrl+Shift+Space"] == nil {
		t.Fatalf("shortcut registrations = %d", shortcuts.registerCalls)
	}
	if controller.currentShortcutError() != "" {
		t.Fatalf("unexpected shortcut error: %q", controller.currentShortcutError())
	}
}

func TestCompanionGlobalShortcutConflictIsVisibleAndDoesNotChangeKey(t *testing.T) {
	window := &fakeCompanionWindow{}
	shortcuts := &fakeCompanionShortcuts{registerErr: errors.New("occupied")}
	controller := &companionWindowController{window: window, shortcuts: shortcuts, logger: zap.NewNop(), settings: services.CompanionSettingsDTO{
		Enabled: true, Scale: 1, Shortcut: "Ctrl+Shift+Space",
	}}

	controller.markShortcutReady()
	if controller.currentShortcutError() != companionShortcutConflictMessage {
		t.Fatalf("shortcut error = %q", controller.currentShortcutError())
	}
	if controller.settings.Shortcut != "Ctrl+Shift+Space" {
		t.Fatalf("shortcut changed after conflict: %q", controller.settings.Shortcut)
	}
	if len(window.events) != 1 || window.events[0].name != "companion:shortcut-status" || window.events[0].data[0] != companionShortcutConflictMessage {
		t.Fatalf("shortcut status events = %+v", window.events)
	}
}

func TestCompanionDisableAndShutdownUnregisterShortcut(t *testing.T) {
	window := &fakeCompanionWindow{}
	shortcuts := &fakeCompanionShortcuts{}
	controller := &companionWindowController{window: window, shortcuts: shortcuts, logger: zap.NewNop()}
	if err := controller.applySettings(services.CompanionSettingsDTO{Enabled: true, Scale: 1, Shortcut: "Ctrl+Shift+Space"}); err != nil {
		t.Fatal(err)
	}
	controller.markShortcutReady()
	if err := controller.applySettings(services.CompanionSettingsDTO{Enabled: false, Scale: 1, Shortcut: "Ctrl+Shift+Space"}); err != nil {
		t.Fatal(err)
	}
	if len(shortcuts.unregistered) != 1 || shortcuts.unregistered[0] != "Ctrl+Shift+Space" {
		t.Fatalf("unregistered = %v", shortcuts.unregistered)
	}

	if err := controller.applySettings(services.CompanionSettingsDTO{Enabled: true, Scale: 1, Shortcut: "Ctrl+Shift+Space"}); err != nil {
		t.Fatal(err)
	}
	controller.Shutdown()
	if len(shortcuts.unregistered) != 2 {
		t.Fatalf("shutdown unregistered = %v", shortcuts.unregistered)
	}
}

func TestCompanionPersistsDraggedScreenAndRelativePosition(t *testing.T) {
	store := &fakeCompanionSettings{}
	service := services.NewCompanionService(store)
	window := &fakeCompanionWindow{
		screen:    &application.Screen{ID: "screen-2", WorkArea: application.Rect{Width: 1920, Height: 1040}},
		relativeX: 120,
		relativeY: 80,
	}
	controller := &companionWindowController{
		window: window, service: service, logger: zap.NewNop(),
		settings: services.CompanionSettingsDTO{Enabled: true, Scale: 1, Shortcut: "Ctrl+Shift+Space"},
	}

	controller.persistPosition()
	var position services.CompanionPositionDTO
	if err := json.Unmarshal([]byte(store.values["ui.companion.position"]), &position); err != nil {
		t.Fatalf("position json: %v", err)
	}
	if position.ScreenID != "screen-2" || position.X != 120 || position.Y != 80 {
		t.Fatalf("persisted position = %+v", position)
	}
}

func TestCompanionPersistedPositionIsClampedBeforeValidation(t *testing.T) {
	store := &fakeCompanionSettings{}
	service := services.NewCompanionService(store)
	window := &fakeCompanionWindow{
		screen:    &application.Screen{ID: "screen-2", WorkArea: application.Rect{Width: 1920, Height: 1040}},
		relativeX: -50,
		relativeY: 9999,
	}
	controller := &companionWindowController{
		window: window, service: service, logger: zap.NewNop(),
		settings: services.CompanionSettingsDTO{Enabled: true, Scale: 1, Shortcut: "Ctrl+Shift+Space"},
	}

	controller.persistPosition()
	var position services.CompanionPositionDTO
	if err := json.Unmarshal([]byte(store.values["ui.companion.position"]), &position); err != nil {
		t.Fatalf("position json: %v", err)
	}
	if position.ScreenID != "screen-2" || position.X != 0 || position.Y != 760 {
		t.Fatalf("clamped persisted position = %+v", position)
	}
}

func TestCompanionEmitsVisibilityAndSettingsChanges(t *testing.T) {
	window := &fakeCompanionWindow{}
	controller := &companionWindowController{window: window, logger: zap.NewNop()}
	if err := controller.applySettings(services.CompanionSettingsDTO{Enabled: true, Scale: 1, Shortcut: "off"}); err != nil {
		t.Fatal(err)
	}
	if !window.visible {
		t.Fatal("enabled companion is not visible")
	}
	if !companionWindowEventSeen(window, "companion:visibility", true) || !companionWindowEventSeen(window, "companion:settings-changed", nil) {
		t.Fatalf("show events = %+v", window.events)
	}
	if err := controller.hide(); err != nil {
		t.Fatal(err)
	}
	if window.visible || !companionWindowEventSeen(window, "companion:visibility", false) {
		t.Fatalf("hide events = %+v", window.events)
	}
}

func companionWindowEventSeen(window *fakeCompanionWindow, name string, value any) bool {
	for _, event := range window.events {
		if event.name != name {
			continue
		}
		if value == nil || len(event.data) == 1 && event.data[0] == value {
			return true
		}
	}
	return false
}

func TestCompanionDesktopObservationFollowsWindowLifecycle(t *testing.T) {
	store := &fakeCompanionSettings{}
	service := services.NewCompanionService(store)
	service.ConfigureCompanionDesktop(func() (bool, error) { return true, nil }, nil)
	initial, err := service.GetDesktopObservation()
	if err != nil {
		t.Fatal(err)
	}
	if !initial.Supported {
		t.Skip("foreground observation is Windows-only")
	}
	window := &fakeCompanionWindow{}
	controller := &companionWindowController{window: window, service: service, logger: zap.NewNop()}
	if _, err := service.SetDesktopObservationAuthorized(true); err != nil {
		t.Fatal(err)
	}

	settings := services.CompanionSettingsDTO{Enabled: true, Scale: 1, Shortcut: "off"}
	if err := controller.applySettings(settings); err != nil {
		t.Fatal(err)
	}
	state, err := service.GetDesktopObservation()
	if err != nil {
		t.Fatal(err)
	}
	if state.State != "observing" || !state.OtherAppActive {
		t.Fatalf("shown companion state = %+v", state)
	}

	if err := controller.hide(); err != nil {
		t.Fatal(err)
	}
	state, err = service.GetDesktopObservation()
	if err != nil {
		t.Fatal(err)
	}
	if state.State != "paused" || !state.Authorized || state.Observing {
		t.Fatalf("hidden companion state = %+v", state)
	}

	if err := controller.applySettings(settings); err != nil {
		t.Fatal(err)
	}
	state, err = service.GetDesktopObservation()
	if err != nil {
		t.Fatal(err)
	}
	if state.State != "observing" || !state.OtherAppActive {
		t.Fatalf("reshown companion state = %+v", state)
	}

	settings.Enabled = false
	if err := controller.applySettings(settings); err != nil {
		t.Fatal(err)
	}
	state, err = service.GetDesktopObservation()
	if err != nil {
		t.Fatal(err)
	}
	if window.visible || state.Authorized || state.State != "unauthorized" {
		t.Fatalf("disabled companion visible=%v state=%+v", window.visible, state)
	}
}
