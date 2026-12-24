package docgen

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	pythonRuntimeCacheTTL = 30 * time.Second
	pythonModuleTimeout   = 10 * time.Second
)

// PythonRuntime 复用受管 Python 解释器，并缓存解释器与模块的可用性探测结果。
// 所有调用都使用 -I 隔离模式，不安装依赖，也不把子进程输出拼入错误文本。
type PythonRuntime struct {
	pathOverride string
	runner       CommandRunner

	mu               sync.Mutex
	interpreter      pythonInterpreter
	interpreterUntil time.Time
	modules          map[string]pythonModuleAvailability
	lookPath         func(string) (string, error)
	now              func() time.Time
}

type pythonInterpreter struct {
	path string
	args []string
}

type pythonModuleAvailability struct {
	available bool
	until     time.Time
}

// NewPythonRuntime 构造可选 Python 运行时；pathOverride 非空时只探测显式解释器。
func NewPythonRuntime(pathOverride string, runner CommandRunner) *PythonRuntime {
	return &PythonRuntime{
		pathOverride: pathOverride,
		runner:       runner,
		modules:      make(map[string]pythonModuleAvailability),
		lookPath:     exec.LookPath,
		now:          time.Now,
	}
}

// Available 检测解释器并验证指定模块；取消或模块缺失时返回 false。
func (r *PythonRuntime) Available(ctx context.Context, module string) bool {
	available, err := r.available(ctx, module)
	return err == nil && available
}

// Run 在模块可用性复核后执行隔离 Python 脚本；失败只返回固定类别，stdout/stderr 原样单独返回。
func (r *PythonRuntime) Run(ctx context.Context, module, scriptPath string, args ...string) (stdout, stderr string, exitCode int, err error) {
	if err := checkContext(ctx); err != nil {
		return "", "", 0, err
	}
	interpreter, err := r.resolveInterpreter(ctx)
	if err != nil {
		return "", "", 0, err
	}
	available, err := r.moduleAvailable(ctx, interpreter, module)
	if err != nil {
		return "", "", 0, err
	}
	if !available || r.runner == nil {
		return "", "", 0, pythonRuntimeUnavailable(nil)
	}
	if err := checkContext(ctx); err != nil {
		return "", "", 0, err
	}
	commandArgs := append([]string(nil), interpreter.args...)
	commandArgs = append(commandArgs, "-I", scriptPath)
	commandArgs = append(commandArgs, args...)
	timeout := defaultPDFBackendTimeout
	if timeout > maximumPDFBackendTimeout {
		timeout = maximumPDFBackendTimeout
	}
	stdout, stderr, exitCode, runErr := r.runner.Run(ctx, interpreter.path, commandArgs, pythonWorkDir(scriptPath), timeout)
	if ctxErr := checkContext(ctx); ctxErr != nil {
		return stdout, stderr, exitCode, ctxErr
	}
	if errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) {
		return stdout, stderr, exitCode, runErr
	}
	if runErr != nil || exitCode != 0 {
		// 失败不沿用旧“模块可用”缓存；重新探测一次，避免解释器/模块在探测后消失导致 30 秒持续失败。
		if runErr != nil && (errors.Is(runErr, exec.ErrNotFound) || errors.Is(runErr, os.ErrNotExist)) {
			r.invalidateInterpreter()
			return stdout, stderr, exitCode, pythonRuntimeUnavailable(runErr)
		}
		r.invalidateModule(module)
		available, probeErr := r.moduleAvailable(ctx, interpreter, module)
		if probeErr != nil {
			if errors.Is(probeErr, ErrBackendUnavailable) {
				return stdout, stderr, exitCode, pythonRuntimeUnavailable(runErr)
			}
			return stdout, stderr, exitCode, probeErr
		}
		if !available {
			return stdout, stderr, exitCode, pythonRuntimeUnavailable(runErr)
		}
		return stdout, stderr, exitCode, newPythonRuntimeRunError(runErr)
	}
	return stdout, stderr, exitCode, nil
}

func (r *PythonRuntime) available(ctx context.Context, module string) (bool, error) {
	if err := checkContext(ctx); err != nil {
		return false, err
	}
	interpreter, err := r.resolveInterpreter(ctx)
	if err != nil {
		return false, err
	}
	return r.moduleAvailable(ctx, interpreter, module)
}

