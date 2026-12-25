package app

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
	wailsEvents "github.com/wailsapp/wails/v3/pkg/events"
)

type fakeTrayWindow struct {
	visible          bool
	minimised        bool
	hiddenCount      int
	shownCount       int
	focusedCount     int
	unminimisedCount int
	hookCancelled    bool
	hookEvent        wailsEvents.WindowEventType
	closeHook        func(*application.WindowEvent)
}

func (w *fakeTrayWindow) Hide() application.Window {
	w.visible = false
	w.hiddenCount++
	return nil
}

func (w *fakeTrayWindow) Show() application.Window {
	w.visible = true
	w.shownCount++
	return nil
}

func (w *fakeTrayWindow) Focus() {
	w.focusedCount++
}

func (w *fakeTrayWindow) IsMinimised() bool {
	return w.minimised
}

func (w *fakeTrayWindow) UnMinimise() {
	w.minimised = false
	w.unminimisedCount++
}

func (w *fakeTrayWindow) RegisterHook(eventType wailsEvents.WindowEventType, callback func(*application.WindowEvent)) func() {
	w.hookEvent = eventType
	w.closeHook = callback
	return func() {
		w.hookCancelled = true
		w.closeHook = nil
	}
}

func TestWindowTrayControllerCloseHidesWithoutQuitting(t *testing.T) {
	window := &fakeTrayWindow{visible: true}
	quitCalls := 0
	controller := newWindowTrayController(window, func() { quitCalls++ })

	if window.hookEvent != wailsEvents.Common.WindowClosing {
		t.Fatalf("hook event = %v, want WindowClosing", window.hookEvent)
	}
	event := application.NewWindowEvent()
	window.closeHook(event)

	if !event.IsCancelled() {
		t.Fatal("close-to-tray did not cancel native window destruction")
	}
	if window.visible || window.hiddenCount != 1 {
		t.Fatalf("window visible = %v, hide calls = %d, want hidden once", window.visible, window.hiddenCount)
	}
	if quitCalls != 0 || controller.quitting.Load() {
		t.Fatalf("close requested quit %d times, quitting = %v", quitCalls, controller.quitting.Load())
	}
}

func TestWindowTrayControllerTrayClickRestoresMinimisedWindow(t *testing.T) {
	window := &fakeTrayWindow{visible: false, minimised: true}
	controller := newWindowTrayController(window, nil)

	controller.showWindow()

	if !window.visible || window.shownCount != 1 || window.focusedCount != 1 {
		t.Fatalf("restored window visible = %v, show calls = %d, focus calls = %d", window.visible, window.shownCount, window.focusedCount)
	}
	if window.minimised || window.unminimisedCount != 1 {
		t.Fatalf("restored window minimised = %v, unminimise calls = %d", window.minimised, window.unminimisedCount)
	}
}

func TestWindowTrayControllerQuitBypassesInFlightCloseHook(t *testing.T) {
	window := &fakeTrayWindow{visible: true}
	quitCalls := 0
	controller := newWindowTrayController(window, func() { quitCalls++ })
	closeHook := window.closeHook

	controller.requestQuit()
	controller.requestQuit()

	if quitCalls != 1 {
		t.Fatalf("quit calls = %d, want 1", quitCalls)
	}
	if !window.hookCancelled || !controller.quitting.Load() {
		t.Fatalf("hook cancelled = %v, quitting = %v", window.hookCancelled, controller.quitting.Load())
	}
	event := application.NewWindowEvent()
	closeHook(event)
	if event.IsCancelled() || window.hiddenCount != 0 {
		t.Fatalf("in-flight close hook cancelled = %v, hide calls = %d during quit", event.IsCancelled(), window.hiddenCount)
	}
}

func TestWindowTrayControllerShutdownBypassesCloseHook(t *testing.T) {
	window := &fakeTrayWindow{visible: true}
	controller := newWindowTrayController(window, nil)
	closeHook := window.closeHook

	controller.prepareShutdown()
	controller.prepareShutdown()
	controller.showWindow()

	event := application.NewWindowEvent()
	closeHook(event)
	if event.IsCancelled() || window.hiddenCount != 0 {
		t.Fatalf("shutdown close hook cancelled = %v, hide calls = %d", event.IsCancelled(), window.hiddenCount)
	}
	if window.shownCount != 0 || window.focusedCount != 0 {
		t.Fatalf("window restored during shutdown: show calls = %d, focus calls = %d", window.shownCount, window.focusedCount)
	}
}

func TestDesktopApplicationOptionsKeepAppAliveForTray(t *testing.T) {
	options := (&App{}).desktopApplicationOptions()

	if options.Mac.ActivationPolicy != application.ActivationPolicyRegular {
		t.Fatalf("macOS activation policy = %v, want regular to retain Dock", options.Mac.ActivationPolicy)
	}
	if options.Mac.ApplicationShouldTerminateAfterLastWindowClosed {
		t.Fatal("macOS must not terminate when the main window is hidden")
	}
	if !options.Windows.DisableQuitOnLastWindowClosed {
		t.Fatal("Windows must not terminate when the main window is hidden")
	}
	if !options.Linux.DisableQuitOnLastWindowClosed {
		t.Fatal("Linux must not terminate when the main window is hidden")
	}
}
