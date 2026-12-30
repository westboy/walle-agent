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
	page           browser.Page
	startErr       error
	stopErr        error
	workspaceErr   error
	openErr        error
	readErr        error
	startCalls     int
	stopCalls      int
	workspaceCalls int
	openCalls      int
	readCalls      int
	lastURL        string
	lastTabID      string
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

func (f *fakeBrowserController) ReadPage(_ context.Context, tabID string) (browser.Page, error) {
	f.readCalls++
	f.lastTabID = tabID
	return f.page, f.readErr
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

func TestBrowserServiceProjectsWorkspaceAndPage(t *testing.T) {
	now := time.Now().UTC()
	controller := &fakeBrowserController{
		workspace: browser.Snapshot{
			Status:      browser.Status{State: browser.StateRunning, Connected: true, Message: "受管浏览器已就绪", UpdatedAt: now},
			ActiveTabID: "tab-1",
			Revision:    7,
			Tabs: []browser.Tab{{
				ID: "tab-1", Title: "示例", URL: "https://example.com", CanGoBack: true, UpdatedAt: now,
			}},
		},
		page: browser.Page{
			TabID: "tab-1", Title: "示例", URL: "https://example.com", Text: "正文",
			ScreenshotDataURL: "data:image/jpeg;base64,c2NyZWVuc2hvdA==", PreviewAvailable: true, CapturedAt: now,
		},
	}
	service := NewBrowserService(controller, zap.NewNop(), lifecycle.New())
	workspace, err := service.GetWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	if workspace.Revision != 7 || workspace.ActiveTabID != "tab-1" || len(workspace.Tabs) != 1 || workspace.Tabs[0].URL != "https://example.com" {
		t.Fatalf("workspace = %+v", workspace)
	}
	opened, err := service.OpenTab("example.com")
	if err != nil || opened.Revision != 7 || controller.lastURL != "example.com" {
		t.Fatalf("open = %+v, %v", opened, err)
	}
	page, err := service.ReadPage("tab-1")
	if err != nil || page.TabID != "tab-1" || page.Text != "正文" || !page.PreviewAvailable {
		t.Fatalf("page = %+v, %v", page, err)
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
	if _, err := service.ReadPage("tab-1"); !errors.Is(err, errBrowserControllerUnavailable) {
		t.Fatalf("ReadPage error = %v", err)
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
