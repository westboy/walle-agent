package app

import (
	"fmt"
	"math"
	"runtime"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	wailsEvents "github.com/wailsapp/wails/v3/pkg/events"
	"go.uber.org/zap"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/services"
)

const (
	companionBaseWidth  = 240
	companionBaseHeight = 280
	companionEdgeMargin = 24

	companionShortcutConflictMessage = "快捷键注册失败，可能已被其他应用占用。请在设置中更换。"
	companionMoveSaveDebounce        = 250 * time.Millisecond
)

// companionWindow 只声明伙伴控制器需要的窗口能力，便于在不启动原生桌面的测试中验证显隐、定位与快捷键。
type companionWindow interface {
	Show() application.Window
	Hide() application.Window
	IsVisible() bool
	SetSize(int, int) application.Window
	SetScreen(*application.Screen) application.Window
	SetRelativePosition(int, int) application.Window
	EmitEvent(string, ...any) bool
	RegisterHook(wailsEvents.WindowEventType, func(*application.WindowEvent)) func()
	GetScreen() (*application.Screen, error)
	RelativePosition() (int, int)
}

// companionShortcutManager 隔离 Wails 全局快捷键管理器，冲突与注销行为可在无原生桌面时测试。
type companionShortcutManager interface {
	Register(string, func()) error
	Unregister(string) error
}

// companionWindowController 把透明窗口的创建、定位、显隐和全局快捷键集中在应用层。
type companionWindowController struct {
	app       *application.App
	bus       *eventbus.Bus
	window    companionWindow
	service   *services.CompanionService
	logger    *zap.Logger
	shortcuts companionShortcutManager

	showMain func()
	mu       sync.Mutex
	settings services.CompanionSettingsDTO

	shortcutReady      bool
	registeredShortcut string
	shortcutError      string
	cancelRuntimeHook  func()
	cancelMoveHook     func()
	moveTimer          *time.Timer
	lastAppliedMove    time.Time
	shuttingDown       bool
}

func newCompanionWindowController(app *application.App, bus *eventbus.Bus, service *services.CompanionService, logger *zap.Logger, showMain func()) *companionWindowController {
	if logger == nil {
		logger = zap.NewNop()
	}
	controller := &companionWindowController{
		app: app, bus: bus, service: service, logger: logger.Named("companion"), showMain: showMain,
		settings: services.CompanionSettingsDTO{Scale: 1, Shortcut: "Ctrl+Shift+Space"},
	}
	if app != nil {
		controller.shortcuts = app.GlobalShortcut
	}
	service.ConfigureCompanionDesktop(services.ObserveOtherDesktopApp, func(state services.CompanionDesktopObservationDTO) {
		if bus != nil {
			bus.Publish("companion:desktop-observation-changed", state)
		}
	})
	service.ConfigureCompanion(services.CompanionCallbacks{
		ApplySettings:  controller.applySettings,
		ShowMainWindow: controller.openMainWindow,
		HideCompanion:  controller.hide,
		OpenSettings:   controller.openSettings,
		ShortcutError:  controller.currentShortcutError,
		ConversationChanged: func(conversationID string) {
			if bus != nil && conversationID != "" {
				bus.Publish("companion:conversation-changed", conversationID)
			}
		},
		ActiveConversationChanged: func(conversationID string) {
			if controller.window != nil {
				controller.window.EmitEvent("companion:refresh-snapshot", conversationID)
			}
		},
	})
	controller.createWindow()
	if app != nil {
		app.OnShutdown(controller.Shutdown)
	}
	return controller
}

func (c *companionWindowController) createWindow() {
	settings, err := c.service.GetSettings()
	if err != nil {
		c.logger.Warn("companion.settings_fallback", zap.String("error_type", fmt.Sprintf("%T", err)))
	} else {
		c.settings = settings
	}

	width, height := companionWindowSize(c.settings.Scale)
	screen := companionScreen(c.app, c.settings.Position.ScreenID)
	_, x, y := companionWindowPosition(screen, width, height, c.settings.Position)
	c.window = c.app.Window.NewWithOptions(companionWindowOptions(screen, width, height, x, y))
	c.cancelRuntimeHook = c.window.RegisterHook(wailsEvents.Common.WindowRuntimeReady, func(*application.WindowEvent) {
		c.markShortcutReady()
	})
	c.cancelMoveHook = c.window.RegisterHook(wailsEvents.Common.WindowDidMove, func(*application.WindowEvent) {
		c.schedulePositionSave()
	})
	c.applySettings(c.settings)
}

