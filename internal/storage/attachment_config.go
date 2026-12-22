// Package storage 管理附件存储配置的持久化与规范化。
package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// AttachmentStorageSettingKey 是附件存储配置在 settings 表中的单一键。
const AttachmentStorageSettingKey = "attachments.storage"

// AttachmentStorageConfig 描述新附件的默认存储后端。
// 每条附件仍独立记录 provider 与 root，修改本配置不会改写历史对象位置。
type AttachmentStorageConfig struct {
	Provider  string `json:"provider"`
	LocalRoot string `json:"localRoot"`
}

// DefaultAttachmentStorageConfig 返回数据目录下的本地附件存储。
func DefaultAttachmentStorageConfig(dataDir string) AttachmentStorageConfig {
	return AttachmentStorageConfig{
		Provider:  AttachmentProviderLocal,
		LocalRoot: filepath.Join(dataDir, "attachments"),
	}
}

// LoadAttachmentStorageConfig 读取并验证配置；未配置时使用默认目录。
func LoadAttachmentStorageConfig(ctx context.Context, settings *SettingsRepo, dataDir string) (AttachmentStorageConfig, error) {
	config := DefaultAttachmentStorageConfig(dataDir)
	if settings == nil {
		return config, config.Normalize(dataDir)
	}
	raw, err := settings.Get(ctx, AttachmentStorageSettingKey)
	if err != nil {
		return AttachmentStorageConfig{}, err
	}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &config); err != nil {
			return AttachmentStorageConfig{}, fmt.Errorf("解析附件存储配置: %w", err)
		}
	}
	if err := config.Normalize(dataDir); err != nil {
		return AttachmentStorageConfig{}, err
	}
	return config, nil
}

// Normalize 校验后端并把本地目录解析为可写的规范化绝对路径。
func (c *AttachmentStorageConfig) Normalize(dataDir string) error {
	if c == nil {
		return fmt.Errorf("%w: 空配置", ErrAttachmentStorageProvider)
	}
	c.Provider = strings.TrimSpace(c.Provider)
	if c.Provider == "" {
		c.Provider = AttachmentProviderLocal
	}
	if c.Provider != AttachmentProviderLocal {
		return fmt.Errorf("%w: %s（当前版本仅支持本地目录）", ErrAttachmentStorageProvider, c.Provider)
	}
	root, err := normalizeLocalRoot(c.LocalRoot, dataDir, true)
	if err != nil {
		return err
	}
	if err := NewLocalAttachmentStore().Check(context.Background(), c.Provider, root); err != nil {
		return err
	}
	c.LocalRoot = root
	return nil
}

// Marshal 序列化为 settings 表中的稳定 JSON。
func (c AttachmentStorageConfig) Marshal() (string, error) {
	data, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("序列化附件存储配置: %w", err)
	}
	return string(data), nil
}
