package remote

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"go.uber.org/zap"
)

func TestFeishuFrameRoundTrip(t *testing.T) {
	want := feishuFrame{
		SeqID:           11,
		LogID:           22,
		Service:         33,
		Method:          1,
		Headers:         []feishuHeader{{Key: "type", Value: "event"}, {Key: "message_id", Value: "m_1"}},
		PayloadEncoding: "json",
		PayloadType:     "event",
		Payload:         []byte(`{"hello":"world"}`),
		LogIDNew:        "log-new",
	}
	encoded, err := marshalFeishuFrame(want)
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	got, err := unmarshalFeishuFrame(encoded)
	if err != nil {
		t.Fatalf("unmarshal frame: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("frame round trip = %#v, want %#v", got, want)
	}
}

func TestFeishuFrameRejectsMissingRequiredFields(t *testing.T) {
	if _, err := unmarshalFeishuFrame(nil); err == nil {
		t.Fatal("empty frame accepted, want required-field error")
	}
}

func TestFeishuFragmentAssemblerOrdersAndCombines(t *testing.T) {
	assembler := newFeishuFragmentAssembler()
	if got := assembler.Add("m_1", 2, 1, []byte("world")); got != nil {
		t.Fatalf("first fragment = %q, want nil", got)
	}
	if got := assembler.Add("m_1", 2, 0, []byte("hello ")); string(got) != "hello world" {
		t.Fatalf("combined payload = %q, want %q", got, "hello world")
	}
}

func TestFeishuWSClientHandlesEventAndAck(t *testing.T) {
	eventPayload := []byte(`{"header":{"event_type":"im.message.receive_v1"},"event":{"sender":{"sender_type":"user","sender_id":{"open_id":"ou_1"}},"message":{"message_id":"m_1","message_type":"text","content":"{\"text\":\"hello\"}"}}}`)
	events := make(chan []byte, 1)
	serverErr := make(chan error, 1)

	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/callback/ws/endpoint":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"URL":"` + wsTestURL(server.URL, "/ws?service_id=7") + `","ClientConfig":{"ReconnectCount":-1,"ReconnectInterval":1,"ReconnectNonce":0,"PingInterval":120}}}`))
		case "/ws":
			upgrader := websocket.Upgrader{}
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				serverErr <- err
				return
			}
			defer conn.Close()
			_, payload, err := conn.ReadMessage()
			if err != nil {
				serverErr <- err
				return
			}
			ping, err := unmarshalFeishuFrame(payload)
			if err != nil {
				serverErr <- err
				return
			}
			if ping.Method != 0 || ping.Service != 7 || feishuHeaderValue(ping.Headers, "type") != "ping" {
				serverErr <- errors.New("first frame is not the expected ping")
				return
			}
			frame := feishuFrame{
				SeqID:   1,
				LogID:   2,
				Service: 7,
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
			_, ackPayload, err := conn.ReadMessage()
			if err != nil {
				serverErr <- err
				return
			}
			ack, err := unmarshalFeishuFrame(ackPayload)
			if err != nil {
				serverErr <- err
				return
			}
			if ack.Method != 1 || feishuHeaderValue(ack.Headers, "message_id") != "m_1" {
				serverErr <- errors.New("ack frame lost event identity")
				return
			}
			var response struct {
				Code int `json:"code"`
			}
			if err := json.Unmarshal(ack.Payload, &response); err != nil || response.Code != http.StatusOK {
				serverErr <- errors.New("ack payload is not HTTP 200")
				return
			}
			serverErr <- nil
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := &feishuWSClient{
		appID:      "app-id",
		appSecret:  "app-secret",
		baseURL:    server.URL,
		httpClient: server.Client(),
		dialer:     &websocket.Dialer{},
		onEvent:    func(payload []byte) { events <- payload },
		logger:     zap.NewNop(),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- client.Start(ctx) }()

	select {
	case got := <-events:
		if string(got) != string(eventPayload) {
			t.Fatalf("event payload = %s, want %s", got, eventPayload)
		}
	case err := <-serverErr:
		t.Fatalf("server: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for event")
	}
	select {
	case err := <-serverErr:
		if err != nil {
			t.Fatalf("server: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ack")
	}
	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Start error = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Start did not stop after cancellation")
	}
}

func TestFeishuWSClientReconnects(t *testing.T) {
	var connections atomic.Int32
	secondPing := make(chan struct{}, 1)
	serverErr := make(chan error, 1)

	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/callback/ws/endpoint":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"URL":"` + wsTestURL(server.URL, "/ws?service_id=9") + `","ClientConfig":{"ReconnectCount":1,"ReconnectInterval":0,"ReconnectNonce":0,"PingInterval":120}}}`))
		case "/ws":
			upgrader := websocket.Upgrader{}
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				serverErr <- err
				return
			}
			defer conn.Close()
			_, _, err = conn.ReadMessage()
			if err != nil {
				serverErr <- err
				return
			}
			if connections.Add(1) == 1 {
				return
			}
			secondPing <- struct{}{}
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

	client := &feishuWSClient{
		appID:      "app-id",
		appSecret:  "app-secret",
		baseURL:    server.URL,
		httpClient: server.Client(),
		dialer:     &websocket.Dialer{},
		logger:     zap.NewNop(),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- client.Start(ctx) }()

	select {
	case <-secondPing:
	case err := <-serverErr:
		t.Fatalf("server: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for reconnect ping")
	}
	if got := connections.Load(); got != 2 {
		t.Fatalf("connections = %d, want 2", got)
	}
	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Start error = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Start did not stop after cancellation")
	}
}

func TestFeishuWSClientDoesNotRetryAuthFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":403,"msg":"forbidden"}`))
	}))
	defer server.Close()
	client := &feishuWSClient{
		appID:      "app-id",
		appSecret:  "app-secret",
		baseURL:    server.URL,
		httpClient: server.Client(),
		dialer:     &websocket.Dialer{},
		logger:     zap.NewNop(),
	}
	_, _, _, err := client.connectOnce(context.Background())
	if err == nil {
		t.Fatal("auth failure accepted")
	}
	if isRetryableFeishuError(err) {
		t.Fatalf("auth failure is retryable: %v", err)
	}
}

func wsTestURL(base, path string) string {
	return "ws" + strings.TrimPrefix(base, "http") + path
}