// companionWindowOptions 让伙伴保持真正透明的 WebView 表面，并作为工具窗口退出任务栏；托盘入口不受影响。
func companionWindowOptions(screen *application.Screen, width, height, x, y int) application.WebviewWindowOptions {
	options := application.WebviewWindowOptions{
		Name:                       "companion",
		Title:                      "小瓦",
		Width:                      width,
		Height:                     height,
		AlwaysOnTop:                true,
		URL:                        "/#/companion",
		DisableResize:              true,
		Frameless:                  true,
		BackgroundType:             application.BackgroundTypeTransparent,
		BackgroundColour:           application.NewRGBA(0, 0, 0, 0),
		Hidden:                     true,
		DefaultContextMenuDisabled: true,
		IgnoreMouseEvents:          false,
		DevToolsEnabled:            false,
		InitialPosition:            application.WindowXY,
		X:                          x,
		Y:                          y,
		Screen:                     screen,
	}
	if runtime.GOOS == "windows" {
		configureWindowsWindowOptions(&options)
		options.Windows.HiddenOnTaskbar = true
		options.Windows.DisableFramelessWindowDecorations = true
	}
	if runtime.GOOS == "linux" {
		// 无合成器时透明窗口可能不可用，Linux 保守降级为不透明圆角面板。
		options.BackgroundType = application.BackgroundTypeSolid
		options.BackgroundColour = application.NewRGB(22, 22, 23)
	}
	return options
}

func (c *companionWindowController) applySettings(settings services.CompanionSettingsDTO) error {
	if c.window == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.shuttingDown {
		return nil
	}

	c.settings = settings
	width, height := companionWindowSize(settings.Scale)
	screen := companionScreen(c.app, settings.Position.ScreenID)
	_, x, y := companionWindowPosition(screen, width, height, settings.Position)
	if screen != nil {
		settings.Position = services.CompanionPositionDTO{ScreenID: screen.ID, X: x, Y: y}
		c.settings = settings
	}
	c.lastAppliedMove = time.Now()
	if screen != nil {
		c.window.SetScreen(screen)
	}
	c.window.SetSize(width, height)
	c.window.SetRelativePosition(x, y)
	if settings.Enabled {
		// 伙伴只悬浮展示，显示时不抢主窗口焦点。
		c.showWindowLocked()
	} else {
		if c.service != nil {
			c.service.RevokeDesktopObservation()
		}
		c.hideWindowLocked()
	}
	c.window.EmitEvent("companion:settings-changed", settings)
	c.syncShortcutLocked()
	return nil
}

func (c *companionWindowController) showWindowLocked() {
	if c.window == nil {
		return
	}
	wasVisible := c.window.IsVisible()
	c.window.Show()
	if c.service != nil {
		c.service.SetCompanionDesktopVisible(true)
	}
	c.window.EmitEvent("companion:visibility", true)
	if !wasVisible {
		c.window.EmitEvent("companion:refresh-snapshot", "")
	}
}

func (c *companionWindowController) hideWindowLocked() {
	if c.window == nil {
		return
	}
	wasVisible := c.window.IsVisible()
	c.window.Hide()
	if c.service != nil {
		c.service.SetCompanionDesktopVisible(false)
	}
	if wasVisible {
		c.window.EmitEvent("companion:visibility", false)
	}
}

