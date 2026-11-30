package remote

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
)

// 渠道 Webhook 的官方域名白名单（保存时强校验，防把任务结果推到仿冒端点）。
var webhookHosts = map[string]string{
	storage.IMPlatformFeishu: "open.feishu.cn",
	storage.IMPlatformWecom:  "qyapi.weixin.qq.com",
}

// ValidateWebhookURL 校验 outbound 渠道的 Webhook URL：
// 必须 https、主机属于该平台官方域名、不含内联凭据。
func ValidateWebhookURL(platform, rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("Webhook URL 解析失败: %w", err)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("Webhook URL 必须为 https")
	}
	host, ok := webhookHosts[platform]
	if !ok {
		return fmt.Errorf("未知平台 %q", platform)
	}
	if !strings.EqualFold(u.Hostname(), host) {
		return fmt.Errorf("Webhook URL 主机必须为 %s", host)
	}
	if u.User != nil {
		return fmt.Errorf("Webhook URL 禁止内联凭据")
	}
	return nil
}

// MaskWebhookURL 掩码显示 Webhook URL：只保留协议、主机与路径前 8 字符，
// 其余（内含 key）打码，供设置页展示与日志安全引用。
func MaskWebhookURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return ""
	}
	path := strings.TrimPrefix(u.Path, "/")
	if len(path) > 8 {
		path = path[:8]
	}
	if path == "" {
		return u.Scheme + "://" + u.Host + "/***"
	}
	return u.Scheme + "://" + u.Host + "/" + path + "***"
}

// FeishuSign 计算飞书自定义机器人加签：HMAC-SHA256(key="{timestamp}\n{secret}", msg="")。
func FeishuSign(timestamp int64, secretKey string) string {
	mac := hmac.New(sha256.New, []byte(fmt.Sprintf("%d\n%s", timestamp, secretKey)))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// Outbound 向渠道 Webhook 推送文本消息。
type Outbound struct {
	Client *http.Client
	// SecretGetter 读取渠道加签 secret；缺省走 OS Keychain（测试可注入假实现）。
	SecretGetter func(channelID string) (string, error)
}

// NewOutbound 创建 outbound 发送器。
func NewOutbound() *Outbound {
	return &Outbound{Client: &http.Client{Timeout: 10 * time.Second}}
}

// secretFor 读取渠道加签 secret（注入优先）。
func (o *Outbound) secretFor(channelID string) (string, error) {
	if o.SecretGetter != nil {
		return o.SecretGetter(channelID)
	}
	return secret.GetIMSecret(channelID)
}

// SendText 向渠道 Webhook 发送文本消息（飞书自定义机器人 / 企业微信机器人协议）。
// 渠道配置了加签 secret（Keychain）时自动附带 timestamp+sign 参数。
func (o *Outbound) SendText(ctx context.Context, ch *storage.IMChannel, text string) error {
	endpoint, err := url.Parse(strings.TrimSpace(ch.WebhookURL))
	if err != nil || endpoint.Scheme == "" || endpoint.Host == "" {
		return fmt.Errorf("渠道 %s Webhook URL 无效", ch.ID)
	}

	var body []byte
	switch ch.Platform {
	case storage.IMPlatformFeishu:
		body, err = json.Marshal(map[string]any{
			"msg_type": "text",
			"content":  map[string]string{"text": text},
		})
		if err != nil {
			return fmt.Errorf("marshal feishu webhook body: %w", err)
		}
		if ch.SecretRef != "" {
			if signKey, err := o.secretFor(ch.ID); err == nil && signKey != "" {
				q := endpoint.Query()
				ts := time.Now().Unix()
				q.Set("timestamp", fmt.Sprintf("%d", ts))
				q.Set("sign", FeishuSign(ts, signKey))
				endpoint.RawQuery = q.Encode()
			}
		}
	case storage.IMPlatformWecom:
		body, err = json.Marshal(map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": text},
		})
		if err != nil {
			return fmt.Errorf("marshal wecom webhook body: %w", err)
		}
	default:
		return fmt.Errorf("渠道 %s 平台 %q 不支持 outbound", ch.ID, ch.Platform)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := o.Client.Do(req)
	if err != nil {
		return fmt.Errorf("post webhook: %w", err)
	}
	defer resp.Body.Close()

	var result struct {
		Code int    `json:"code"`
		Err  int    `json:"errcode"`
		Msg  string `json:"msg"`
		ErrM string `json:"errmsg"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("decode webhook response (http %d): %w", resp.StatusCode, err)
	}
	if code := result.Code; code != 0 || result.Err != 0 {
		msg := result.Msg
		if msg == "" {
			msg = result.ErrM
		}
		return fmt.Errorf("webhook 返回错误 code=%d/%d msg=%s", result.Code, result.Err, msg)
	}
	return nil
}
