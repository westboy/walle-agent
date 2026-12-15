package services

import (
	"context"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/mcp"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"go.uber.org/zap"
)

// setupMCPService 搭建 MCP 服务测试环境（manager 不真实连接）。
func setupMCPService(t *testing.T) (*MCPService, *storage.MCPServerRepo, *mcp.Manager) {
	t.Helper()
	service, repo, manager, _ := setupMCPServiceWithDB(t)
	return service, repo, manager
}

func setupMCPServiceWithDB(t *testing.T) (*MCPService, *storage.MCPServerRepo, *mcp.Manager, *storage.DB) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	repo := storage.NewMCPServerRepo(db)
	mgr := mcp.NewManager(repo, tools.NewRegistry(), zap.NewNop())
	return NewMCPService(mgr, repo), repo, mgr, db
}

// TestMCPServerCRUD 验证：保存/列表/停用/删除（连接失败不影响配置持久化）。
func TestMCPServerCRUD(t *testing.T) {
	svc, _, _ := setupMCPService(t)

	// 用一个必然失败的命令：连接失败但配置应保留
	_, err := svc.SaveServer(MCPServerInput{
		Name: "broken", Transport: "stdio",
		Command: "definitely-not-a-real-command-xyz",
		Args:    []string{"--foo"},
		Enabled: true,
	})
	if err == nil {
		t.Fatal("connection failure must be returned")
	}

	list, err := svc.ListServers()
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v len=%d", err, len(list))
	}
	if list[0].Name != "broken" || list[0].Status != "error" {
		t.Fatalf("unexpected server: %+v", list[0])
	}

	// 停用
	if err := svc.SetServerEnabled(list[0].ID, false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	list, _ = svc.ListServers()
	if list[0].Enabled {
		t.Fatal("should be disabled")
	}

	// 删除
	if err := svc.DeleteServer(list[0].ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	list, _ = svc.ListServers()
	if len(list) != 0 {
		t.Fatal("should be deleted")
	}
}

// TestImportClaudeConfig 验证：Claude Desktop 配置导入（stdio + sse 两种）。
func TestImportClaudeConfig(t *testing.T) {
	svc, repo, _ := setupMCPService(t)

	config := `{
  "mcpServers": {
    "filesystem": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
      "env": {"FOO": "bar"}
    },
    "remote-sse": {
      "url": "https://example.com/sse",
      "headers": {"Authorization": "Bearer x"}
    }
  }
}`
	n, err := svc.ImportClaudeConfig(config)
	if err == nil {
		t.Fatal("connection failures during import must be reported")
	}
	if n != 2 {
		t.Fatalf("expected 2 imported, got %d", n)
	}

	list, _ := repo.List(context.Background())
	if len(list) != 2 {
		t.Fatalf("expected 2 servers in db, got %d", len(list))
	}
	var fs, sse *storage.MCPServer
	for i := range list {
		switch list[i].Name {
		case "filesystem":
			fs = &list[i]
		case "remote-sse":
			sse = &list[i]
		}
	}
	if fs == nil || fs.Transport != "stdio" || fs.Command != "npx" || !strings.Contains(fs.Args, "server-filesystem") || !strings.Contains(fs.Env, "FOO") {
		t.Fatalf("stdio server wrong: %+v", fs)
	}
	if sse == nil || sse.Transport != "sse" || sse.URL != "https://example.com/sse" {
		t.Fatalf("sse server wrong: %+v", sse)
	}

	// 非法 JSON 报错
	if _, err := svc.ImportClaudeConfig("not json"); err == nil {
		t.Fatal("expected parse error")
	}
	// 空配置报错
	if _, err := svc.ImportClaudeConfig(`{"mcpServers":{}}`); err == nil {
		t.Fatal("expected empty error")
	}
}

// TestMCPTemplates 发现目录非空且字段完整。
func TestMCPTemplates(t *testing.T) {
	svc, _, _ := setupMCPService(t)
	templates, err := svc.ListTemplates()
	if err != nil {
		t.Fatal(err)
	}
	if len(templates) < 3 {
		t.Fatalf("expected >=3 templates, got %d", len(templates))
	}
	for _, tpl := range templates {
		if tpl.Name == "" || tpl.Description == "" {
			t.Fatalf("incomplete template: %+v", tpl)
		}
		if tpl.Transport == "stdio" && tpl.Command == "" {
			t.Fatalf("stdio template needs command: %+v", tpl)
		}
	}
}

func TestMCPServerRepoUpdatePreservesIdentityAndCreatedAt(t *testing.T) {
	_, repo, _, db := setupMCPServiceWithDB(t)
	createdAt := time.Now().Add(-time.Hour).UTC()
	original := &storage.MCPServer{ID: "srv", Name: "old", Transport: "stdio", CreatedAt: createdAt}
	if err := repo.Create(context.Background(), original); err != nil {
		t.Fatal(err)
	}
	updated := &storage.MCPServer{ID: "srv", Name: "new", Transport: "stdio", Command: "cmd", Enabled: true}
	if err := repo.Update(context.Background(), updated); err != nil {
		t.Fatalf("update: %v", err)
	}
	stored, err := repo.Get(context.Background(), "srv")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Name != "new" || !stored.CreatedAt.Equal(createdAt) {
		t.Fatalf("update changed identity or creation time: %+v", stored)
	}
	if _, err := db.SQL.ExecContext(context.Background(), `CREATE TRIGGER fail_mcp_update BEFORE UPDATE ON mcp_servers
		BEGIN SELECT RAISE(ABORT, 'injected update failure'); END;`); err != nil {
		t.Fatal(err)
	}
	updated.Name = "must-not-win"
	if err := repo.Update(context.Background(), updated); err == nil {
		t.Fatal("expected injected update failure")
	}
	stored, _ = repo.Get(context.Background(), "srv")
	if stored.Name != "new" {
		t.Fatalf("failed update replaced config: %+v", stored)
	}
}

func TestImportClaudeConfigReportsFailures(t *testing.T) {
	svc, _, _ := setupMCPService(t)
	n, err := svc.ImportClaudeConfig(`{"mcpServers":{"":{"command":"missing"}}}`)
	if err == nil {
		t.Fatalf("failed import must be explicit, got %d", n)
	}
	if n != 0 {
		t.Fatalf("failed server counted as imported: %d", n)
	}
}
