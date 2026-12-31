package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.uber.org/zap"

	"walle-agent/internal/browser"
	"walle-agent/internal/lifecycle"
)

type fakeBrowserController struct {
	status         browser.Status
	startStatus    browser.Status
	stopStatus     browser.Status
	workspace      browser.Snapshot
	startErr       error
	stopErr        error
	workspaceErr   error
	openErr        error
	startCalls     int
	stopCalls      int
	workspaceCalls int
	openCalls      int
	lastURL        string
	lastTabID      string
	lastZoom       float64
	zoomCalls      int
	zoomErr        error
}

func (f *fakeBrowserController) Status() browser.Status { return f.status }

func (f *fakeBrowserController) Start(context.Context) (browser.Status, error) {
	f.startCalls++
	return f.startStatus, f.startErr
}

func (f *fakeBrowserController) Stop(context.Context) (browser.Status, error) {
	f.stopCalls++
	return f.stopStatus, f.stopErr
}

func (f *fakeBrowserController) Workspace(context.Context) (browser.Snapshot, error) {
	f.workspaceCalls++
	return f.workspace, f.workspaceErr
}

func (f *fakeBrowserController) OpenTab(_ context.Context, rawURL string) (browser.Snapshot, error) {
	f.openCalls++
	f.lastURL = rawURL
	return f.workspace, f.openErr
}

func (f *fakeBrowserController) ActivateTab(context.Context, string) (browser.Snapshot, error) {
	return f.workspace, nil
}

func (f *fakeBrowserController) CloseTab(context.Context, string) (browser.Snapshot, error) {
	return f.workspace, nil
}

func (f *fakeBrowserController) Navigate(_ context.Context, tabID, rawURL string) (browser.Snapshot, error) {
	f.lastTabID = tabID
	f.lastURL = rawURL
	return f.workspace, f.openErr
}

func (f *fakeBrowserController) Reload(context.Context, string) (browser.Snapshot, error) {
	return f.workspace, nil
}

func (f *fakeBrowserController) GoBack(context.Context, string) (browser.Snapshot, error) {
	return f.workspace, nil
}

func (f *fakeBrowserController) SetZoomFactor(_ context.Context, tabID string, zoomFactor float64) (browser.Snapshot, error) {
	f.zoomCalls++
	f.lastTabID = tabID
	f.lastZoom = zoomFactor
	return f.workspace, f.zoomErr
}

func TestBrowserServiceProjectsStatusAndLifecycle(t *testing.T) {
	now := time.Now().UTC()
	controller := &fakeBrowserController{
		status:      browser.Status{State: browser.StateStopped, Available: true, Browser: "Microsoft Edge", Message: "浏览器未启动", UpdatedAt: now},
		startStatus: browser.Status{State: browser.StateRunning, Available: true, Browser: "Microsoft Edge", Connected: true, Product: "Edge/Test", Message: "受管浏览器已就绪", UpdatedAt: now},
		stopStatus:  browser.Status{State: browser.StateStopped, Available: true, Browser: "Microsoft Edge", Message: "浏览器已停止", UpdatedAt: now},
	}
	service := NewBrowserService(controller, zap.NewNop(), lifecycle.New())
	status, err := service.GetStatus()
	if err != nil {
		t.Fatal(err)
	}
	if status.State != "stopped" || !status.Available || status.Browser != "Microsoft Edge" {
		t.Fatalf("status = %+v", status)
	}
	started, err := service.Start()
	if err != nil || !started.Connected || started.State != "running" {
		t.Fatalf("start = %+v, %v", started, err)
	}
	stopped, err := service.Stop()
	if err != nil || stopped.State != "stopped" || stopped.Connected {
		t.Fatalf("stop = %+v, %v", stopped, err)
	}
	if controller.startCalls != 1 || controller.stopCalls != 1 {
		t.Fatalf("controller calls = start %d, stop %d", controller.startCalls, controller.stopCalls)
	}
}

