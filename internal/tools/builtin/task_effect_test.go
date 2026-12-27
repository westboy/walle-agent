package builtin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

type taskEffectReceiptJournal struct {
	input  storage.TaskOperationInput
	result storage.FinishTaskOperationInput
	began  bool
}

func (j *taskEffectReceiptJournal) BeginOperation(_ context.Context, input storage.TaskOperationInput) (*storage.TaskOperation, error) {
	j.began = true
	j.input = input
	return &storage.TaskOperation{ID: "operation"}, nil
}

func (j *taskEffectReceiptJournal) FinishOperation(_ context.Context, result storage.FinishTaskOperationInput) error {
	j.result = result
	return nil
}

func TestShellExecKnownExitReceipts(t *testing.T) {
	workspace := t.TempDir()
	for _, tc := range []struct {
		name       string
		args       string
		wantOutput []string
		wantStatus storage.TaskOperationStatus
		wantExit   int
	}{
		{
			name: "non-zero exit preserves output", args: `{"command":"echo shell-failure-marker & exit 7"}`,
			wantOutput: []string{"shell-failure-marker", "退出码非零"}, wantStatus: storage.TaskOperationFailed, wantExit: 7,
		},
		{
			name: "zero exit without output", args: `{"command":"cd ."}`,
			wantOutput: []string{"（无输出）"}, wantStatus: storage.TaskOperationSucceeded, wantExit: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invokable, err := NewShellExec(workspace)
			if err != nil {
				t.Fatal(err)
			}
			journal := &taskEffectReceiptJournal{}
			ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
				RunID: "run", ConversationID: "conversation", Workspace: workspace, WorkspaceBound: true,
				OperationJournal: journal,
			})
			entry := tools.Entry{Name: "shell_exec", Identity: "shell_exec", Risk: tools.RiskLow, Effect: tools.EffectReported, Tool: invokable}
			out, err := tools.ExecuteGuarded(ctx, entry, tc.args, nil)
			if err != nil {
				t.Fatalf("known process exit must remain a tool result: %v", err)
			}
			for _, want := range tc.wantOutput {
				if !strings.Contains(out, want) {
					t.Fatalf("output = %q, want %q", out, want)
				}
			}
			if journal.result.Status != tc.wantStatus {
				t.Fatalf("receipt status = %q, want %q", journal.result.Status, tc.wantStatus)
			}
			var observed tools.EffectEvidence
			if err := json.Unmarshal([]byte(journal.result.Evidence), &observed); err != nil || observed.ExitCode == nil || *observed.ExitCode != tc.wantExit {
				t.Fatalf("receipt = %+v, decode = %v", journal.result, err)
			}
		})
	}
}

func TestWebFetchReadOnlyFailureDoesNotCreateOperation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	serverArgs, err := json.Marshal(map[string]string{"url": server.URL + "?secret=unpublished"})
	if err != nil {
		t.Fatal(err)
	}
	invokable, err := NewWebFetch()
	if err != nil {
		t.Fatal(err)
	}
	journal := &taskEffectReceiptJournal{}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		PermissionMode: tools.PermAuto, RunID: "run", ConversationID: "conversation", Workspace: t.TempDir(), WorkspaceBound: true,
		OperationJournal: journal,
	})
	registry := tools.NewRegistry()
	if err := registry.Register(tools.Entry{Name: "web_fetch", Identity: "web_fetch", Risk: tools.RiskLow, Effect: tools.EffectNone, Tool: invokable}); err != nil {
		t.Fatal(err)
	}
	guarded, err := registry.WrapWhitelist([]string{"web_fetch"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := guarded[0].(*tools.GuardedTool).InvokableRun(ctx, string(serverArgs))
	if err != nil {
		t.Fatalf("read-only HTTP failure must remain a tool result: %v", err)
	}
	if journal.began {
		t.Fatalf("read-only web fetch must not create a reviewable operation: %+v", journal.input)
	}
	if !strings.Contains(out, "503") || strings.Contains(out, "secret") {
		t.Fatalf("unexpected safe tool result: %q", out)
	}
}

func TestFileWriteOutsidePathRejectedBeforeOperationJournal(t *testing.T) {
	workspace := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	relativeOutside, err := filepath.Rel(workspace, outside)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := NewFileWrite(workspace)
	if err != nil {
		t.Fatal(err)
	}
	for _, rejectedPath := range []string{outside, filepath.ToSlash(relativeOutside)} {
		t.Run(rejectedPath, func(t *testing.T) {
			journal := &taskEffectReceiptJournal{}
			ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
				PermissionMode: tools.PermAuto, RunID: "run", ConversationID: "conversation",
				Workspace: workspace, WorkspaceMode: storage.WorkspaceBound, WorkspaceBound: true,
				OperationJournal: journal,
			})
			entry := tools.Entry{Name: "file_write", Identity: "builtin:file_write", Risk: tools.RiskHigh, Effect: tools.EffectReported, Tool: writer}
			args, err := json.Marshal(map[string]string{"path": rejectedPath, "content": "must not write"})
			if err != nil {
				t.Fatal(err)
			}
			out, err := tools.ExecuteGuarded(ctx, entry, string(args), nil)
			if err != nil {
				t.Fatalf("ordinary path rejection escaped the tool boundary: %v", err)
			}
			if journal.began {
				t.Fatalf("pre-execution path rejection created an operation: %+v", journal.input)
			}
			if !strings.Contains(out, "工具调用已拒绝") || strings.Contains(out, outside) || strings.Contains(out, workspace) {
				t.Fatalf("unsafe rejection result: %q", out)
			}
			if _, err := os.Stat(outside); !os.IsNotExist(err) {
				t.Fatalf("outside file was created: %v", err)
			}
		})
	}
}

