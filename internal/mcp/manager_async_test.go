package mcp

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"go.uber.org/zap"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

type fakeMCPClient struct {
	client.MCPClient
	start      func(context.Context) error
	initialize func(context.Context, mcp.InitializeRequest) (*mcp.InitializeResult, error)
	listTools  func(context.Context, mcp.ListToolsRequest) (*mcp.ListToolsResult, error)
	closeCount atomic.Int32
}

func (f *fakeMCPClient) Start(ctx context.Context) error {
	if f.start != nil {
		return f.start(ctx)
	}
	return nil
}

func (f *fakeMCPClient) Initialize(ctx context.Context, request mcp.InitializeRequest) (*mcp.InitializeResult, error) {
	if f.initialize != nil {
		return f.initialize(ctx, request)
	}
	return &mcp.InitializeResult{}, nil
}

func (f *fakeMCPClient) ListTools(ctx context.Context, request mcp.ListToolsRequest) (*mcp.ListToolsResult, error) {
	if f.listTools != nil {
		return f.listTools(ctx, request)
	}
	return &mcp.ListToolsResult{Tools: []mcp.Tool{{Name: "x", Description: "test tool", InputSchema: mcp.ToolInputSchema{Type: "object", Properties: map[string]any{}}}}}, nil
}

func (f *fakeMCPClient) Close() error {
	f.closeCount.Add(1)
	return nil
}

