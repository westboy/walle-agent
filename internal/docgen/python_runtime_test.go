package docgen

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

type pythonRuntimeTestRunner struct {
	run func(context.Context, string, []string, string, time.Duration) (string, string, int, error)
}

func (r pythonRuntimeTestRunner) Run(ctx context.Context, name string, args []string, workDir string, timeout time.Duration) (string, string, int, error) {
	return r.run(ctx, name, args, workDir, timeout)
}

func pythonRuntimeTestArgsHave(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

func newPythonRuntimeTestRuntime(runner CommandRunner) *PythonRuntime {
	pyRuntime := NewPythonRuntime("", runner)
	pyRuntime.lookPath = func(name string) (string, error) {
		if runtime.GOOS == "windows" && name == "py" {
			return `C:\fake\py.exe`, nil
		}
		return filepath.Join(`C:\fake`, name), nil
	}
	return pyRuntime
}

func TestPythonRuntimeAvailableCachesInterpreterAndModules(t *testing.T) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	lookPathCalls := 0
	var imports []string
	pyRuntime := NewPythonRuntime("", pythonRuntimeTestRunner{run: func(_ context.Context, _ string, args []string, _ string, _ time.Duration) (string, string, int, error) {
		if !pythonRuntimeTestArgsHave(args, "-c") {
			t.Fatalf("module probe args = %#v", args)
		}
		imports = append(imports, args[len(args)-1])
		return "", "", 0, nil
	}})
	pyRuntime.now = func() time.Time { return now }
	pyRuntime.lookPath = func(name string) (string, error) {
		lookPathCalls++
		if runtime.GOOS == "windows" && name == "py" {
			return `C:\fake\py.exe`, nil
		}
		return filepath.Join(`C:\fake`, name), nil
	}

	if !pyRuntime.Available(context.Background(), "reportlab") || !pyRuntime.Available(context.Background(), "reportlab") {
		t.Fatal("reportlab should be available")
	}
	if !pyRuntime.Available(context.Background(), "PIL") {
		t.Fatal("PIL should be available")
	}
	if lookPathCalls != 1 || !reflect.DeepEqual(imports, []string{"import reportlab", "import PIL"}) {
		t.Fatalf("cache mismatch: lookPath=%d imports=%#v", lookPathCalls, imports)
	}

	now = now.Add(pythonRuntimeCacheTTL + time.Second)
	if !pyRuntime.Available(context.Background(), "reportlab") {
		t.Fatal("availability should recover after cache expiry")
	}
	if lookPathCalls != 2 || !reflect.DeepEqual(imports, []string{"import reportlab", "import PIL", "import reportlab"}) {
		t.Fatalf("cache did not expire: lookPath=%d imports=%#v", lookPathCalls, imports)
	}
}

func TestPythonRuntimeMissingModuleIsSanitizedAndCached(t *testing.T) {
	calls := 0
	pyRuntime := newPythonRuntimeTestRuntime(pythonRuntimeTestRunner{run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
		calls++
		return "", "secret stderr C:\\private\\python", 1, nil
	}})
	if pyRuntime.Available(context.Background(), "reportlab") || pyRuntime.Available(context.Background(), "reportlab") {
		t.Fatal("missing module should be unavailable")
	}
	_, stderr, _, err := pyRuntime.Run(context.Background(), "reportlab", "script.py", "input.json", "output.pdf")
	if !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("Run error = %v, want ErrBackendUnavailable", err)
	}
	if stderr != "" || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), `C:\private`) {
		t.Fatalf("module failure leaked details: stderr=%q err=%v", stderr, err)
	}
	if calls != 1 {
		t.Fatalf("module probes = %d, want 1", calls)
	}
}

