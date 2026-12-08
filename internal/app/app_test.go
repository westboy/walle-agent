package app

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// TestNewAssemblesDependencies 覆盖装配契约（契约 §7.2 可测拆分）：
// New 在隔离数据目录下完整装配不 panic，引擎/总线/工具表/服务清单依赖齐全，
// Close 幂等。GUI（Run）与 Headless（RunOnce）复用同一装配。
func TestNewAssemblesDependencies(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	t.Setenv("WALLE_WORKSPACE", t.TempDir())

	a, err := New(Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if a.Engine() == nil {
		t.Fatal("engine not assembled")
	}
	if a.Bus() == nil {
		t.Fatal("bus not assembled")
	}
	if a.ConvRepo() == nil || a.MsgRepo() == nil {
		t.Fatal("repos not assembled")
	}
	names := a.toolReg.Names()
	for _, want := range []string{"file_read", "file_write", "shell_exec", "load_skill",
		"save_memory", "task", "task_batch", "worktree_merge", "create_tool", "run_program", "knowledge_search"} {
		if !containsString(names, want) {
			t.Fatalf("tool %q not registered: %v", want, names)
		}
	}
	services := a.WailsServices()
	if len(services) < 12 {
		t.Fatalf("wails services incomplete: %d", len(services))
	}

	// 无 Provider 时 FirstModelRef 返回引导错误（不 panic）
	if _, err := a.FirstModelRef(t.Context()); err == nil {
		t.Fatal("expected error when no provider configured")
	}

	// Close 幂等：重复调用不 panic（双关闭会触发 sqlite 双关闭）
	a.Close()
	a.Close()
}

// TestResolveWorkspace 覆盖 workspace 解析优先级：显式参数 > 环境变量 > 主目录。
func TestResolveWorkspace(t *testing.T) {
	t.Setenv("WALLE_WORKSPACE", "/tmp/from-env")
	if got := resolveWorkspace(""); got != "/tmp/from-env" {
		t.Fatalf("env workspace = %q", got)
	}
	if got := resolveWorkspace("/tmp/explicit"); got != "/tmp/explicit" {
		t.Fatalf("explicit workspace = %q", got)
	}
}

func TestInitialWindowSize(t *testing.T) {
	tests := []struct {
		name       string
		screen     *application.Screen
		wantWidth  int
		wantHeight int
	}{
		{name: "桌面使用默认尺寸", screen: &application.Screen{WorkArea: application.Rect{Width: 1920, Height: 1040}}, wantWidth: 1440, wantHeight: 900},
		{name: "小屏保留工作区余量", screen: &application.Screen{WorkArea: application.Rect{Width: 1366, Height: 728}}, wantWidth: 1229, wantHeight: 655},
		{name: "不低于窗口最小尺寸", screen: &application.Screen{WorkArea: application.Rect{Width: 1000, Height: 650}}, wantWidth: 960, wantHeight: 600},
		{name: "缺少屏幕信息使用默认尺寸", screen: nil, wantWidth: 1440, wantHeight: 900},
		{name: "空工作区使用默认尺寸", screen: &application.Screen{}, wantWidth: 1440, wantHeight: 900},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			width, height := initialWindowSize(tt.screen)
			if width != tt.wantWidth || height != tt.wantHeight {
				t.Fatalf("initialWindowSize() = %dx%d, want %dx%d", width, height, tt.wantWidth, tt.wantHeight)
			}
		})
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
