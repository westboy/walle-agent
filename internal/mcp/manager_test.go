package mcp

import (
	"context"
	"strings"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"

	"go.uber.org/zap"
)

// fakeInvokable 测试替身工具。
type fakeInvokable struct{ name string }

func (f *fakeInvokable) Info(ctx context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: f.name, Desc: "原始描述"}, nil
}

func (f *fakeInvokable) InvokableRun(ctx context.Context, args string, opts ...tool.Option) (string, error) {
	return "ran:" + f.name, nil
}

// TestNamespacedToolInfo 验证：mcp__server__tool 前缀与来源标注。
func TestNamespacedToolInfo(t *testing.T) {
	base, err := utils.InferTool("original_tool", "做某事", func(ctx context.Context, in struct {
		X int `json:"x"`
	}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	wrapped := &namespacedTool{InvokableTool: base, name: "mcp__demo__original_tool", origName: "original_tool"}

	info, err := wrapped.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "mcp__demo__original_tool" {
		t.Fatalf("unexpected name: %s", info.Name)
	}
	if !strings.HasPrefix(info.Desc, "[MCP:original_tool]") {
		t.Fatalf("desc should carry source tag: %q", info.Desc)
	}
	// 执行仍委托原工具
	out, err := wrapped.InvokableRun(context.Background(), `{"x":1}`)
	if err != nil || out != "ok" {
		t.Fatalf("delegate failed: %q %v", out, err)
	}
}

// TestToolNamesOf 限定名生成。
func TestToolNamesOf(t *testing.T) {
	names := ToolNamesOf("srv", []string{"a", "b"})
	if len(names) != 2 || names[0] != "mcp__srv__a" {
		t.Fatalf("unexpected: %v", names)
	}
}

// TestRegistryRemove 验证：Remove 后工具不可解析（MCP 断开场景）。
func TestRegistryRemove(t *testing.T) {
	reg := tools.NewRegistry()
	fake := &fakeInvokable{name: "mcp__srv__x"}
	if err := reg.Register(tools.Entry{Name: "mcp__srv__x", Risk: tools.RiskMedium, Tool: fake}); err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Get("mcp__srv__x"); !ok {
		t.Fatal("should exist after register")
	}
	reg.Remove("mcp__srv__x")
	if _, ok := reg.Get("mcp__srv__x"); ok {
		t.Fatal("should be gone after remove")
	}
	// 白名单解析同步失效
	if _, err := reg.Resolve([]string{"mcp__srv__x"}); err == nil {
		t.Fatal("resolve should fail for removed tool")
	}
}

func TestRegisterToolsConflictPreservesExistingAndConditionalRemove(t *testing.T) {
	registry := tools.NewRegistry()
	original := &fakeInvokable{name: "original"}
	if err := registry.Register(tools.Entry{Name: "mcp__same__x", Identity: "original", Tool: original, Risk: tools.RiskMedium}); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(nil, registry, zap.NewNop())
	server := &storage.MCPServer{Name: "same"}
	if _, err := manager.registerTools(context.Background(), server, []tool.BaseTool{&fakeInvokable{name: "x"}}); err == nil {
		t.Fatal("same namespace must fail instead of replacing the existing tool")
	}
	current, _ := registry.Get("mcp__same__x")
	if current.Tool != original {
		t.Fatal("failed registration replaced the existing tool")
	}

	registry.Remove("mcp__same__x")
	entries, err := manager.registerTools(context.Background(), server, []tool.BaseTool{&fakeInvokable{name: "x"}})
	if err != nil {
		t.Fatalf("register after conflict cleanup: %v", err)
	}
	other := &fakeInvokable{name: "other"}
	if err := registry.Register(tools.Entry{Name: "mcp__same__x", Identity: "other", Tool: other, Risk: tools.RiskMedium}); err != nil {
		t.Fatal(err)
	}
	manager.unregisterTools(&ServerConn{Tools: entries})
	current, _ = registry.Get("mcp__same__x")
	if current.Tool != other {
		t.Fatal("old connection removed a newer tool registration")
	}
}

func TestPrepareToolsUsesStableIdentityAndSchemaFingerprint(t *testing.T) {
	makeTool := func(description string, withFlag bool) tool.InvokableTool {
		if withFlag {
			tl, err := utils.InferTool("lookup", description, func(context.Context, struct {
				Flag bool `json:"flag"`
			}) (string, error) {
				return "ok", nil
			})
			if err != nil {
				t.Fatal(err)
			}
			return tl
		}
		tl, err := utils.InferTool("lookup", description, func(context.Context, struct{}) (string, error) { return "ok", nil })
		if err != nil {
			t.Fatal(err)
		}
		return tl
	}
	manager := NewManager(nil, tools.NewRegistry(), zap.NewNop())
	server := &storage.MCPServer{ID: "srv-id", Name: "srv"}
	first, err := manager.prepareTools(context.Background(), server, []tool.BaseTool{makeTool("lookup", false)})
	if err != nil {
		t.Fatal(err)
	}
	second, err := manager.prepareTools(context.Background(), server, []tool.BaseTool{makeTool("lookup", false)})
	if err != nil {
		t.Fatal(err)
	}
	changed, err := manager.prepareTools(context.Background(), server, []tool.BaseTool{makeTool("lookup", true)})
	if err != nil {
		t.Fatal(err)
	}
	if first[0].Identity != second[0].Identity || first[0].Version != second[0].Version {
		t.Fatalf("stable reconnect changed identity: %+v vs %+v", first[0], second[0])
	}
	if first[0].Version == changed[0].Version {
		t.Fatalf("schema change did not change fingerprint: %+v vs %+v", first[0], changed[0])
	}
}
