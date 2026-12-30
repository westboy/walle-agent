package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestValidateDebugEndpoint(t *testing.T) {
	valid := []string{
		"ws://127.0.0.1:9222/devtools/browser/browser-id",
		"ws://localhost:9222/devtools/browser/browser-id",
		"ws://[::1]:9222/devtools/browser/browser-id",
	}
	for _, endpoint := range valid {
		if err := validateDebugEndpoint(endpoint); err != nil {
			t.Fatalf("validate %q: %v", endpoint, err)
		}
	}
	invalid := []string{
		"http://127.0.0.1:9222/devtools/browser/id",
		"ws://example.com/devtools/browser/id",
		"ws://user:pass@127.0.0.1:9222/devtools/browser/id",
		"ws://127.0.0.1:9222/devtools/browser/id?token=secret",
		"ws://127.0.0.1:9222/devtools/page/id",
		"ws://127.0.0.1:9222/devtools/browser/",
	}
	for _, endpoint := range invalid {
		if err := validateDebugEndpoint(endpoint); err == nil {
			t.Fatalf("validate %q: expected error", endpoint)
		}
	}
}

func TestWebsocketCDPCallHandlesEventBeforeResponse(t *testing.T) {
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var request struct {
			ID     uint64 `json:"id"`
			Method string `json:"method"`
		}
		if err := conn.ReadJSON(&request); err != nil {
			return
		}
		_ = conn.WriteJSON(map[string]any{"method": "Runtime.event", "params": map[string]any{}})
		_ = conn.WriteJSON(map[string]any{
			"id": request.ID,
			"result": map[string]any{
				"protocolVersion": "1.3",
				"product":         "Chrome/Test",
			},
		})
	}))
	defer server.Close()

	endpoint := "ws" + strings.TrimPrefix(server.URL, "http") + "/devtools/browser/test-id"
	conn, err := dialCDP(context.Background(), endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var version browserVersion
	if err := conn.Call(ctx, "Browser.getVersion", map[string]any{}, &version); err != nil {
		t.Fatal(err)
	}
	if version.Product != "Chrome/Test" || version.ProtocolVersion != "1.3" {
		t.Fatalf("version = %+v", version)
	}
}

func TestWebsocketCDPCallReturnsProtocolError(t *testing.T) {
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var request struct {
			ID uint64 `json:"id"`
		}
		if err := conn.ReadJSON(&request); err != nil {
			return
		}
		_ = conn.WriteJSON(map[string]any{
			"id":    request.ID,
			"error": map[string]any{"code": -32601, "message": "method not found"},
		})
	}))
	defer server.Close()

	endpoint := "ws" + strings.TrimPrefix(server.URL, "http") + "/devtools/browser/test-id"
	conn, err := dialCDP(context.Background(), endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	err = conn.Call(context.Background(), "Unknown.method", map[string]any{}, nil)
	if err == nil || !strings.Contains(err.Error(), "-32601") {
		t.Fatalf("error = %v, want CDP protocol error", err)
	}
}