func TestBrowserServiceRequiresController(t *testing.T) {
	service := NewBrowserService(nil, zap.NewNop())
	if _, err := service.GetStatus(); !errors.Is(err, errBrowserControllerUnavailable) {
		t.Fatalf("GetStatus error = %v", err)
	}
	if _, err := service.Start(); !errors.Is(err, errBrowserControllerUnavailable) {
		t.Fatalf("Start error = %v", err)
	}
	if _, err := service.Stop(); !errors.Is(err, errBrowserControllerUnavailable) {
		t.Fatalf("Stop error = %v", err)
	}
}

func TestBrowserServiceProjectsWorkspace(t *testing.T) {
	now := time.Now().UTC()
	controller := &fakeBrowserController{
		workspace: browser.Snapshot{
			Status:      browser.Status{State: browser.StateRunning, Connected: true, Message: "受管浏览器已就绪", UpdatedAt: now},
			ActiveTabID: "tab-1",
			Revision:    7,
			Tabs: []browser.Tab{{
				ID: "tab-1", Title: "示例", URL: "https://example.com", CanGoBack: true, ZoomFactor: 1.25, UpdatedAt: now,
			}},
		},
	}
	service := NewBrowserService(controller, zap.NewNop(), lifecycle.New())
	workspace, err := service.GetWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	if workspace.Revision != 7 || workspace.ActiveTabID != "tab-1" || len(workspace.Tabs) != 1 || workspace.Tabs[0].URL != "https://example.com" || workspace.Tabs[0].ZoomFactor != 1.25 {
		t.Fatalf("workspace = %+v", workspace)
	}
	opened, err := service.OpenTab("example.com")
	if err != nil || opened.Revision != 7 || controller.lastURL != "example.com" {
		t.Fatalf("open = %+v, %v", opened, err)
	}
}

func TestBrowserServiceSetsTabZoomFactor(t *testing.T) {
	controller := &fakeBrowserController{workspace: browser.Snapshot{ActiveTabID: "tab-1", Revision: 8, Tabs: []browser.Tab{{ID: "tab-1", ZoomFactor: 1.4}}}}
	service := NewBrowserService(controller, zap.NewNop(), lifecycle.New())
	snapshot, err := service.SetZoomFactor("tab-1", 1.4)
	if err != nil || snapshot.Revision != 8 || len(snapshot.Tabs) != 1 || snapshot.Tabs[0].ZoomFactor != 1.4 || controller.zoomCalls != 1 || controller.lastTabID != "tab-1" || controller.lastZoom != 1.4 {
		t.Fatalf("SetZoomFactor = %+v, %v, calls = %d, tab = %q, zoom = %v", snapshot, err, controller.zoomCalls, controller.lastTabID, controller.lastZoom)
	}
}

func TestBrowserServiceHidesZoomDiagnosticError(t *testing.T) {
	controller := &fakeBrowserController{zoomErr: errors.New("secret native zoom diagnostic")}
	service := NewBrowserService(controller, zap.NewNop(), lifecycle.New())
	if _, err := service.SetZoomFactor("tab-1", 1.2); !errors.Is(err, errBrowserOperationFailed) || err.Error() != "浏览器操作失败，请稍后重试" {
		t.Fatalf("SetZoomFactor error = %v", err)
	}
}

func TestBrowserServiceRequiresControllerForWorkspaceOperations(t *testing.T) {
	service := NewBrowserService(nil, zap.NewNop())
	if _, err := service.GetWorkspace(); !errors.Is(err, errBrowserControllerUnavailable) {
		t.Fatalf("GetWorkspace error = %v", err)
	}
	if _, err := service.OpenTab("example.com"); !errors.Is(err, errBrowserControllerUnavailable) {
		t.Fatalf("OpenTab error = %v", err)
	}
}

type fakeBrowserSurface struct {
	state      BrowserSurfaceDTO
	attachRect BrowserSurfaceRectDTO
	visible    bool
	detachCall int
	attachCall int
	attachErr  error
}

func (f *fakeBrowserSurface) AttachSurface(_ context.Context, rect BrowserSurfaceRectDTO) (BrowserSurfaceDTO, error) {
	f.attachCall++
	f.attachRect = rect
	f.visible = true
	f.state.Attached = true
	f.state.Visible = true
	return f.state, f.attachErr
}

func (f *fakeBrowserSurface) SetSurfaceVisible(_ context.Context, visible bool) (BrowserSurfaceDTO, error) {
	f.visible = visible
	f.state.Visible = visible
	return f.state, nil
}

