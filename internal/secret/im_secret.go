package secret

import (
	"log"

	"github.com/zalando/go-keyring"
)

// SetIMSecret 存储 IM 渠道密钥（飞书 App Secret / 群机器人加签 secret）到 OS Keychain。
// 密钥禁入库禁日志；渠道表只存引用（im/<channelID>）。
func SetIMSecret(channelID, secret string) error {
	if err := keyringSet(serviceName, "im/"+channelID, secret); err != nil {
		return err
	}
	log.Printf("[secret] im secret stored for channel %s", channelID)
	return nil
}

// GetIMSecret 读取 IM 渠道密钥。返回空字符串表示未设置。
func GetIMSecret(channelID string) (string, error) {
	v, err := keyringGet(serviceName, "im/"+channelID)
	if err == keyring.ErrNotFound {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return v, nil
}

// DeleteIMSecret 删除 IM 渠道密钥（渠道删除时调用）。
func DeleteIMSecret(channelID string) error {
	if err := keyringDelete(serviceName, "im/"+channelID); err != nil && err != keyring.ErrNotFound {
		return err
	}
	return nil
}
