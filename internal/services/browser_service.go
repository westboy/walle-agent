package services

import (
	"context"
	"errors"
	"time"

	"go.uber.org/zap"

	"walle-agent/internal/browser"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
)

var (
	errBrowserControllerUnavailable = errors.New("受管浏览器控制器尚未就绪")
	errBrowserOperationFailed       = errors.New("浏览器操作失败，请稍后重试")
)

// BrowserStatusDTO 是前端可安全展示的浏览器状态，不包含宿主路径、PID 或调试端点。
type BrowserStatusDTO struct {
	State     string    `json:"state"`
	Available bool      `json:"available"`
	Browser   string    `json:"browser,omitempty"`
	Connected bool      `json:"connected"`
	Product   string    `json:"product,omitempty"`
	Message   string    `json:"message"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// BrowserTabDTO 是侧边栏标签页摘要，不包含 CDP Target 会话或调试端点。
type BrowserTabDTO struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Loading   bool      `json:"loading"`
	CanGoBack bool      `json:"canGoBack"`
	ErrorCode string    `json:"errorCode,omitempty"`
	Message   string    `json:"message,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// BrowserSnapshotDTO 汇总浏览器状态与标签页，用于侧边栏恢复和变更事件回查。
type BrowserSnapshotDTO struct {
	Status      BrowserStatusDTO `json:"status"`
	Tabs        []BrowserTabDTO  `json:"tabs"`
	ActiveTabID string           `json:"activeTabId,omitempty"`
	Revision    uint64           `json:"revision"`
}

// BrowserPageDTO 只返回当前桌面界面所需的正文、来源与可视区域快照，不持久化。
type BrowserPageDTO struct {
	TabID             string    `json:"tabId"`
	URL               string    `json:"url"`
	Title             string    `json:"title"`
	Text              string    `json:"text"`
	Truncated         bool      `json:"truncated"`
	ScreenshotDataURL string    `json:"screenshotDataUrl,omitempty"`
	PreviewAvailable  bool      `json:"previewAvailable"`
	CapturedAt        time.Time `json:"capturedAt"`
}

// BrowserService 为桌面界面提供受管浏览器生命周期、标签页与只读页面入口；不注册为 Agent 工具。
type BrowserService struct {
	controller browser.Controller
	lifecycle  *lifecycle.Manager
	logger     *zap.Logger
}

// NewBrowserService 注入浏览器控制器与应用生命周期，窗口和进程实现仍由应用层持有。
func NewBrowserService(controller browser.Controller, logger *zap.Logger, managers ...*lifecycle.Manager) *BrowserService {
	if logger == nil {
		logger = zap.NewNop()
	}
	service := &BrowserService{controller: controller, logger: logger}
	if len(managers) > 0 {
		service.lifecycle = managers[0]
	}
	return service
}

// GetStatus 查询浏览器可发现性与当前生命周期状态。
func (s *BrowserService) GetStatus() (BrowserStatusDTO, error) {
	_, done, controller, err := s.acquireController()
	if err != nil {
		return BrowserStatusDTO{}, err
	}
	defer done()
	return browserStatusDTO(controller.Status()), nil
}

// Start 启动隔离的受管浏览器并等待 CDP 握手完成。
func (s *BrowserService) Start() (BrowserStatusDTO, error) {
	ctx, done, controller, err := s.acquireController()
	if err != nil {
		return BrowserStatusDTO{}, err
	}
	defer done()
	status, err := controller.Start(ctx)
	if err != nil {
		s.logFailure("start", err)
	}
	return browserStatusDTO(status), publicBrowserError(err)
}

// Stop 关闭浏览器连接并等待进程树回收；重复调用安全。
func (s *BrowserService) Stop() (BrowserStatusDTO, error) {
	ctx, done, controller, err := s.acquireController()
	if err != nil {
		return BrowserStatusDTO{}, err
	}
	defer done()
	status, err := controller.Stop(ctx)
	if err != nil {
		s.logFailure("stop", err)
	}
	return browserStatusDTO(status), publicBrowserError(err)
}

// GetWorkspace 查询浏览器状态与当前标签页，用于侧边栏首次恢复。
func (s *BrowserService) GetWorkspace() (BrowserSnapshotDTO, error) {
	ctx, done, controller, err := s.acquireController()
	if err != nil {
		return BrowserSnapshotDTO{}, err
	}
	defer done()
	snapshot, err := controller.Workspace(ctx)
	if err != nil {
		s.logFailure("workspace", err)
	}
	return browserSnapshotDTO(snapshot), publicBrowserError(err)
}

// OpenTab 创建并激活一个受管标签页，浏览器未运行时会自动启动。
func (s *BrowserService) OpenTab(rawURL string) (BrowserSnapshotDTO, error) {
	ctx, done, controller, err := s.acquireController()
	if err != nil {
		return BrowserSnapshotDTO{}, err
	}
	defer done()
	snapshot, err := controller.OpenTab(ctx, rawURL)
	if err != nil {
		s.logFailure("open_tab", err)
	}
	return browserSnapshotDTO(snapshot), publicBrowserError(err)
}

// ActivateTab 切换侧边栏当前标签页。
func (s *BrowserService) ActivateTab(tabID string) (BrowserSnapshotDTO, error) {
	ctx, done, controller, err := s.acquireController()
	if err != nil {
		return BrowserSnapshotDTO{}, err
	}
	defer done()
	snapshot, err := controller.ActivateTab(ctx, tabID)
	if err != nil {
		s.logFailure("activate_tab", err)
	}
	return browserSnapshotDTO(snapshot), publicBrowserError(err)
}

// CloseTab 关闭指定标签页并返回剩余标签页状态。
func (s *BrowserService) CloseTab(tabID string) (BrowserSnapshotDTO, error) {
	ctx, done, controller, err := s.acquireController()
	if err != nil {
		return BrowserSnapshotDTO{}, err
	}
	defer done()
	snapshot, err := controller.CloseTab(ctx, tabID)
	if err != nil {
		s.logFailure("close_tab", err)
	}
	return browserSnapshotDTO(snapshot), publicBrowserError(err)
}

// Navigate 在当前标签页打开新的 HTTP 或 HTTPS 地址。
func (s *BrowserService) Navigate(tabID, rawURL string) (BrowserSnapshotDTO, error) {
	ctx, done, controller, err := s.acquireController()
	if err != nil {
		return BrowserSnapshotDTO{}, err
	}
	defer done()
	snapshot, err := controller.Navigate(ctx, tabID, rawURL)
	if err != nil {
		s.logFailure("navigate", err)
	}
	return browserSnapshotDTO(snapshot), publicBrowserError(err)
}

// Reload 重新加载当前标签页。
func (s *BrowserService) Reload(tabID string) (BrowserSnapshotDTO, error) {
	ctx, done, controller, err := s.acquireController()
	if err != nil {
		return BrowserSnapshotDTO{}, err
	}
	defer done()
	snapshot, err := controller.Reload(ctx, tabID)
	if err != nil {
		s.logFailure("reload", err)
	}
	return browserSnapshotDTO(snapshot), publicBrowserError(err)
}

// GoBack 返回当前标签页历史中的上一条记录。
func (s *BrowserService) GoBack(tabID string) (BrowserSnapshotDTO, error) {
	ctx, done, controller, err := s.acquireController()
	if err != nil {
		return BrowserSnapshotDTO{}, err
	}
	defer done()
	snapshot, err := controller.GoBack(ctx, tabID)
	if err != nil {
		s.logFailure("back", err)
	}
	return browserSnapshotDTO(snapshot), publicBrowserError(err)
}

// ReadPage 读取当前标签页正文与快照，用于侧边栏只读阅读和来源引用。
func (s *BrowserService) ReadPage(tabID string) (BrowserPageDTO, error) {
	ctx, done, controller, err := s.acquireController()
	if err != nil {
		return BrowserPageDTO{}, err
	}
	defer done()
	page, err := controller.ReadPage(ctx, tabID)
	if err != nil {
		s.logFailure("read_page", err)
	}
	return browserPageDTO(page), publicBrowserError(err)
}

func (s *BrowserService) acquireController() (context.Context, func(), browser.Controller, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, nil, nil, err
	}
	if s.controller == nil {
		op.Done()
		return nil, nil, nil, errBrowserControllerUnavailable
	}
	return op.Context, op.Done, s.controller, nil
}

