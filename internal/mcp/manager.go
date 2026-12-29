// Package mcp 实现 MCP Host：
// 管理 MCP Server 配置（stdio / SSE / Streamable HTTP），
// 将其工具以 mcp__{server}__{tool} 命名空间注册进统一工具门面。
package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"sync"
	"time"

	mcptool "github.com/cloudwego/eino-ext/components/tool/mcp"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"go.uber.org/zap"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

// ToolPrefix MCP 工具命名空间前缀。
const ToolPrefix = "mcp__"

const connectTimeout = 30 * time.Second

var (
	errManagerStopped       = errors.New("mcp manager stopped")
	errConnectionSuperseded = errors.New("mcp connection superseded")
)

// ToolRegistrar 工具注册门面（避免 mcp 包依赖具体装配）。
type ToolRegistrar interface {
	RegisterUniqueBatch(entries []tools.Entry) error
	RemoveEntry(snapshot tools.Entry)
	Names() []string
	Get(name string) (tools.Entry, bool)
}

// ServerConn 一个已连接的 MCP Server 及其工具。
type ServerConn struct {
	Config *storage.MCPServer
	Client client.MCPClient
	Tools  []tools.Entry
	cancel context.CancelFunc
}

type connectionAttempt struct {
	version          uint64
	config           storage.MCPServer
	cancel           context.CancelFunc
	stopParentCancel func() bool
	done             chan struct{}
	client           client.MCPClient

	finishOnce sync.Once
	err        error
}

func (a *connectionAttempt) stop() {
	if a.stopParentCancel != nil {
		a.stopParentCancel()
	}
	a.cancel()
}

func (a *connectionAttempt) detachFromParent() {
	if a.stopParentCancel != nil {
		a.stopParentCancel()
	}
}

func (a *connectionAttempt) finish(err error) {
	a.finishOnce.Do(func() {
		a.err = err
		close(a.done)
	})
}

// Manager MCP Host 管理器。
type Manager struct {
	logger  *zap.Logger
	repo    *storage.MCPServerRepo
	toolReg ToolRegistrar

	mu             sync.RWMutex
	conns          map[string]*ServerConn // serverID → 已发布连接
	attempts       map[string]*connectionAttempt
	generations    map[string]uint64
	stopped        bool
	lifetimeCtx    context.Context
	lifetimeCancel context.CancelFunc
	clientFactory  func(context.Context, *storage.MCPServer) (client.MCPClient, error)
}

// NewManager 创建管理器。
func NewManager(repo *storage.MCPServerRepo, toolReg ToolRegistrar, logger *zap.Logger) *Manager {
	if logger == nil {
		logger = zap.NewNop()
	}
	lifetimeCtx, lifetimeCancel := context.WithCancel(context.Background())
	return &Manager{
		logger: logger, repo: repo, toolReg: toolReg,
		conns: make(map[string]*ServerConn), attempts: make(map[string]*connectionAttempt),
		generations: make(map[string]uint64), clientFactory: newMCPClient,
		lifetimeCtx: lifetimeCtx, lifetimeCancel: lifetimeCancel,
	}
}

// Start 连接全部启用的 Server（由 GUI 启动事件后台调用）。
func (m *Manager) Start(ctx context.Context) error {
	if m.repo == nil {
		return nil
	}
	servers, err := m.repo.List(ctx)
	if err != nil {
		return err
	}
	connected, failed := 0, 0
	for i := range servers {
		if err := ctx.Err(); err != nil {
			return err
		}
		s := servers[i]
		if !s.Enabled {
			continue
		}
		started := time.Now()
		err := m.Connect(ctx, &s)
		if err == nil {
			connected++
			continue
		}
		if errors.Is(err, errConnectionSuperseded) || errors.Is(err, context.Canceled) || errors.Is(err, errManagerStopped) {
			continue
		}
		failed++
		m.logConnectFailure(&s, err, time.Since(started))
	}
	m.logger.Info("mcp.start_finished", zap.Int("connected", connected), zap.Int("failed", failed))
	return nil
}

