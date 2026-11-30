package notify

import (
	"runtime"
	"strings"
	"testing"
)

// TestNotifyTruncate 覆盖正文截断契约（全平台一致）：
// 超 120 rune 截断并加省略号；短正文原样返回。
func TestNotifyTruncate(t *testing.T) {
	if got := truncateBody("短通知"); got != "短通知" {
		t.Fatalf("short body changed: %q", got)
	}
	long := strings.Repeat("通", 200)
	got := truncateBody(long)
	if !strings.HasSuffix(got, "…") || len([]rune(got)) != 121 {
		t.Fatalf("long body not truncated to 120+…: %d runes", len([]rune(got)))
	}
	// 恰好等于上限不截断
	exact := strings.Repeat("x", bodyLimit)
	if got := truncateBody(exact); got != exact {
		t.Fatalf("exact-length body should be unchanged")
	}
}

// TestNotifyPlatformContract 覆盖平台编译与降级契约：
// 非 Windows 恒 no-op（Show 返回 nil）且 Available=false；
// Windows 不实弹通知（避免测试打扰用户），仅验证 Available 与截断入口。
// 跨平台编译由 scripts/build.sh 的 GOOS 矩阵覆盖。
func TestNotifyPlatformContract(t *testing.T) {
	if runtime.GOOS == "windows" {
		if !Available() {
			t.Fatal("windows should report Available=true")
		}
		return
	}
	if Available() {
		t.Fatal("non-windows should report Available=false")
	}
	if err := Show("walle 测试", "这是一条测试通知"); err != nil {
		t.Fatalf("non-windows Show should be no-op nil, got %v", err)
	}
}
