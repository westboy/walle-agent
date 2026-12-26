package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"go.uber.org/zap"
)

// FeishuListener 飞书事件订阅长连接 inbound 监听器（主动出站，无需公网落地）。
type FeishuListener interface {
	// Start 建立长连接并阻塞至 ctx 取消或连接失败。
	Start(ctx context.Context) error
	// Stop 主动断开长连接。
	Stop()
}

// ListenerDeps 是单个飞书渠道监听器的依赖。OnMessage 返回回复文本，
// 空串表示不回复（未绑定用户的指令即此路径：静默忽略）。
type ListenerDeps struct {
	Logger    *zap.Logger
	ChannelID string
	AppID     string
	AppSecret string
	OnMessage func(openID, text string) string
}

type feishuClientConfig struct {
	apiBaseURL string
	httpClient *http.Client
	dialer     *websocket.Dialer
}

type feishuListener struct {
	deps ListenerDeps
	ws   *feishuWSClient
	http *feishuHTTPClient

	mu     sync.Mutex
	cancel context.CancelFunc
	conn   *websocket.Conn
}

type feishuEventEnvelope struct {
	Header struct {
		EventType string `json:"event_type"`
	} `json:"header"`
	Event *feishuMessageEventData `json:"event"`
}

type feishuMessageEvent struct {
	Event *feishuMessageEventData `json:"event"`
}

type feishuMessageEventData struct {
	Sender  *feishuEventSender  `json:"sender"`
	Message *feishuEventMessage `json:"message"`
}

type feishuEventSender struct {
	SenderType string               `json:"sender_type"`
	SenderID   *feishuEventSenderID `json:"sender_id"`
}

type feishuEventSenderID struct {
	OpenID string `json:"open_id"`
}

type feishuEventMessage struct {
	MessageID   string `json:"message_id"`
	MessageType string `json:"message_type"`
	Content     string `json:"content"`
}

// newFeishuListener 用最小飞书协议客户端构建长连接监听器。
func newFeishuListener(deps ListenerDeps) FeishuListener {
	return newFeishuListenerWithConfig(deps, feishuClientConfig{})
}

func newFeishuListenerWithConfig(deps ListenerDeps, config feishuClientConfig) FeishuListener {
	if config.apiBaseURL == "" {
		config.apiBaseURL = feishuAPIBaseURL
	}
	if config.httpClient == nil {
		config.httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	if config.dialer == nil {
		config.dialer = &websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	}
	if deps.Logger == nil {
		deps.Logger = zap.NewNop()
	}
	httpClient := newFeishuHTTPClient(deps.AppID, deps.AppSecret, config.apiBaseURL, config.httpClient)
	return &feishuListener{
		deps: deps,
		http: httpClient,
		ws: &feishuWSClient{
			appID:      deps.AppID,
			appSecret:  deps.AppSecret,
			baseURL:    config.apiBaseURL,
			httpClient: config.httpClient,
			dialer:     config.dialer,
			logger:     deps.Logger,
			onEvent:    nil,
		},
	}
}

func (l *feishuListener) Start(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("飞书渠道 %s 启动上下文为空", l.deps.ChannelID)
	}
	if l.deps.AppID == "" || l.deps.AppSecret == "" {
		return fmt.Errorf("飞书渠道 %s 缺少 AppID 或 AppSecret", l.deps.ChannelID)
	}
	runCtx, cancel := context.WithCancel(ctx)
	l.mu.Lock()
	l.cancel = cancel
	l.ws.onEvent = l.handleEventPayload
	l.ws.onConnect = func(conn *websocket.Conn) {
		l.mu.Lock()
		l.conn = conn
		l.mu.Unlock()
	}
	l.mu.Unlock()
	defer func() {
		cancel()
		l.mu.Lock()
		l.cancel = nil
		l.conn = nil
		l.mu.Unlock()
	}()
	if err := l.ws.Start(runCtx); err != nil {
		return fmt.Errorf("start feishu ws: %w", err)
	}
	return nil
}

func (l *feishuListener) Stop() {
	l.mu.Lock()
	cancel := l.cancel
	conn := l.conn
	l.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if conn != nil {
		_ = conn.Close()
	}
}

func (l *feishuListener) handleEventPayload(payload []byte) {
	var envelope feishuEventEnvelope
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return
	}
	if envelope.Header.EventType != feishuMessageReceiveV1 {
		return
	}
	l.handleEvent(&feishuMessageEvent{Event: envelope.Event})
}

