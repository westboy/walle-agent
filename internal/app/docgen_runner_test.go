package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/docgen"
)

func TestManagedCommandRunnerHelperProcess(t *testing.T) {
	if os.Getenv("WALLE_DOCGEN_RUNNER_HELPER") != "1" {
		return
	}
	switch os.Getenv("WALLE_DOCGEN_RUNNER_HELPER_MODE") {
	case "ok":
		fmt.Fprint(os.Stdout, "helper-ok")
		fmt.Fprint(os.Stderr, "helper-stderr")
		os.Exit(0)
	case "large":
		fmt.Fprint(os.Stdout, strings.Repeat("x", 64<<10))
		os.Exit(0)
	case "sleep":
		time.Sleep(5 * time.Second)
		os.Exit(0)
	default:
		os.Exit(7)
	}
}

func TestManagedCommandRunnerSuccessAndBoundedOutput(t *testing.T) {
	t.Setenv("WALLE_DOCGEN_RUNNER_HELPER", "1")
	t.Setenv("WALLE_DOCGEN_RUNNER_HELPER_MODE", "ok")
	runner := managedCommandRunner{}
	stdout, stderr, exitCode, err := runner.Run(context.Background(), os.Args[0], []string{"-test.run=TestManagedCommandRunnerHelperProcess"}, t.TempDir(), 5*time.Second)
	if err != nil || exitCode != 0 || stdout != "helper-ok" || stderr != "helper-stderr" {
		t.Fatalf("Run = (%q, %q, %d, %v)", stdout, stderr, exitCode, err)
	}
	t.Setenv("WALLE_DOCGEN_RUNNER_HELPER_MODE", "large")
	stdout, _, exitCode, err = runner.Run(context.Background(), os.Args[0], []string{"-test.run=TestManagedCommandRunnerHelperProcess"}, t.TempDir(), 5*time.Second)
	if err != nil || exitCode != 0 || len(stdout) != 32<<10 {
		t.Fatalf("bounded Run = (len=%d, exit=%d, err=%v)", len(stdout), exitCode, err)
	}
}

func TestManagedCommandRunnerCancellationAndTimeout(t *testing.T) {
	t.Setenv("WALLE_DOCGEN_RUNNER_HELPER", "1")
	runner := managedCommandRunner{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, _, err := runner.Run(ctx, os.Args[0], []string{"-test.run=TestManagedCommandRunnerHelperProcess"}, t.TempDir(), time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("parent cancellation = %v", err)
	}

	t.Setenv("WALLE_DOCGEN_RUNNER_HELPER_MODE", "sleep")
	_, _, _, err := runner.Run(context.Background(), os.Args[0], []string{"-test.run=TestManagedCommandRunnerHelperProcess"}, t.TempDir(), 100*time.Millisecond)
	if !errors.Is(err, docgen.ErrPDFBackendTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("child timeout = %v", err)
	}
	var timeoutError *docgen.PDFBackendTimeoutError
	if !errors.As(err, &timeoutError) || !timeoutError.NonFatalTimeout() {
		t.Fatalf("child timeout is not non-fatal: %T %v", err, err)
	}
}
