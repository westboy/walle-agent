package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/gitdiff"
	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/components/tool/utils"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

type effectTestJournal struct {
	beginErr, finishErr error
	finishErrors        []error
	finishCalls         int
	nilOperation        bool
	steps               []string
	input               storage.TaskOperationInput
	result              storage.FinishTaskOperationInput
}

func (j *effectTestJournal) BeginOperation(_ context.Context, input storage.TaskOperationInput) (*storage.TaskOperation, error) {
	j.steps = append(j.steps, "begin")
	j.input = input
	if j.nilOperation {
		return nil, j.beginErr
	}
	return &storage.TaskOperation{ID: "operation"}, j.beginErr
}

func (j *effectTestJournal) FinishOperation(_ context.Context, input storage.FinishTaskOperationInput) error {
	j.steps = append(j.steps, "finish")
	j.finishCalls++
	j.result = input
	if len(j.finishErrors) > 0 {
		err := j.finishErrors[0]
		j.finishErrors = j.finishErrors[1:]
		return err
	}
	return j.finishErr
}

func TestTaskOperationJournalGuardsBeforeEffect(t *testing.T) {
	beginCause := errors.New("db unavailable")
	for _, tc := range []struct {
		name           string
		beginErr       error
		nilOperation   bool
		finishErr      error
		wantErr        error
		wantSteps      string
		wantSuppressed bool
	}{
		{name: "persist-before-effect", wantSteps: "begin,invoke,finish"},
		{name: "persistence-failed", beginErr: beginCause, wantErr: ErrOperationEvidence, wantSteps: "begin"},
		{name: "nil-operation", nilOperation: true, wantErr: ErrOperationEvidence, wantSteps: "begin"},
		{name: "existing-effect", beginErr: storage.ErrTaskOperationDuplicate, wantSteps: "begin", wantSuppressed: true},
		{name: "receipt-persistence-failed", finishErr: errors.New("db unavailable"), wantErr: ErrOperationEvidence, wantSteps: "begin,invoke,finish"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			journal := &effectTestJournal{beginErr: tc.beginErr, nilOperation: tc.nilOperation, finishErr: tc.finishErr}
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
			if tc.beginErr != nil && tc.wantErr == ErrOperationEvidence {
				// §4.1：分类链不穿透内层 cause（避免底层超时/DB 哨兵被外层误分类），诊断链必须能读到根因文本。
				if errors.Is(err, tc.beginErr) || !strings.Contains(storage.DiagnosticErrorText(err), tc.beginErr.Error()) {
					t.Fatalf("operation evidence classification/diagnostic separation broken: %v", err)
				}
			}
			if tc.wantSuppressed && (!strings.Contains(out, "本次未执行") || !strings.Contains(out, "请勿假定此前操作已成功")) {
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

func TestJournaledRejectionWithoutTrustedReceiptIsNonFatalAndNotMarkedNotStarted(t *testing.T) {
	journal := &effectTestJournal{}
	testTool, err := utils.InferTool("sample_effect", "test missing rejection receipt", func(context.Context, struct{}) (string, error) {
		return "", ErrToolRejected
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRunContext(context.Background(), &RunContext{ConversationID: "conversation", RunID: "run", OperationJournal: journal})
	out, err := ExecuteGuarded(ctx, Entry{Name: "sample_effect", Identity: "builtin:sample_effect", Effect: EffectReported, Tool: testTool}, `{}`, nil)
	if err != nil || !strings.Contains(out, "工具回执待核对") || !strings.Contains(out, "未提供可信的未执行回执") {
		t.Fatalf("missing receipt result = %q, err = %v, want non-fatal guidance", out, err)
	}
	if journal.result.NotStarted || journal.result.Status != storage.TaskOperationUnknown {
		t.Fatalf("untrusted rejection must not persist not_started=true: %+v", journal.result)
	}
}

func TestOrdinaryErrorDoesNotPersistRejectedReceipt(t *testing.T) {
	journal := &effectTestJournal{}
	testTool, err := utils.InferTool("sample_effect", "test rejected receipt scope", func(ctx context.Context, _ struct{}) (string, error) {
		ReportToolRejected(ctx, "test", "a.txt")
		return "", errTestToolFailed
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRunContext(context.Background(), &RunContext{ConversationID: "conversation", RunID: "run", OperationJournal: journal})
	_, err = ExecuteGuarded(ctx, Entry{Name: "sample_effect", Identity: "builtin:sample_effect", Effect: EffectReported, Tool: testTool}, `{}`, nil)
	if !errors.Is(err, errTestToolFailed) {
		t.Fatal(err)
	}
	if journal.result.NotStarted {
		t.Fatal("ordinary error persisted as retryable rejection")
	}
}

func TestNotStartedErrorPersistsRetryableReceipt(t *testing.T) {
	journal := &effectTestJournal{}
	cause := errors.New("injected pre-write I/O failure")
	testTool, err := utils.InferTool("sample_effect", "test trusted not-started receipt", func(ctx context.Context, _ struct{}) (string, error) {
		ReportToolNotStarted(ctx, EffectEvidence{Summary: "写入未启动"})
		return "", fmt.Errorf("%w: %w", ErrToolNotStarted, cause)
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRunContext(context.Background(), &RunContext{ConversationID: "conversation", RunID: "run", OperationJournal: journal})
	postHooks := 0
	guard := &GuardedTool{
		Entry: Entry{Name: "sample_effect", Identity: "builtin:sample_effect", Effect: EffectReported, Tool: testTool},
		postHook: func(context.Context, string, json.RawMessage, string, error) error {
			postHooks++
			return nil
		},
	}
	out, err := guard.InvokableRun(ctx, `{}`)
	if err != nil || !strings.Contains(out, "工具调用未执行") || !strings.Contains(out, cause.Error()) {
		t.Fatalf("not-started result = %q, %v", out, err)
	}
	if journal.result.Status != storage.TaskOperationFailed || !journal.result.NotStarted {
		t.Fatalf("not-started receipt = %+v", journal.result)
	}
	if postHooks != 0 {
		t.Fatalf("post hooks ran after a trusted not-started result: %d", postHooks)
	}
}

func TestFileWriteOrdinaryUnknownErrorReturnsToModelWithAudit(t *testing.T) {
	journal := &effectTestJournal{}
	cause := errors.New("injected write failure")
	testTool, err := utils.InferTool("file_write", "test unknown file write boundary", func(ctx context.Context, _ struct{}) (string, error) {
		ReportToolEffect(ctx, storage.TaskOperationUnknown, EffectEvidence{Summary: "写入结果待核验"})
		return "", cause
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRunContext(context.Background(), &RunContext{ConversationID: "conversation", RunID: "run", OperationJournal: journal})
	out, err := ExecuteGuarded(ctx, Entry{Name: "file_write", Identity: "builtin:file_write", Risk: RiskLow, Effect: EffectReported, Tool: testTool}, `{"path":"x"}`, nil)
	// 非高风险核验的 file_write 普通 unknown 只记审计并交模型核对现场，不包 ErrOperationOutcome 停轮（§5.7）。
	if err != nil || !strings.Contains(out, "未完全确认") || !strings.Contains(out, cause.Error()) {
		t.Fatalf("ordinary unknown write result = %q, err = %v, want non-fatal audit notice", out, err)
	}
	if journal.result.Status != storage.TaskOperationUnknown || journal.result.NotStarted {
		t.Fatalf("unknown write receipt = %+v", journal.result)
	}
}

func TestFullAccessDoesNotPersistHostTargetPath(t *testing.T) {
	journal := &effectTestJournal{}
	testTool, err := utils.InferTool("file_write", "test host path evidence", func(ctx context.Context, _ struct{}) (string, error) {
		ReportToolEffect(ctx, storage.TaskOperationSucceeded, EffectEvidence{Summary: "已写入", Path: `C:\outside\x`})
		return "done", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRunContext(context.Background(), &RunContext{ConversationID: "conversation", RunID: "run", OperationJournal: journal, FullAccess: &FullAccessGrant{}})
	if _, err := ExecuteGuarded(ctx, Entry{Name: "file_write", Identity: "builtin:file_write", Effect: EffectReported, Tool: testTool}, `{}`, nil); err != nil {
		t.Fatal(err)
	}
	if journal.result.TargetPath != "" {
		t.Fatalf("host target path persisted: %q", journal.result.TargetPath)
	}
}

func TestFullAccessWriteConflictKeepsOnlySafeRelativeTargetPath(t *testing.T) {
	for _, tc := range []struct {
		name         string
		path         string
		want         string
		wantConflict string
	}{
		{name: "primary workspace", path: "docs/a.md", want: "docs/a.md", wantConflict: "version-1"},
		// 宿主绝对路径不允许落 target_path 列；存储约束要求 conflict_version 仅绑定非空相对 target_path，故一并留空且只记 Evidence。
		{name: "host absolute", path: filepath.Join(t.TempDir(), "outside.txt"), want: "", wantConflict: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			journal := &effectTestJournal{}
			implementation, err := utils.InferTool("file_write", "test full access write conflict", func(ctx context.Context, _ struct{}) (string, error) {
				ReportWriteConflict(ctx, tc.path, "version-1")
				return "", fmt.Errorf("%w: %w", ErrToolRejected, gitdiff.ErrWriteConflict)
			})
			if err != nil {
				t.Fatal(err)
			}
			registry := NewRegistry()
			if err := registry.RegisterFullAccessBuiltin(Entry{Name: "file_write", Identity: "builtin:file_write", Risk: RiskHigh, Effect: EffectReported, Tool: implementation}); err != nil {
				t.Fatal(err)
			}
			entry, _ := registry.Get("file_write")
			expires := time.Now().Add(time.Minute)
			grant, err := NewFullAccessGrant(FullAccessGrantSpec{ID: "grant", RunID: "run", ConversationID: "conversation",
				Workspace: t.TempDir(), ExpiresAt: &expires,
				Tools: map[string]ToolCeiling{entry.Name: {Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk}},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer grant.Revoke()
			rc := &RunContext{ConversationID: "conversation", RunID: "run", Workspace: grant.spec.Workspace,
				WorkspaceBound: true, WorkspaceMode: "bound", FullAccess: grant, OperationJournal: journal,
				Approval: NewApprovalManager(eventbus.New(8)), ValidateWorkspace: func(context.Context) error { return nil },
			}
			guarded, err := registry.WrapWhitelist([]string{"file_write"}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			out, err := guarded[0].(*GuardedTool).InvokableRun(WithRunContext(context.Background(), rc), `{}`)
			if err != nil || !strings.Contains(out, "写入未启动") {
				t.Fatalf("write conflict result = %q, %v", out, err)
			}
			if journal.result.TargetPath != tc.want || journal.result.ConflictVersion != tc.wantConflict ||
				journal.result.Status != storage.TaskOperationFailed || !journal.result.NotStarted {
				t.Fatalf("conflict receipt = %+v, want target %q", journal.result, tc.want)
			}
			// §4.3/§10.1：evidence JSON 列同样不得持久化宿主绝对路径（不只清空 target_path 列）。
			if tc.want != "" && !strings.Contains(journal.result.Evidence, tc.want) {
				t.Fatalf("workspace-relative path missing from evidence JSON: %s", journal.result.Evidence)
			}
			if tc.want == "" && (strings.Contains(journal.result.Evidence, "outside.txt") || strings.Contains(journal.result.Evidence, tc.path)) {
				t.Fatalf("host absolute path leaked into evidence JSON: %s", journal.result.Evidence)
			}
		})
	}
}

func TestEffectTargetPathNormalization(t *testing.T) {
	got := effectTargetPath(`A\B.TXT`)
	want := "A/B.TXT"
	if runtime.GOOS == "windows" {
		want = "a/b.txt"
	}
	if got != want {
		t.Fatalf("target path = %q, want %q", got, want)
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

func TestManagedEditOperationKeyNormalizesLineEndings(t *testing.T) {
	entry := Entry{Name: "file_write", Identity: "builtin:file_write", Effect: EffectReported}
	key := func(args string) string { return taskOperationKey("workspace", entry, args) }
	crlf := key(`{"path":"a","oldText":"a\r\nb","content":"x\r\ny"}`)
	lf := key(`{"path":"a","oldText":"a\nb","content":"x\ny"}`)
	if crlf != lf {
		t.Fatal("newline-equivalent edits have different operation keys")
	}
	if crlf == key(`{"path":"a","oldText":"a\nb","content":"x\ny","append":true}`) {
		t.Fatal("replacement key ignores append")
	}
	legacy := func(args string) string { return legacyTaskOperationKey("workspace", entry, args) }
	if legacy(`{"path":"a","oldText":"a\r\nb","content":"x\r\ny"}`) == legacy(`{"path":"a","oldText":"a\nb","content":"x\ny"}`) {
		t.Fatal("legacy key lost original text identity")
	}
}

func TestUnknownEffectOnlyStopsExplicitReviewOperation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		policy  PostExecutionReviewPolicy
		wantErr bool
	}{{"ordinary", PostExecutionReviewNever, false}, {"explicit review", PostExecutionReviewRequired, true}} {
		t.Run(tc.name, func(t *testing.T) {
			journal := &effectTestJournal{}
			implementation, err := utils.InferTool("effect", "effect test", func(ctx context.Context, _ struct{}) (string, error) {
				ReportToolEffect(ctx, storage.TaskOperationUnknown, EffectEvidence{Summary: "结果无法确认"})
				return "partial", errors.New("injected I/O failure")
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx := WithRunContext(context.Background(), &RunContext{ConversationID: "c", RunID: "r", OperationJournal: journal})
			guard := &GuardedTool{Entry: Entry{Name: "effect", Tool: implementation, Effect: EffectReported, PostExecutionReview: tc.policy}}
			out, err := guard.InvokableRun(ctx, `{}`)
			if tc.wantErr && !errors.Is(err, ErrOperationOutcome) {
				t.Fatalf("error = %v", err)
			}
			if !tc.wantErr && (err != nil || !strings.Contains(out, "未完全确认") || !strings.Contains(out, "injected I/O failure")) {
				t.Fatalf("out = %q, err = %v", out, err)
			}
			if journal.input.ReviewRequired != tc.wantErr {
				t.Fatalf("review snapshot = %v", journal.input.ReviewRequired)
			}
		})
	}
}

func TestShellOperationKeyIncludesDirectoryAndVersion(t *testing.T) {
	entry := Entry{Name: "shell_exec", Identity: "builtin:shell_exec", Version: "1", Effect: EffectReported}
	root := taskOperationKey("/workspace", entry, `{"command":"go test ./...","cwd":"."}`)
	frontend := taskOperationKey("/workspace", entry, `{"command":"go test ./...","cwd":"frontend"}`)
	if root == frontend {
		t.Fatal("different shell directories must have different operation keys")
	}
	entry.Version = "2"
	if root == taskOperationKey("/workspace", entry, `{"command":"go test ./...","cwd":"."}`) {
		t.Fatal("tool version must be part of the shell operation identity")
	}
}

type diagnosticCodedError int

func (e diagnosticCodedError) Error() string { return "database is locked" }
func (e diagnosticCodedError) Code() int     { return int(e) }

func TestOperationEvidenceDiagnosticsPreserveStageCodeAndCause(t *testing.T) {
	cause := diagnosticCodedError(5)
	err := NewOperationEvidenceError(OperationEvidenceRegister, "operation-1", cause)
	if !errors.Is(err, ErrOperationEvidence) {
		t.Fatalf("operation evidence sentinel was lost: %v", err)
	}
	if errors.Is(err, cause) {
		t.Fatalf("operation evidence classification chain must not unwrap to inner cause: %v", err)
	}
	var causeCarrier interface{ DiagnosticCause() error }
	if !errors.As(err, &causeCarrier) || !errors.Is(causeCarrier.DiagnosticCause(), cause) {
		t.Fatalf("operation evidence diagnostic cause chain was lost: %v", err)
	}
	if strings.Contains(err.Error(), "database is locked") {
		t.Fatalf("public error leaked storage text: %v", err)
	}
	stage, operationID, ok := OperationEvidenceDetails(fmt.Errorf("wrapped: %w", err))
	if !ok || stage != OperationEvidenceRegister || operationID != "operation-1" {
		t.Fatalf("details = %q, %q, %v", stage, operationID, ok)
	}
	core, logs := observer.New(zap.DebugLevel)
	logToolResult(context.Background(), zap.New(core), Entry{Name: "shell_exec", Effect: EffectReported}, false, err, time.Now())
	rows := logs.FilterMessage("tool.finished").All()
	if len(rows) != 1 {
		t.Fatalf("tool logs = %+v", logs.All())
	}
	fields := rows[0].ContextMap()
	if fields["operation_stage"] != OperationEvidenceRegister || fields["operation_id"] != "operation-1" ||
		fields["sqlite_code"] != int64(5) || fields["sqlite_kind"] != "sqlite_busy" ||
		fields["cause_kind"] != "operation_evidence" || fields["root_cause_kind"] != "database_error" {
		t.Fatalf("fields = %v", fields)
	}
	if !strings.Contains(fmt.Sprint(fields["error"]), "database is locked") || !strings.Contains(fmt.Sprint(fields["error_chain"]), "OperationEvidenceError") {
		t.Fatalf("root cause diagnostics missing: %v", fields)
	}
}

func TestJournaledFailureIncludesCorrectionNotice(t *testing.T) {
	journal := &effectTestJournal{}
	testTool, err := utils.InferTool("fail_probe", "business failure", func(ctx context.Context, _ struct{}) (string, error) {
		ReportToolEffect(ctx, storage.TaskOperationFailed, EffectEvidence{Summary: "预期业务失败"})
		return "failed", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ctx = WithRunContext(ctx, &RunContext{OperationJournal: journal})
	output, err := ExecuteGuarded(ctx, Entry{Name: "fail_probe", Tool: testTool, Risk: RiskLow, Effect: EffectReported}, `{}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, operationFailureCorrectionNotice) {
		t.Fatalf("output = %q, want correction notice", output)
	}
	if journal.result.Status != storage.TaskOperationFailed {
		t.Fatalf("journal result = %+v", journal.result)
	}
}

func TestDocumentRenderConflictTargetPaths(t *testing.T) {
	absolute := filepath.Join(t.TempDir(), "report.pdf")
	for _, tc := range []struct {
		name, tool, args string
		want             []string
	}{
		{name: "pdf fallback", tool: "document_render", args: `{"path":"Out/Report.PDF","format":"pdf","fallbackFormat":"docx"}`, want: []string{"Out/Report.PDF", "Out/Report.docx"}},
		{name: "pdf without fallback", tool: "document_render", args: `{"path":"out/report.pdf","format":"pdf"}`, want: []string{"out/report.pdf"}},
		{name: "fallback only applies to pdf", tool: "document_render", args: `{"path":"out/report.docx","format":"docx","fallbackFormat":"docx"}`, want: []string{"out/report.docx"}},
		{name: "escaping path", tool: "document_render", args: `{"path":"../report.pdf","format":"pdf","fallbackFormat":"docx"}`},
		{name: "backslash escaping path", tool: "document_render", args: `{"path":"..\\report.pdf","format":"pdf","fallbackFormat":"docx"}`},
		{name: "backslash local path", tool: "document_render", args: `{"path":"Out\\Report.PDF","format":"pdf","fallbackFormat":"docx"}`, want: []string{"Out/Report.PDF", "Out/Report.docx"}},
		{name: "absolute path", tool: "document_render", args: fmt.Sprintf(`{"path":%q,"format":"pdf","fallbackFormat":"docx"}`, absolute)},
		{name: "other tool", tool: "file_write", args: `{"path":"out/report.pdf"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.want
			if runtime.GOOS == "windows" {
				for i := range want {
					want[i] = strings.ToLower(want[i])
				}
			}
			if got := documentRenderConflictTargetPaths(tc.tool, tc.args); !reflect.DeepEqual(got, want) {
				t.Fatalf("candidate paths = %#v, want %#v", got, want)
			}
		})
	}
}

func TestDocumentRenderPassesFallbackConflictTargetsAndReceiptPath(t *testing.T) {
	journal := &effectTestJournal{}
	implementation, err := utils.InferTool("document_render", "document conflict target test", func(ctx context.Context, _ struct{}) (string, error) {
		ReportToolEffect(ctx, storage.TaskOperationSucceeded, EffectEvidence{Summary: "已生成", Path: "output/report.docx"})
		return "generated", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rc := &RunContext{ConversationID: "conversation", RunID: "run", OperationJournal: journal}
	ctx := WithRunContext(context.Background(), rc)
	out, executed, err := invokeJournaledTool(ctx, rc,
		Entry{Name: "document_render", Identity: "document_render", Effect: EffectReported, Tool: implementation},
		`{"path":"output/report.pdf","format":"pdf","fallbackFormat":"docx"}`, nil)
	if err != nil || !executed || out != "generated" {
		t.Fatalf("render = %q, executed=%v, err=%v", out, executed, err)
	}
	if !reflect.DeepEqual(journal.input.ConflictTargetPaths, documentRenderConflictTargetPaths("document_render", `{"path":"output/report.pdf","format":"pdf","fallbackFormat":"docx"}`)) {
		t.Fatalf("journal conflict targets = %#v", journal.input.ConflictTargetPaths)
	}
	if journal.input.TargetPath != "" {
		t.Fatalf("document request target must remain in memory only: %q", journal.input.TargetPath)
	}
	if journal.result.TargetPath != effectTargetPath("output/report.docx") {
		t.Fatalf("receipt target = %q", journal.result.TargetPath)
	}
}

func TestDocumentRenderWriteConflictReturnsFixedGuidance(t *testing.T) {
	journal := &effectTestJournal{beginErr: storage.ErrTaskWriteConflict}
	invoked := false
	implementation, err := utils.InferTool("document_render", "document conflict guidance test", func(context.Context, struct{}) (string, error) {
		invoked = true
		return "unexpected", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rc := &RunContext{ConversationID: "conversation", RunID: "run", OperationJournal: journal}
	ctx := WithRunContext(context.Background(), rc)
	out, executed, err := invokeJournaledTool(ctx, rc, Entry{Name: "document_render", Identity: "document_render", Effect: EffectReported, Tool: implementation},
		`{"path":"output/report.pdf","format":"pdf","fallbackFormat":"docx"}`, nil)
	want := "[工具调用已拒绝] 目标文件存在未解决的写冲突，请先读取当前版本并完成原 file_write 冲突恢复或接受失败，再重新生成。"
	if err != nil || executed || invoked || out != want || strings.Join(journal.steps, ",") != "begin" {
		t.Fatalf("conflict = %q, executed=%v, invoked=%v, err=%v, steps=%v", out, executed, invoked, err, journal.steps)
	}
}

func TestOpaqueNotStartedWithoutReceiptReturnsModelResultAndUnknownAudit(t *testing.T) {
	journal := &effectTestJournal{}
	implementation, err := utils.InferTool("opaque", "opaque missing receipt fixture", func(context.Context, struct{}) (string, error) {
		return "", ErrToolNotStarted
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRunContext(context.Background(), &RunContext{ConversationID: "c", RunID: "r", OperationJournal: journal})
	guard := &GuardedTool{Entry: Entry{Name: "opaque", Tool: implementation, Effect: EffectOpaque}}
	out, err := guard.InvokableRun(ctx, `{}`)
	if err != nil || !strings.Contains(out, "工具调用未执行") {
		t.Fatalf("opaque not-started result = %q, err = %v, want non-fatal model feedback", out, err)
	}
	// EffectOpaque 未提供可信未启动回执时账本如实保留 unknown 审计，既不伪造 not_started=true，也不包 operation_evidence 停轮。
	if journal.result.Status != storage.TaskOperationUnknown || journal.result.NotStarted {
		t.Fatalf("opaque untrusted not-started receipt = %+v, want unknown audit", journal.result)
	}
}

func TestOpaqueNotStartedReturnsModelResultWithTrustedReceipt(t *testing.T) {
	journal := &effectTestJournal{}
	implementation, err := utils.InferTool("opaque", "opaque prestart fixture", func(ctx context.Context, _ struct{}) (string, error) {
		ReportToolNotStarted(ctx, EffectEvidence{Summary: "进程未启动"})
		return "", fmt.Errorf("%w: process missing", ErrToolNotStarted)
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRunContext(context.Background(), &RunContext{ConversationID: "c", RunID: "r", OperationJournal: journal})
	guard := &GuardedTool{Entry: Entry{Name: "opaque", Tool: implementation, Effect: EffectOpaque}}
	out, err := guard.InvokableRun(ctx, `{}`)
	if err != nil || !strings.Contains(out, "工具调用未执行") || !strings.Contains(out, "process missing") {
		t.Fatalf("opaque not-started result = %q, %v", out, err)
	}
	if journal.result.Status != storage.TaskOperationFailed || !journal.result.NotStarted {
		t.Fatalf("opaque not-started receipt = %+v", journal.result)
	}
}

func TestFinishOperationDomainConflictIsFatal(t *testing.T) {
	for _, cause := range []error{storage.ErrTaskConflict, storage.ErrNotFound, storage.ErrTaskPolicyRequired} {
		t.Run(cause.Error(), func(t *testing.T) {
			journal := &effectTestJournal{finishErr: cause}
			invoked := false
			implementation, err := utils.InferTool("sample_effect", "receipt conflict fixture", func(ctx context.Context, _ struct{}) (string, error) {
				invoked = true
				ReportToolEffect(ctx, storage.TaskOperationSucceeded, EffectEvidence{Summary: "已执行"})
				return "confirmed", nil
			})
			if err != nil {
				t.Fatal(err)
			}
			guard := &GuardedTool{Entry: Entry{Name: "sample_effect", Identity: "builtin:sample_effect", Risk: RiskLow, Effect: EffectReported, Tool: implementation}}
			ctx := WithRunContext(t.Context(), &RunContext{ConversationID: "conversation", RunID: "run", OperationJournal: journal})
			out, err := guard.InvokableRun(ctx, `{}`)
			if !invoked || !errors.Is(err, storage.ErrTaskConflict) || !fatalToolError(err) {
				t.Fatalf("out = %q, invoked = %v, err = %v", out, invoked, err)
			}
			if out != "confirmed" {
				t.Fatalf("executed output was lost: %q", out)
			}
			if !storage.DiagnosticErrorIs(err, cause) {
				t.Fatalf("diagnostic cause was lost: %v", err)
			}
		})
	}
}

func TestTaskOperationAdmissionRejectionDoesNotBecomeEvidenceFailure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		beginErr error
		want     string
	}{
		{name: "needs review", beginErr: fmt.Errorf("wrapped: %w", storage.ErrTaskNeedsReview), want: "待核验的高风险未知结果"},
		{name: "task conflict", beginErr: storage.ErrTaskConflict, want: "任务状态或执行归属已变化"},
		{name: "policy required", beginErr: storage.ErrTaskPolicyRequired, want: "状态策略"},
		{name: "write conflict", beginErr: storage.ErrTaskWriteConflict, want: "目标文件存在未解决的写冲突"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			journal := &effectTestJournal{beginErr: tc.beginErr}
			invoked := false
			implementation, err := utils.InferTool("file_write", "task admission rejection fixture", func(context.Context, struct {
				Path    string `json:"path"`
				Content string `json:"content"`
			}) (string, error) {
				invoked = true
				return "unexpected execution", nil
			})
			if err != nil {
				t.Fatal(err)
			}
			rc := &RunContext{ConversationID: "conversation", RunID: "run", OperationJournal: journal}
			ctx := WithRunContext(context.Background(), rc)
			out, executed, err := invokeJournaledTool(ctx, rc,
				Entry{Name: "file_write", Identity: "builtin:file_write", Effect: EffectReported, Tool: implementation},
				`{"path":"a.txt","content":"next"}`, nil)
			if err != nil || executed || invoked || !strings.Contains(out, tc.want) || strings.Join(journal.steps, ",") != "begin" {
				t.Fatalf("admission rejection = %q, executed=%v, invoked=%v, err=%v, steps=%v", out, executed, invoked, err, journal.steps)
			}
			if errors.Is(err, ErrOperationEvidence) || errors.Is(err, ErrOperationOutcome) {
				t.Fatalf("domain admission rejection became a fatal evidence error: %v", err)
			}
		})
	}
}
