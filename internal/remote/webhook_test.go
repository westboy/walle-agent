package remote

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"walle-agent/internal/storage"
)

func TestValidateWebhookURL(t *testing.T) {
	cases := []struct {
		name     string
		platform string
		url      string
		wantErr  bool
	}{
		{"飞书官方域名通过", storage.IMPlatformFeishu, "https://open.feishu.cn/open-apis/bot/v2/hook/abc123", false},
		{"企微官方域名通过", storage.IMPlatformWecom, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc", false},
		{"主机大小写不敏感", storage.IMPlatformFeishu, "https://OPEN.FEISHU.CN/open-apis/bot/v2/hook/abc", false},
		{"非https拒绝", storage.IMPlatformFeishu, "http://open.feishu.cn/open-apis/bot/v2/hook/abc", true},
		{"仿冒主机拒绝", storage.IMPlatformFeishu, "https://open.feishu.cn.evil.com/bot", true},
		{"平台主机不匹配拒绝", storage.IMPlatformFeishu, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=k", true},
		{"内联凭据拒绝", storage.IMPlatformFeishu, "https://user:pass@open.feishu.cn/bot", true},
		{"空URL拒绝", storage.IMPlatformFeishu, "", true},
		{"未知平台拒绝", "wechat", "https://open.feishu.cn/bot", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateWebhookURL(tc.platform, tc.url)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %q", tc.url)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestMaskWebhookURL(t *testing.T) {
	got := MaskWebhookURL("https://open.feishu.cn/open-apis/bot/v2/hook/9f8e7d6c-secret")
	if want := "https://open.feishu.cn/open-api***"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	// 掩码值不得包含 key 全串。
	if strings.Contains(got, "9f8e7d6c-secret") {
		t.Fatalf("masked url leaked key: %q", got)
	}
}

func TestFeishuSign(t *testing.T) {
	// 测试向量由 python hmac-sha256(key="{ts}\n{secret}", msg="") 预计算。
	got := FeishuSign(1699999999, "s3cret")
	want := "I+J+fub50ZRzsQ7OSicAQP1mrpaazFyqr8Qcdle4t/g="
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSendTextPlatformBodies(t *testing.T) {
	cases := []struct {
		name     string
		platform string
		// check 校验协议体：飞书 {msg_type, content.text}；企微 {msgtype, text.content}。
		check func(t *testing.T, body map[string]any)
	}{
		{"飞书协议", storage.IMPlatformFeishu, func(t *testing.T, body map[string]any) {
			if body["msg_type"] != "text" {
				t.Fatalf("feishu body missing msg_type: %v", body)
			}
			content, _ := body["content"].(map[string]any)
			if content["text"] != "任务完成" {
				t.Fatalf("feishu body content.text mismatch: %v", body)
			}
		}},
		{"企微协议", storage.IMPlatformWecom, func(t *testing.T, body map[string]any) {
			if body["msgtype"] != "text" {
				t.Fatalf("wecom body missing msgtype: %v", body)
			}
			text, _ := body["text"].(map[string]any)
			if text["content"] != "任务完成" {
				t.Fatalf("wecom body text.content mismatch: %v", body)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(raw, &body)
				w.Write([]byte(`{"code":0,"msg":"success"}`))
			}))
			defer srv.Close()

			out := NewOutbound()
			ch := &storage.IMChannel{ID: "ch-1", Platform: tc.platform, WebhookURL: srv.URL}
			if err := out.SendText(context.Background(), ch, "任务完成"); err != nil {
				t.Fatalf("send: %v", err)
			}
			tc.check(t, body)
		})
	}
}

func TestSendTextAPIErrorSurfaced(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"errcode":93000,"errmsg":"invalid webhook key"}`))
	}))
	defer srv.Close()

	out := NewOutbound()
	ch := &storage.IMChannel{ID: "ch-1", Platform: storage.IMPlatformWecom, WebhookURL: srv.URL}
	err := out.SendText(context.Background(), ch, "x")
	if err == nil {
		t.Fatal("expected error on non-zero errcode")
	}
}

func TestSendTextSignsWhenSecretRefSet(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		w.Write([]byte(`{"code":0}`))
	}))
	defer srv.Close()

	out := NewOutbound()
	out.SecretGetter = func(channelID string) (string, error) { return "bot-secret", nil }
	ch := &storage.IMChannel{ID: "ch-sign", Platform: storage.IMPlatformFeishu, WebhookURL: srv.URL, SecretRef: "im/ch-sign"}
	if err := out.SendText(context.Background(), ch, "x"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if gotQuery.Get("timestamp") == "" || gotQuery.Get("sign") == "" {
		t.Fatalf("expected timestamp+sign query params, got %v", gotQuery)
	}
}

func TestSendTextInvalidURLRejected(t *testing.T) {
	out := NewOutbound()
	ch := &storage.IMChannel{ID: "ch-1", Platform: storage.IMPlatformFeishu, WebhookURL: "not-a-url"}
	if err := out.SendText(context.Background(), ch, "x"); err == nil {
		t.Fatal("expected error for malformed webhook url")
	}
}

func TestSendTextUnsupportedPlatform(t *testing.T) {
	out := NewOutbound()
	ch := &storage.IMChannel{ID: "ch-1", Platform: "wechat", WebhookURL: "https://example.com/hook"}
	err := out.SendText(context.Background(), ch, "x")
	if err == nil {
		t.Fatal("expected error for unsupported platform")
	}
	if !strings.Contains(err.Error(), "wechat") {
		t.Fatalf("error should name the platform: %v", err)
	}
}
