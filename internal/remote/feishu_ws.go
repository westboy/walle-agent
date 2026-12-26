package remote

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"go.uber.org/zap"
)

const (
	feishuAPIBaseURL       = "https://open.feishu.cn"
	feishuWSEndpointPath   = "/callback/ws/endpoint"
	feishuMessageReceiveV1 = "im.message.receive_v1"

	feishuDefaultPingInterval = 2 * time.Minute
	feishuPongGracePeriod     = 5 * time.Second
	feishuWriteTimeout        = 10 * time.Second
	feishuMaxFrameBytes       = 4 << 20
	feishuMaxFragments        = 128
	feishuFragmentTTL         = 5 * time.Second
)

var errFeishuProtocol = errors.New("feishu protocol error")

type feishuHeader struct {
	Key   string
	Value string
}

type feishuFrame struct {
	SeqID           uint64
	LogID           uint64
	Service         int32
	Method          int32
	Headers         []feishuHeader
	PayloadEncoding string
	PayloadType     string
	Payload         []byte
	LogIDNew        string
}

type feishuServerConfig struct {
	ReconnectCount    int `json:"ReconnectCount,omitempty"`
	ReconnectInterval int `json:"ReconnectInterval,omitempty"`
	ReconnectNonce    int `json:"ReconnectNonce,omitempty"`
	PingInterval      int `json:"PingInterval,omitempty"`
}

type feishuEndpointResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data *struct {
		URL          string              `json:"URL"`
		ClientConfig *feishuServerConfig `json:"ClientConfig"`
	} `json:"data"`
}

type feishuWSConfig struct {
	reconnectCount    int
	reconnectInterval time.Duration
	reconnectNonce    time.Duration
	pingInterval      time.Duration
}

func defaultFeishuWSConfig() feishuWSConfig {
	return feishuWSConfig{
		reconnectCount:    -1,
		reconnectInterval: 2 * time.Minute,
		reconnectNonce:    30 * time.Second,
		pingInterval:      feishuDefaultPingInterval,
	}
}

func feishuWSConfigFromServer(value *feishuServerConfig) feishuWSConfig {
	config := defaultFeishuWSConfig()
	if value == nil {
		return config
	}
	config.reconnectCount = value.ReconnectCount
	if value.ReconnectInterval >= 0 {
		config.reconnectInterval = time.Duration(value.ReconnectInterval) * time.Second
	}
	if value.ReconnectNonce >= 0 {
		config.reconnectNonce = time.Duration(value.ReconnectNonce) * time.Second
	}
	if value.PingInterval > 0 {
		config.pingInterval = time.Duration(value.PingInterval) * time.Second
	}
	return config
}

type feishuWSClient struct {
	appID      string
	appSecret  string
	baseURL    string
	httpClient *http.Client
	dialer     *websocket.Dialer
	onEvent    func([]byte)
	onConnect  func(*websocket.Conn)
	logger     *zap.Logger

	configMu   sync.RWMutex
	config     feishuWSConfig
	configured bool
}

func (c *feishuWSClient) Start(ctx context.Context) error {
	if ctx == nil {
		return errors.New("feishu websocket context is nil")
	}
	if c.httpClient == nil {
		c.httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	if c.dialer == nil {
		c.dialer = &websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	}
	if c.logger == nil {
		c.logger = zap.NewNop()
	}

	retries := 0
	var lastErr error
	for {
		conn, config, serviceID, err := c.connectOnce(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !isRetryableFeishuError(err) {
				return err
			}
			lastErr = err
			c.logReconnect(retries+1, err)
			if !c.waitBeforeReconnect(ctx, retries, config) {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return fmt.Errorf("feishu websocket reconnect exhausted after %d retries: %w", retries, lastErr)
			}
			retries++
			continue
		}

		c.applyConfig(config)
		if c.onConnect != nil {
			c.onConnect(conn)
		}
		err = c.runConnection(ctx, conn, serviceID)
		if c.onConnect != nil {
			c.onConnect(nil)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil && !isRetryableFeishuError(err) {
			return err
		}
		lastErr = err
		c.logReconnect(retries+1, err)
		if !c.waitBeforeReconnect(ctx, retries, config) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("feishu websocket reconnect exhausted after %d retries: %w", retries, lastErr)
		}
		retries++
	}
}

func (c *feishuWSClient) connectOnce(ctx context.Context) (*websocket.Conn, feishuWSConfig, int64, error) {
	config := defaultFeishuWSConfig()
	rawURL, serverConfig, err := c.fetchEndpoint(ctx)
	if err != nil {
		return nil, config, 0, err
	}
	config = feishuWSConfigFromServer(serverConfig)
	endpoint, err := url.Parse(rawURL)
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "ws" && endpoint.Scheme != "wss") {
		return nil, config, 0, fmt.Errorf("%w: invalid websocket endpoint", errFeishuProtocol)
	}

	conn, response, err := c.dialer.DialContext(ctx, rawURL, nil)
	if response != nil && response.Body != nil {
		_ = response.Body.Close()
	}
	if err != nil {
		if response != nil {
			status := response.StatusCode
			if rawStatus := response.Header.Get("Handshake-Status"); rawStatus != "" {
				if parsed, parseErr := strconv.Atoi(rawStatus); parseErr == nil {
					status = parsed
				}
			}
			return nil, config, 0, &feishuHTTPError{StatusCode: status}
		}
		return nil, config, 0, err
	}
	if conn == nil {
		return nil, config, 0, fmt.Errorf("%w: nil websocket connection", errFeishuProtocol)
	}
	conn.SetReadLimit(feishuMaxFrameBytes)
	serviceID, _ := strconv.ParseInt(endpoint.Query().Get("service_id"), 10, 32)
	return conn, config, serviceID, nil
}