// StopStarting 拒绝新连接并取消在途尝试，但保留已发布连接供统一停机关闭。
func (m *Manager) StopStarting() {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}
	m.stopped = true
	attempts := m.attempts
	m.attempts = make(map[string]*connectionAttempt)
	clients := make([]client.MCPClient, 0, len(attempts))
	for _, attempt := range attempts {
		attempt.stop()
		attempt.finish(errManagerStopped)
		if attempt.client != nil {
			clients = append(clients, attempt.client)
		}
	}
	m.mu.Unlock()
	for _, cli := range clients {
		_ = cli.Close()
	}
}

// Stop 断开全部连接。
func (m *Manager) Stop() {
	m.StopStarting()
	m.lifetimeCancel()
	m.mu.Lock()
	conns := m.conns
	m.conns = make(map[string]*ServerConn)
	m.mu.Unlock()
	for _, conn := range conns {
		if conn.cancel != nil {
			conn.cancel()
		}
		m.unregisterTools(conn)
		_ = conn.Client.Close()
	}
}

// Connect 连接一个 Server 并注册其工具。相同配置的在途尝试由调用方共享。
func (m *Manager) Connect(ctx context.Context, s *storage.MCPServer) error {
	if s == nil || s.ID == "" {
		return errors.New("MCP Server 标识不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if m.toolReg == nil {
		return errors.New("MCP 工具注册表未配置")
	}
	server := *s
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return errManagerStopped
	}
	if current, ok := m.attempts[server.ID]; ok && sameServerConfig(&current.config, &server) {
		m.mu.Unlock()
		select {
		case <-current.done:
			return current.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	m.generations[server.ID]++
	version := m.generations[server.ID]
	var previousClient client.MCPClient
	if previous, ok := m.attempts[server.ID]; ok {
		previous.stop()
		previous.finish(errConnectionSuperseded)
		previousClient = previous.client
	}
	attemptCtx, cancel := context.WithCancel(m.lifetimeCtx)
	stopParentCancel := context.AfterFunc(ctx, cancel)
	attempt := &connectionAttempt{version: version, config: server, cancel: cancel, stopParentCancel: stopParentCancel, done: make(chan struct{})}
	m.attempts[server.ID] = attempt
	m.persistStatusLocked(server.ID, "connecting", "", 0)
	m.mu.Unlock()
	if previousClient != nil {
		_ = previousClient.Close()
	}
	return m.connectAttempt(attemptCtx, &server, attempt)
}

func (m *Manager) connectAttempt(ctx context.Context, server *storage.MCPServer, attempt *connectionAttempt) error {
	started := time.Now()
	cli, einoTools, err := m.prepareConnection(ctx, server, attempt)
	if err != nil {
		if cli != nil {
			_ = cli.Close()
		}
		return m.finishAttemptError(server, attempt, err)
	}
	entries, err := m.prepareTools(ctx, server, einoTools)
	if err != nil {
		_ = cli.Close()
		return m.finishAttemptError(server, attempt, &connectError{stage: "tool_prepare", cause: err})
	}

	m.mu.Lock()
	if !m.currentAttemptLocked(attempt) {
		m.mu.Unlock()
		_ = cli.Close()
		attempt.stop()
		attempt.finish(errConnectionSuperseded)
		return errConnectionSuperseded
	}
	old := m.conns[server.ID]
	if old != nil {
		m.unregisterTools(old)
	}
	if err := m.toolReg.RegisterUniqueBatch(entries); err != nil {
		if old != nil {
			if restoreErr := m.toolReg.RegisterUniqueBatch(old.Tools); restoreErr != nil {
				err = errors.Join(err, restoreErr)
			}
		}
		m.persistStatusLocked(server.ID, "error", publicMCPError(err), 0)
		delete(m.attempts, server.ID)
		attempt.stop()
		attempt.finish(err)
		m.mu.Unlock()
		_ = cli.Close()
		return &connectError{stage: "tool_register", cause: err}
	}
	registered, err := m.registeredSnapshots(entries)
	if err != nil {
		if old != nil {
			if restoreErr := m.toolReg.RegisterUniqueBatch(old.Tools); restoreErr != nil {
				err = errors.Join(err, restoreErr)
			}
		}
		m.persistStatusLocked(server.ID, "error", publicMCPError(err), 0)
		delete(m.attempts, server.ID)
		attempt.stop()
		attempt.finish(err)
		m.mu.Unlock()
		_ = cli.Close()
		return &connectError{stage: "tool_register", cause: err}
	}
	conn := &ServerConn{Config: server, Client: cli, Tools: registered, cancel: attempt.cancel}
	attempt.detachFromParent()
	m.conns[server.ID] = conn
	delete(m.attempts, server.ID)
	m.persistStatusLocked(server.ID, "connected", "", len(conn.Tools))
	attempt.finish(nil)
	m.mu.Unlock()
	if old != nil {
		if old.cancel != nil {
			old.cancel()
		}
		_ = old.Client.Close()
	}
	m.logger.Info("mcp.connected", zap.String("server_id", server.ID), zap.Int("tool_count", len(conn.Tools)), zap.Int64("duration_ms", time.Since(started).Milliseconds()))
	return nil
}

func (m *Manager) prepareConnection(ctx context.Context, server *storage.MCPServer, attempt *connectionAttempt) (client.MCPClient, []tool.BaseTool, error) {
	connectCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	cli, err := m.clientFactory(connectCtx, server)
	if err != nil {
		return nil, nil, &connectError{stage: "client", cause: err}
	}
	m.mu.Lock()
	if !m.currentAttemptLocked(attempt) {
		m.mu.Unlock()
		_ = cli.Close()
		return nil, nil, errConnectionSuperseded
	}
	attempt.client = cli
	m.mu.Unlock()

	if starter, ok := cli.(interface{ Start(context.Context) error }); ok {
		startDone := make(chan error, 1)
		go func() { startDone <- starter.Start(ctx) }()
		select {
		case err := <-startDone:
			if err != nil {
				return cli, nil, &connectError{stage: "start", cause: err}
			}
		case <-connectCtx.Done():
			_ = cli.Close()
			<-startDone
			return cli, nil, &connectError{stage: "start", cause: connectCtx.Err()}
		}
	}

	initReq := mcp.InitializeRequest{}
	initReq.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	initReq.Params.ClientInfo = mcp.Implementation{Name: "walle", Version: "0.1.0"}
	if _, err := cli.Initialize(connectCtx, initReq); err != nil {
		return cli, nil, &connectError{stage: "initialize", cause: err}
	}
	einoTools, err := mcptool.GetTools(connectCtx, &mcptool.Config{Cli: cli})
	if err != nil {
		return cli, nil, &connectError{stage: "tool_discovery", cause: err}
	}
	return cli, einoTools, nil
}

func (m *Manager) finishAttemptError(server *storage.MCPServer, attempt *connectionAttempt, err error) error {
	m.mu.Lock()
	if !m.currentAttemptLocked(attempt) {
		m.mu.Unlock()
		attempt.stop()
		attempt.finish(errConnectionSuperseded)
		return errConnectionSuperseded
	}
	status := "error"
	lastError := publicMCPError(err)
	if errors.Is(err, context.Canceled) {
		status = "disconnected"
		lastError = ""
	}
	m.persistStatusLocked(server.ID, status, lastError, 0)
	delete(m.attempts, server.ID)
	attempt.stop()
	attempt.finish(err)
	m.mu.Unlock()
	return err
}

func (m *Manager) currentAttemptLocked(attempt *connectionAttempt) bool {
	return !m.stopped && m.attempts[attempt.config.ID] == attempt && m.generations[attempt.config.ID] == attempt.version
}

func (m *Manager) persistStatusLocked(serverID, status, lastError string, toolCount int) {
	if m.repo == nil {
		return
	}
	statusCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := m.repo.UpdateStatus(statusCtx, serverID, status, lastError, toolCount); err != nil {
		m.logger.Warn("mcp.status_update_failed", zap.String("server_id", serverID), zap.String("status", status), zap.String("error_type", fmt.Sprintf("%T", err)), zap.String("error", storage.DiagnosticErrorText(err)))
	}
}

func (m *Manager) prepareTools(ctx context.Context, server *storage.MCPServer, einoTools []tool.BaseTool) ([]tools.Entry, error) {
	entries := make([]tools.Entry, 0, len(einoTools))
	for _, tl := range einoTools {
		info, err := tl.Info(ctx)
		if err != nil {
			return nil, err
		}
		invokable, ok := tl.(tool.InvokableTool)
		if !ok {
			return nil, fmt.Errorf("MCP 工具 %q 不支持直接调用", info.Name)
		}
		prefixed := ToolPrefix + server.Name + "__" + info.Name
		wrapped := &namespacedTool{InvokableTool: invokable, name: prefixed, origName: info.Name}
		fingerprintSource, _ := json.Marshal(info)
		sum := sha256.Sum256(append([]byte(server.ID+"\x00"), fingerprintSource...))
		entries = append(entries, tools.Entry{
			Name: prefixed, Identity: "mcp:" + server.ID + ":" + info.Name, Version: hex.EncodeToString(sum[:]),
			Risk: tools.RiskMedium, Tool: wrapped,
		})
	}
	return entries, nil
}

func (m *Manager) registerTools(ctx context.Context, server *storage.MCPServer, einoTools []tool.BaseTool) ([]tools.Entry, error) {
	entries, err := m.prepareTools(ctx, server, einoTools)
	if err != nil {
		return nil, err
	}
	if err := m.toolReg.RegisterUniqueBatch(entries); err != nil {
		return nil, err
	}
	return m.registeredSnapshots(entries)
}

func (m *Manager) registeredSnapshots(entries []tools.Entry) ([]tools.Entry, error) {
	registered := make([]tools.Entry, 0, len(entries))
	for _, entry := range entries {
		current, ok := m.toolReg.Get(entry.Name)
		if !ok {
			return nil, fmt.Errorf("注册后未找到 MCP 工具 %q", entry.Name)
		}
		registered = append(registered, current)
	}
	return registered, nil
}

// Disconnect 断开并注销工具，同时使在途连接尝试失效。
func (m *Manager) Disconnect(ctx context.Context, serverID string) error {
	m.mu.Lock()
	m.generations[serverID]++
	var attemptClient, connClient client.MCPClient
	var conn *ServerConn
	if attempt, ok := m.attempts[serverID]; ok {
		attempt.stop()
		attempt.finish(context.Canceled)
		attemptClient = attempt.client
		delete(m.attempts, serverID)
	}
	if current, ok := m.conns[serverID]; ok {
		conn = current
		connClient = current.Client
		delete(m.conns, serverID)
	}
	m.persistStatusLocked(serverID, "disconnected", "", 0)
	m.mu.Unlock()
	if attemptClient != nil {
		_ = attemptClient.Close()
	}
	if conn != nil {
		if conn.cancel != nil {
			conn.cancel()
		}
		m.unregisterTools(conn)
	}
	if connClient != nil {
		_ = connClient.Close()
	}
	return nil
}

// unregisterTools 只移除与当前注册快照完全匹配的工具，避免误删后续同名注册。
func (m *Manager) unregisterTools(conn *ServerConn) {
	for _, entry := range conn.Tools {
		m.toolReg.RemoveEntry(entry)
	}
}

// Status 返回各 Server 已发布连接的工具数（Service 层用）。
func (m *Manager) Status() map[string]int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]int, len(m.conns))
	for id, conn := range m.conns {
		out[id] = len(conn.Tools)
	}
	return out
}

