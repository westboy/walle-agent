package tools

import (
	"context"
	"errors"
	"strings"
	"testing"

	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/components/tool/utils"
)

type effectTestJournal struct {
	beginErr, finishErr error
	steps               []string
	input               storage.TaskOperationInput
	result              storage.FinishTaskOperationInput
}

func (j *effectTestJournal) BeginOperation(_ context.Context, input storage.TaskOperationInput) (*storage.TaskOperation, error) {
	j.steps = append(j.steps, "begin")
	j.input = input
	return &storage.TaskOperation{ID: "operation"}, j.beginErr
}

func (j *effectTestJournal) FinishOperation(_ context.Context, input storage.FinishTaskOperationInput) error {
	j.steps = append(j.steps, "finish")
	j.result = input
	return j.finishErr
}

func TestTaskOperationJournalGuardsBeforeEffect(t *testing.T) {
	for _, tc := range []struct {
		name           string
		beginErr       error
		finishErr      error
		wantErr        error
		wantSteps      string
		wantSuppressed bool
	}{
		{name: "persist-before-effect", wantSteps: "begin,invoke,finish"},
		{name: "persistence-failed", beginErr: errors.New("db unavailable"), wantErr: ErrOperationEvidence, wantSteps: "begin"},
		{name: "existing-effect", beginErr: storage.ErrTaskOperationDuplicate, wantSteps: "begin", wantSuppressed: true},
		{name: "receipt-persistence-failed", finishErr: errors.New("db unavailable"), wantErr: ErrOperationOutcome, wantSteps: "begin,invoke,finish"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			journal := &effectTestJournal{beginErr: tc.beginErr, finishErr: tc.finishErr}
			testTool, err := utils.InferTool("sample_effect", "test typed operation receipt", func(ctx context.Context, _ struct{ Arg string }) (string, error) {
				journal.steps = append(journal.steps, "invoke")
				ReportToolEffect(ctx, storage.TaskOperationSucceeded, EffectEvidence{Summary: "已确认结果"})
				return "confirmed", nil
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx := WithRunContext(context.Background(), &RunContext{ConversationID: "conversation", RunID: "run", OperationJournal: journal})
			out, err := ExecuteGuarded(ctx, Entry{Name: "sample_effect", Identity: "builtin:sample_effect", Risk: RiskLow, Effect: EffectReported, Tool: testTool}, `{"Arg":"private test value"}`, nil)
			if !errors.Is(err, tc.wantErr) || strings.Join(journal.steps, ",") != tc.wantSteps {
				t.Fatalf("outcome = %q, %v, steps %v", out, err, journal.steps)
			}
			if tc.wantSuppressed && !strings.Contains(out, "操作未重复执行") {
				t.Fatalf("duplicate result = %q", out)
			}
			if strings.Contains(journal.input.OperationKey, "private") || journal.input.RunID != "run" || journal.input.ConversationID != "conversation" {
				t.Fatalf("unexpected journal input: %+v", journal.input)
			}
			if tc.wantSteps == "begin,invoke,finish" && (journal.result.Status != storage.TaskOperationSucceeded || strings.Contains(journal.result.Evidence, "private")) {
				t.Fatalf("unexpected receipt: %+v", journal.result)
			}
		})
	}
}

func TestTaskOperationKeyUsesNativeEffectIdentity(t *testing.T) {
	entry := Entry{Name: "shell_exec", Identity: "shell_exec", Effect: EffectReported}
	one := taskOperationKey("workspace", entry, `{"command":"echo result","timeout":1}`)
	two := taskOperationKey("workspace", entry, `{"validationItemId":"check","timeout":20,"command":"echo result"}`)
	other := taskOperationKey("workspace", entry, `{"command":"echo other"}`)
	if one != two || one == other {
		t.Fatalf("unexpected stable operation identities: %q %q %q", one, two, other)
	}
}
func TestManagedEditOperationKeyIncludesOriginalText(t *testing.T) {
	entry := Entry{Name: "file_write", Identity: "builtin:file_write", Effect: EffectReported}
	key := func(args string) string { return taskOperationKey("workspace", entry, args) }
	a := key(`{"path":"a","oldText":"one","content":"new"}`)
	if a == key(`{"path":"a","oldText":"two","content":"new"}`) || a == key(`{"path":"a","content":"new"}`) ||
		a != key(`{"content":"new","oldText":"one","path":"a"}`) {
		t.Fatal("incorrect edit replay identity")
	}
}
