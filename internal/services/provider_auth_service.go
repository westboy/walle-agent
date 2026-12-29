package services

import (
	"context"
	"fmt"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
)

// CodexLoginDTO 是前端轮询登录 attempt 的安全视图，不包含 token、state 或 PKCE verifier。
type CodexLoginDTO struct {
	AttemptID string `json:"attemptId"`
	AuthURL   string `json:"authUrl,omitempty"`
	Status    string `json:"status"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	ErrorCode string `json:"errorCode,omitempty"`
	Message   string `json:"message,omitempty"`
}

type providerAuthRegistry interface {
	Reload(context.Context) error
	Invalidate(string)
}

// ProviderAuthService 暴露 Codex 账户登录、目录同步和退出能力。
type ProviderAuthService struct {
	repo        *storage.ProviderRepo
	registry    providerAuthRegistry
	oauth       *provider.OAuthManager
	lifecycle   *lifecycle.Manager
	openBrowser func(string) error
	onChanged   func()
}

// NewProviderAuthService 创建账户认证服务。
func NewProviderAuthService(repo *storage.ProviderRepo, registry providerAuthRegistry, oauth *provider.OAuthManager, managers ...*lifecycle.Manager) *ProviderAuthService {
	var manager *lifecycle.Manager
	if len(managers) > 0 {
		manager = managers[0]
	}
	return &ProviderAuthService{repo: repo, registry: registry, oauth: oauth, lifecycle: manager}
}

// ConfigureBrowser 注入桌面浏览器打开能力；失败时前端仍可复制授权链接。
//
//wails:ignore
func (s *ProviderAuthService) ConfigureBrowser(open func(string) error) {
	s.openBrowser = open
}

// ConfigureChanged 注入配置变更回调，用于完全访问等授权范围复核。
//
//wails:ignore
func (s *ProviderAuthService) ConfigureChanged(changed func()) {
	s.onChanged = changed
}

// BeginCodexLogin 开始 ChatGPT 账户授权；providerID 为空表示新登录，非空表示重新登录。
func (s *ProviderAuthService) BeginCodexLogin(providerID string) (*CodexLoginDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	login, err := s.oauth.Begin(op.Context, providerID)
	if err != nil {
		return nil, err
	}
	if s.openBrowser != nil && login.AuthURL != "" {
		_ = s.openBrowser(login.AuthURL)
	}
	s.notifyChanged()
	return toCodexLoginDTO(login), nil
}

// GetCodexLogin 查询登录 attempt；终态会保留到下一次登录，便于前端收读结果。
func (s *ProviderAuthService) GetCodexLogin(attemptID string) (*CodexLoginDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	login, err := s.oauth.Get(attemptID)
	if err != nil {
		return nil, err
	}
	return toCodexLoginDTO(login), nil
}

// CancelCodexLogin 取消当前登录 attempt。
func (s *ProviderAuthService) CancelCodexLogin(attemptID string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	if err := s.oauth.Cancel(attemptID); err != nil {
		return err
	}
	s.notifyChanged()
	return nil
}

// RefreshCodexModels 手动同步账号模型目录，不发送推理请求。
func (s *ProviderAuthService) RefreshCodexModels(providerID string) (*ProviderDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if err := s.oauth.RefreshModels(op.Context, providerID); err != nil {
		return nil, err
	}
	p, err := s.repo.Get(op.Context, providerID)
	if err != nil {
		return nil, err
	}
	dto, err := toProviderDTO(p)
	if err != nil {
		return nil, err
	}
	s.notifyChanged()
	return dto, nil
}

// RevokeCodexLogin 撤销授权并清理本地凭据，保留非秘密账号记录供用户查看或删除。
func (s *ProviderAuthService) RevokeCodexLogin(providerID string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	if err := s.oauth.Revoke(op.Context, providerID); err != nil {
		return fmt.Errorf("退出 Codex 登录失败: %w", err)
	}
	s.notifyChanged()
	return nil
}

func toCodexLoginDTO(login *provider.CodexLogin) *CodexLoginDTO {
	if login == nil {
		return nil
	}
	return &CodexLoginDTO{AttemptID: login.AttemptID, AuthURL: login.AuthURL, Status: login.Status,
		ExpiresAt: login.ExpiresAt, ErrorCode: login.ErrorCode, Message: login.Message}
}

func (s *ProviderAuthService) notifyChanged() {
	if s.onChanged != nil {
		s.onChanged()
	}
}
