package docgen

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	defaultPDFBackendTimeout = 90 * time.Second
	maximumPDFBackendTimeout = 120 * time.Second
	pdfBackendCacheTTL       = 30 * time.Second
)

// LibreOfficeBackend 通过受管 CommandRunner 调用本机 LibreOffice；不拼接 shell，不读取文档正文。
type LibreOfficeBackend struct {
	pathOverride string
	runner       CommandRunner

	mu           sync.Mutex
	cachedPath   string
	cachedSnap   bool
	cacheUntil   time.Time
	probe        func(context.Context) (string, bool, error)
	validatePath func(string) error
	userHomeDir  func() (string, error)
	now          func() time.Time
	timeout      time.Duration
}

// NewLibreOfficeBackend 构造后端；pathOverride 为空时按 PATH 与平台常见位置探测。
func NewLibreOfficeBackend(pathOverride string, runner CommandRunner) *LibreOfficeBackend {
	backend := &LibreOfficeBackend{
		pathOverride: pathOverride,
		runner:       runner,
		userHomeDir:  os.UserHomeDir,
		now:          time.Now,
		timeout:      defaultPDFBackendTimeout,
	}
	backend.probe = backend.probeExecutable
	backend.validatePath = validateExecutablePath
	return backend
}

// ID 返回稳定的后端标识，用于 Report.BackendUsed。
func (b *LibreOfficeBackend) ID() string { return "libreoffice" }

// SupportsInput 表明一期 LibreOffice 后端只接受 DOCX 作为转换源。
func (b *LibreOfficeBackend) SupportsInput(format Format) bool { return format == FormatDOCX }

// Available 惰性探测并缓存 30 秒；不运行 --version，也不启动 LibreOffice。
func (b *LibreOfficeBackend) Available(ctx context.Context) bool {
	_, _, err := b.resolve(ctx)
	return err == nil
}

func (b *LibreOfficeBackend) resolve(ctx context.Context) (string, bool, error) {
	if err := checkContext(ctx); err != nil {
		return "", false, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	if now.Before(b.cacheUntil) {
		if b.cachedPath == "" {
			return "", false, fmt.Errorf("%w: LibreOffice 不可用", ErrBackendUnavailable)
		}
		if err := b.validatePath(b.cachedPath); err == nil {
			return b.cachedPath, b.cachedSnap, nil
		}
		b.cachedPath = ""
		b.cachedSnap = false
		b.cacheUntil = time.Time{}
	}
	executable, snap, err := b.probe(ctx)
	if err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return "", false, err
	}
	if err != nil || executable == "" {
		b.cachedPath = ""
		b.cachedSnap = false
		b.cacheUntil = now.Add(pdfBackendCacheTTL)
		return "", false, fmt.Errorf("%w: LibreOffice 不可用", ErrBackendUnavailable)
	}
	b.cachedPath = executable
	b.cachedSnap = snap
	b.cacheUntil = now.Add(pdfBackendCacheTTL)
	return executable, snap, nil
}

func (b *LibreOfficeBackend) clearCache() {
	b.mu.Lock()
	b.cachedPath = ""
	b.cachedSnap = false
	b.cacheUntil = time.Time{}
	b.mu.Unlock()
}

func libreOfficePathCandidates(goos string) []string {
	candidates := []string{"soffice", "soffice.exe"}
	if goos == "linux" {
		candidates = append(candidates, "libreoffice")
	}
	return candidates
}

func (b *LibreOfficeBackend) probeExecutable(ctx context.Context) (string, bool, error) {
	if err := checkContext(ctx); err != nil {
		return "", false, err
	}
	if b.pathOverride != "" {
		executable, err := resolveExecutableCandidate(b.pathOverride)
		if err != nil || executable == "" {
			return "", false, nil
		}
		return executable, isSnapExecutable(executable), nil
	}
	for _, candidate := range libreOfficePathCandidates(runtime.GOOS) {
		executable, err := exec.LookPath(candidate)
		if err != nil {
			continue
		}
		executable, err = resolveExecutableCandidate(executable)
		if err == nil && executable != "" {
			return executable, isSnapExecutable(executable), nil
		}
	}
	for _, candidate := range commonLibreOfficePaths() {
		executable, err := resolveExecutableCandidate(candidate)
		if err != nil {
			continue
		}
		if executable != "" {
			return executable, isSnapExecutable(executable), nil
		}
	}
	return "", false, nil
}

func resolveExecutableCandidate(candidate string) (string, error) {
	var executable string
	if strings.ContainsAny(candidate, `/\\`) {
		absolute, err := filepath.Abs(candidate)
		if err != nil {
			return "", err
		}
		executable = absolute
	} else {
		located, err := exec.LookPath(candidate)
		if err != nil {
			return "", err
		}
		absolute, err := filepath.Abs(located)
		if err != nil {
			return "", err
		}
		executable = absolute
	}
	if err := validateExecutablePath(executable); err != nil {
		return "", err
	}
	return executable, nil
}

func validateExecutablePath(executable string) error {
	info, err := os.Stat(executable)
	if err != nil || !info.Mode().IsRegular() {
		if err != nil {
			return err
		}
		return fmt.Errorf("executable is not a regular file")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("executable permission denied")
	}
	return nil
}

func commonLibreOfficePaths() []string {
	switch runtime.GOOS {
	case "windows":
		paths := make([]string, 0, 2)
		for _, key := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
			if base := os.Getenv(key); base != "" {
				paths = append(paths, filepath.Join(base, "LibreOffice", "program", "soffice.exe"))
			}
		}
		return paths
	case "darwin":
		return []string{"/Applications/LibreOffice.app/Contents/MacOS/soffice"}
	case "linux":
		return []string{"/usr/bin/soffice", "/snap/bin/libreoffice"}
	default:
		return nil
	}
}

