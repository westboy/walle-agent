package browser

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"
)

type fakeProcess struct {
	endpoint string
	wait     chan error
	done     chan struct{}
	finish   sync.Once
	stopped  atomic.Bool
}

func newFakeProcess(endpoint string) *fakeProcess {
	return &fakeProcess{endpoint: endpoint, wait: make(chan error, 1), done: make(chan struct{})}
}

func (p *fakeProcess) Endpoint(ctx context.Context) (string, error) {
	if p.endpoint != "" {
		return p.endpoint, nil
	}
	select {
	case <-p.done:
		return "", errors.New("process stopped before endpoint")
	case <-ctx.Done():
		return "", startContextError(ctx)
	}
}

func (p *fakeProcess) Wait() <-chan error { return p.wait }

func (p *fakeProcess) Done() <-chan struct{} { return p.done }

func (p *fakeProcess) Stop(context.Context) error {
	p.stopped.Store(true)
	p.exit(errors.New("forced stop"))
	return nil
}

func (p *fakeProcess) exit(err error) {
	p.finish.Do(func() {
		p.wait <- err
		close(p.done)
	})
}

type fakeConnection struct {
	mu         sync.Mutex
	calls      []string
	sessionIDs []string
	version    browserVersion
	closed     bool
	onCall     func(string)
	errors     map[string]error
}

func newFakeConnection() *fakeConnection {
	return &fakeConnection{version: browserVersion{Product: "Chrome/Test", ProtocolVersion: "1.3"}}
}

func (c *fakeConnection) Call(_ context.Context, method string, _ any, result any) error {
	c.mu.Lock()
	c.calls = append(c.calls, method)
	err := c.errors[method]
	callback := c.onCall
	version := c.version
	c.mu.Unlock()
	if callback != nil {
		callback(method)
	}
	if err != nil {
		return err
	}
	if output, ok := result.(*browserVersion); ok {
		*output = version
	}
	return nil
}

func (c *fakeConnection) CallSession(_ context.Context, sessionID, method string, _ any, result any) error {
	c.mu.Lock()
	c.calls = append(c.calls, "session:"+method)
	c.sessionIDs = append(c.sessionIDs, sessionID)
	err := c.errors[method]
	c.mu.Unlock()
	if err != nil {
		return err
	}
	return nil
}

func (c *fakeConnection) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	return nil
}

func (c *fakeConnection) callNames() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.calls...)
}

func newTestManager(t *testing.T, process *fakeProcess, conn *fakeConnection) *Manager {
	t.Helper()
	return newTestManagerWithConnection(t, process, conn)
}

func newTestManagerWithConnection(t *testing.T, process *fakeProcess, conn cdpConnection) *Manager {
	t.Helper()
	manager := NewManager(t.TempDir(), zap.NewNop())
	manager.resolveExecutable = func() (detectedExecutable, error) {
		return detectedExecutable{Name: "Microsoft Edge", Path: `C:\browser\msedge.exe`}, nil
	}
	manager.startProcess = func(context.Context, launchConfig) (managedProcess, error) {
		return process, nil
	}
	manager.dial = func(context.Context, string) (cdpConnection, error) {
		return conn, nil
	}
	manager.stopTimeout = 10 * time.Millisecond
	return manager
}

