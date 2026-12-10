package services

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/remote"
	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
)

// IMChannelDTO 返回给前端的渠道信息。Webhook URL 掩码显示，密钥只报有无
// （§10.1：Webhook URL 内含 key，禁全串展示与日志）。
type IMChannelDTO struct {
	ID         string `json:"id"`
	Platform   string `json:"platform"`
	Name       string `json:"name"`
	Direction  string `json:"direction"`
	AppID      string `json:"appId"`
	WebhookURL string `json:"webhookUrl"` // 掩码后的展示值
	HasSecret  bool   `json:"hasSecret"`
	BindCode   string `json:"bindCode"` // inbound 配对码（设置页展示用）
	Enabled    bool   `json:"enabled"`
	CreatedAt  string `json:"createdAt"`
}

// IMChannelInput 保存渠道的入参。Secret 为明文传入，落 OS Keychain 不入库。
type IMChannelInput struct {
	ID         string `json:"id"`
	Platform   string `json:"platform"`
	Name       string `json:"name"`
	Direction  string `json:"direction"`
	AppID      string `json:"appId"`
	WebhookURL string `json:"webhookUrl"`
	Secret     string `json:"secret"`
	Enabled    bool   `json:"enabled"`
}

// IMBindingDTO 渠道的配对绑定（前端展示与解绑用）。
type IMBindingDTO struct {
	OpenID  string `json:"openId"`
	BoundAt string `json:"boundAt"`
}

// IMService IM 远程控制管理 API：渠道 CRUD、配对码重置、绑定管理与监听热重载。
type IMService struct {
	manager   *remote.Manager
	channels  *storage.IMChannelRepo
	bindings  *storage.IMBindingRepo
	lifecycle *lifecycle.Manager
}

// NewIMService 创建 IMService。
func NewIMService(manager *remote.Manager, channels *storage.IMChannelRepo, bindings *storage.IMBindingRepo, managers ...*lifecycle.Manager) *IMService {
	var managerLifecycle *lifecycle.Manager
	if len(managers) > 0 {
		managerLifecycle = managers[0]
	}
	return &IMService{manager: manager, channels: channels, bindings: bindings, lifecycle: managerLifecycle}
}

// ListChannels 返回全部渠道（Webhook 掩码、密钥只报有无）。
func (s *IMService) ListChannels() ([]IMChannelDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	channels, err := s.channels.List(op.Context)
	if err != nil {
		return nil, err
	}
	out := make([]IMChannelDTO, 0, len(channels))
	for i := range channels {
		out = append(out, toIMChannelDTO(&channels[i]))
	}
	return out, nil
}

