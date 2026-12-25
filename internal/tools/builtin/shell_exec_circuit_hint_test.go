package builtin

import (
	"context"
	"strings"
	"testing"
)

func TestShellFailureHintIsDeterministicAndDoesNotSuggestAcceptFailure(t *testing.T) {
	shell, err := NewShellExec(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	first, err := shell.InvokableRun(ctx, `{"command":"exit 7"}`)
	if err != nil {
		t.Fatal(err)
	}
	second, err := shell.InvokableRun(ctx, `{"command":"exit 7"}`)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("shell failure hint not deterministic:\n%q\n%q", first, second)
	}
	if strings.Contains(first, "显式接受失败") || !strings.Contains(first, "同一命令后续执行成功会自动结算此前的失败记录") {
		t.Fatalf("unexpected shell failure hint: %s", first)
	}
}
