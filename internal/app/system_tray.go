package app

import (
	"runtime"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	wailsEvents "github.com/wailsapp/wails/v3/pkg/events"
)

const systemTrayTooltip = "walle"

// trayWindow 只声明窗口生命周期需要的能力，便于在不启动原生桌面的测试中验证关闭与恢复契约。
type trayWindow interface {
	Hide() application.Window
	Show() application.Window
	Focus()
	IsMinimised() bool
	UnMinimise()
	RegisterHook(wailsEvents.WindowEventType, func(*application.WindowEvent)) func()
}

// windowTrayController 把“关闭窗口”和“退出应用”分成两个独立动作：
// 普通关闭只隐藏窗口，显式退出才允许原生窗口销毁并进入统一停机流程。
type windowTrayController struct {
	window          trayWindow
	onQuit          func()
	cancelCloseHook func()
	quitting        atomic.Bool
}

func newWindowTrayController(window trayWindow, onQuit func()) *windowTrayController {
	controller := &windowTrayController{window: window, onQuit: onQuit}
	controller.cancelCloseHook = window.RegisterHook(wailsEvents.Common.WindowClosing, controller.handleWindowClosing)
	return controller
}

func (c *windowTrayController) handleWindowClosing(event *application.WindowEvent) {
	if c.quitting.Load() {
		return
	}
	event.Cancel()
	c.window.Hide()
}

func (c *windowTrayController) showWindow() {
	if c.quitting.Load() {
		return
	}
	if c.window.IsMinimised() {
		c.window.UnMinimise()
	}
	c.window.Show()
	c.window.Focus()
}

func (c *windowTrayController) requestQuit() {
	if !c.quitting.CompareAndSwap(false, true) {
		return
	}
	if c.cancelCloseHook != nil {
		c.cancelCloseHook()
	}
	if c.onQuit != nil {
		c.onQuit()
	}
}

// prepareShutdown 覆盖 Cmd+Q、系统关停和上下文取消等非托盘退出入口，
// 避免 Wails 清理窗口时再次被“关闭到托盘”钩子拦截。
func (c *windowTrayController) prepareShutdown() {
	if !c.quitting.CompareAndSwap(false, true) {
		return
	}
	if c.cancelCloseHook != nil {
		c.cancelCloseHook()
	}
}

// attachSystemTray 在应用层集中创建托盘、菜单和窗口钩子；Wails 负责在应用退出时销毁原生托盘。
func attachSystemTray(app *application.App, window *application.WebviewWindow, toggleCompanion func()) *windowTrayController {
	controller := newWindowTrayController(window, app.Quit)
	tray := app.SystemTray.New()

	menu := app.NewMenu()
	menu.Add("打开 walle").OnClick(func(*application.Context) {
		controller.showWindow()
	})
	if toggleCompanion != nil {
		menu.Add("显示/隐藏小瓦").OnClick(func(*application.Context) {
			toggleCompanion()
		})
	}
	menu.AddSeparator()
	menu.Add("退出 walle").OnClick(func(*application.Context) {
		controller.requestQuit()
	})

	tray.SetMenu(menu)
	tray.SetTooltip(systemTrayTooltip)
	configureSystemTrayIcon(tray)
	tray.OnClick(controller.showWindow)
	tray.OnRightClick(func() {
		tray.OpenMenu()
	})
	app.OnShutdown(controller.prepareShutdown)
	return controller
}

// configureSystemTrayIcon 在 macOS 使用模板图标跟随菜单栏明暗外观，其他平台保留品牌色图标。
func configureSystemTrayIcon(tray *application.SystemTray) {
	if runtime.GOOS == "darwin" {
		tray.SetTemplateIcon(appIcon)
		return
	}
	tray.SetIcon(systemTrayIcon())
}
