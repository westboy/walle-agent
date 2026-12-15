// Package artifact 是 walle 的产物领域：长文档/代码/HTML 的版本化存储。
// Manager 持 repo 与 bus（同 plugin.Creator 先例），创建/更新时发布
// artifact_created / artifact_updated 事件供前端产物面板刷新（设计 M5 D7）。
// 版本 append-only：更新即 version+1 新行，历史版本可回切。
package artifact

import (
	"context"
	"errors"
	"strings"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
)

// 产物类型白名单（设计 §3.1：markdown / code / html / svg）。
const (
	TypeMarkdown = "markdown"
	TypeCode     = "code"
	TypeHTML     = "html"
	TypeSVG      = "svg"
)

// 待主代理收敛：M5 设计 §3.6 预分配 artifact_created/artifact_updated 两个
// 事件类型与 payload 于 internal/events/stream_event.go（契约冻结，本范围禁止修改）。

// ArtifactCreatedPayload 产物创建事件负载（与设计 §3.6 对齐）。
type ArtifactCreatedPayload struct {
	ArtifactID string `json:"artifactId"`
	Type       string `json:"type"`
	Title      string `json:"title"`
}

// ArtifactUpdatedPayload 产物更新事件负载（与设计 §3.6 对齐）。
type ArtifactUpdatedPayload struct {
	ArtifactID string `json:"artifactId"`
	Version    int    `json:"version"`
}

// 可用性哨兵错误。
var (
	// ErrEmptyContent 产物内容为空。
	ErrEmptyContent = errors.New("产物内容不能为空")
	// ErrInvalidType 产物类型不在白名单。
	ErrInvalidType = errors.New("产物类型必须是 markdown / code / html / svg")
)

// maxTitleRunes 标题默认截断长度（内容首行派生）。
const maxTitleRunes = 30

// Manager 产物领域管理器：创建/更新/查询/删除 + 事件发布。
type Manager struct {
	repo *storage.ArtifactRepo
	bus  *eventbus.Bus
}

// NewManager 创建产物管理器。bus 为 nil 时不发事件（测试可用）。
func NewManager(repo *storage.ArtifactRepo, bus *eventbus.Bus) *Manager {
	return &Manager{repo: repo, bus: bus}
}

// Create 创建产物（v1）并发 artifact_created 事件。
// title 为空时取内容首行前 30 字；type 必须在白名单内。
func (m *Manager) Create(ctx context.Context, conversationID, runID, typ, title, content string) (*storage.Artifact, error) {
	if strings.TrimSpace(content) == "" {
		return nil, ErrEmptyContent
	}
	if !validType(typ) {
		return nil, ErrInvalidType
	}
	a := &storage.Artifact{
		ConversationID: conversationID,
		RunID:          runID,
		Title:          deriveTitle(title, content),
		Type:           typ,
	}
	if err := m.repo.Create(ctx, a, content); err != nil {
		return nil, err
	}
	m.emit(events.EventArtifactCreated, ArtifactCreatedPayload{ArtifactID: a.ID, Type: a.Type, Title: a.Title})
	return a, nil
}

// Update 追加新版本（version+1）并发 artifact_updated 事件；返回更新后的头记录。
func (m *Manager) Update(ctx context.Context, artifactID, content string) (*storage.Artifact, error) {
	return m.update(ctx, artifactID, content, "")
}

// UpdateForRun 追加新版本，并在同一事务中登记本次 Run 的固定版本引用。
func (m *Manager) UpdateForRun(ctx context.Context, artifactID, content, runID string) (*storage.Artifact, error) {
	return m.update(ctx, artifactID, content, runID)
}

func (m *Manager) update(ctx context.Context, artifactID, content, runID string) (*storage.Artifact, error) {
	if strings.TrimSpace(content) == "" {
		return nil, ErrEmptyContent
	}
	a, err := m.repo.UpdateContentForRun(ctx, artifactID, content, runID)
	if err != nil {
		return nil, err
	}
	m.emit(events.EventArtifactUpdated, ArtifactUpdatedPayload{ArtifactID: a.ID, Version: a.CurrentVersion})
	return a, nil
}

// List 返回会话的全部产物（创建时间倒序）。
func (m *Manager) List(ctx context.Context, conversationID string) ([]storage.Artifact, error) {
	return m.repo.ListByConversation(ctx, conversationID)
}

// Get 返回产物头记录。
func (m *Manager) Get(ctx context.Context, id string) (*storage.Artifact, error) {
	return m.repo.Get(ctx, id)
}

// Versions 返回产物的全部版本（按版本号升序）。
func (m *Manager) Versions(ctx context.Context, id string) ([]storage.ArtifactVersion, error) {
	return m.repo.Versions(ctx, id)
}

// RunIDForVersion 查询固定版本在指定会话中的执行来源。
func (m *Manager) RunIDForVersion(ctx context.Context, conversationID, artifactID string, version int) (string, error) {
	return m.repo.RunIDForVersion(ctx, conversationID, artifactID, version)
}

// Detail 返回产物头记录与全部版本（面板编辑/版本回切用）。
func (m *Manager) Detail(ctx context.Context, id string) (*storage.Artifact, []storage.ArtifactVersion, error) {
	a, err := m.repo.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	versions, err := m.repo.Versions(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	return a, versions, nil
}

// Delete 删除产物（级联版本）；不存在返回 storage.ErrNotFound。
func (m *Manager) Delete(ctx context.Context, id string) error {
	return m.repo.Delete(ctx, id)
}

// validType 校验产物类型白名单；空串按默认 markdown 放行（建列默认值）。
func validType(typ string) bool {
	switch typ {
	case TypeMarkdown, TypeCode, TypeHTML, TypeSVG:
		return true
	default:
		return false
	}
}

// deriveTitle 标题缺省取内容首行前 maxTitleRunes 字。
func deriveTitle(title, content string) string {
	if t := strings.TrimSpace(title); t != "" {
		return t
	}
	first := strings.TrimSpace(strings.SplitN(content, "\n", 2)[0])
	runes := []rune(first)
	if len(runes) > maxTitleRunes {
		return string(runes[:maxTitleRunes]) + "…"
	}
	if first == "" {
		return "未命名产物"
	}
	return first
}

// emit 发布产物事件（chat:event 主题）；bus 为空时跳过。
func (m *Manager) emit(t events.EventType, payload any) {
	if m.bus == nil {
		return
	}
	m.bus.Publish("chat:event", events.StreamEvent{
		Type:      t,
		Seq:       0,
		Payload:   payload,
		Timestamp: time.Now().UnixMilli(),
	})
}