// Toggle 供托盘统一切换；未启用时可从托盘直接开启。
func (c *companionWindowController) Toggle() {
	settings, err := c.service.GetSettings()
	if err != nil {
		c.logger.Warn("companion.toggle_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
		return
	}
	if !settings.Enabled {
		settings.Enabled = true
		if err := c.service.SaveSettings(settings); err != nil {
			c.logger.Warn("companion.enable_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
		}
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.window == nil || c.shuttingDown {
		return
	}
	if c.window.IsVisible() {
		c.hideWindowLocked()
		return
	}
	c.showWindowLocked()
}

func (c *companionWindowController) hide() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.window == nil || c.shuttingDown {
		return nil
	}
	c.hideWindowLocked()
	return nil
}

func (c *companionWindowController) openMainWindow(conversationID string) error {
	if c.showMain != nil {
		c.showMain()
	}
	if conversationID != "" && c.bus != nil {
		c.bus.Publish("companion:open-main", conversationID)
	}
	return nil
}

func (c *companionWindowController) openSettings() error {
	if c.showMain != nil {
		c.showMain()
	}
	if c.bus != nil {
		c.bus.Publish("companion:open-settings", "companion")
	}
	return nil
}

func (c *companionWindowController) markShortcutReady() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.shuttingDown {
		return
	}
	c.shortcutReady = true
	c.syncShortcutLocked()
}

// syncShortcutLocked 在窗口运行后注册全局快捷键；冲突只提示，不自动改键或阻止伙伴显示。
func (c *companionWindowController) syncShortcutLocked() {
	desired := ""
	if c.settings.Enabled && c.settings.Shortcut != "" && c.settings.Shortcut != "off" {
		desired = c.settings.Shortcut
	}
	if c.registeredShortcut == desired {
		return
	}
	if c.registeredShortcut != "" && c.shortcuts != nil {
		if err := c.shortcuts.Unregister(c.registeredShortcut); err != nil {
			c.logger.Warn("companion.shortcut_unregister_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
		}
		c.registeredShortcut = ""
	}
	if desired == "" {
		c.setShortcutErrorLocked("")
		return
	}
	if !c.shortcutReady {
		return
	}
	if c.shortcuts == nil {
		c.setShortcutErrorLocked("当前平台暂不支持全局快捷键，请使用托盘或悬停菜单打开对话。")
		return
	}
	if err := c.shortcuts.Register(desired, c.toggleInputFromShortcut); err != nil {
		c.logger.Warn("companion.shortcut_register_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
		c.setShortcutErrorLocked(companionShortcutConflictMessage)
		return
	}
	c.registeredShortcut = desired
	c.setShortcutErrorLocked("")
}

func (c *companionWindowController) toggleInputFromShortcut() {
	application.InvokeSync(func() {
		c.mu.Lock()
		window := c.window
		enabled := c.settings.Enabled
		if window == nil || !enabled {
			c.mu.Unlock()
			return
		}
		c.showWindowLocked()
		c.mu.Unlock()
		window.EmitEvent("companion:toggle-input")
	})
}

func (c *companionWindowController) setShortcutErrorLocked(message string) {
	if c.shortcutError == message {
		return
	}
	c.shortcutError = message
	if c.window != nil {
		c.window.EmitEvent("companion:shortcut-status", message)
	}
}

func (c *companionWindowController) currentShortcutError() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.shortcutError
}

// schedulePositionSave 在原生拖拽结束后统一落库，避免移动过程中高频写设置。
func (c *companionWindowController) schedulePositionSave() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.shuttingDown || c.window == nil || time.Since(c.lastAppliedMove) < companionMoveSaveDebounce {
		return
	}
	if c.moveTimer != nil {
		c.moveTimer.Stop()
	}
	c.moveTimer = time.AfterFunc(companionMoveSaveDebounce, c.persistPosition)
}

func (c *companionWindowController) persistPosition() {
	c.mu.Lock()
	if c.shuttingDown || c.window == nil || c.service == nil {
		c.mu.Unlock()
		return
	}
	c.moveTimer = nil
	window := c.window
	c.mu.Unlock()

	screen, err := window.GetScreen()
	if err != nil || screen == nil || screen.ID == "" {
		return
	}
	x, y := window.RelativePosition()

	c.mu.Lock()
	settings := c.settings
	position := services.CompanionPositionDTO{ScreenID: screen.ID, X: x, Y: y}
	width, height := companionWindowSize(settings.Scale)
	_, position.X, position.Y = companionWindowPosition(screen, width, height, position)
	settings.Position = position
	c.lastAppliedMove = time.Now()
	c.mu.Unlock()
	if err := c.service.SaveSettings(settings); err != nil {
		c.logger.Warn("companion.position_save_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
	}
}

// Shutdown 在应用停机时注销快捷键、取消移动写盘并尽力保存最后位置。
func (c *companionWindowController) Shutdown() {
	if c.service != nil {
		c.service.RevokeDesktopObservation()
	}
	c.mu.Lock()
	if c.shuttingDown {
		c.mu.Unlock()
		return
	}
	if c.moveTimer != nil {
		c.moveTimer.Stop()
		c.moveTimer = nil
	}
	c.mu.Unlock()

	c.persistPosition()

	c.mu.Lock()
	c.shuttingDown = true
	if c.cancelRuntimeHook != nil {
		c.cancelRuntimeHook()
	}
	if c.cancelMoveHook != nil {
		c.cancelMoveHook()
	}
	registered := c.registeredShortcut
	c.registeredShortcut = ""
	c.mu.Unlock()
	if registered != "" && c.shortcuts != nil {
		if err := c.shortcuts.Unregister(registered); err != nil {
			c.logger.Warn("companion.shortcut_shutdown_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
		}
	}
}

func companionWindowSize(scale float64) (int, int) {
	if scale <= 0 {
		scale = 1
	}
	return int(math.Round(float64(companionBaseWidth) * scale)),
		int(math.Round(float64(companionBaseHeight) * scale))
}

func companionScreen(app *application.App, screenID string) *application.Screen {
	if app == nil || app.Screen == nil {
		return nil
	}
	if screenID != "" {
		if screen := app.Screen.GetByID(screenID); screen != nil {
			return screen
		}
	}
	return app.Screen.GetPrimary()
}

// companionWindowPosition 统一把窗口限制在目标屏幕工作区内；位置按 DIP 相对工作区左上角保存。
func companionWindowPosition(screen *application.Screen, width, height int, position services.CompanionPositionDTO) (*application.Screen, int, int) {
	if screen == nil || screen.WorkArea.Width <= 0 || screen.WorkArea.Height <= 0 {
		return screen, companionEdgeMargin, companionEdgeMargin
	}
	maxX := max(0, screen.WorkArea.Width-width)
	maxY := max(0, screen.WorkArea.Height-height)
	if position.ScreenID == "" || (screen.ID != "" && screen.ID != position.ScreenID) {
		return screen,
			clampCompanionCoordinate(maxX-companionEdgeMargin, 0, maxX),
			clampCompanionCoordinate(maxY-companionEdgeMargin, 0, maxY)
	}
	return screen, clampCompanionCoordinate(position.X, 0, maxX), clampCompanionCoordinate(position.Y, 0, maxY)
}

func clampCompanionCoordinate(value, minimum, maximum int) int {
	if maximum < minimum {
		return minimum
	}
	return min(max(value, minimum), maximum)
}
