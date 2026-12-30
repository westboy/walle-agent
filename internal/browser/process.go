package browser

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	maxBrowserDiagnostics = 8 * 1024
	maxBrowserStderrLine  = 64 * 1024
)

var devToolsEndpointPattern = regexp.MustCompile(`DevTools listening on\s+(ws://\S+)`)

type launchConfig struct {
	Executable string
	ProfileDir string
	Args       []string
}

type managedProcess interface {
	Endpoint(context.Context) (string, error)
	Wait() <-chan error
	Done() <-chan struct{}
	Stop(context.Context) error
}

type processStarter func(context.Context, launchConfig) (managedProcess, error)

type browserProcess struct {
	cmd           *exec.Cmd
	state         *processState
	stderrReader  *os.File
	endpoint      chan string
	wait          chan error
	done          chan struct{}
	scanDone      chan struct{}
	stopOnce      sync.Once
	stopErr       error
	diagnosticsMu sync.Mutex
	diagnostics   string
}

func startBrowserProcess(ctx context.Context, config launchConfig) (managedProcess, error) {
	if err := ctx.Err(); err != nil {
		return nil, cancelledBrowserError(ctx)
	}
	cmd := exec.Command(config.Executable, config.Args...)
	cmd.Dir = config.ProfileDir
	cmd.Stdout = io.Discard
	state, err := prepareProcess(cmd)
	if err != nil {
		return nil, newBrowserError(ErrStartFailed, "browser_process_setup_failed", "无法创建受管浏览器进程组", err)
	}
	stderrReader, stderrWriter, err := os.Pipe()
	if err != nil {
		state.close()
		return nil, newBrowserError(ErrStartFailed, "browser_stderr_failed", "无法读取浏览器启动诊断", err)
	}
	cmd.Stderr = stderrWriter
	if err := cmd.Start(); err != nil {
		_ = stderrReader.Close()
		_ = stderrWriter.Close()
		state.close()
		return nil, newBrowserError(ErrStartFailed, "browser_launch_failed", "浏览器进程启动失败", err)
	}
	_ = stderrWriter.Close()
	if err := state.attach(cmd); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = stderrReader.Close()
		state.close()
		return nil, newBrowserError(ErrStartFailed, "browser_process_attach_failed", "无法将浏览器纳入受管进程组", err)
	}

	process := &browserProcess{
		cmd:          cmd,
		state:        state,
		stderrReader: stderrReader,
		endpoint:     make(chan string, 1),
		wait:         make(chan error, 1),
		done:         make(chan struct{}),
		scanDone:     make(chan struct{}),
	}
	go process.scanStderr()
	go process.waitForExit()
	return process, nil
}

func (p *browserProcess) Endpoint(ctx context.Context) (string, error) {
	select {
	case endpoint := <-p.endpoint:
		if err := validateDebugEndpoint(endpoint); err != nil {
			return "", newBrowserError(ErrConnectFailed, "browser_endpoint_rejected", "浏览器调试端点未通过安全校验", err)
		}
		return endpoint, nil
	case err := <-p.wait:
		return "", p.exitBeforeEndpoint(err)
	case <-p.done:
		select {
		case err := <-p.wait:
			return "", p.exitBeforeEndpoint(err)
		default:
			return "", p.exitBeforeEndpoint(nil)
		}
	case <-ctx.Done():
		return "", startContextError(ctx)
	}
}

func (p *browserProcess) Wait() <-chan error { return p.wait }

func (p *browserProcess) Done() <-chan struct{} { return p.done }

func (p *browserProcess) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	p.stopOnce.Do(func() {
		p.state.terminate(p.cmd)
		select {
		case <-p.done:
		case <-ctx.Done():
			p.stopErr = newBrowserError(ErrStopFailed, "browser_stop_timeout", "浏览器进程停止超时，结果待核验", ctx.Err())
		}
		p.state.close()
	})
	return p.stopErr
}

func (p *browserProcess) waitForExit() {
	err := p.cmd.Wait()
	_ = p.stderrReader.Close()
	<-p.scanDone
	p.wait <- err
	close(p.done)
}

func (p *browserProcess) scanStderr() {
	defer close(p.scanDone)
	scanner := bufio.NewScanner(p.stderrReader)
	scanner.Buffer(make([]byte, 4096), maxBrowserStderrLine)
	endpointSent := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !endpointSent {
			if match := devToolsEndpointPattern.FindStringSubmatch(line); len(match) == 2 {
				select {
				case p.endpoint <- match[1]:
					endpointSent = true
					p.diagnosticsMu.Lock()
					p.diagnostics = ""
					p.diagnosticsMu.Unlock()
				default:
				}
			} else {
				p.appendDiagnostic(line)
			}
		}
	}
	if err := scanner.Err(); err != nil && !endpointSent {
		p.appendDiagnostic(fmt.Sprintf("读取浏览器诊断失败: %v", err))
	}
}

func (p *browserProcess) appendDiagnostic(line string) {
	if line == "" {
		return
	}
	p.diagnosticsMu.Lock()
	defer p.diagnosticsMu.Unlock()
	remaining := maxBrowserDiagnostics - len(p.diagnostics)
	if remaining <= 0 {
		return
	}
	if len(line) > remaining {
		line = line[:remaining]
	}
	if p.diagnostics != "" {
		p.diagnostics += "\n"
	}
	p.diagnostics += line
}

func (p *browserProcess) exitBeforeEndpoint(exitErr error) error {
	p.diagnosticsMu.Lock()
	diagnostics := p.diagnostics
	p.diagnosticsMu.Unlock()
	if exitErr == nil {
		exitErr = fmt.Errorf("browser exited before CDP endpoint")
	}
	if diagnostics != "" {
		exitErr = fmt.Errorf("%w; diagnostics: %s", exitErr, diagnostics)
	}
	return newBrowserError(ErrStartFailed, "browser_exited_before_ready", "浏览器在完成启动前退出", exitErr)
}

func waitForProcess(ctx context.Context, done <-chan struct{}) error {
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func processCleanupContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 3*time.Second)
}