func (f *fakeBrowserSurface) DetachSurface(context.Context) (BrowserSurfaceDTO, error) {
	f.detachCall++
	f.state.Attached = false
	f.state.Visible = false
	return f.state, nil
}

func TestBrowserServiceAttachesAndControlsSurface(t *testing.T) {
	surface := &fakeBrowserSurface{state: BrowserSurfaceDTO{State: "detached", Supported: true}}
	service := NewBrowserServiceWithSurface(&fakeBrowserController{}, surface, zap.NewNop(), lifecycle.New())
	rect := BrowserSurfaceRectDTO{X: 10, Y: 20, Width: 600, Height: 400, ViewportWidth: 1000, ViewportHeight: 700}
	state, err := service.AttachSurface(rect)
	if err != nil || !state.Attached || !state.Visible || surface.attachRect != rect {
		t.Fatalf("attach = %+v, %v, rect = %+v", state, err, surface.attachRect)
	}
	state, err = service.SetSurfaceVisible(false)
	if err != nil || state.Visible || surface.visible {
		t.Fatalf("hide = %+v, %v", state, err)
	}
}

func TestBrowserServiceRejectsInvalidSurfaceRect(t *testing.T) {
	surface := &fakeBrowserSurface{}
	service := NewBrowserServiceWithSurface(&fakeBrowserController{}, surface, zap.NewNop(), lifecycle.New())
	_, err := service.AttachSurface(BrowserSurfaceRectDTO{Width: 0, Height: 100, ViewportWidth: 100, ViewportHeight: 100})
	if !errors.Is(err, errBrowserSurfaceInvalidRect) || surface.attachCall != 0 {
		t.Fatalf("error = %v, attach calls = %d", err, surface.attachCall)
	}
}

func TestBrowserServiceSurfaceUnsupportedWithoutController(t *testing.T) {
	service := NewBrowserServiceWithSurface(&fakeBrowserController{}, nil, zap.NewNop(), lifecycle.New())
	state, err := service.AttachSurface(BrowserSurfaceRectDTO{Width: 100, Height: 100, ViewportWidth: 100, ViewportHeight: 100})
	if err != nil || state.Supported || state.State != "unsupported" {
		t.Fatalf("surface = %+v, %v", state, err)
	}
}

func TestBrowserServiceStopDetachesSurfaceBeforeStoppingBrowser(t *testing.T) {
	surface := &fakeBrowserSurface{state: BrowserSurfaceDTO{State: "attached", Supported: true, Attached: true, Visible: true}}
	controller := &fakeBrowserController{stopStatus: browser.Status{State: browser.StateStopped}}
	service := NewBrowserServiceWithSurface(controller, surface, zap.NewNop(), lifecycle.New())
	if _, err := service.Stop(); err != nil {
		t.Fatal(err)
	}
	if surface.detachCall != 1 || controller.stopCalls != 1 {
		t.Fatalf("detach calls = %d, stop calls = %d", surface.detachCall, controller.stopCalls)
	}
}
func TestBrowserServiceHidesUnknownControllerError(t *testing.T) {
	controller := &fakeBrowserController{openErr: errors.New("secret browser diagnostic")}
	service := NewBrowserService(controller, zap.NewNop())
	_, err := service.OpenTab("example.com")
	if !errors.Is(err, errBrowserOperationFailed) {
		t.Fatalf("error = %v", err)
	}
	if err.Error() != "浏览器操作失败，请稍后重试" {
		t.Fatalf("public error leaked diagnostic: %v", err)
	}
}

func TestBrowserServiceHidesUnknownSurfaceError(t *testing.T) {
	surface := &fakeBrowserSurface{attachErr: errors.New("secret native diagnostic")}
	service := NewBrowserServiceWithSurface(&fakeBrowserController{}, surface, zap.NewNop(), lifecycle.New())
	_, err := service.AttachSurface(BrowserSurfaceRectDTO{Width: 100, Height: 100, ViewportWidth: 100, ViewportHeight: 100})
	if !errors.Is(err, errBrowserSurfaceFailed) || err.Error() != "无法在侧边栏显示网页，请在系统浏览器打开或重试" {
		t.Fatalf("surface error = %v", err)
	}
}