func (m *Manager) logConnectFailure(server *storage.MCPServer, err error, duration time.Duration) {
	stage := "unknown"
	var connectErr *connectError
	if errors.As(err, &connectErr) {
		stage = connectErr.stage
	}
	m.logger.Warn("mcp.connect_failed",
		zap.String("server_id", server.ID),
		zap.String("transport", server.Transport),
		zap.String("stage", stage),
		zap.Int64("duration_ms", duration.Milliseconds()),
		zap.String("cause_kind", mcpCauseKind(err)),
		zap.String("error_type", fmt.Sprintf("%T", err)),
		zap.String("error", storage.DiagnosticErrorText(err)),
		zap.Strings("error_chain", storage.DiagnosticErrorChain(err, 6)),
	)
}

type connectError struct {
	stage string
	cause error
}

func (e *connectError) Error() string { return e.stage + ": " + e.cause.Error() }
func (e *connectError) Unwrap() error { return e.cause }

func mcpCauseKind(err error) string {
	var connectErr *connectError
	if errors.As(err, &connectErr) {
		err = connectErr.cause
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled), errors.Is(err, errConnectionSuperseded), errors.Is(err, errManagerStopped):
		return "cancelled"
	case errors.Is(err, exec.ErrNotFound):
		return "process_start"
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return "network"
	}
	if connectErr != nil {
		switch connectErr.stage {
		case "client", "start":
			return "process_start"
		case "initialize", "tool_discovery":
			return "protocol"
		case "tool_prepare", "tool_register":
			return "registration"
		}
	}
	return "unknown"
}

