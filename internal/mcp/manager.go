// Package mcp 实现 MCP Host：
// 管理 MCP Server 配置（stdio / SSE / Streamable HTTP），
// 将其工具以 mcp__{server}__{tool} 命名空间注册进统一工具门面。
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	mcptool "github.com/cloudwego/eino-ext/components/tool/mcp"
	"github.com/mark3labs/mcp-go/client"

	"walle-agent/internal/storage"

	"github.com/mark3labs/mcp-go/mcp"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"go.uber.org/zap"
)

// ToolPrefix MCP 工具命名空间前缀。
const ToolPrefix = "mcp__"

// ToolRegistrar 工具注册门面（避免 mcp 包依赖具体装配）。
type ToolRegistrar interface {
	RegisterUniqueBatch(entries []tools.Entry) error
	RemoveEntry(snapshot tools.Entry)
	Names() []string
}

// ServerConn 一个已连接的 MCP Server 及其工具。
type ServerConn struct {
	Config *storage.MCPServer
	Client client.MCPClient
	Tools  []tools.Entry
}

// Manager MCP Host 管理器。
type Manager struct {
	logger  *zap.Logger
	repo    *storage.MCPServerRepo
	toolReg ToolRegistrar

	mu    sync.RWMutex
	conns map[string]*ServerConn // serverID → 连接
}

// NewManager 创建管理器。
func NewManager(repo *storage.MCPServerRepo, toolReg ToolRegistrar, logger *zap.Logger) *Manager {
	return &Manager{logger: logger, repo: repo, toolReg: toolReg, conns: make(map[string]*ServerConn)}
}

// Start 连接全部启用的 Server（启动时调用）。
func (m *Manager) Start(ctx context.Context) error {
	servers, err := m.repo.List(ctx)
	if err != nil {
		return err
	}
	for i := range servers {
		s := servers[i]
		if !s.Enabled {
			continue
		}
		if err := m.Connect(ctx, &s); err != nil {
			m.logger.Warn("mcp.connect_failed", zap.String("server_id", s.ID), zap.String("error_type", fmt.Sprintf("%T", err)))
			m.repo.UpdateStatus(ctx, s.ID, "error", err.Error(), 0)
		}
	}
	return nil
}

// Stop 断开全部连接。
func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, conn := range m.conns {
		conn.Client.Close()
		m.unregisterTools(conn)
		delete(m.conns, id)
	}
}

// Connect 连接一个 Server 并注册其工具。
func (m *Manager) Connect(ctx context.Context, s *storage.MCPServer) error {
	cli, err := m.newClient(ctx, s)
	if err != nil {
		return err
	}

	// 初始化握手（带超时）
	initCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	initReq := mcp.InitializeRequest{}
	initReq.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	initReq.Params.ClientInfo = mcp.Implementation{Name: "walle", Version: "0.1.0"}
	if _, err := cli.Initialize(initCtx, initReq); err != nil {
		cli.Close()
		return fmt.Errorf("initialize: %w", err)
	}

	// 拉取工具并加命名空间注册
	einoTools, err := mcptool.GetTools(ctx, &mcptool.Config{Cli: cli})
	if err != nil {
		cli.Close()
		return fmt.Errorf("get tools: %w", err)
	}

	m.mu.RLock()
	old := m.conns[s.ID]
	m.mu.RUnlock()
	if old != nil {
		m.unregisterTools(old)
	}
	registered, err := m.registerTools(ctx, s, einoTools)
	if err != nil {
		if old != nil {
			if restoreErr := m.toolReg.RegisterUniqueBatch(old.Tools); restoreErr != nil {
				err = errors.Join(err, restoreErr)
			}
		}
		cli.Close()
		return err
	}
	conn := &ServerConn{Config: s, Client: cli, Tools: registered}

	m.mu.Lock()
	if old != nil {
		old.Client.Close()
	}
	m.conns[s.ID] = conn
	m.mu.Unlock()

	m.repo.UpdateStatus(ctx, s.ID, "connected", "", len(conn.Tools))
	m.logger.Info("mcp.connected", zap.String("server_id", s.ID), zap.Int("tool_count", len(conn.Tools)))
	return nil
}

func (m *Manager) registerTools(ctx context.Context, server *storage.MCPServer, einoTools []tool.BaseTool) ([]tools.Entry, error) {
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
		entries = append(entries, tools.Entry{Name: prefixed, Identity: prefixed, Risk: tools.RiskMedium, Tool: wrapped})
	}
	if err := m.toolReg.RegisterUniqueBatch(entries); err != nil {
		return nil, err
	}
	return entries, nil
}

// Disconnect 断开并注销工具。
func (m *Manager) Disconnect(ctx context.Context, serverID string) error {
	m.mu.Lock()
	conn, ok := m.conns[serverID]
	if ok {
		m.unregisterTools(conn)
		conn.Client.Close()
		delete(m.conns, serverID)
	}
	m.mu.Unlock()
	if ok {
		m.repo.UpdateStatus(ctx, serverID, "disconnected", "", 0)
	}
	return nil
}

// unregisterTools 只移除与当前注册快照完全匹配的工具，避免误删后续同名注册。
func (m *Manager) unregisterTools(conn *ServerConn) {
	for _, entry := range conn.Tools {
		m.toolReg.RemoveEntry(entry)
	}
}

// Status 返回各 Server 连接状态（Service 层用）。
func (m *Manager) Status() map[string]int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]int, len(m.conns))
	for id, conn := range m.conns {
		out[id] = len(conn.Tools)
	}
	return out
}

// newClient 按传输方式创建 MCP 客户端。
func (m *Manager) newClient(ctx context.Context, s *storage.MCPServer) (client.MCPClient, error) {
	switch s.Transport {
	case "stdio":
		if s.Command == "" {
			return nil, fmt.Errorf("stdio 传输需要 command")
		}
		var args []string
		if s.Args != "" {
			json.Unmarshal([]byte(s.Args), &args)
		}
		var env []string
		if s.Env != "" {
			var envMap map[string]string
			if json.Unmarshal([]byte(s.Env), &envMap) == nil {
				for k, v := range envMap {
					env = append(env, k+"="+v)
				}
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