func TestPythonRuntimeRunUsesIsolatedCommandAndArgumentOrder(t *testing.T) {
	scriptPath := filepath.Join(t.TempDir(), "render.py")
	inputPath := filepath.Join(filepath.Dir(scriptPath), "input.json")
	outputPath := filepath.Join(filepath.Dir(scriptPath), "output.pdf")
	var calls [][]string
	var workDirs []string
	var timeouts []time.Duration
	pyRuntime := newPythonRuntimeTestRuntime(pythonRuntimeTestRunner{run: func(_ context.Context, name string, args []string, workDir string, timeout time.Duration) (string, string, int, error) {
		if name == "" {
			t.Fatal("interpreter name is empty")
		}
		calls = append(calls, append([]string(nil), args...))
		workDirs = append(workDirs, workDir)
		timeouts = append(timeouts, timeout)
		if pythonRuntimeTestArgsHave(args, "-c") {
			return "", "", 0, nil
		}
		return "safe stdout", "safe stderr", 0, nil
	}})
	stdout, stderr, exitCode, err := pyRuntime.Run(context.Background(), "reportlab", scriptPath, inputPath, outputPath)
	if err != nil || stdout != "safe stdout" || stderr != "safe stderr" || exitCode != 0 {
		t.Fatalf("Run = (%q, %q, %d, %v)", stdout, stderr, exitCode, err)
	}
	if len(calls) != 2 {
		t.Fatalf("runner calls = %d, want module probe and script", len(calls))
	}
	wantScript := []string{"-I", scriptPath, inputPath, outputPath}
	if runtime.GOOS == "windows" {
		wantScript = append([]string{"-3"}, wantScript...)
	}
	if !reflect.DeepEqual(calls[1], wantScript) {
		t.Fatalf("script args = %#v, want %#v", calls[1], wantScript)
	}
	for _, args := range calls {
		found := false
		for _, arg := range args {
			if arg == "-I" {
				found = true
			}
		}
		if !found {
			t.Fatalf("command is not isolated: %#v", args)
		}
	}
	if workDirs[0] != "" || workDirs[1] != filepath.Dir(scriptPath) || timeouts[0] != pythonModuleTimeout || timeouts[1] != defaultPDFBackendTimeout {
		t.Fatalf("unexpected execution context: workDirs=%#v timeouts=%#v", workDirs, timeouts)
	}

	if _, _, _, err := pyRuntime.Run(context.Background(), "reportlab", scriptPath, inputPath, outputPath); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if len(calls) != 3 {
		t.Fatalf("module probe was not reused: calls=%#v", calls)
	}
}

func TestPythonRuntimeCancellationIsReturnedUnchanged(t *testing.T) {
	t.Run("before probe", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		calls := 0
		pyRuntime := newPythonRuntimeTestRuntime(pythonRuntimeTestRunner{run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
			calls++
			return "", "", 0, nil
		}})
		if _, _, _, err := pyRuntime.Run(ctx, "reportlab", "script.py"); err != context.Canceled {
			t.Fatalf("Run error = %v, want context.Canceled", err)
		}
		if pyRuntime.Available(ctx, "reportlab") || calls != 0 {
			t.Fatalf("cancelled availability ran commands: calls=%d", calls)
		}
	})

	t.Run("runner cancellation", func(t *testing.T) {
		calls := 0
		pyRuntime := newPythonRuntimeTestRuntime(pythonRuntimeTestRunner{run: func(_ context.Context, _ string, args []string, _ string, _ time.Duration) (string, string, int, error) {
			calls++
			if pythonRuntimeTestArgsHave(args, "-c") {
				return "", "", 0, nil
			}
			return "", "", 0, context.Canceled
		}})
		if _, _, _, err := pyRuntime.Run(context.Background(), "reportlab", "script.py"); err != context.Canceled || calls != 2 {
			t.Fatalf("Run = %v, calls=%d", err, calls)
		}
	})

	t.Run("during module probe", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		calls := 0
		pyRuntime := newPythonRuntimeTestRuntime(pythonRuntimeTestRunner{run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
			calls++
			if calls == 1 {
				cancel()
				return "", "", 0, context.Canceled
			}
			return "", "", 0, nil
		}})
		if _, _, _, err := pyRuntime.Run(ctx, "reportlab", "script.py"); err != context.Canceled {
			t.Fatalf("Run error = %v, want context.Canceled", err)
		}
		if calls != 1 {
			t.Fatalf("runner calls = %d, want 1", calls)
		}
		pyRuntime.lookPath = func(string) (string, error) { return "python", nil }
		if !pyRuntime.Available(context.Background(), "reportlab") {
			t.Fatal("cancelled probe should not poison the module cache")
		}
		if calls != 2 {
			t.Fatalf("module probe was cached after cancellation: calls=%d", calls)
		}
	})
}

func TestPythonRuntimeUnavailableAndInvalidInputs(t *testing.T) {
	t.Run("missing interpreter", func(t *testing.T) {
		calls := 0
		lookPathCalls := 0
		pyRuntime := NewPythonRuntime("missing-python", pythonRuntimeTestRunner{run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
			calls++
			return "", "", 0, nil
		}})
		pyRuntime.lookPath = func(string) (string, error) {
			lookPathCalls++
			return "", exec.ErrNotFound
		}
		if pyRuntime.Available(context.Background(), "reportlab") || pyRuntime.Available(context.Background(), "reportlab") {
			t.Fatal("missing interpreter should be unavailable")
		}
		if _, _, _, err := pyRuntime.Run(context.Background(), "reportlab", "script.py"); !errors.Is(err, ErrBackendUnavailable) || calls != 0 {
			t.Fatalf("Run = %v, calls=%d", err, calls)
		}
		if lookPathCalls != 1 {
			t.Fatalf("missing interpreter was not cached: lookPath=%d", lookPathCalls)
		}
	})

	t.Run("invalid module", func(t *testing.T) {
		calls := 0
		pyRuntime := newPythonRuntimeTestRuntime(pythonRuntimeTestRunner{run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
			calls++
			return "", "", 0, nil
		}})
		if _, _, _, err := pyRuntime.Run(context.Background(), "reportlab; print('unsafe')", "script.py"); !errors.Is(err, ErrBackendUnavailable) || calls != 0 {
			t.Fatalf("Run = %v, calls=%d", err, calls)
		}
	})

	t.Run("nil runner", func(t *testing.T) {
		pyRuntime := newPythonRuntimeTestRuntime(nil)
		if pyRuntime.Available(context.Background(), "reportlab") {
			t.Fatal("nil runner should be unavailable")
		}
	})
}

