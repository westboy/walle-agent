package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"golang.org/x/sys/windows"
)

const managedChildCommand = `powershell.exe -NoProfile -NonInteractive -Command "Set-Content -LiteralPath ready.txt -Value 'child running'; Start-Sleep -Seconds 60; Set-Content -LiteralPath late.txt -Value 'child was not stopped'"`

func TestFullAccessShellAvailabilityReportsActionableReason(t *testing.T) {
	status := InspectFullAccessShell()
	ordinary, tokenErr := ordinaryWindowsToken()
	if tokenErr != nil {
		if status.Available || status.ReasonCode != "token_inspection_failed" || !status.Retryable {
			t.Fatalf("token inspection failure = %+v", status)
		}
		return
	}
	if !ordinary {
		if status.Available || status.ReasonCode != "elevated_token" || status.Retryable {
			t.Fatalf("elevated availability = %+v", status)
		}
		return
	}
	if !status.Available && (status.ReasonCode == "" || status.Message == "" || !status.Retryable) {
		t.Fatalf("shell failure lacks retry guidance: %+v", status)
	}
}

func TestWindowsShellPreservesQuotedCommandPaths(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker with spaces.txt")
	shell, err := NewShellExec(dir)
	if err != nil {
		t.Fatal(err)
	}
	input, err := json.Marshal(shellExecInput{Command: fmt.Sprintf(`echo QUOTED-OK>"%s"`, marker)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := shell.InvokableRun(t.Context(), string(input)); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(marker)
	if err != nil || strings.TrimSpace(string(content)) != "QUOTED-OK" {
		t.Fatalf("approved Shell did not preserve the quoted marker path: %q, %v", content, err)
	}
}

func TestWindowsShellJobWaitsForLaunchAndStopsDescendants(t *testing.T) {
	if ordinary, err := ordinaryWindowsToken(); err != nil || !ordinary {
		t.Skip("managed Shell requires an ordinary Windows token")
	}
	workDir := t.TempDir()
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	job, err := newShellJob()
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(job)
	proc, err := startSuspendedShell(job, workDir, managedChildCommand, null, null)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(proc.Process)
	defer windows.CloseHandle(proc.Thread)

	ready := filepath.Join(workDir, "ready.txt")
	if _, err := os.Stat(ready); !os.IsNotExist(err) {
		t.Fatalf("child touched disk before the primary thread was resumed: %v", err)
	}
	if count, err := windows.ResumeThread(proc.Thread); err != nil || count != 1 {
		t.Fatalf("resume thread: %d, %v", count, err)
	}
	waitForShellMarker(t, ready)
	if err := stopShellJob(job); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(workDir, "late.txt")); !os.IsNotExist(err) {
		t.Fatalf("terminated descendant produced the delayed marker: %v", err)
	}
}

func TestFullAccessShellRevocationCancelsManagedCommand(t *testing.T) {
	if ordinary, err := ordinaryWindowsToken(); err != nil || !ordinary {
		t.Skip("managed Shell requires an ordinary Windows token")
	}
	dir := t.TempDir()
	shell, err := NewShellExec(dir)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.RegisterFullAccessBuiltin(tools.Entry{Name: "shell_exec", Risk: tools.RiskHigh, Tool: shell}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := registry.SnapshotFullAccessTools([]string{"shell_exec"})
	if err != nil || len(snapshot) != 1 {
		t.Fatalf("trusted Shell snapshot: %+v, %v", snapshot, err)
	}
	entry := snapshot[0]
	expires := time.Now().Add(25 * time.Second)
	grant, err := tools.NewFullAccessGrant(tools.FullAccessGrantSpec{
		ID: "confirmed", RunID: "run", ConversationID: "conversation", Workspace: dir,
		ExpiresAt: &expires,
		Tools: map[string]tools.ToolCeiling{
			"shell_exec": {Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer grant.Revoke()
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{
		RunID: "run", ConversationID: "conversation", Workspace: dir, WorkspaceMode: "bound", WorkspaceBound: true,
		Approval: tools.NewApprovalManager(eventbus.New(8)), FullAccess: grant,
		ValidateWorkspace: func(context.Context) error { return nil },
	})
	guarded, err := registry.WrapWhitelist([]string{"shell_exec"}, nil, nil)
	if err != nil || len(guarded) != 1 {
		t.Fatalf("wrap Shell: %+v, %v", guarded, err)
	}
	args, err := json.Marshal(shellExecInput{Command: managedChildCommand})
	if err != nil {
		t.Fatal(err)
	}
	type shellResult struct {
		out string
		err error
	}
	finished := make(chan shellResult, 1)
	go func() {
		out, callErr := guarded[0].(tool.InvokableTool).InvokableRun(ctx, string(args))
		finished <- shellResult{out: out, err: callErr}
	}()
	waitForShellMarker(t, filepath.Join(dir, "ready.txt"))
	grant.Revoke()
	var res shellResult
	select {
	case res = <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("revoked managed Shell remained active")
	}
	if _, err := os.Stat(filepath.Join(dir, "late.txt")); !os.IsNotExist(err) {
		t.Fatalf("revoked descendant produced the delayed marker: %v", err)
	}
	// 撤权取消的是授权子上下文而非外层 Run：守卫给模型非致命的中断结果文本，绝不伪装 user_cancelled 杀整轮（§5.7）。
	if res.err != nil || (!strings.Contains(res.out, "工具执行中断") && !strings.Contains(res.out, "已撤回")) {
		t.Fatalf("revoked Shell tool result = %q, err=%v", res.out, res.err)
	}
}

func waitForShellMarker(t *testing.T, path string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for {
		if _, err := os.Stat(path); err == nil {
			return
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatal("expected managed child to start")
		case <-time.After(20 * time.Millisecond):
		}
	}
}
