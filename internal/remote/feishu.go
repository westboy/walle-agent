package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkdispatcher "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"

	"go.uber.org/zap"
)

// FeishuListener 飞书事件订阅长连接 inbound 监听器（SDK 主动出站，无需公网落地）。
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

type feishuListener struct {
	deps ListenerDeps
	ws   *larkws.Client
	cli  *lark.Client
}

// newFeishuListener 用飞书官方 SDK 构建长连接监听器（main.go 装配时经 Deps 注入）。
func newFeishuListener(deps ListenerDeps) FeishuListener {
	return &feishuListener{deps: deps}
}

func (l *feishuListener) Start(ctx context.Context) error {
	if l.deps.AppID == "" || l.deps.AppSecret == "" {
		return fmt.Errorf("飞书渠道 %s 缺少 AppID 或 AppSecret", l.deps.ChannelID)
	}
	l.cli = lark.NewClient(l.deps.AppID, l.deps.AppSecret)
	handler := larkdispatcher.NewEventDispatcher("", "").
		OnP2MessageReceiveV1(func(_ context.Context, ev *larkim.P2MessageReceiveV1) error {
			l.handleEvent(ev)
			return nil
		})
	l.ws = larkws.NewClient(l.deps.AppID, l.deps.AppSecret,
		larkws.WithEventHandler(handler),
		larkws.WithLogLevel(larkcore.LogLevelError))
	if err := l.ws.Start(ctx); err != nil {
		return fmt.Errorf("start feishu ws: %w", err)
	}
	return nil
}

func (l *feishuListener) Stop() {
	if l.ws != nil {
		l.ws.Close()
	}
}

// handleEvent 提取发送者与文本，转交指令处理并回复；解析失败只记日志不中断连接。
func (l *feishuListener) handleEvent(ev *larkim.P2MessageReceiveV1) {
	if ev == nil || ev.Event == nil || ev.Event.Message == nil || ev.Event.Sender == nil {
		return
	}
	// 忽略机器人自身消息，防自答回路。
	if ev.Event.Sender.SenderType != nil && *ev.Event.Sender.SenderType == "bot" {
		return
	}
	if ev.Event.Message.MessageType == nil || *ev.Event.Message.MessageType != "text" {
		return
	}
	openID := ""
	if ev.Event.Sender.SenderId != nil && ev.Event.Sender.SenderId.OpenId != nil {
		openID = *ev.Event.Sender.SenderId.OpenId
	}
	if openID == "" {
		return
	}
	text := extractTextContent(ev.Event.Message.Content)
	if text == "" {
		return
	}
	reply := l.deps.OnMessage(openID, text)
	if reply == "" {
		return
	}
	if ev.Event.Message.MessageId == nil {
		return
	}
	if err := l.reply(*ev.Event.Message.MessageId, reply); err != nil {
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

// reply 以文本消息回复指定消息。
func (l *feishuListener) reply(messageID, text string) error {
	if l.cli == nil {
		return fmt.Errorf("feishu client not initialized")
	}
	content, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return fmt.Errorf("marshal reply content: %w", err)
	}
	req := larkim.NewReplyMessageReqBuilder().
		MessageId(messageID).
		Body(&larkim.ReplyMessageReqBody{
			MsgType: strPtr("text"),
			Content: strPtr(string(content)),
		}).
		Build()
	resp, err := l.cli.Im.Message.Reply(context.Background(), req)
	if err != nil {
		return fmt.Errorf("reply message: %w", err)
	}
	if !resp.Success() {
		return fmt.Errorf("reply message api error: code=%d msg=%s", resp.Code, resp.Msg)
	}
	return nil
}

func strPtr(s string) *string { return &s }
