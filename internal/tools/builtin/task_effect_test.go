package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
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

func TestTaskEffectFailureReceiptsDoNotClaimNoEffect(t *testing.T) {
	workspace := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	serverArgs, err := json.Marshal(map[string]string{"url": server.URL + "?secret=unpublished"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		make     func() (tool.InvokableTool, error)
		args     string
		validate func(tools.EffectEvidence) bool
	}{
		{
			name: "shell_exec", make: func() (tool.InvokableTool, error) { return NewShellExec(workspace) }, args: `{"command":"exit 7"}`,
			validate: func(evidence tools.EffectEvidence) bool { return evidence.ExitCode != nil && *evidence.ExitCode == 7 },
		},
		{
			name: "web_fetch", make: NewWebFetch, args: string(serverArgs),
			validate: func(evidence tools.EffectEvidence) bool { return evidence.HTTPStatus == http.StatusServiceUnavailable },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invokable, err := tc.make()
			if err != nil {
				t.Fatal(err)
			}
			journal := &taskEffectReceiptJournal{}
			ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
				RunID: "run", ConversationID: "conversation", Workspace: workspace, WorkspaceBound: true,
				OperationJournal: journal,
			})
			entry := tools.Entry{Name: tc.name, Identity: tc.name, Risk: tools.RiskLow, Effect: tools.EffectReported, Tool: invokable}
			if _, err := tools.ExecuteGuarded(ctx, entry, tc.args, nil); !errors.Is(err, tools.ErrOperationOutcome) {
				t.Fatalf("uncertain side effect did not stop the attempt: %v", err)
			}
			var observed tools.EffectEvidence
			if err := json.Unmarshal([]byte(journal.result.Evidence), &observed); err != nil || !tc.validate(observed) || journal.result.Status != storage.TaskOperationUnknown {
				t.Fatalf("result = %+v, receipt = %+v, decode = %v", journal.result, observed, err)
			}
			safeReceipt, err := json.Marshal(observed)
			if err != nil || string(safeReceipt) != journal.result.Evidence || journal.input.OperationKey == "" {
				t.Fatalf("expected an allowlisted receipt and an operation digest, got %q, %v", safeReceipt, err)
			}
		})
	}
}
