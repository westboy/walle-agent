package browser

import "time"

type managedTab struct {
	targetID  string
	sessionID string
	tab       Tab
}

// SetChangeHandler 注册浏览器摘要变更回调；页面正文与截图不进入回调。
func (m *Manager) SetChangeHandler(handler func(Snapshot)) {
	m.mu.Lock()
	m.onChange = handler
	m.mu.Unlock()
}

func (m *Manager) snapshotLocked() Snapshot {
	tabs := make([]Tab, 0, len(m.tabOrder))
	for _, id := range m.tabOrder {
		if tab := m.tabs[id]; tab != nil {
			tabs = append(tabs, tab.tab)
		}
	}
	return Snapshot{
		Status:      m.status,
		Tabs:        tabs,
		ActiveTabID: m.activeTabID,
		Revision:    m.revision,
	}
}

func (m *Manager) snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

func (m *Manager) publishChange() {
	m.mu.Lock()
	m.revision++
	snapshot := m.snapshotLocked()
	handler := m.onChange
	m.mu.Unlock()
	if handler != nil {
		handler(snapshot)
	}
}

func (m *Manager) touchTabLocked(tab *managedTab) {
	tab.tab.UpdatedAt = time.Now().UTC()
}