func TestFileReadOutsidePathReturnsCorrectableToolResult(t *testing.T) {
	workspace := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	relativeOutside, err := filepath.Rel(workspace, outside)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := NewFileRead(workspace)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.Register(tools.Entry{Name: "file_read", Identity: "builtin:file_read", Risk: tools.RiskLow, Effect: tools.EffectNone, Tool: reader}); err != nil {
		t.Fatal(err)
	}
	guarded, err := registry.WrapWhitelist([]string{"file_read"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		PermissionMode: tools.PermAuto, WorkspaceMode: storage.WorkspaceBound, WorkspaceBound: true, Workspace: workspace,
	})
	for _, rejectedPath := range []string{outside, filepath.ToSlash(relativeOutside)} {
		args, err := json.Marshal(map[string]string{"path": rejectedPath})
		if err != nil {
			t.Fatal(err)
		}
		out, err := guarded[0].(*tools.GuardedTool).InvokableRun(ctx, string(args))
		if err != nil {
			t.Fatalf("ordinary read rejection escaped the tool boundary: %v", err)
		}
		if !strings.Contains(out, "工具调用已拒绝") || strings.Contains(out, "outside-secret") || strings.Contains(out, outside) || strings.Contains(out, workspace) {
			t.Fatalf("unsafe read rejection result: %q", out)
		}
	}
}

func TestShellExecTimeoutReturnsModelResult(t *testing.T) {
	workspace := t.TempDir()
	invokable, err := NewShellExec(workspace)
	if err != nil {
		t.Fatal(err)
	}
	journal := &taskEffectReceiptJournal{}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		RunID: "run", ConversationID: "conversation", Workspace: workspace,
		WorkspaceBound: true, OperationJournal: journal,
	})
	command := "sleep 2"
	if runtime.GOOS == "windows" {
		command = "ping -n 3 127.0.0.1"
	}
	out, err := tools.ExecuteGuarded(ctx, tools.Entry{
		Name: "shell_exec", Identity: "shell_exec", Risk: tools.RiskLow,
		Effect: tools.EffectReported, Tool: invokable,
	}, `{"command":`+strconv.Quote(command)+`,"timeout":1}`, nil)
	if err != nil {
		t.Fatalf("timeout must return a model-visible result: %v", err)
	}
	if !strings.Contains(out, "命令执行超时") || !strings.Contains(out, "避免未经检查直接重复") || !strings.Contains(out, "继续本轮可执行的下一步") {
		t.Fatalf("timeout output = %q", out)
	}
	if journal.result.Status != storage.TaskOperationUnknown {
		t.Fatalf("timeout receipt = %q", journal.result.Status)
	}
}