func (r *PythonRuntime) resolveInterpreter(ctx context.Context) (pythonInterpreter, error) {
	if err := checkContext(ctx); err != nil {
		return pythonInterpreter{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := checkContext(ctx); err != nil {
		return pythonInterpreter{}, err
	}
	now := r.now()
	if now.Before(r.interpreterUntil) {
		if !interpreterPath(r.interpreter) {
			return pythonInterpreter{}, pythonRuntimeUnavailable(nil)
		}
		return r.interpreter, nil
	}
	interpreter, err := r.probeInterpreter(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return pythonInterpreter{}, err
		}
		r.interpreter = pythonInterpreter{}
		r.interpreterUntil = now.Add(pythonRuntimeCacheTTL)
		r.modules = make(map[string]pythonModuleAvailability)
		return pythonInterpreter{}, pythonRuntimeUnavailable(err)
	}
	if !interpreterPath(interpreter) {
		r.interpreter = pythonInterpreter{}
		r.interpreterUntil = now.Add(pythonRuntimeCacheTTL)
		r.modules = make(map[string]pythonModuleAvailability)
		return pythonInterpreter{}, pythonRuntimeUnavailable(nil)
	}
	if r.interpreter.path != interpreter.path || strings.Join(r.interpreter.args, "\x00") != strings.Join(interpreter.args, "\x00") {
		r.modules = make(map[string]pythonModuleAvailability)
	}
	r.interpreter = interpreter
	r.interpreterUntil = now.Add(pythonRuntimeCacheTTL)
	return interpreter, nil
}

func (r *PythonRuntime) probeInterpreter(ctx context.Context) (pythonInterpreter, error) {
	if err := checkContext(ctx); err != nil {
		return pythonInterpreter{}, err
	}
	if r.pathOverride != "" {
		path, err := r.lookPath(r.pathOverride)
		if err != nil || path == "" {
			return pythonInterpreter{}, pythonRuntimeUnavailable(err)
		}
		return pythonInterpreter{path: path}, nil
	}
	for _, candidate := range pythonPathCandidates(runtime.GOOS) {
		if err := checkContext(ctx); err != nil {
			return pythonInterpreter{}, err
		}
		path, err := r.lookPath(candidate.name)
		if err != nil || path == "" {
			continue
		}
		return pythonInterpreter{path: path, args: candidate.args}, nil
	}
	return pythonInterpreter{}, pythonRuntimeUnavailable(nil)
}

func (r *PythonRuntime) invalidateModule(module string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.modules, module)
}

func (r *PythonRuntime) invalidateInterpreter() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.interpreter = pythonInterpreter{}
	r.interpreterUntil = time.Time{}
	r.modules = make(map[string]pythonModuleAvailability)
}

func (r *PythonRuntime) moduleAvailable(ctx context.Context, interpreter pythonInterpreter, module string) (bool, error) {
	if err := checkContext(ctx); err != nil {
		return false, err
	}
	if !validPythonModule(module) || r.runner == nil {
		return false, pythonRuntimeUnavailable(nil)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := checkContext(ctx); err != nil {
		return false, err
	}
	now := r.now()
	if cached, ok := r.modules[module]; ok && now.Before(cached.until) {
		return cached.available, nil
	}
	args := append([]string(nil), interpreter.args...)
	args = append(args, "-I", "-c", "import "+module)
	_, _, exitCode, runErr := r.runner.Run(ctx, interpreter.path, args, "", pythonModuleTimeout)
	if ctxErr := checkContext(ctx); ctxErr != nil {
		return false, ctxErr
	}
	if errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) {
		return false, runErr
	}
	available := runErr == nil && exitCode == 0
	r.modules[module] = pythonModuleAvailability{available: available, until: now.Add(pythonRuntimeCacheTTL)}
	if !available {
		return false, pythonRuntimeUnavailable(runErr)
	}
	return true, nil
}

type pythonPathCandidate struct {
	name string
	args []string
}

func pythonPathCandidates(goos string) []pythonPathCandidate {
	if goos == "windows" {
		return []pythonPathCandidate{
			{name: "py", args: []string{"-3"}},
			{name: "python3"},
			{name: "python"},
		}
	}
	return []pythonPathCandidate{{name: "python3"}, {name: "python"}}
}

func interpreterPath(interpreter pythonInterpreter) bool { return interpreter.path != "" }

func pythonWorkDir(scriptPath string) string {
	if index := strings.LastIndexAny(scriptPath, `/\`); index >= 0 {
		return scriptPath[:index]
	}
	return ""
}

func validPythonModule(module string) bool {
	if module == "" {
		return false
	}
	for _, part := range strings.Split(module, ".") {
		if part == "" {
			return false
		}
		for index, char := range part {
			if char == '_' || char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || index > 0 && char >= '0' && char <= '9' {
				continue
			}
			return false
		}
	}
	return true
}

// pythonRuntimeError 保留启动根因供 errors.Is/As 判定，但对外文本不包含路径或 stderr。
type pythonRuntimeError struct {
	Cause error
}

func (e *pythonRuntimeError) Error() string {
	return ErrBackendUnavailable.Error() + ": Python 运行时不可用"
}

func (e *pythonRuntimeError) Unwrap() []error {
	if e == nil || e.Cause == nil {
		return []error{ErrBackendUnavailable}
	}
	return []error{ErrBackendUnavailable, e.Cause}
}

// pythonRuntimeRunError 保留可判定底层原因，同时确保错误文本不含 stderr、宿主路径或 runner 原文。
type pythonRuntimeRunError struct {
	Cause error
}

func (e *pythonRuntimeRunError) Error() string {
	return ErrRenderFailed.Error() + ": python runtime execution failed"
}

func (e *pythonRuntimeRunError) Unwrap() []error {
	if e == nil || e.Cause == nil {
		return []error{ErrRenderFailed}
	}
	return []error{ErrRenderFailed, e.Cause}
}

func newPythonRuntimeRunError(cause error) error { return &pythonRuntimeRunError{Cause: cause} }

func pythonRuntimeUnavailable(cause error) error {
	return &pythonRuntimeError{Cause: cause}
}