func (c *feishuWSClient) fetchEndpoint(ctx context.Context) (string, *feishuServerConfig, error) {
	baseURL := c.baseURL
	if baseURL == "" {
		baseURL = feishuAPIBaseURL
	}
	body, err := json.Marshal(struct {
		AppID     string `json:"AppID"`
		AppSecret string `json:"AppSecret"`
	}{AppID: c.appID, AppSecret: c.appSecret})
	if err != nil {
		return "", nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+feishuWSEndpointPath, bytes.NewReader(body))
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("locale", "zh")
	req.Header.Set("User-Agent", "walle-feishu")

	client := c.httpClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	response, err := client.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return "", nil, err
	}
	if response.StatusCode != http.StatusOK {
		return "", nil, &feishuHTTPError{StatusCode: response.StatusCode}
	}
	var endpoint feishuEndpointResponse
	if err := json.Unmarshal(payload, &endpoint); err != nil {
		return "", nil, fmt.Errorf("%w: decode endpoint response", errFeishuProtocol)
	}
	if endpoint.Code != 0 {
		return "", nil, &feishuAPIError{Code: endpoint.Code}
	}
	if endpoint.Data == nil || endpoint.Data.URL == "" {
		return "", nil, fmt.Errorf("%w: endpoint response missing URL", errFeishuProtocol)
	}
	return endpoint.Data.URL, endpoint.Data.ClientConfig, nil
}

func (c *feishuWSClient) runConnection(ctx context.Context, conn *websocket.Conn, serviceID int64) error {
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()
	sessionCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	pingDone := make(chan struct{})
	go func() {
		defer close(pingDone)
		c.pingLoop(sessionCtx, conn, serviceID)
	}()

	err := c.readLoop(sessionCtx, conn)
	cancel()
	_ = conn.Close()
	<-pingDone
	return err
}

