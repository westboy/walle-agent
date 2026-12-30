package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	cdpHandshakeTimeout = 5 * time.Second
	cdpCallTimeout      = 20 * time.Second
)

type cdpConnection interface {
	Call(context.Context, string, any, any) error
	CallSession(context.Context, string, string, any, any) error
	Close() error
}

type cdpDialer func(context.Context, string) (cdpConnection, error)

type browserVersion struct {
	ProtocolVersion string `json:"protocolVersion"`
	Product         string `json:"product"`
	Revision        string `json:"revision"`
	UserAgent       string `json:"userAgent"`
	JSVersion       string `json:"jsVersion"`
}

func dialCDP(ctx context.Context, endpoint string) (cdpConnection, error) {
	if err := validateDebugEndpoint(endpoint); err != nil {
		return nil, newBrowserError(ErrConnectFailed, "browser_endpoint_rejected", "浏览器调试端点未通过安全校验", err)
	}
	dialer := websocket.Dialer{
		HandshakeTimeout: cdpHandshakeTimeout,
		Proxy:            nil,
	}
	conn, response, err := dialer.DialContext(ctx, endpoint, nil)
	if response != nil && response.Body != nil {
		_ = response.Body.Close()
	}
	if err != nil {
		return nil, newBrowserError(ErrConnectFailed, "browser_connect_failed", "无法连接受管浏览器", err)
	}
	return &websocketCDP{conn: conn}, nil
}

func validateDebugEndpoint(endpoint string) error {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return fmt.Errorf("invalid debug endpoint: %w", err)
	}
	if parsed.Scheme != "ws" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("debug endpoint must be a plain ws URL")
	}
	switch parsed.Hostname() {
	case "127.0.0.1", "localhost", "::1":
	default:
		return fmt.Errorf("debug endpoint host is not loopback")
	}
	if !strings.HasPrefix(parsed.Path, "/devtools/browser/") || strings.TrimPrefix(parsed.Path, "/devtools/browser/") == "" {
		return fmt.Errorf("debug endpoint path is not a browser endpoint")
	}
	return nil
}

type websocketCDP struct {
	mu     sync.Mutex
	conn   *websocket.Conn
	nextID uint64
}

func (c *websocketCDP) Call(ctx context.Context, method string, params, result any) error {
	return c.call(ctx, "", method, params, result)
}

// CallSession 在已附着 Target 的 CDP 会话中调用页面域命令。
func (c *websocketCDP) CallSession(ctx context.Context, sessionID, method string, params, result any) error {
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("CDP session id is required")
	}
	return c.call(ctx, sessionID, method, params, result)
}

func (c *websocketCDP) call(ctx context.Context, sessionID, method string, params, result any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	c.nextID++
	id := c.nextID
	payload := struct {
		ID        uint64 `json:"id"`
		Method    string `json:"method"`
		SessionID string `json:"sessionId,omitempty"`
		Params    any    `json:"params,omitempty"`
	}{ID: id, Method: method, SessionID: sessionID, Params: params}

	deadline := time.Now().Add(cdpCallTimeout)
	if contextDeadline, ok := ctx.Deadline(); ok && contextDeadline.Before(deadline) {
		deadline = contextDeadline
	}
	if err := c.conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	if err := c.conn.WriteJSON(payload); err != nil {
		return err
	}
	if err := c.conn.SetReadDeadline(deadline); err != nil {
		return err
	}

	stopCancel := context.AfterFunc(ctx, func() {
		_ = c.conn.UnderlyingConn().Close()
	})
	defer stopCancel()

	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		var message struct {
			ID     uint64          `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &message); err != nil {
			return fmt.Errorf("decode CDP response: %w", err)
		}
		if message.ID == 0 {
			continue
		}
		if message.ID != id {
			continue
		}
		if message.Error != nil {
			return fmt.Errorf("CDP %s failed (%d): %s", method, message.Error.Code, message.Error.Message)
		}
		if result != nil && len(message.Result) > 0 {
			if err := json.Unmarshal(message.Result, result); err != nil {
				return fmt.Errorf("decode CDP result: %w", err)
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return nil
	}
}

func (c *websocketCDP) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn.Close()
}
