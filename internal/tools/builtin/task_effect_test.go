package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

type taskEffectReceiptJournal struct {
	input  storage.TaskOperationInput
	result storage.FinishTaskOperationInput
}

func (j *taskEffectReceiptJournal) BeginOperation(_ context.Context, input storage.TaskOperationInput) (*storage.TaskOperation, error) {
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

func TestTaskEffectUnknownReceiptStopsAttempt(t *testing.T) {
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
		RunID: "run", ConversationID: "conversation", Workspace: t.TempDir(), WorkspaceBound: true,
		OperationJournal: journal,
	})
	entry := tools.Entry{Name: "web_fetch", Identity: "web_fetch", Risk: tools.RiskLow, Effect: tools.EffectReported, Tool: invokable}
	if _, err := tools.ExecuteGuarded(ctx, entry, string(serverArgs), nil); !errors.Is(err, tools.ErrOperationOutcome) {
		t.Fatalf("uncertain side effect did not stop the attempt: %v", err)
	}
	var observed tools.EffectEvidence
	if err := json.Unmarshal([]byte(journal.result.Evidence), &observed); err != nil || observed.HTTPStatus != http.StatusServiceUnavailable || journal.result.Status != storage.TaskOperationUnknown {
		t.Fatalf("result = %+v, receipt = %+v, decode = %v", journal.result, observed, err)
	}
	safeReceipt, err := json.Marshal(observed)
	if err != nil || string(safeReceipt) != journal.result.Evidence || journal.input.OperationKey == "" {
		t.Fatalf("expected an allowlisted receipt and an operation digest, got %q, %v", safeReceipt, err)
	}
}