func (c *feishuWSClient) pingLoop(ctx context.Context, conn *websocket.Conn, serviceID int64) {
	for {
		if ctx.Err() != nil {
			return
		}
		if err := c.writePing(conn, serviceID); err != nil {
			_ = conn.Close()
			return
		}
		interval := c.snapshotConfig().pingInterval
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (c *feishuWSClient) writePing(conn *websocket.Conn, serviceID int64) error {
	frame := feishuFrame{
		Service: int32(serviceID),
		Method:  0,
		Headers: []feishuHeader{{Key: "type", Value: "ping"}},
	}
	payload, err := marshalFeishuFrame(frame)
	if err != nil {
		return err
	}
	return writeFeishuFrame(conn, payload)
}

func (c *feishuWSClient) readLoop(ctx context.Context, conn *websocket.Conn) error {
	fragments := newFeishuFragmentAssembler()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		messageType, payload, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		_ = conn.SetReadDeadline(time.Now().Add(feishuPongWait(c.snapshotConfig().pingInterval)))
		if messageType != websocket.BinaryMessage {
			continue
		}
		frame, err := unmarshalFeishuFrame(payload)
		if err != nil {
			c.logger.Warn("remote.feishu_frame_invalid", zap.String("error_type", fmt.Sprintf("%T", err)))
			continue
		}
		switch frame.Method {
		case 0:
			c.handleControlFrame(conn, frame)
		case 1:
			c.handleDataFrame(conn, fragments, frame)
		}
	}
}

func (c *feishuWSClient) handleControlFrame(conn *websocket.Conn, frame feishuFrame) {
	if feishuHeaderValue(frame.Headers, "type") != "pong" || len(frame.Payload) == 0 {
		return
	}
	var serverConfig feishuServerConfig
	if err := json.Unmarshal(frame.Payload, &serverConfig); err != nil {
		c.logger.Warn("remote.feishu_config_invalid", zap.String("error_type", fmt.Sprintf("%T", err)))
		return
	}
	c.applyConfig(feishuWSConfigFromServer(&serverConfig))
	_ = conn.SetReadDeadline(time.Now().Add(feishuPongWait(c.snapshotConfig().pingInterval)))
}

func (c *feishuWSClient) handleDataFrame(conn *websocket.Conn, fragments *feishuFragmentAssembler, frame feishuFrame) {
	if feishuHeaderValue(frame.Headers, "type") != "event" {
		return
	}
	sum := feishuHeaderInt(frame.Headers, "sum", 1)
	seq := feishuHeaderInt(frame.Headers, "seq", 0)
	messageID := feishuHeaderValue(frame.Headers, "message_id")
	payload := frame.Payload
	if sum > 1 {
		payload = fragments.Add(messageID, sum, seq, frame.Payload)
		if payload == nil {
			return
		}
	}

	startedAt := time.Now()
	if c.onEvent != nil {
		func() {
			defer func() { _ = recover() }()
			c.onEvent(payload)
		}()
	}
	response := struct {
		StatusCode int               `json:"code"`
		Headers    map[string]string `json:"headers"`
		Data       []byte            `json:"data"`
	}{StatusCode: http.StatusOK}
	ackPayload, err := json.Marshal(response)
	if err != nil {
		return
	}
	frame.Payload = ackPayload
	setFeishuHeader(&frame.Headers, "biz_rt", strconv.FormatInt(time.Since(startedAt).Milliseconds(), 10))
	encoded, err := marshalFeishuFrame(frame)
	if err != nil {
		return
	}
	if err := writeFeishuFrame(conn, encoded); err != nil {
		_ = conn.Close()
	}
}

func (c *feishuWSClient) applyConfig(config feishuWSConfig) {
	c.configMu.Lock()
	c.config = config
	c.configured = true
	c.configMu.Unlock()
}

func (c *feishuWSClient) snapshotConfig() feishuWSConfig {
	c.configMu.RLock()
	defer c.configMu.RUnlock()
	if !c.configured {
		return defaultFeishuWSConfig()
	}
	return c.config
}

func (c *feishuWSClient) waitBeforeReconnect(ctx context.Context, retries int, config feishuWSConfig) bool {
	if config.reconnectCount >= 0 && retries >= config.reconnectCount {
		return false
	}
	delay := config.reconnectInterval
	if retries == 0 && config.reconnectNonce > 0 {
		delay = time.Duration(rand.Int63n(int64(config.reconnectNonce)))
	}
	if delay <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (c *feishuWSClient) logReconnect(attempt int, err error) {
	c.logger.Warn("remote.feishu_reconnect", zap.Int("attempt", attempt), zap.String("error_type", fmt.Sprintf("%T", err)))
}

func feishuPongWait(interval time.Duration) time.Duration {
	return 2*interval + feishuPongGracePeriod
}

func writeFeishuFrame(conn *websocket.Conn, payload []byte) error {
	_ = conn.SetWriteDeadline(time.Now().Add(feishuWriteTimeout))
	return conn.WriteMessage(websocket.BinaryMessage, payload)
}

func feishuHeaderValue(headers []feishuHeader, key string) string {
	for _, header := range headers {
		if header.Key == key {
			return header.Value
		}
	}
	return ""
}

func feishuHeaderInt(headers []feishuHeader, key string, fallback int) int {
	value := feishuHeaderValue(headers, key)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func setFeishuHeader(headers *[]feishuHeader, key, value string) {
	for i := range *headers {
		if (*headers)[i].Key == key {
			(*headers)[i].Value = value
			return
		}
	}
	*headers = append(*headers, feishuHeader{Key: key, Value: value})
}

type feishuFragmentBatch struct {
	parts     [][]byte
	updatedAt time.Time
}

type feishuFragmentAssembler struct {
	mu    sync.Mutex
	items map[string]*feishuFragmentBatch
}

func newFeishuFragmentAssembler() *feishuFragmentAssembler {
	return &feishuFragmentAssembler{items: make(map[string]*feishuFragmentBatch)}
}

func (a *feishuFragmentAssembler) Add(messageID string, sum, seq int, payload []byte) []byte {
	if sum <= 1 {
		return payload
	}
	if messageID == "" || sum <= 0 || sum > 64 || seq < 0 || seq >= sum {
		return nil
	}
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	for key, batch := range a.items {
		if now.Sub(batch.updatedAt) > feishuFragmentTTL {
			delete(a.items, key)
		}
	}
	batch := a.items[messageID]
	if batch == nil {
		if len(a.items) >= feishuMaxFragments {
			oldestKey := ""
			var oldestAt time.Time
			for key, candidate := range a.items {
				if oldestKey == "" || candidate.updatedAt.Before(oldestAt) {
					oldestKey = key
					oldestAt = candidate.updatedAt
				}
			}
			if oldestKey != "" {
				delete(a.items, oldestKey)
			}
		}
		batch = &feishuFragmentBatch{parts: make([][]byte, sum), updatedAt: now}
		a.items[messageID] = batch
	}
	if len(batch.parts) != sum {
		delete(a.items, messageID)
		return nil
	}
	batch.parts[seq] = append([]byte(nil), payload...)
	batch.updatedAt = now
	total := 0
	for _, part := range batch.parts {
		if len(part) == 0 {
			return nil
		}
		total += len(part)
	}
	combined := make([]byte, 0, total)
	for _, part := range batch.parts {
		combined = append(combined, part...)
	}
	delete(a.items, messageID)
	return combined
}

type feishuAPIError struct {
	Code int
}

func (e *feishuAPIError) Error() string {
	return fmt.Sprintf("feishu api error: code=%d", e.Code)
}

type feishuHTTPError struct {
	StatusCode int
}

func (e *feishuHTTPError) Error() string {
	return fmt.Sprintf("feishu http error: status=%d", e.StatusCode)
}

func isRetryableFeishuError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errFeishuProtocol) {
		return false
	}
	var apiErr *feishuAPIError
	if errors.As(err, &apiErr) {
		return apiErr.Code == 1 || apiErr.Code == 1000040343
	}
	var httpErr *feishuHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.StatusCode == http.StatusRequestTimeout || httpErr.StatusCode == http.StatusTooManyRequests || httpErr.StatusCode >= 500
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var closeErr *websocket.CloseError
	if errors.As(err, &closeErr) {
		return true
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF)
}

func marshalFeishuFrame(frame feishuFrame) ([]byte, error) {
	result := make([]byte, 0, 128+len(frame.Payload))
	result = appendFeishuVarintField(result, 1, frame.SeqID)
	result = appendFeishuVarintField(result, 2, frame.LogID)
	result = appendFeishuVarintField(result, 3, uint64(int64(frame.Service)))
	result = appendFeishuVarintField(result, 4, uint64(int64(frame.Method)))
	for _, header := range frame.Headers {
		encodedHeader, err := marshalFeishuHeader(header)
		if err != nil {
			return nil, err
		}
		result = appendFeishuBytesField(result, 5, encodedHeader)
	}
	if frame.PayloadEncoding != "" {
		result = appendFeishuBytesField(result, 6, []byte(frame.PayloadEncoding))
	}
	if frame.PayloadType != "" {
		result = appendFeishuBytesField(result, 7, []byte(frame.PayloadType))
	}
	if frame.Payload != nil {
		result = appendFeishuBytesField(result, 8, frame.Payload)
	}
	if frame.LogIDNew != "" {
		result = appendFeishuBytesField(result, 9, []byte(frame.LogIDNew))
	}
	return result, nil
}

func marshalFeishuHeader(header feishuHeader) ([]byte, error) {
	result := make([]byte, 0, len(header.Key)+len(header.Value)+8)
	result = appendFeishuBytesField(result, 1, []byte(header.Key))
	result = appendFeishuBytesField(result, 2, []byte(header.Value))
	return result, nil
}

func appendFeishuVarintField(dst []byte, field int, value uint64) []byte {
	dst = binary.AppendUvarint(dst, uint64(field<<3))
	return binary.AppendUvarint(dst, value)
}

func appendFeishuBytesField(dst []byte, field int, value []byte) []byte {
	dst = binary.AppendUvarint(dst, uint64(field<<3|2))
	dst = binary.AppendUvarint(dst, uint64(len(value)))
	return append(dst, value...)
}

func unmarshalFeishuFrame(payload []byte) (feishuFrame, error) {
	var frame feishuFrame
	var seen uint8
	for len(payload) > 0 {
		tag, n, err := consumeFeishuVarint(payload)
		if err != nil {
			return frame, err
		}
		payload = payload[n:]
		field := int(tag >> 3)
		wire := int(tag & 7)
		if field <= 0 {
			return frame, errFeishuProtocol
		}
		switch field {
		case 1, 2, 3, 4:
			if wire != 0 {
				return frame, errFeishuProtocol
			}
			value, n, err := consumeFeishuVarint(payload)
			if err != nil {
				return frame, err
			}
			payload = payload[n:]
			switch field {
			case 1:
				frame.SeqID = value
			case 2:
				frame.LogID = value
			case 3:
				frame.Service = int32(value)
			case 4:
				frame.Method = int32(value)
			}
			seen |= 1 << (field - 1)
		case 5, 6, 7, 8, 9:
			if wire != 2 {
				return frame, errFeishuProtocol
			}
			value, n, err := consumeFeishuBytes(payload)
			if err != nil {
				return frame, err
			}
			payload = payload[n:]
			switch field {
			case 5:
				header, err := unmarshalFeishuHeader(value)
				if err != nil {
					return frame, err
				}
				frame.Headers = append(frame.Headers, header)
			case 6:
				frame.PayloadEncoding = string(value)
			case 7:
				frame.PayloadType = string(value)
			case 8:
				frame.Payload = append([]byte(nil), value...)
			case 9:
				frame.LogIDNew = string(value)
			}
		default:
			n, err := skipFeishuField(payload, wire)
			if err != nil {
				return frame, err
			}
			payload = payload[n:]
		}
	}
	if seen&0x0f != 0x0f {
		return frame, fmt.Errorf("%w: missing required frame field", errFeishuProtocol)
	}
	return frame, nil
}

func unmarshalFeishuHeader(payload []byte) (feishuHeader, error) {
	var header feishuHeader
	var seen uint8
	for len(payload) > 0 {
		tag, n, err := consumeFeishuVarint(payload)
		if err != nil {
			return header, err
		}
		payload = payload[n:]
		field := int(tag >> 3)
		wire := int(tag & 7)
		switch field {
		case 1, 2:
			if wire != 2 {
				return header, errFeishuProtocol
			}
			value, n, err := consumeFeishuBytes(payload)
			if err != nil {
				return header, err
			}
			payload = payload[n:]
			if field == 1 {
				header.Key = string(value)
				seen |= 1
			} else {
				header.Value = string(value)
				seen |= 2
			}
		default:
			n, err := skipFeishuField(payload, wire)
			if err != nil {
				return header, err
			}
			payload = payload[n:]
		}
	}
	if seen&0x03 != 0x03 {
		return header, fmt.Errorf("%w: missing required header field", errFeishuProtocol)
	}
	return header, nil
}

func consumeFeishuVarint(payload []byte) (uint64, int, error) {
	var value uint64
	for index := 0; index < len(payload) && index < 10; index++ {
		current := payload[index]
		if index == 9 && current > 1 {
			return 0, 0, errFeishuProtocol
		}
		value |= uint64(current&0x7f) << (7 * index)
		if current < 0x80 {
			return value, index + 1, nil
		}
	}
	return 0, 0, fmt.Errorf("%w: invalid varint", errFeishuProtocol)
}

func consumeFeishuBytes(payload []byte) ([]byte, int, error) {
	length, n, err := consumeFeishuVarint(payload)
	if err != nil {
		return nil, 0, err
	}
	payload = payload[n:]
	if length > uint64(len(payload)) {
		return nil, 0, fmt.Errorf("%w: truncated bytes field", errFeishuProtocol)
	}
	end := n + int(length)
	return payload[:int(length)], end, nil
}

func skipFeishuField(payload []byte, wire int) (int, error) {
	switch wire {
	case 0:
		_, n, err := consumeFeishuVarint(payload)
		return n, err
	case 1:
		if len(payload) < 8 {
			return 0, errFeishuProtocol
		}
		return 8, nil
	case 2:
		_, n, err := consumeFeishuBytes(payload)
		return n, err
	case 5:
		if len(payload) < 4 {
			return 0, errFeishuProtocol
		}
		return 4, nil
	default:
		return 0, errFeishuProtocol
	}
}
