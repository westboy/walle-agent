package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

type diagnosticCodedError int

func (e diagnosticCodedError) Error() string { return "database is locked" }
func (e diagnosticCodedError) Code() int     { return int(e) }

func TestDatabaseErrorDiagnosticsUseNumericCodeAndFixedKind(t *testing.T) {
	err := fmt.Errorf("wrapped: %w", diagnosticCodedError(5))
	code, ok := DatabaseErrorCode(err)
	if !ok || code != 5 || DatabaseErrorKind(code) != "sqlite_busy" {
		t.Fatalf("code = %d, ok = %v, kind = %q", code, ok, DatabaseErrorKind(code))
	}
	if _, ok := DatabaseErrorCode(errors.New("database is locked")); ok {
		t.Fatal("unclassified error exposed a database code")
	}
}

func TestDiagnosticErrorTextPreservesRootCause(t *testing.T) {
	err := fmt.Errorf("operation register: %w", errors.New("database is locked"))
	got := DiagnosticErrorText(err)
	if !strings.Contains(got, "database is locked") {
		t.Fatalf("root cause missing: %q", got)
	}
}

func TestDiagnosticErrorTextRedactsSensitiveValues(t *testing.T) {
	secret := "sk-123456789abcdef"
	cause := errors.New(`Post "https://example.com/v1?api_key=` + secret + `": open C:\Users\alice\secret.txt: Authorization: Bearer abcdef123456`)
	got := DiagnosticErrorText(cause)
	for _, unwanted := range []string{"https://example.com", secret, `C:\Users\alice`, "abcdef123456", "secret.txt"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("sensitive value %q leaked: %q", unwanted, got)
		}
	}
	for _, want := range []string{"[url]", "[path]", "[redacted]"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing redaction marker %q: %q", want, got)
		}
	}
}

func TestDiagnosticErrorTextRedactsProviderPayload(t *testing.T) {
	for _, cause := range []error{
		errors.New("error, status code: 401, status: 401 Unauthorized, message: private-provider-body"),
		errors.New(`{"error":{"message":"private-provider-body","type":"unauthorized"}}`),
	} {
		got := DiagnosticErrorText(cause)
		if strings.Contains(got, "private-provider-body") || !strings.Contains(got, "[redacted]") {
			t.Fatalf("provider payload leaked: %q", got)
		}
	}
}

func TestDiagnosticErrorTextRedactsRelativePathsAndToolOutput(t *testing.T) {
	err := errors.New(`read frontend/src/private.go failed: stdout="private-output" stderr='private-error'`)
	got := DiagnosticErrorText(err)
	for _, unwanted := range []string{"frontend/src/private.go", "private-output", "private-error"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("sensitive value %q leaked: %q", unwanted, got)
		}
	}
	for _, want := range []string{"[path]", "[redacted]"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing redaction marker %q: %q", want, got)
		}
	}
}

func TestDiagnosticErrorTextRedactsCommandsAndSQL(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{name: "command", err: errors.New(`exec: "go test ./...": executable file not found`), want: "executable file not found"},
		{name: "sql", err: errors.New("UPDATE conversation_tasks SET revision = revision + 1 WHERE id = ?: database is locked"), want: "database is locked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := DiagnosticErrorText(tc.err)
			if !strings.Contains(got, tc.want) || !strings.Contains(got, "[redacted]") && !strings.Contains(got, "[sql]") {
				t.Fatalf("diagnostic text = %q", got)
			}
			if strings.Contains(got, "go test") || strings.Contains(got, "conversation_tasks") {
				t.Fatalf("command or sql leaked: %q", got)
			}
		})
	}
}

func TestDiagnosticErrorChainHandlesJoinedErrorsAndLimit(t *testing.T) {
	err := errors.Join(fmt.Errorf("outer: %w", errors.New("root")), io.ErrUnexpectedEOF)
	chain := DiagnosticErrorChain(err, 6)
	if len(chain) < 3 || !strings.Contains(strings.Join(chain, ","), "*errors.joinError") || !strings.Contains(strings.Join(chain, ","), "*errors.errorString") {
		t.Fatalf("chain = %v", chain)
	}
	if got := DiagnosticErrorChain(err, 1); len(got) != 1 {
		t.Fatalf("limited chain = %v", got)
	}
}

func TestTaskConflictDetailsPreserveSafeRevisions(t *testing.T) {
	err := fmt.Errorf("wrapped: %w", &TaskConflictError{ExpectedRevision: 214, ActualRevision: 210})
	expected, actual, ok := TaskConflictDetails(err)
	if !ok || expected != 214 || actual != 210 {
		t.Fatalf("details = %d, %d, %v", expected, actual, ok)
	}
	if _, _, ok := TaskConflictDetails(errors.New("task conflict")); ok {
		t.Fatal("unclassified error exposed task revisions")
	}
}

type diagnosticCauseOnlyWrapper struct{ cause error }

func (e *diagnosticCauseOnlyWrapper) Error() string          { return "classified outer failure" }
func (e *diagnosticCauseOnlyWrapper) DiagnosticCause() error { return e.cause }

func TestDiagnosticErrorIsWalksDiagnosticCauseWithoutChangingClassification(t *testing.T) {
	root := errors.New("private sqlite root cause")
	wrapped := &diagnosticCauseOnlyWrapper{cause: fmt.Errorf("save backup: %w", context.DeadlineExceeded)}
	if errors.Is(wrapped, context.DeadlineExceeded) {
		t.Fatal("classification chain must not leak inner context.DeadlineExceeded")
	}
	if !DiagnosticErrorIs(wrapped, context.DeadlineExceeded) {
		t.Fatal("diagnostic chain lost inner context.DeadlineExceeded")
	}
	if DiagnosticErrorIs(wrapped, root) || DiagnosticErrorIs(wrapped, os.ErrPermission) {
		t.Fatal("unrelated sentinel matched in diagnostic chain")
	}
	multi := errors.Join(&diagnosticCauseOnlyWrapper{cause: root}, io.ErrUnexpectedEOF)
	if !DiagnosticErrorIs(multi, root) || !DiagnosticErrorIs(multi, io.ErrUnexpectedEOF) {
		t.Fatal("DiagnosticErrorIs failed on joined diagnostic branches")
	}
}
