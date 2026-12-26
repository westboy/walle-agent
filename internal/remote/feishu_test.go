package remote

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"go.uber.org/zap"
)

func TestExtractTextContent(t *testing.T) {
	tests := []struct {
		name    string
		content *string
		want    string
	}{
		{name: "nil"},
		{name: "invalid json", content: feishuTestString("{")},
		{name: "trim text", content: feishuTestString(`{"text":"  hello \n"}`), want: "hello"},
		{name: "missing text", content: feishuTestString(`{"image_key":"img"}`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extractTextContent(tt.content); got != tt.want {
				t.Fatalf("extractTextContent() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFeishuListenerFiltersEvents(t *testing.T) {
	called := false
	listener := &feishuListener{deps: ListenerDeps{OnMessage: func(openID, text string) string {
		called = true
		return "unexpected"
	}}}
	tests := []*feishuMessageEvent{
		nil,
		{},
		{Event: &feishuMessageEventData{Sender: &feishuEventSender{SenderType: "bot"}, Message: &feishuEventMessage{MessageType: "text", Content: `{"text":"hello"}`}}},
		{Event: &feishuMessageEventData{Sender: &feishuEventSender{SenderType: "user", SenderID: &feishuEventSenderID{OpenID: "ou_1"}}, Message: &feishuEventMessage{MessageType: "image", Content: `{"text":"hello"}`}}},
		{Event: &feishuMessageEventData{Sender: &feishuEventSender{SenderType: "user", SenderID: &feishuEventSenderID{OpenID: "ou_1"}}, Message: &feishuEventMessage{MessageType: "text", Content: `{"text":" "}`}}},
	}
	for _, event := range tests {
		listener.handleEvent(event)
	}
	if called {
		t.Fatal("filtered event reached OnMessage")
	}
}

func TestFeishuListenerStartReceivesAndReplies(t *testing.T) {
	messageCh := make(chan string, 1)
	replyCh := make(chan string, 1)
	serverErr := make(chan error, 1)

	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			var body struct {
				AppID     string `json:"app_id"`
				AppSecret string `json:"app_secret"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				serverErr <- err
				return
			}
			if body.AppID != "app-id" || body.AppSecret != "app-secret" {
				serverErr <- errors.New("token request credentials mismatch")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"tenant-token","expire":7200}`))
		case "/open-apis/im/v1/messages/m_1/reply":
			if got := r.Header.Get("Authorization"); got != "Bearer tenant-token" {
				serverErr <- errors.New("reply authorization mismatch")
				return
			}
			var body struct {
				MsgType string `json:"msg_type"`
				Content string `json:"content"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				serverErr <- err
				return
			}
			if body.MsgType != "text" {
				serverErr <- errors.New("reply msg_type mismatch")
				return
			}
			var content struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal([]byte(body.Content), &content); err != nil {
				serverErr <- err
				return
			}
			replyCh <- content.Text
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"msg":"success"}`))
		case "/callback/ws/endpoint":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"URL":"` + wsTestURL(server.URL, "/ws?service_id=5") + `","ClientConfig":{"ReconnectCount":-1,"ReconnectInterval":1,"ReconnectNonce":0,"PingInterval":120}}}`))
		case "/ws":
			upgrader := websocket.Upgrader{}
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				serverErr <- err
				return
			}
			defer conn.Close()
			if _, _, err := conn.ReadMessage(); err != nil {
				serverErr <- err
				return
			}
			eventPayload := []byte(`{"header":{"event_type":"im.message.receive_v1"},"event":{"sender":{"sender_type":"user","sender_id":{"open_id":"ou_1"}},"message":{"message_id":"m_1","message_type":"text","content":"{\"text\":\" hello \"}"}}}`)
			frame := feishuFrame{
				SeqID:   1,
				LogID:   2,
				Service: 5,
				Method:  1,
				Headers: []feishuHeader{
					{Key: "type", Value: "event"},
					{Key: "message_id", Value: "m_1"},
					{Key: "sum", Value: "1"},
					{Key: "seq", Value: "0"},
				},
				Payload: eventPayload,
			}
			encoded, err := marshalFeishuFrame(frame)
			if err != nil {
				serverErr <- err
				return
			}
			if err := conn.WriteMessage(websocket.BinaryMessage, encoded); err != nil {
				serverErr <- err
				return
			}
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	listener := newFeishuListenerWithConfig(ListenerDeps{
		Logger:    zap.NewNop(),
		ChannelID: "feishu-test",
		AppID:     "app-id",
		AppSecret: "app-secret",
		OnMessage: func(openID, text string) string {
			messageCh <- openID + ":" + text
			return "pong"
		},
	}, feishuClientConfig{
		apiBaseURL: server.URL,
		httpClient: server.Client(),
		dialer:     &websocket.Dialer{},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- listener.Start(ctx) }()

	select {
	case got := <-messageCh:
		if got != "ou_1:hello" {
			t.Fatalf("message = %q, want %q", got, "ou_1:hello")
		}
	case err := <-serverErr:
		t.Fatalf("server: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for inbound message")
	}
	select {
	case got := <-replyCh:
		if got != "pong" {
			t.Fatalf("reply = %q, want pong", got)
		}
	case err := <-serverErr:
		t.Fatalf("server: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for reply")
	}
	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Start error = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("listener did not stop after cancellation")
	}
}

func feishuTestString(value string) *string { return &value }

func TestFeishuReplyPathEscapesMessageID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"tenant-token","expire":7200}`))
			return
		}
		if !strings.HasSuffix(r.URL.EscapedPath(), "/m_1%2Fchild/reply") {
			t.Errorf("reply path = %s", r.URL.EscapedPath())
		}
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	defer server.Close()
	client := newFeishuHTTPClient("app-id", "app-secret", server.URL, server.Client())
	if err := client.Reply(context.Background(), "m_1/child", "pong"); err != nil {
		t.Fatalf("Reply: %v", err)
	}
}

func TestFeishuHTTPReplyRefreshesInvalidToken(t *testing.T) {
	var tokenCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			call := tokenCalls.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"token-` + strconv.Itoa(int(call)) + `","expire":7200}`))
			return
		}
		if r.Header.Get("Authorization") == "Bearer token-1" {
			_, _ = w.Write([]byte(`{"code":99991663}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer token-2" {
			t.Errorf("authorization = %q, want refreshed token", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	defer server.Close()
	client := newFeishuHTTPClient("app-id", "app-secret", server.URL, server.Client())
	if err := client.Reply(context.Background(), "m_1", "pong"); err != nil {
		t.Fatalf("Reply: %v", err)
	}
	if got := tokenCalls.Load(); got != 2 {
		t.Fatalf("token calls = %d, want 2", got)
	}
}
