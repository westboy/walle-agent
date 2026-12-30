package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"go.uber.org/zap"
)

const maxManagedTabs = 12

type cdpTargetInfo struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	URL      string `json:"url"`
}

type cdpTargetList struct {
	TargetInfos []cdpTargetInfo `json:"targetInfos"`
}

type cdpCreateTargetResult struct {
	TargetID string `json:"targetId"`
}

type cdpAttachTargetResult struct {
	SessionID string `json:"sessionId"`
}

type cdpNavigateResult struct {
	ErrorText string `json:"errorText"`
}

type cdpNavigationHistory struct {
	CurrentIndex int `json:"currentIndex"`
	Entries      []struct {
		ID    int64  `json:"id"`
		URL   string `json:"url"`
		Title string `json:"title"`
	} `json:"entries"`
}

// Workspace 返回当前生命周期与标签页摘要，并在运行时与 CDP Target 列表对齐。
func (m *Manager) Workspace(ctx context.Context) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, cancelledBrowserError(ctx)
	}
	m.tabMu.Lock()
	defer m.tabMu.Unlock()

	session, err := m.runningSession()
	if err != nil {
		return m.snapshot(), nil
	}
	if err := m.syncTabs(ctx, session); err != nil {
		return Snapshot{}, err
	}
	return m.snapshot(), nil
}

// OpenTab 创建并激活一个受管标签页；浏览器未运行时会先完成 B0 启动链路。
func (m *Manager) OpenTab(ctx context.Context, rawURL string) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	pageURL, err := normalizePageURL(rawURL)
	if err != nil {
		return m.snapshot(), err
	}
	m.tabMu.Lock()
	defer m.tabMu.Unlock()
	if err := ctx.Err(); err != nil {
		return m.snapshot(), cancelledBrowserError(ctx)
	}
	if _, err := m.Start(ctx); err != nil {
		return m.snapshot(), err
	}
	session, err := m.runningSession()
	if err != nil {
		return m.snapshot(), err
	}

	m.mu.Lock()
	if len(m.tabs) >= maxManagedTabs {
		m.mu.Unlock()
		return m.snapshot(), newBrowserError(ErrTabLimit, "browser_tab_limit", "受管浏览器标签页过多，请先关闭部分标签页", nil)
	}
	m.mu.Unlock()

	conn := session.connection()
	if conn == nil {
		return m.snapshot(), notRunningBrowserError()
	}
	var created cdpCreateTargetResult
	if err := conn.Call(ctx, "Target.createTarget", map[string]any{
		"url":        pageURL,
		"newWindow":  false,
		"background": false,
		"forTab":     false,
	}, &created); err != nil {
		return m.snapshot(), newBrowserError(ErrTabOperationFailed, "browser_tab_create_failed", "无法创建浏览器标签页", err)
	}
	if strings.TrimSpace(created.TargetID) == "" {
		return m.snapshot(), newBrowserError(ErrTabOperationFailed, "browser_tab_create_failed", "浏览器未返回有效的标签页标识", nil)
	}
	sessionID, err := attachTab(ctx, conn, created.TargetID)
	if err != nil {
		m.cleanupCreatedTarget(conn, created.TargetID)
		return m.snapshot(), err
	}
	if err := conn.Call(ctx, "Target.activateTarget", map[string]any{"targetId": created.TargetID}, nil); err != nil {
		m.cleanupCreatedTarget(conn, created.TargetID)
		return m.snapshot(), newBrowserError(ErrTabOperationFailed, "browser_tab_activate_failed", "无法激活浏览器标签页", err)
	}

	tab := &managedTab{
		targetID:  created.TargetID,
		sessionID: sessionID,
		tab: Tab{
			ID:        created.TargetID,
			Title:     tabTitle(pageURL, ""),
			URL:       pageURL,
			UpdatedAt: m.now().UTC(),
		},
	}
	m.mu.Lock()
	if m.session != session || m.state != StateRunning {
		m.mu.Unlock()
		m.cleanupCreatedTarget(conn, created.TargetID)
		return m.snapshot(), notRunningBrowserError()
	}
	m.tabs[tab.targetID] = tab
	m.tabOrder = append(m.tabOrder, tab.targetID)
	m.activeTabID = tab.targetID
	m.mu.Unlock()
	m.publishChange()

	if pageURL != "about:blank" {
		if err := waitForPageReady(ctx, conn, sessionID); err != nil {
			m.markTabFailure(created.TargetID, err)
			return m.snapshot(), err
		}
	}
	if err := m.refreshTabMetadata(ctx, session, tab); err != nil {
		m.markTabFailure(created.TargetID, err)
		return m.snapshot(), err
	}
	m.publishChange()
	return m.snapshot(), nil
}