// SaveChannel 新建或更新渠道。校验通过后热重载 inbound 监听；
// inbound 新建时自动生成配对码。
func (s *IMService) SaveChannel(in IMChannelInput) (*IMChannelDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	ctx := op.Context
	if in.Name == "" {
		return nil, fmt.Errorf("渠道名称不能为空")
	}
	if in.Platform != storage.IMPlatformFeishu && in.Platform != storage.IMPlatformWecom {
		return nil, fmt.Errorf("平台必须是 feishu 或 wecom")
	}
	if in.Direction != storage.IMDirectionIn && in.Direction != storage.IMDirectionOut {
		return nil, fmt.Errorf("方向必须是 inbound 或 outbound")
	}
	if in.Direction == storage.IMDirectionIn {
		// inbound 只做飞书长连接（微信/企微机器人 Webhook 是单向推送）。
		if in.Platform != storage.IMPlatformFeishu {
			return nil, fmt.Errorf("inbound 仅支持飞书渠道")
		}
		if in.AppID == "" {
			return nil, fmt.Errorf("飞书 inbound 渠道必须填写 App ID")
		}
	} else if err := remote.ValidateWebhookURL(in.Platform, in.WebhookURL); err != nil {
		return nil, err
	}

	isNew := in.ID == ""
	if isNew {
		in.ID = uuid.NewString()
	}
	ch := &storage.IMChannel{
		ID:         in.ID,
		Platform:   in.Platform,
		Name:       in.Name,
		Direction:  in.Direction,
		AppID:      in.AppID,
		WebhookURL: in.WebhookURL,
		Enabled:    in.Enabled,
	}
	if isNew && ch.Direction == storage.IMDirectionIn {
		ch.BindCode = remote.NewBindCode()
	}
	if in.Secret != "" {
		ch.SecretRef = "im/" + ch.ID
	} else if !isNew {
		// 更新且未传密钥：保留既有 Keychain 引用。
		existing, err := s.channels.Get(ctx, ch.ID)
		if err != nil {
			return nil, err
		}
		ch.SecretRef = existing.SecretRef
		ch.BindCode = existing.BindCode
	}

	if isNew {
		if err := s.channels.Create(ctx, ch); err != nil {
			return nil, err
		}
	} else {
		if err := s.channels.Update(ctx, ch); err != nil {
			return nil, err
		}
	}
	if in.Secret != "" {
		if err := secret.SetIMSecret(ch.ID, in.Secret); err != nil {
			return nil, fmt.Errorf("密钥保存失败: %w", err)
		}
	}
	if err := s.manager.Reload(ctx); err != nil {
		return nil, err
	}
	dto := toIMChannelDTO(ch)
	return &dto, nil
}

// DeleteChannel 删除渠道（联动解绑、停监听、清 Keychain 密钥）。
func (s *IMService) DeleteChannel(id string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	ctx := op.Context
	if err := s.channels.Delete(ctx, id); err != nil {
		return err
	}
	s.manager.StopListener(id)
	if err := secret.DeleteIMSecret(id); err != nil {
		return fmt.Errorf("删除渠道密钥失败: %w", err)
	}
	return nil
}

// SetChannelEnabled 启用/停用渠道并热重载监听。
func (s *IMService) SetChannelEnabled(id string, enabled bool) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	ctx := op.Context
	if err := s.channels.SetEnabled(ctx, id, enabled); err != nil {
		return err
	}
	if !enabled {
		s.manager.StopListener(id)
	}
	return s.manager.Reload(ctx)
}

// ResetBindCode 重置 inbound 渠道配对码并返回新码。
func (s *IMService) ResetBindCode(id string) (string, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return "", err
	}
	defer op.Done()
	ctx := op.Context
	code := remote.NewBindCode()
	if err := s.channels.ResetBindCode(ctx, id, code); err != nil {
		return "", err
	}
	return code, nil
}

// ListBindings 返回渠道的配对绑定列表。
func (s *IMService) ListBindings(channelID string) ([]IMBindingDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	bindings, err := s.bindings.ListByChannel(op.Context, channelID)
	if err != nil {
		return nil, err
	}
	out := make([]IMBindingDTO, 0, len(bindings))
	for i := range bindings {
		out = append(out, IMBindingDTO{
			OpenID:  bindings[i].OpenID,
			BoundAt: bindings[i].BoundAt.Format("2006-01-02 15:04"),
		})
	}
	return out, nil
}

// Unbind 解绑指定 open_id（前端"移除设备"用）。
func (s *IMService) Unbind(channelID, openID string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	return s.bindings.Unbind(op.Context, channelID, openID)
}

func toIMChannelDTO(c *storage.IMChannel) IMChannelDTO {
	return IMChannelDTO{
		ID:         c.ID,
		Platform:   c.Platform,
		Name:       c.Name,
		Direction:  c.Direction,
		AppID:      c.AppID,
		WebhookURL: remote.MaskWebhookURL(c.WebhookURL),
		HasSecret:  c.SecretRef != "",
		BindCode:   c.BindCode,
		Enabled:    c.Enabled,
		CreatedAt:  c.CreatedAt.Format("2006-01-02 15:04"),
	}
}