func TestManagerStartAndStopLifecycle(t *testing.T) {
	process := newFakeProcess("ws://127.0.0.1:9222/devtools/browser/test-id")
	conn := newFakeConnection()
	conn.onCall = func(method string) {
		if method == "Browser.close" {
			process.exit(nil)
		}
	}
	manager := newTestManager(t, process, conn)

	status, err := manager.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.State != StateRunning || !status.Connected || status.Product != "Chrome/Test" {
		t.Fatalf("start status = %+v", status)
	}
	again, err := manager.Start(context.Background())
	if err != nil || again.State != StateRunning {
		t.Fatalf("second start = %+v, %v", again, err)
	}
	if calls := conn.callNames(); len(calls) != 1 || calls[0] != "Browser.getVersion" {
		t.Fatalf("calls after idempotent start = %v", calls)
	}
	status, err = manager.Stop(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.State != StateStopped || status.Connected {
		t.Fatalf("stop status = %+v", status)
	}
	calls := conn.callNames()
	if len(calls) != 2 || calls[1] != "Browser.close" {
		t.Fatalf("calls after stop = %v", calls)
	}
	visible := fmt.Sprintf("%+v", status)
	if strings.Contains(visible, "127.0.0.1") || strings.Contains(visible, "devtools") || strings.Contains(visible, "profile") {
		t.Fatalf("status leaked browser internals: %s", visible)
	}
}

func TestManagerStopForcesProcessTreeWhenCloseDoesNotExit(t *testing.T) {
	process := newFakeProcess("ws://127.0.0.1:9222/devtools/browser/test-id")
	manager := newTestManager(t, process, newFakeConnection())
	if _, err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	status, err := manager.Stop(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != StateStopped || !process.stopped.Load() {
		t.Fatalf("status = %+v, process stopped = %v", status, process.stopped.Load())
	}
}

func TestManagerStartFailureCleansUpProcess(t *testing.T) {
	process := newFakeProcess("ws://127.0.0.1:9222/devtools/browser/test-id")
	conn := newFakeConnection()
	manager := newTestManager(t, process, conn)
	manager.dial = func(context.Context, string) (cdpConnection, error) {
		return nil, errors.New("dial failed")
	}
	_, err := manager.Start(context.Background())
	if !errors.Is(err, ErrConnectFailed) {
		t.Fatalf("error = %v, want ErrConnectFailed", err)
	}
	if !process.stopped.Load() {
		t.Fatal("failed start left browser process running")
	}
	if status := manager.Status(); status.State != StateFailed || status.Connected {
		t.Fatalf("status after failure = %+v", status)
	}
}

func TestManagerRejectsUnsafeEndpointAndCleansUp(t *testing.T) {
	process := newFakeProcess("ws://example.com/devtools/browser/test-id")
	manager := newTestManager(t, process, newFakeConnection())
	_, err := manager.Start(context.Background())
	if !errors.Is(err, ErrConnectFailed) {
		t.Fatalf("error = %v, want ErrConnectFailed", err)
	}
	if !process.stopped.Load() {
		t.Fatal("unsafe endpoint left browser process running")
	}
}

func TestManagerUnavailableBrowserDoesNotLaunch(t *testing.T) {
	process := newFakeProcess("ws://127.0.0.1:9222/devtools/browser/test-id")
	manager := newTestManager(t, process, newFakeConnection())
	manager.resolveExecutable = func() (detectedExecutable, error) {
		return detectedExecutable{}, unavailableExecutableError(nil)
	}
	started := false
	manager.startProcess = func(context.Context, launchConfig) (managedProcess, error) {
		started = true
		return process, nil
	}
	_, err := manager.Start(context.Background())
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("error = %v, want ErrUnavailable", err)
	}
	if started {
		t.Fatal("browser process started without an executable")
	}
}

func TestManagerProcessExitUpdatesStatus(t *testing.T) {
	process := newFakeProcess("ws://127.0.0.1:9222/devtools/browser/test-id")
	conn := newFakeConnection()
	manager := newTestManager(t, process, conn)
	if _, err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	process.exit(nil)
	deadline := time.Now().Add(time.Second)
	for manager.Status().State != StateStopped {
		if time.Now().After(deadline) {
			t.Fatalf("status did not settle: %+v", manager.Status())
		}
		time.Sleep(time.Millisecond)
	}
	conn.mu.Lock()
	closed := conn.closed
	conn.mu.Unlock()
	if !closed {
		t.Fatal("process exit did not close CDP connection")
	}
}

func TestManagerStopCancelsStartingAndCleansUp(t *testing.T) {
	process := newFakeProcess("")
	manager := newTestManager(t, process, newFakeConnection())
	started := make(chan struct{})
	manager.startProcess = func(context.Context, launchConfig) (managedProcess, error) {
		close(started)
		return process, nil
	}
	startResult := make(chan error, 1)
	go func() {
		_, err := manager.Start(context.Background())
		startResult <- err
	}()
	<-started
	status, err := manager.Stop(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.State != StateStopped || !process.stopped.Load() {
		t.Fatalf("status = %+v, process stopped = %v", status, process.stopped.Load())
	}
	if err := <-startResult; !errors.Is(err, ErrCancelled) {
		t.Fatalf("start error = %v, want ErrCancelled", err)
	}
}

func TestManagerConcurrentStartReturnsBusy(t *testing.T) {
	process := newFakeProcess("ws://127.0.0.1:9222/devtools/browser/test-id")
	manager := newTestManager(t, process, newFakeConnection())
	entered := make(chan struct{})
	release := make(chan struct{})
	manager.startProcess = func(context.Context, launchConfig) (managedProcess, error) {
		close(entered)
		<-release
		return process, nil
	}
	firstResult := make(chan error, 1)
	go func() {
		_, err := manager.Start(context.Background())
		firstResult <- err
	}()
	<-entered
	if _, err := manager.Start(context.Background()); !errors.Is(err, ErrBusy) {
		t.Fatalf("concurrent start error = %v, want ErrBusy", err)
	}
	close(release)
	if err := <-firstResult; err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestManagerStartTimeoutCleansUpProcess(t *testing.T) {
	process := newFakeProcess("")
	manager := newTestManager(t, process, newFakeConnection())
	manager.startupTimeout = 20 * time.Millisecond
	_, err := manager.Start(context.Background())
	if !errors.Is(err, ErrStartTimeout) {
		t.Fatalf("error = %v, want ErrStartTimeout", err)
	}
	if !process.stopped.Load() {
		t.Fatal("timed out start left browser process running")
	}
}