func TestConnectPublishesAndDisconnectRemovesRegisteredTools(t *testing.T) {
	registry := tools.NewRegistry()
	cli := &fakeMCPClient{}
	manager := NewManager(nil, registry, zap.NewNop())
	manager.clientFactory = func(context.Context, *storage.MCPServer) (client.MCPClient, error) { return cli, nil }
	server := &storage.MCPServer{ID: "srv", Name: "srv", Transport: "sse", URL: "https://example.test", Enabled: true}

	if err := manager.Connect(context.Background(), server); err != nil {
		t.Fatal(err)
	}
	if _, ok := registry.Get("mcp__srv__x"); !ok {
		t.Fatal("connected MCP tool was not published")
	}
	if err := manager.Disconnect(context.Background(), server.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := registry.Get("mcp__srv__x"); ok {
		t.Fatal("disconnect left the MCP tool registered")
	}
	if cli.closeCount.Load() != 1 {
		t.Fatalf("client close count = %d, want 1", cli.closeCount.Load())
	}
}

func TestDisconnectInvalidatesInFlightConnect(t *testing.T) {
	registry := tools.NewRegistry()
	started := make(chan struct{})
	release := make(chan struct{})
	cli := &fakeMCPClient{initialize: func(context.Context, mcp.InitializeRequest) (*mcp.InitializeResult, error) {
		close(started)
		<-release
		return &mcp.InitializeResult{}, nil
	}}
	manager := NewManager(nil, registry, zap.NewNop())
	manager.clientFactory = func(context.Context, *storage.MCPServer) (client.MCPClient, error) { return cli, nil }
	server := &storage.MCPServer{ID: "srv", Name: "srv", Transport: "sse", Enabled: true}
	done := make(chan error, 1)
	go func() { done <- manager.Connect(context.Background(), server) }()
	<-started

	if err := manager.Disconnect(context.Background(), server.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; !errors.Is(err, errConnectionSuperseded) {
		t.Fatalf("stale Connect error = %v, want errConnectionSuperseded", err)
	}
	if _, ok := registry.Get("mcp__srv__x"); ok {
		t.Fatal("stale connection published a tool after disconnect")
	}
}

func TestNewerConnectWinsOverStaleResult(t *testing.T) {
	registry := tools.NewRegistry()
	started := make(chan struct{})
	release := make(chan struct{})
	staleClient := &fakeMCPClient{initialize: func(context.Context, mcp.InitializeRequest) (*mcp.InitializeResult, error) {
		close(started)
		<-release
		return &mcp.InitializeResult{}, nil
	}}
	currentClient := &fakeMCPClient{}
	var calls atomic.Int32
	manager := NewManager(nil, registry, zap.NewNop())
	manager.clientFactory = func(context.Context, *storage.MCPServer) (client.MCPClient, error) {
		if calls.Add(1) == 1 {
			return staleClient, nil
		}
		return currentClient, nil
	}
	oldServer := &storage.MCPServer{ID: "srv", Name: "old", Transport: "sse", Enabled: true}
	newServer := &storage.MCPServer{ID: "srv", Name: "new", Transport: "sse", Enabled: true}
	done := make(chan error, 1)
	go func() { done <- manager.Connect(context.Background(), oldServer) }()
	<-started

	if err := manager.Connect(context.Background(), newServer); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; !errors.Is(err, errConnectionSuperseded) {
		t.Fatalf("stale Connect error = %v, want errConnectionSuperseded", err)
	}
	if _, ok := registry.Get("mcp__new__x"); !ok {
		t.Fatal("newer connection did not publish its tool")
	}
	if _, ok := registry.Get("mcp__old__x"); ok {
		t.Fatal("stale connection replaced the newer tool set")
	}
	if staleClient.closeCount.Load() == 0 {
		t.Fatal("stale client was not closed")
	}
}

func TestDuplicateConnectSharesInFlightAttempt(t *testing.T) {
	registry := tools.NewRegistry()
	started := make(chan struct{})
	release := make(chan struct{})
	cli := &fakeMCPClient{initialize: func(context.Context, mcp.InitializeRequest) (*mcp.InitializeResult, error) {
		close(started)
		<-release
		return &mcp.InitializeResult{}, nil
	}}
	var calls atomic.Int32
	manager := NewManager(nil, registry, zap.NewNop())
	manager.clientFactory = func(context.Context, *storage.MCPServer) (client.MCPClient, error) {
		calls.Add(1)
		return cli, nil
	}
	server := &storage.MCPServer{ID: "srv", Name: "srv", Transport: "sse", Enabled: true}
	done := make(chan error, 1)
	go func() { done <- manager.Connect(context.Background(), server) }()
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := manager.Connect(ctx, server); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("duplicate Connect error = %v, want deadline exceeded", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("client factory calls = %d, want 1", calls.Load())
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestStopStartingCancelsInFlightConnect(t *testing.T) {
	registry := tools.NewRegistry()
	started := make(chan struct{})
	release := make(chan struct{})
	cli := &fakeMCPClient{initialize: func(context.Context, mcp.InitializeRequest) (*mcp.InitializeResult, error) {
		close(started)
		<-release
		return &mcp.InitializeResult{}, nil
	}}
	manager := NewManager(nil, registry, zap.NewNop())
	manager.clientFactory = func(context.Context, *storage.MCPServer) (client.MCPClient, error) { return cli, nil }
	server := &storage.MCPServer{ID: "srv", Name: "srv", Transport: "sse", Enabled: true}
	done := make(chan error, 1)
	go func() { done <- manager.Connect(context.Background(), server) }()
	<-started

	manager.StopStarting()
	close(release)
	if err := <-done; !errors.Is(err, errConnectionSuperseded) {
		t.Fatalf("Connect after StopStarting = %v, want errConnectionSuperseded", err)
	}
	if _, ok := registry.Get("mcp__srv__x"); ok {
		t.Fatal("connection completed after shutdown began")
	}
	manager.Stop()
}

func TestStartIsolatesServerFailure(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo := storage.NewMCPServerRepo(db)
	bad := &storage.MCPServer{ID: "bad", Name: "bad", Transport: "sse", Enabled: true}
	good := &storage.MCPServer{ID: "good", Name: "good", Transport: "sse", Enabled: true}
	if err := repo.Create(context.Background(), bad); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(context.Background(), good); err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	manager := NewManager(repo, registry, zap.NewNop())
	manager.clientFactory = func(_ context.Context, server *storage.MCPServer) (client.MCPClient, error) {
		if server.ID == "bad" {
			return nil, errors.New("injected connection failure")
		}
		return &fakeMCPClient{}, nil
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := registry.Get("mcp__good__x"); !ok {
		t.Fatal("healthy server was not connected after another server failed")
	}
	stored, err := repo.Get(context.Background(), bad.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != "error" || stored.LastError == "" {
		t.Fatalf("failed server status = %+v", stored)
	}
}

func TestConnectStartsTransportBeforeInitialize(t *testing.T) {
	registry := tools.NewRegistry()
	var order []string
	cli := &fakeMCPClient{
		start: func(context.Context) error {
			order = append(order, "start")
			return nil
		},
		initialize: func(context.Context, mcp.InitializeRequest) (*mcp.InitializeResult, error) {
			order = append(order, "initialize")
			return &mcp.InitializeResult{}, nil
		},
	}
	manager := NewManager(nil, registry, zap.NewNop())
	manager.clientFactory = func(context.Context, *storage.MCPServer) (client.MCPClient, error) { return cli, nil }
	server := &storage.MCPServer{ID: "srv", Name: "srv", Transport: "sse", Enabled: true}
	if err := manager.Connect(context.Background(), server); err != nil {
		t.Fatal(err)
	}
	if len(order) != 2 || order[0] != "start" || order[1] != "initialize" {
		t.Fatalf("connection order = %v, want [start initialize]", order)
	}
}

func TestConnectedTransportOutlivesCallerContext(t *testing.T) {
	registry := tools.NewRegistry()
	transportCtx := make(chan context.Context, 1)
	cli := &fakeMCPClient{start: func(ctx context.Context) error {
		transportCtx <- ctx
		return nil
	}}
	manager := NewManager(nil, registry, zap.NewNop())
	manager.clientFactory = func(context.Context, *storage.MCPServer) (client.MCPClient, error) { return cli, nil }
	server := &storage.MCPServer{ID: "srv", Name: "srv", Transport: "sse", Enabled: true}
	callerCtx, cancelCaller := context.WithCancel(context.Background())
	if err := manager.Connect(callerCtx, server); err != nil {
		t.Fatal(err)
	}
	cancelCaller()
	connectedCtx := <-transportCtx
	select {
	case <-connectedCtx.Done():
		t.Fatal("caller cancellation stopped a published MCP transport")
	default:
	}
	manager.Stop()
	select {
	case <-connectedCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("manager stop did not cancel the published MCP transport")
	}
}