// handleEvent 提取发送者与文本，转交指令处理并回复；解析失败只记日志不中断连接。
func (l *feishuListener) handleEvent(event *feishuMessageEvent) {
	if event == nil || event.Event == nil || event.Event.Message == nil || event.Event.Sender == nil {
		return
	}
	// 忽略机器人自身消息，防自答回路。
	if event.Event.Sender.SenderType == "bot" {
		return
	}
	if event.Event.Message.MessageType != "text" {
		return
	}
	openID := ""
	if event.Event.Sender.SenderID != nil {
		openID = event.Event.Sender.SenderID.OpenID
	}
	if openID == "" {
		return
	}
	text := extractTextContent(&event.Event.Message.Content)
	if text == "" || l.deps.OnMessage == nil {
		return
	}
	reply := l.deps.OnMessage(openID, text)
	if reply == "" || event.Event.Message.MessageID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := l.http.Reply(ctx, event.Event.Message.MessageID, reply); err != nil {
		l.deps.Logger.Warn("remote.reply_failed", zap.String("channel_id", l.deps.ChannelID), zap.String("error_type", fmt.Sprintf("%T", err)))
	}
}

// extractTextContent 从飞书消息 content JSON 中取 text 字段。
func extractTextContent(content *string) string {
	if content == nil {
		return ""
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(*content), &body); err != nil {
		return ""
	}
	return strings.TrimSpace(body.Text)
}

type feishuHTTPClient struct {
	appID      string
	appSecret  string
	baseURL    string
	httpClient *http.Client

	mu          sync.Mutex
	token       string
	tokenExpiry time.Time
}

func newFeishuHTTPClient(appID, appSecret, baseURL string, httpClient *http.Client) *feishuHTTPClient {
	if baseURL == "" {
		baseURL = feishuAPIBaseURL
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &feishuHTTPClient{appID: appID, appSecret: appSecret, baseURL: baseURL, httpClient: httpClient}
}

func (c *feishuHTTPClient) Reply(ctx context.Context, messageID, text string) error {
	if messageID == "" {
		return fmt.Errorf("feishu message id is empty")
	}
	content, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return fmt.Errorf("marshal reply content: %w", err)
	}
	body, err := json.Marshal(struct {
		MsgType string `json:"msg_type"`
		Content string `json:"content"`
	}{MsgType: "text", Content: string(content)})
	if err != nil {
		return fmt.Errorf("marshal reply body: %w", err)
	}
	endpoint := c.baseURL + "/open-apis/im/v1/messages/" + url.PathEscape(messageID) + "/reply"
	for attempt := 0; attempt < 2; attempt++ {
		token, err := c.tenantAccessToken(ctx)
		if err != nil {
			return fmt.Errorf("get tenant access token: %w", err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("build reply request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		response, err := c.httpClient.Do(req)
		if err != nil {
			return fmt.Errorf("reply message: %w", err)
		}
		payload, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		_ = response.Body.Close()
		if readErr != nil {
			return fmt.Errorf("read reply response: %w", readErr)
		}
		if response.StatusCode != http.StatusOK {
			return &feishuHTTPError{StatusCode: response.StatusCode}
		}
		var result struct {
			Code int `json:"code"`
		}
		if err := json.Unmarshal(payload, &result); err != nil {
			return fmt.Errorf("decode reply response: %w", err)
		}
		if result.Code == 0 {
			return nil
		}
		if result.Code == 99991663 || result.Code == 99991671 {
			c.invalidateToken()
			continue
		}
		return &feishuAPIError{Code: result.Code}
	}
	return fmt.Errorf("reply message failed after token refresh")
}

func (c *feishuHTTPClient) tenantAccessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Now().Before(c.tokenExpiry) {
		return c.token, nil
	}
	body, err := json.Marshal(struct {
		AppID     string `json:"app_id"`
		AppSecret string `json:"app_secret"`
	}{AppID: c.appID, AppSecret: c.appSecret})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/open-apis/auth/v3/tenant_access_token/internal", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "walle-feishu")
	response, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if response.StatusCode != http.StatusOK {
		return "", &feishuHTTPError{StatusCode: response.StatusCode}
	}
	var result struct {
		Code   int    `json:"code"`
		Token  string `json:"tenant_access_token"`
		Expire int64  `json:"expire"`
	}
	if err := json.Unmarshal(payload, &result); err != nil {
		return "", err
	}
	if result.Code != 0 {
		return "", &feishuAPIError{Code: result.Code}
	}
	if result.Token == "" {
		return "", fmt.Errorf("feishu tenant access token is empty")
	}
	ttl := time.Duration(result.Expire) * time.Second
	if ttl > 3*time.Minute {
		ttl -= 3 * time.Minute
	} else if ttl > 0 {
		ttl /= 2
	} else {
		ttl = time.Minute
	}
	c.token = result.Token
	c.tokenExpiry = time.Now().Add(ttl)
	return c.token, nil
}

func (c *feishuHTTPClient) invalidateToken() {
	c.mu.Lock()
	c.token = ""
	c.tokenExpiry = time.Time{}
	c.mu.Unlock()
}