func browserStatusDTO(status browser.Status) BrowserStatusDTO {
	return BrowserStatusDTO{
		State:     string(status.State),
		Available: status.Available,
		Browser:   status.Browser,
		Connected: status.Connected,
		Product:   status.Product,
		Message:   status.Message,
		UpdatedAt: status.UpdatedAt,
	}
}

func browserSnapshotDTO(snapshot browser.Snapshot) BrowserSnapshotDTO {
	tabs := make([]BrowserTabDTO, 0, len(snapshot.Tabs))
	for _, tab := range snapshot.Tabs {
		tabs = append(tabs, BrowserTabDTO{
			ID:        tab.ID,
			Title:     tab.Title,
			URL:       tab.URL,
			Loading:   tab.Loading,
			CanGoBack: tab.CanGoBack,
			ErrorCode: tab.ErrorCode,
			Message:   tab.Message,
			UpdatedAt: tab.UpdatedAt,
		})
	}
	return BrowserSnapshotDTO{
		Status:      browserStatusDTO(snapshot.Status),
		Tabs:        tabs,
		ActiveTabID: snapshot.ActiveTabID,
		Revision:    snapshot.Revision,
	}
}

func browserPageDTO(page browser.Page) BrowserPageDTO {
	return BrowserPageDTO{
		TabID:             page.TabID,
		URL:               page.URL,
		Title:             page.Title,
		Text:              page.Text,
		Truncated:         page.Truncated,
		ScreenshotDataURL: page.ScreenshotDataURL,
		PreviewAvailable:  page.PreviewAvailable,
		CapturedAt:        page.CapturedAt,
	}
}

func publicBrowserError(err error) error {
	if err == nil || errors.Is(err, lifecycle.ErrStopping) {
		return err
	}
	var classified *browser.Error
	if errors.As(err, &classified) {
		return err
	}
	return errBrowserOperationFailed
}

func (s *BrowserService) logFailure(action string, err error) {
	if s.logger == nil || err == nil {
		return
	}
	s.logger.Warn("browser."+action+"_failed",
		zap.String("error", storage.DiagnosticErrorText(err)),
		zap.Strings("error_chain", storage.DiagnosticErrorChain(err, 6)),
	)
}