func isSnapExecutable(executable string) bool {
	slashPath := filepath.ToSlash(executable)
	return strings.HasPrefix(slashPath, "/snap/") || strings.Contains(slashPath, "/snap/")
}

// pdfTempDir 让 Engine 在保留临时目录创建与清理职责的同时，获知 snap 的父目录约束。
func (b *LibreOfficeBackend) pdfTempDir(ctx context.Context) (string, error) {
	_, snap, err := b.resolve(ctx)
	if err != nil {
		return "", fmt.Errorf("%w: LibreOffice 不可用", ErrBackendUnavailable)
	}
	if !snap {
		workDir, err := os.MkdirTemp("", "walle-pdf-*")
		if err != nil {
			return "", fmt.Errorf("%w: 无法创建 PDF 临时目录", ErrBackendUnavailable)
		}
		return workDir, nil
	}
	home, err := b.userHomeDir()
	if err != nil || home == "" || !filepath.IsAbs(home) {
		return "", fmt.Errorf("%w: 无法为 snap LibreOffice 创建临时目录", ErrBackendUnavailable)
	}
	parent := filepath.Join(home, "walle-pdf-tmp")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", fmt.Errorf("%w: 无法为 snap LibreOffice 创建临时目录", ErrBackendUnavailable)
	}
	workDir, err := os.MkdirTemp(parent, "walle-pdf-*")
	if err != nil {
		return "", fmt.Errorf("%w: 无法为 snap LibreOffice 创建临时目录", ErrBackendUnavailable)
	}
	return workDir, nil
}

// Convert 使用固定参数数组调用 LibreOffice；stdout/stderr 不进入错误文本或 Report。
func (b *LibreOfficeBackend) Convert(ctx context.Context, srcPath, outDir string) (string, error) {
	executable, _, err := b.resolve(ctx)
	if err != nil {
		if ctxErr := checkContext(ctx); ctxErr != nil {
			return "", ctxErr
		}
		return "", fmt.Errorf("%w: LibreOffice 不可用", ErrBackendUnavailable)
	}
	if b.runner == nil {
		return "", fmt.Errorf("%w: 未装配受管命令执行器", ErrBackendUnavailable)
	}
	profileDir := filepath.Join(filepath.Dir(outDir), "profile")
	args := []string{
		"--headless", "--norestore", "--nolockcheck", "--nodefault", "--nofirststartwizard", "--nologo",
		"-env:UserInstallation=" + pdfFileURL(profileDir),
		"--convert-to", "pdf",
		"--outdir", outDir,
		srcPath,
	}
	timeout := b.timeout
	if timeout <= 0 {
		timeout = defaultPDFBackendTimeout
	}
	if timeout > maximumPDFBackendTimeout {
		timeout = maximumPDFBackendTimeout
	}
	run := func(path string) (int, error) {
		_, _, exitCode, runErr := b.runner.Run(ctx, path, args, filepath.Dir(outDir), timeout)
		return exitCode, runErr
	}
	exitCode, runErr := run(executable)
	if errors.Is(runErr, exec.ErrNotFound) || isPDFStartError(runErr) {
		b.clearCache()
		if retryPath, _, retryErr := b.resolve(ctx); retryErr == nil {
			executable = retryPath
			exitCode, runErr = run(executable)
		}
	}
	if err := checkContext(ctx); err != nil {
		return "", err
	}
	if runErr != nil {
		if errors.Is(runErr, context.DeadlineExceeded) {
			return "", &PDFBackendTimeoutError{Cause: context.DeadlineExceeded}
		}
		if errors.Is(runErr, exec.ErrNotFound) || isPDFStartError(runErr) {
			return "", &pdfBackendStartError{Cause: runErr}
		}
		return "", &pdfConvertError{ExitCode: exitCode, CauseKind: "runner_error", Cause: runErr}
	}
	if exitCode != 0 {
		return "", &pdfConvertError{ExitCode: exitCode, CauseKind: "nonzero_exit"}
	}
	return filepath.Join(outDir, "input.pdf"), nil
}

func isPDFStartError(err error) bool {
	var pathError *os.PathError
	return errors.As(err, &pathError)
}

func pdfFileURL(path string) string {
	slashPath := filepath.ToSlash(path)
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	return (&url.URL{Scheme: "file", Path: slashPath}).String()
}

// pdfBackendStartError 只暴露固定类别，同时保留启动根因供调用方判定。
type pdfBackendStartError struct {
	Cause error
}

func (e *pdfBackendStartError) Error() string {
	return ErrBackendUnavailable.Error() + ": LibreOffice 无法启动"
}

func (e *pdfBackendStartError) Unwrap() []error {
	if e == nil || e.Cause == nil {
		return []error{ErrBackendUnavailable}
	}
	return []error{ErrBackendUnavailable, e.Cause}
}

// pdfConvertError 保留底层 cause 供 errors.Is/As 与脱敏日志定位；Error 文本不拼接原始 cause。
type pdfConvertError struct {
	ExitCode  int
	CauseKind string
	Cause     error
}

func (e *pdfConvertError) Error() string {
	if e == nil {
		return ErrPDFConvertFailed.Error()
	}
	if e.ExitCode > 0 {
		return fmt.Sprintf("%s: exit_code=%d", ErrPDFConvertFailed, e.ExitCode)
	}
	return fmt.Sprintf("%s: cause_kind=%s", ErrPDFConvertFailed, e.CauseKind)
}

func (e *pdfConvertError) Unwrap() []error {
	if e == nil {
		return []error{ErrPDFConvertFailed}
	}
	if e.Cause == nil {
		return []error{ErrPDFConvertFailed}
	}
	return []error{ErrPDFConvertFailed, e.Cause}
}