func executeWebFetchReceipt(t *testing.T, rawURL string) (string, storage.FinishTaskOperationInput) {
	t.Helper()
	invokable, err := NewWebFetch()
	if err != nil {
		t.Fatal(err)
	}
	journal := &taskEffectReceiptJournal{}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		PermissionMode: tools.PermAuto, RunID: "run", ConversationID: "conversation", Workspace: t.TempDir(), WorkspaceBound: true,
		OperationJournal: journal,
	})
	args, err := json.Marshal(map[string]string{"url": rawURL})
	if err != nil {
		t.Fatal(err)
	}
	entry := tools.Entry{Name: "web_fetch", Identity: "web_fetch", Risk: tools.RiskLow, Effect: tools.EffectReported, Tool: invokable}
	registry := tools.NewRegistry()
	if err := registry.Register(entry); err != nil {
		t.Fatal(err)
	}
	guarded, err := registry.WrapWhitelist([]string{"web_fetch"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := guarded[0].(*tools.GuardedTool).InvokableRun(ctx, string(args))
	if err != nil {
		t.Fatalf("web_fetch failure must remain a non-fatal tool result: %v", err)
	}
	return out, journal.result
}

func TestWebFetchDispatchBoundaryReceipts(t *testing.T) {
	t.Run("completed response is succeeded", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html><body><article>fetch-success-marker</article></body></html>"))
		}))
		defer server.Close()

		out, result := executeWebFetchReceipt(t, server.URL)
		if result.Status != storage.TaskOperationSucceeded || result.NotStarted || !strings.Contains(out, "fetch-success-marker") {
			t.Fatalf("output = %q, receipt = %+v", out, result)
		}
		var evidence tools.EffectEvidence
		if err := json.Unmarshal([]byte(result.Evidence), &evidence); err != nil {
			t.Fatal(err)
		}
		if evidence.HTTPStatus != http.StatusOK || evidence.Reason != "" {
			t.Fatalf("evidence = %+v", evidence)
		}
	})

	t.Run("request construction failure is not started", func(t *testing.T) {
		out, result := executeWebFetchReceipt(t, "http://[::1")
		if result.Status != storage.TaskOperationFailed || !result.NotStarted {
			t.Fatalf("receipt = %+v, want failed/not_started", result)
		}
		var evidence tools.EffectEvidence
		if err := json.Unmarshal([]byte(result.Evidence), &evidence); err != nil {
			t.Fatal(err)
		}
		if evidence.Reason != "request_build_failed" || !strings.Contains(out, "参数无效") {
			t.Fatalf("output = %q, evidence = %+v", out, evidence)
		}
	})

	t.Run("dispatched request failure is unknown", func(t *testing.T) {
		dispatched := make(chan struct{}, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if hijacker, ok := w.(http.Hijacker); ok {
				if conn, _, err := hijacker.Hijack(); err == nil {
					_ = conn.Close()
				}
			}
			dispatched <- struct{}{}
		}))
		defer server.Close()

		out, result := executeWebFetchReceipt(t, server.URL)
		select {
		case <-dispatched:
		default:
			t.Fatal("request did not reach the test server")
		}
		if result.Status != storage.TaskOperationUnknown || result.NotStarted {
			t.Fatalf("receipt = %+v, want unknown/not not_started", result)
		}
		var evidence tools.EffectEvidence
		if err := json.Unmarshal([]byte(result.Evidence), &evidence); err != nil {
			t.Fatal(err)
		}
		if evidence.Reason != "http_request_failed" || !strings.Contains(out, "核对") || strings.Contains(out, "未发起") || strings.Contains(out, "未启动") {
			t.Fatalf("output = %q, evidence = %+v", out, evidence)
		}
	})

	t.Run("response body failure is unknown", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("partial"))
		}))
		defer server.Close()

		out, result := executeWebFetchReceipt(t, server.URL)
		if result.Status != storage.TaskOperationUnknown || result.NotStarted {
			t.Fatalf("receipt = %+v, want unknown/not not_started", result)
		}
		var evidence tools.EffectEvidence
		if err := json.Unmarshal([]byte(result.Evidence), &evidence); err != nil {
			t.Fatal(err)
		}
		if evidence.Reason != "http_body_read_failed" || !strings.Contains(out, "正文读取中断") || !strings.Contains(out, "核对") {
			t.Fatalf("output = %q, evidence = %+v", out, evidence)
		}
	})
}