// ActivateTab 将指定受管标签页设为当前标签，并切换到浏览器前台。
func (m *Manager) ActivateTab(ctx context.Context, tabID string) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.tabMu.Lock()
	defer m.tabMu.Unlock()
	if err := ctx.Err(); err != nil {
		return m.snapshot(), cancelledBrowserError(ctx)
	}
	session, tab, err := m.tabForOperation(tabID)
	if err != nil {
		return m.snapshot(), err
	}
	conn := session.connection()
	if conn == nil {
		return m.snapshot(), notRunningBrowserError()
	}
	if err := conn.Call(ctx, "Target.activateTarget", map[string]any{"targetId": tab.targetID}, nil); err != nil {
		return m.snapshot(), newBrowserError(ErrTabOperationFailed, "browser_tab_activate_failed", "无法切换浏览器标签页", err)
	}
	m.mu.Lock()
	if m.session == session && m.tabs[tabID] == tab {
		m.activeTabID = tabID
		m.touchTabLocked(tab)
	}
	m.mu.Unlock()
	m.publishChange()
	return m.snapshot(), nil
}

// CloseTab 关闭指定标签页；关闭当前标签后自动选择相邻标签。
func (m *Manager) CloseTab(ctx context.Context, tabID string) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.tabMu.Lock()
	defer m.tabMu.Unlock()
	if err := ctx.Err(); err != nil {
		return m.snapshot(), cancelledBrowserError(ctx)
	}
	session, tab, err := m.tabForOperation(tabID)
	if err != nil {
		return m.snapshot(), err
	}
	conn := session.connection()
	if conn == nil {
		return m.snapshot(), notRunningBrowserError()
	}
	var closed struct {
		Success bool `json:"success"`
	}
	if err := conn.Call(ctx, "Target.closeTarget", map[string]any{"targetId": tab.targetID}, &closed); err != nil {
		return m.snapshot(), newBrowserError(ErrTabOperationFailed, "browser_tab_close_failed", "无法关闭浏览器标签页", err)
	}
	if !closed.Success {
		return m.snapshot(), newBrowserError(ErrTabOperationFailed, "browser_tab_close_failed", "浏览器标签页已经关闭", nil)
	}
	m.removeTabLocked(tabID)
	m.publishChange()
	return m.snapshot(), nil
}

// Navigate 在当前标签页打开新的 HTTP 或 HTTPS 地址。
func (m *Manager) Navigate(ctx context.Context, tabID, rawURL string) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	pageURL, err := normalizePageURL(rawURL)
	if err != nil {
		return m.snapshot(), err
	}
	m.tabMu.Lock()
	defer m.tabMu.Unlock()
	if err := ctx.Err(); err != nil {
		return m.snapshot(), cancelledBrowserError(ctx)
	}
	session, tab, err := m.tabForOperation(tabID)
	if err != nil {
		return m.snapshot(), err
	}
	sessionID, conn, err := m.ensureTabSession(ctx, session, tab)
	if err != nil {
		return m.snapshot(), err
	}
	m.setTabLoading(tabID, true)
	var navigated cdpNavigateResult
	if err := conn.CallSession(ctx, sessionID, "Page.navigate", map[string]any{"url": pageURL}, &navigated); err != nil {
		navigationErr := newBrowserError(ErrNavigationFailed, "browser_navigate_failed", "无法打开该网页", err)
		m.markTabFailure(tabID, navigationErr)
		return m.snapshot(), navigationErr
	}
	if strings.TrimSpace(navigated.ErrorText) != "" {
		navigationErr := newBrowserError(ErrNavigationFailed, "browser_navigate_rejected", "网页无法加载，请检查地址后重试", nil)
		m.markTabFailure(tabID, navigationErr)
		return m.snapshot(), navigationErr
	}
	if err := waitForPageReady(ctx, conn, sessionID); err != nil {
		m.markTabFailure(tabID, err)
		return m.snapshot(), err
	}
	if err := m.refreshTabMetadata(ctx, session, tab); err != nil {
		m.markTabFailure(tabID, err)
		return m.snapshot(), err
	}
	m.setTabLoading(tabID, false)
	m.publishChange()
	return m.snapshot(), nil
}