func TestPythonRuntimeRunFailurePreservesCauseWithoutStderr(t *testing.T) {
	cause := errors.New("secret runner cause C:\\private\\python")
	calls := 0
	pyRuntime := newPythonRuntimeTestRuntime(pythonRuntimeTestRunner{run: func(_ context.Context, _ string, args []string, _ string, _ time.Duration) (string, string, int, error) {
		calls++
		if pythonRuntimeTestArgsHave(args, "-c") {
			return "", "", 0, nil
		}
		return "secret stdout", "secret stderr C:\\private\\python", 7, cause
	}})
	_, stderr, exitCode, err := pyRuntime.Run(context.Background(), "reportlab", "script.py")
	if !errors.Is(err, ErrRenderFailed) || !errors.Is(err, cause) {
		t.Fatalf("Run error lost classification/cause: %v", err)
	}
	if stderr != "secret stderr C:\\private\\python" || exitCode != 7 {
		t.Fatalf("raw outputs were not returned separately: %q %d", stderr, exitCode)
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), `C:\private`) {
		t.Fatalf("error leaked runner details: %v", err)
	}
	if calls != 3 {
		t.Fatalf("runner calls = %d, want 3", calls)
	}
}

func TestPythonRuntimeFailureRechecksAndInvalidatesModuleAvailability(t *testing.T) {
	calls := 0
	moduleAvailable := true
	pyRuntime := newPythonRuntimeTestRuntime(pythonRuntimeTestRunner{run: func(_ context.Context, _ string, args []string, _ string, _ time.Duration) (string, string, int, error) {
		calls++
		if pythonRuntimeTestArgsHave(args, "-c") {
			if moduleAvailable {
				return "", "", 0, nil
			}
			return "", "secret module error", 1, nil
		}
		return "", "secret render stderr", 1, nil
	}})
	if !pyRuntime.Available(context.Background(), "reportlab") {
		t.Fatal("module should initially be available")
	}
	_, _, _, err := pyRuntime.Run(context.Background(), "reportlab", "script.py")
	if !errors.Is(err, ErrRenderFailed) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("Run error = %v", err)
	}
	moduleAvailable = false
	_, _, _, err = pyRuntime.Run(context.Background(), "reportlab", "script.py")
	if !errors.Is(err, ErrBackendUnavailable) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("Run after module removal = %v", err)
	}
	if calls < 4 {
		t.Fatalf("runner calls = %d, want at least 4", calls)
	}
}

func TestPythonRuntimeProcessStartFailureInvalidatesInterpreter(t *testing.T) {
	lookPathCalls := 0
	pyRuntime := NewPythonRuntime("", pythonRuntimeTestRunner{run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
		return "", "", 0, nil
	}})
	pyRuntime.lookPath = func(name string) (string, error) {
		lookPathCalls++
		if runtime.GOOS == "windows" && name == "py" {
			return `C:\fake\py.exe`, nil
		}
		return filepath.Join(`C:\fake`, name), nil
	}
	if !pyRuntime.Available(context.Background(), "reportlab") {
		t.Fatal("interpreter should initially be available")
	}
	runner := pythonRuntimeTestRunner{run: func(_ context.Context, _ string, args []string, _ string, _ time.Duration) (string, string, int, error) {
		if pythonRuntimeTestArgsHave(args, "-c") {
			return "", "", 0, nil
		}
		return "", "", 0, exec.ErrNotFound
	}}
	pyRuntime.runner = runner
	_, _, _, err := pyRuntime.Run(context.Background(), "reportlab", "script.py")
	if !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("start failure = %v", err)
	}
	if !pyRuntime.Available(context.Background(), "reportlab") {
		t.Fatal("interpreter cache should be invalidated and recover")
	}
	if lookPathCalls != 2 {
		t.Fatalf("lookPath calls = %d, want 2", lookPathCalls)
	}
}

func TestPythonRuntimePathCandidates(t *testing.T) {
	windows := pythonPathCandidates("windows")
	if len(windows) != 3 || windows[0].name != "py" || !reflect.DeepEqual(windows[0].args, []string{"-3"}) || windows[1].name != "python3" || windows[2].name != "python" {
		t.Fatalf("Windows candidates = %#v", windows)
	}
	linux := pythonPathCandidates("linux")
	if len(linux) != 2 || linux[0].name != "python3" || linux[1].name != "python" {
		t.Fatalf("non-Windows candidates = %#v", linux)
	}
}
