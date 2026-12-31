package browser

import "strings"

func (m *Manager) snapshotLocked() Snapshot {
	tabs := make([]Tab, 0)
	activeTabID := ""
	if m.host != nil {
		pages := m.host.Pages()
		tabs = make([]Tab, 0, len(pages))
		for _, page := range pages {
			title := strings.TrimSpace(page.Title)
			if title == "" {
				title = tabTitle(page.URL, "")
			}
			if page.Active {
				activeTabID = page.ID
			}
			tabs = append(tabs, Tab{
				ID:         page.ID,
				Title:      title,
				URL:        page.URL,
				Loading:    page.Loading,
				CanGoBack:  page.CanGoBack,
				ZoomFactor: page.ZoomFactor,
				ErrorCode:  page.ErrorCode,
				Message:    page.Message,
				UpdatedAt:  page.UpdatedAt,
			})
		}
	}
	return Snapshot{
		Status:      m.status,
		Tabs:        tabs,
		ActiveTabID: activeTabID,
		Revision:    m.revision,
	}
}

func (m *Manager) snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}