func publicMCPError(err error) string {
	switch mcpCauseKind(err) {
	case "timeout":
		return "连接超时，请检查服务是否可用"
	case "cancelled":
		return "连接已取消"
	case "network":
		return "网络连接失败，请检查地址和代理"
	case "process_start":
		return "无法启动服务进程，请检查命令配置"
	case "protocol":
		return "服务协议交互失败，请检查服务配置"
	case "registration":
		return "工具注册失败，请检查是否存在重名工具"
	default:
		return "连接失败，请检查服务配置"
	}
}

func sameServerConfig(a, b *storage.MCPServer) bool {
	return a != nil && b != nil && a.ID == b.ID && a.Name == b.Name && a.Transport == b.Transport &&
		a.Command == b.Command && a.Args == b.Args && a.Env == b.Env && a.URL == b.URL && a.Headers == b.Headers && a.Enabled == b.Enabled
}

// newMCPClient 按传输方式创建 MCP 客户端。
func newMCPClient(_ context.Context, s *storage.MCPServer) (client.MCPClient, error) {
	switch s.Transport {
	case "stdio":
		if s.Command == "" {
			return nil, fmt.Errorf("stdio 传输需要 command")
		}
		var args []string
		if s.Args != "" {
			if err := json.Unmarshal([]byte(s.Args), &args); err != nil {
				return nil, fmt.Errorf("解析 stdio 参数: %w", err)
			}
		}
		var env []string
		if s.Env != "" {
			var envMap map[string]string
			if err := json.Unmarshal([]byte(s.Env), &envMap); err != nil {
				return nil, fmt.Errorf("解析 stdio 环境变量: %w", err)
			}
			for k, v := range envMap {
				env = append(env, k+"="+v)
			}
		}
		return client.NewStdioMCPClient(s.Command, env, args...)
	case "sse":
		if s.URL == "" {
			return nil, fmt.Errorf("sse 传输需要 url")
		}
		return client.NewSSEMCPClient(s.URL)
	case "streamable-http":
		if s.URL == "" {
			return nil, fmt.Errorf("streamable-http 传输需要 url")
		}
		return client.NewStreamableHttpClient(s.URL)
	default:
		return nil, fmt.Errorf("不支持的传输方式: %s", s.Transport)
	}
}

// namespacedTool 给 MCP 工具加 mcp__server__tool 前缀的包装。
type namespacedTool struct {
	tool.InvokableTool
	name     string
	origName string
}

func (t *namespacedTool) Info(ctx context.Context) (*schema.ToolInfo, error) {
	info, err := t.InvokableTool.Info(ctx)
	if err != nil {
		return nil, err
	}
	cp := *info
	cp.Name = t.name
	// 描述中标注来源，帮助模型识别
	cp.Desc = fmt.Sprintf("[MCP:%s] %s", t.origName, info.Desc)
	return &cp, nil
}

// ToolNamesOf 返回某 Server 已注册的限定工具名（测试/调试用）。
func ToolNamesOf(serverName string, toolNames []string) []string {
	out := make([]string, 0, len(toolNames))
	for _, n := range toolNames {
		out = append(out, ToolPrefix+serverName+"__"+n)
	}
	return out
}