// Reload 重新加载当前标签页。
func (m *Manager) Reload(ctx context.Context, tabID string) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.tabMu.Lock()
	defer m.tabMu.Unlock()
	if err := ctx.Err(); err != nil {
		return m.snapshot(), cancelledBrowserError(ctx)
	}
	session, tab, err := m.tabForOperation(tabID)
	if err != nil {
		return m.snapshot(), err
	}
	sessionID, conn, err := m.ensureTabSession(ctx, session, tab)
	if err != nil {
		return m.snapshot(), err
	}
	m.setTabLoading(tabID, true)
	if err := conn.CallSession(ctx, sessionID, "Page.reload", map[string]any{"ignoreCache": false}, nil); err != nil {
		navigationErr := newBrowserError(ErrNavigationFailed, "browser_reload_failed", "无法刷新当前网页", err)
		m.markTabFailure(tabID, navigationErr)
		return m.snapshot(), navigationErr
	}
	if err := waitForPageReady(ctx, conn, sessionID); err != nil {
		m.markTabFailure(tabID, err)
		return m.snapshot(), err
	}
	if err := m.refreshTabMetadata(ctx, session, tab); err != nil {
		m.markTabFailure(tabID, err)
		return m.snapshot(), err
	}
	m.setTabLoading(tabID, false)
	m.publishChange()
	return m.snapshot(), nil
}

// GoBack 导航到当前标签页历史中的上一条记录。
func (m *Manager) GoBack(ctx context.Context, tabID string) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.tabMu.Lock()
	defer m.tabMu.Unlock()
	if err := ctx.Err(); err != nil {
		return m.snapshot(), cancelledBrowserError(ctx)
	}
	session, tab, err := m.tabForOperation(tabID)
	if err != nil {
		return m.snapshot(), err
	}
	sessionID, conn, err := m.ensureTabSession(ctx, session, tab)
	if err != nil {
		return m.snapshot(), err
	}
	var history cdpNavigationHistory
	if err := conn.CallSession(ctx, sessionID, "Page.getNavigationHistory", map[string]any{}, &history); err != nil {
		return m.snapshot(), newBrowserError(ErrNavigationFailed, "browser_history_failed", "无法读取网页历史", err)
	}
	if history.CurrentIndex <= 0 || history.CurrentIndex >= len(history.Entries) {
		return m.snapshot(), nil
	}
	entryID := history.Entries[history.CurrentIndex-1].ID
	m.setTabLoading(tabID, true)
	if err := conn.CallSession(ctx, sessionID, "Page.navigateToHistoryEntry", map[string]any{"entryId": entryID}, nil); err != nil {
		navigationErr := newBrowserError(ErrNavigationFailed, "browser_back_failed", "无法返回上一个网页", err)
		m.markTabFailure(tabID, navigationErr)
		return m.snapshot(), navigationErr
	}
	if err := waitForPageReady(ctx, conn, sessionID); err != nil {
		m.markTabFailure(tabID, err)
		return m.snapshot(), err
	}
	if err := m.refreshTabMetadata(ctx, session, tab); err != nil {
		m.markTabFailure(tabID, err)
		return m.snapshot(), err
	}
	m.setTabLoading(tabID, false)
	m.publishChange()
	return m.snapshot(), nil
}

func (m *Manager) runningSession() (*browserSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state != StateRunning || m.session == nil {
		return nil, notRunningBrowserError()
	}
	return m.session, nil
}

func (m *Manager) tabForOperation(tabID string) (*browserSession, *managedTab, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state != StateRunning || m.session == nil {
		return nil, nil, notRunningBrowserError()
	}
	tab := m.tabs[strings.TrimSpace(tabID)]
	if tab == nil {
		return nil, nil, newBrowserError(ErrTabNotFound, "browser_tab_not_found", "浏览器标签页不存在或已关闭", nil)
	}
	return m.session, tab, nil
}

func (m *Manager) ensureTabSession(ctx context.Context, session *browserSession, tab *managedTab) (string, cdpConnection, error) {
	conn := session.connection()
	if conn == nil {
		return "", nil, notRunningBrowserError()
	}
	m.mu.Lock()
	sessionID := tab.sessionID
	m.mu.Unlock()
	if sessionID != "" {
		return sessionID, conn, nil
	}
	attachedID, err := attachTab(ctx, conn, tab.targetID)
	if err != nil {
		return "", nil, err
	}
	m.mu.Lock()
	if m.session != session || m.tabs[tab.targetID] != tab {
		m.mu.Unlock()
		return "", nil, notRunningBrowserError()
	}
	tab.sessionID = attachedID
	m.mu.Unlock()
	return attachedID, conn, nil
}

func (m *Manager) cleanupCreatedTarget(conn cdpConnection, targetID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := conn.Call(ctx, "Target.closeTarget", map[string]any{"targetId": targetID}, nil); err != nil {
		m.logger.Warn("browser.tab_cleanup_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
	}
}

func attachTab(ctx context.Context, conn cdpConnection, targetID string) (string, error) {
	var attached cdpAttachTargetResult
	if err := conn.Call(ctx, "Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true}, &attached); err != nil {
		return "", newBrowserError(ErrTabOperationFailed, "browser_tab_attach_failed", "无法连接浏览器标签页", err)
	}
	if strings.TrimSpace(attached.SessionID) == "" {
		return "", newBrowserError(ErrTabOperationFailed, "browser_tab_attach_failed", "浏览器未返回有效的标签页会话", nil)
	}
	if err := conn.CallSession(ctx, attached.SessionID, "Page.enable", map[string]any{}, nil); err != nil {
		return "", newBrowserError(ErrTabOperationFailed, "browser_page_enable_failed", "无法启用页面读取", err)
	}
	if err := conn.CallSession(ctx, attached.SessionID, "Runtime.enable", map[string]any{}, nil); err != nil {
		return "", newBrowserError(ErrTabOperationFailed, "browser_runtime_enable_failed", "无法启用页面读取", err)
	}
	return attached.SessionID, nil
}

func (m *Manager) syncTabs(ctx context.Context, session *browserSession) error {
	conn := session.connection()
	if conn == nil {
		return notRunningBrowserError()
	}
	var targets cdpTargetList
	if err := conn.Call(ctx, "Target.getTargets", map[string]any{}, &targets); err != nil {
		return newBrowserError(ErrTabOperationFailed, "browser_tab_list_failed", "无法读取浏览器标签页", err)
	}

	m.mu.Lock()
	if m.session != session || m.state != StateRunning {
		m.mu.Unlock()
		return notRunningBrowserError()
	}
	changed := false
	seen := make(map[string]struct{}, len(targets.TargetInfos))
	nextOrder := make([]string, 0, len(targets.TargetInfos))
	for _, target := range targets.TargetInfos {
		if target.Type != "page" || strings.TrimSpace(target.TargetID) == "" {
			continue
		}
		seen[target.TargetID] = struct{}{}
		nextOrder = append(nextOrder, target.TargetID)
		pageURL := strings.TrimSpace(target.URL)
		if pageURL == "" {
			pageURL = "about:blank"
		}
		title := tabTitle(pageURL, target.Title)
		tab := m.tabs[target.TargetID]
		if tab == nil {
			m.tabs[target.TargetID] = &managedTab{targetID: target.TargetID, tab: Tab{
				ID: target.TargetID, Title: title, URL: pageURL, UpdatedAt: m.now().UTC(),
			}}
			changed = true
			continue
		}
		if tab.tab.Title != title || tab.tab.URL != pageURL {
			tab.tab.Title = title
			tab.tab.URL = pageURL
			tab.tab.UpdatedAt = m.now().UTC()
			changed = true
		}
	}
	for id := range m.tabs {
		if _, ok := seen[id]; ok {
			continue
		}
		delete(m.tabs, id)
		changed = true
	}
	m.tabOrder = nextOrder
	if m.activeTabID == "" || m.tabs[m.activeTabID] == nil {
		m.activeTabID = ""
		if len(nextOrder) > 0 {
			m.activeTabID = nextOrder[0]
			changed = true
		}
	}
	m.mu.Unlock()
	if changed {
		m.publishChange()
	}
	return nil
}

func (m *Manager) refreshTabMetadata(ctx context.Context, session *browserSession, tab *managedTab) error {
	conn := session.connection()
	if conn == nil {
		return notRunningBrowserError()
	}
	m.mu.Lock()
	sessionID := tab.sessionID
	m.mu.Unlock()
	if sessionID == "" {
		return newBrowserError(ErrTabOperationFailed, "browser_tab_session_missing", "浏览器标签页会话未就绪", nil)
	}
	var evaluated struct {
		Result struct {
			Value struct {
				Title      string `json:"title"`
				URL        string `json:"url"`
				ReadyState string `json:"readyState"`
			} `json:"value"`
		} `json:"result"`
		ExceptionDetails *json.RawMessage `json:"exceptionDetails"`
	}
	expression := `(() => ({title: document.title || '', url: location.href, readyState: document.readyState}))()`
	if err := conn.CallSession(ctx, sessionID, "Runtime.evaluate", map[string]any{
		"expression":    expression,
		"returnByValue": true,
	}, &evaluated); err != nil {
		return newBrowserError(ErrPageReadFailed, "browser_page_metadata_failed", "无法读取网页信息", err)
	}
	if evaluated.ExceptionDetails != nil {
		return newBrowserError(ErrPageReadFailed, "browser_page_metadata_failed", "无法读取网页信息", nil)
	}
	var history cdpNavigationHistory
	if err := conn.CallSession(ctx, sessionID, "Page.getNavigationHistory", map[string]any{}, &history); err != nil {
		return newBrowserError(ErrNavigationFailed, "browser_history_failed", "无法读取网页历史", err)
	}
	pageURL := strings.TrimSpace(evaluated.Result.Value.URL)
	if pageURL == "" {
		pageURL = tab.tab.URL
	}
	title := tabTitle(pageURL, evaluated.Result.Value.Title)
	m.mu.Lock()
	if m.session == session && m.tabs[tab.targetID] == tab {
		tab.tab.Title = title
		tab.tab.URL = pageURL
		tab.tab.CanGoBack = history.CurrentIndex > 0
		tab.tab.ErrorCode = ""
		tab.tab.Message = ""
		m.touchTabLocked(tab)
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) setTabLoading(tabID string, loading bool) {
	m.mu.Lock()
	if tab := m.tabs[tabID]; tab != nil {
		tab.tab.Loading = loading
		if loading {
			tab.tab.ErrorCode = ""
			tab.tab.Message = ""
		}
		m.touchTabLocked(tab)
	}
	m.mu.Unlock()
	m.publishChange()
}

func (m *Manager) markTabFailure(tabID string, err error) {
	code := "browser_operation_failed"
	var classified *Error
	if errors.As(err, &classified) {
		code = classified.Code()
	}
	m.mu.Lock()
	if tab := m.tabs[tabID]; tab != nil {
		tab.tab.Loading = false
		tab.tab.ErrorCode = code
		tab.tab.Message = safeBrowserMessage(err)
		m.touchTabLocked(tab)
	}
	m.mu.Unlock()
	m.publishChange()
}

func (m *Manager) removeTabLocked(tabID string) {
	index := -1
	for i, id := range m.tabOrder {
		if id == tabID {
			index = i
			break
		}
	}
	delete(m.tabs, tabID)
	if index >= 0 {
		m.tabOrder = append(m.tabOrder[:index], m.tabOrder[index+1:]...)
	}
	if m.activeTabID == tabID {
		m.activeTabID = ""
		if index >= 0 && len(m.tabOrder) > 0 {
			m.activeTabID = m.tabOrder[min(index, len(m.tabOrder)-1)]
		}
	}
}

func waitForPageReady(ctx context.Context, conn cdpConnection, sessionID string) error {
	waitCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	expression := `new Promise((resolve) => {
		const done = () => setTimeout(() => resolve(document.readyState), 250);
		if (document.readyState === 'complete') done();
		else window.addEventListener('load', done, { once: true });
	})`
	var evaluated struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
		ExceptionDetails *json.RawMessage `json:"exceptionDetails"`
	}
	if err := conn.CallSession(waitCtx, sessionID, "Runtime.evaluate", map[string]any{
		"expression":    expression,
		"awaitPromise":  true,
		"returnByValue": true,
	}, &evaluated); err != nil {
		if waitCtx.Err() != nil {
			return newBrowserError(ErrNavigationFailed, "browser_page_load_timeout", "页面加载超时，请稍后重试", waitCtx.Err())
		}
		return newBrowserError(ErrNavigationFailed, "browser_page_load_failed", "页面加载失败", err)
	}
	if evaluated.ExceptionDetails != nil {
		return newBrowserError(ErrNavigationFailed, "browser_page_load_failed", "页面加载失败", nil)
	}
	return nil
}

func tabTitle(pageURL, title string) string {
	title = strings.TrimSpace(title)
	if title != "" {
		return title
	}
	parsed, err := url.Parse(pageURL)
	if err == nil && parsed.Hostname() != "" {
		return parsed.Hostname()
	}
	if pageURL == "about:blank" {
		return "新标签页"
	}
	return "未命名网页"
}

func notRunningBrowserError() error {
	return newBrowserError(ErrNotRunning, "browser_not_running", "受管浏览器尚未启动", nil)
}

func safeBrowserMessage(err error) string {
	if err == nil {
		return ""
	}
	var classified *Error
	if errors.As(err, &classified) {
		return classified.Error()
	}
	return "浏览器操作失败，请稍后重试"
}
