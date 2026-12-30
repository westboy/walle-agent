package browser

import (
	"context"
	"fmt"
	"sync"
	"time"

	"go.uber.org/zap"
)

// State 是受管浏览器的生命周期状态。
type State string

const (
	// StateStopped 表示没有运行中的受管浏览器。
	StateStopped State = "stopped"
	// StateStarting 表示正在启动并完成 CDP 握手。
	StateStarting State = "starting"
	// StateRunning 表示浏览器进程和 CDP 连接均已就绪。
	StateRunning State = "running"
	// StateStopping 表示正在关闭浏览器并回收进程树。
	StateStopping State = "stopping"
	// StateFailed 表示最近一次启动失败，尚未成功运行。
	StateFailed State = "failed"
)

// Status 是可安全展示的浏览器状态，不包含配置路径、PID 或调试端点。
type Status struct {
	State     State     `json:"state"`
	Available bool      `json:"available"`
	Browser   string    `json:"browser,omitempty"`
	Connected bool      `json:"connected"`
	Product   string    `json:"product,omitempty"`
	Message   string    `json:"message"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type browserSession struct {
	process managedProcess
	mu      sync.Mutex
	conn    cdpConnection
}

func (s *browserSession) setConnection(conn cdpConnection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conn = conn
}

func (s *browserSession) connection() cdpConnection {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn
}

func (s *browserSession) closeConnection() {
	s.mu.Lock()
	conn := s.conn
	s.conn = nil
	s.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// Manager 管理唯一一份受管浏览器会话；启动和停止均幂等。
type Manager struct {
	profileRoot string
	logger      *zap.Logger

	startProcess      processStarter
	resolveExecutable func() (detectedExecutable, error)
	dial              cdpDialer
	now               func() time.Time
	startupTimeout    time.Duration
	stopTimeout       time.Duration
	headless          bool

	mu          sync.Mutex
	state       State
	status      Status
	session     *browserSession
	startCancel context.CancelFunc
	startDone   chan struct{}
	stopDone    chan struct{}
	generation  uint64

	tabMu       sync.Mutex
	tabs        map[string]*managedTab
	tabOrder    []string
	activeTabID string
	revision    uint64
	onChange    func(Snapshot)
}

// NewManager 创建尚未启动的浏览器管理器；构造过程不探测、不创建目录、不启动进程。
func NewManager(profileRoot string, logger *zap.Logger) *Manager {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Manager{
		profileRoot:       profileRoot,
		logger:            logger,
		startProcess:      startBrowserProcess,
		resolveExecutable: detectExecutable,
		dial:              dialCDP,
		now:               time.Now,
		startupTimeout:    15 * time.Second,
		stopTimeout:       3 * time.Second,
		state:             StateStopped,
		status:            Status{State: StateStopped, Message: "浏览器未启动"},
		tabs:              make(map[string]*managedTab),
	}
}

// Status 返回当前状态，并在空闲时做一次无副作用的浏览器可发现性检查。
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	status := m.status
	if status.State == "" {
		status.State = StateStopped
	}
	if m.state == StateStopped || m.state == StateFailed {
		if executable, err := m.resolveExecutable(); err == nil {
			status.Available = true
			status.Browser = executable.Name
		} else {
			status.Available = false
			status.Browser = ""
			if m.state == StateStopped {
				status.Message = "未检测到可用的受管浏览器"
			}
		}
	}
	if m.state == StateRunning {
		status.Available = true
		status.Connected = true
	}
	if status.UpdatedAt.IsZero() {
		status.UpdatedAt = m.now()
	}
	return status
}

// Start 启动隔离的浏览器进程并完成 CDP 握手；已有运行会话时直接返回当前状态。
func (m *Manager) Start(ctx context.Context) (Status, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return m.Status(), startContextError(ctx)
	}

	m.mu.Lock()
	switch m.state {
	case StateRunning:
		status := m.status
		m.mu.Unlock()
		return status, nil
	case StateStarting, StateStopping:
		m.mu.Unlock()
		return m.Status(), newBrowserError(ErrBusy, "browser_busy", "浏览器正在启动或停止，请稍后再试", nil)
	}
	m.generation++
	generation := m.generation
	startCtx, cancel := context.WithTimeout(ctx, m.startupTimeout)
	done := make(chan struct{})
	m.startCancel = cancel
	m.startDone = done
	m.state = StateStarting
	m.status = Status{
		State:     StateStarting,
		Available: m.status.Available,
		Browser:   m.status.Browser,
		Message:   "正在启动受管浏览器",
		UpdatedAt: m.now(),
	}
	m.mu.Unlock()

	status, err := m.start(startCtx, generation)
	cancel()

	m.mu.Lock()
	if err != nil {
		if m.generation == generation {
			m.state = StateFailed
			m.status = Status{
				State:     StateFailed,
				Available: status.Available,
				Browser:   status.Browser,
				Message:   err.Error(),
				UpdatedAt: m.now(),
			}
		}
	} else if m.generation == generation {
		m.state = StateRunning
		m.status = status
	} else {
		err = newBrowserError(ErrBusy, "browser_busy", "浏览器启动已被新的停止请求取代", nil)
	}
	m.startCancel = nil
	close(done)
	m.mu.Unlock()
	m.publishChange()

	if err != nil {
		return m.Status(), err
	}
	return status, nil
}

func (m *Manager) start(ctx context.Context, generation uint64) (Status, error) {
	executable, err := m.resolveExecutable()
	if err != nil {
		return Status{}, err
	}
	status := Status{Available: true, Browser: executable.Name}
	profileDir, err := ensureProfileDir(m.profileRoot)
	if err != nil {
		return status, err
	}
	process, err := m.startProcess(ctx, launchConfig{
		Executable: executable.Path,
		ProfileDir: profileDir,
		Args:       m.launchArguments(profileDir),
	})
	if err != nil {
		return status, err
	}
	if process == nil {
		return status, newBrowserError(ErrStartFailed, "browser_process_missing", "浏览器进程未正确创建", nil)
	}
	endpoint, err := process.Endpoint(ctx)
	if err != nil {
		m.cleanupFailedStart(process, nil)
		return status, err
	}
	if err := validateDebugEndpoint(endpoint); err != nil {
		m.cleanupFailedStart(process, nil)
		return status, newBrowserError(ErrConnectFailed, "browser_endpoint_rejected", "浏览器调试端点未通过安全校验", err)
	}
	conn, err := m.dial(ctx, endpoint)
	if err != nil {
		m.cleanupFailedStart(process, nil)
		return status, newBrowserError(ErrConnectFailed, "browser_connect_failed", "无法连接受管浏览器", err)
	}
	if conn == nil {
		m.cleanupFailedStart(process, nil)
		return status, newBrowserError(ErrConnectFailed, "browser_connection_missing", "浏览器连接未正确建立", nil)
	}
	var version browserVersion
	if err := conn.Call(ctx, "Browser.getVersion", map[string]any{}, &version); err != nil {
		m.cleanupFailedStart(process, conn)
		if ctx.Err() != nil {
			return status, startContextError(ctx)
		}
		return status, newBrowserError(ErrConnectFailed, "browser_handshake_failed", "浏览器连接握手失败", err)
	}

	session := &browserSession{process: process}
	session.setConnection(conn)
	m.mu.Lock()
	if m.generation != generation {
		m.mu.Unlock()
		m.cleanupFailedStart(process, conn)
		return status, newBrowserError(ErrBusy, "browser_busy", "浏览器启动已被新的停止请求取代", nil)
	}
	m.session = session
	m.mu.Unlock()
	go m.monitorProcess(generation, session)

	status.State = StateRunning
	status.Connected = true
	status.Product = version.Product
	status.Message = "受管浏览器已就绪"
	status.UpdatedAt = m.now()
	return status, nil
}

func (m *Manager) launchArguments(profileDir string) []string {
	arguments := []string{
		"--user-data-dir=" + profileDir,
		"--remote-debugging-address=127.0.0.1",
		"--remote-debugging-port=0",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-session-crashed-bubble",
		"--window-size=1280,800",
	}
	if m.headless {
		arguments = append(arguments, "--headless=new", "--disable-gpu")
	}
	return append(arguments, "about:blank")
}

// Stop 优先通过 CDP 正常关闭；超时后强制回收整个浏览器进程树。
func (m *Manager) Stop(ctx context.Context) (Status, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	if m.state == StateStarting {
		cancel := m.startCancel
		done := m.startDone
		m.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if done != nil {
			select {
			case <-done:
			case <-ctx.Done():
				return m.Status(), cancelledBrowserError(ctx)
			}
		}
		m.mu.Lock()
	}
	if m.state == StateStopping {
		done := m.stopDone
		m.mu.Unlock()
		if done != nil {
			select {
			case <-done:
			case <-ctx.Done():
				return m.Status(), cancelledBrowserError(ctx)
			}
		}
		return m.Status(), nil
	}
	if m.state == StateStopped {
		status := m.status
		m.mu.Unlock()
		return status, nil
	}
	if m.state != StateRunning {
		status := m.status
		status.State = StateStopped
		status.Connected = false
		if m.state == StateFailed {
			status.Message = "浏览器未启动"
		}
		m.state = StateStopped
		m.status = status
		status.UpdatedAt = m.now()
		m.status = status
		m.mu.Unlock()
		return status, nil
	}

	m.state = StateStopping
	m.status.State = StateStopping
	m.status.Connected = false
	m.status.Message = "正在停止受管浏览器"
	m.status.UpdatedAt = m.now()
	session := m.session
	done := make(chan struct{})
	m.stopDone = done
	m.mu.Unlock()

	err := m.stopSession(ctx, session)

	m.mu.Lock()
	if m.session == session {
		m.session = nil
	}
	m.tabs = make(map[string]*managedTab)
	m.tabOrder = nil
	m.activeTabID = ""
	m.state = StateStopped
	m.status = Status{
		State:     StateStopped,
		Available: m.status.Available,
		Browser:   m.status.Browser,
		Message:   "浏览器已停止",
		UpdatedAt: m.now(),
	}
	status := m.status
	close(done)
	m.stopDone = nil
	m.mu.Unlock()
	m.publishChange()
	return status, err
}

func (m *Manager) stopSession(ctx context.Context, session *browserSession) error {
	if session == nil || session.process == nil {
		return nil
	}
	if conn := session.connection(); conn != nil {
		callCtx, cancel := context.WithTimeout(ctx, m.stopTimeout)
		_ = conn.Call(callCtx, "Browser.close", map[string]any{}, nil)
		cancel()
	}

	forceCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	waitCtx, waitCancel := context.WithTimeout(ctx, m.stopTimeout)
	defer waitCancel()
	if err := waitForProcess(waitCtx, session.process.Done()); err != nil {
		stopErr := session.process.Stop(forceCtx)
		if waitErr := waitForProcess(forceCtx, session.process.Done()); waitErr != nil {
			return newBrowserError(ErrStopFailed, "browser_stop_timeout", "浏览器进程停止超时，结果待核验", waitErr)
		}
		if stopErr != nil {
			return newBrowserError(ErrStopFailed, "browser_stop_failed", "浏览器进程树回收失败", stopErr)
		}
	}
	session.closeConnection()
	return nil
}

func (m *Manager) cleanupFailedStart(process managedProcess, conn cdpConnection) {
	if conn != nil {
		_ = conn.Close()
	}
	if process == nil {
		return
	}
	ctx, cancel := processCleanupContext()
	defer cancel()
	if err := process.Stop(ctx); err != nil {
		m.logger.Warn("browser.cleanup_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
	}
}

func (m *Manager) monitorProcess(generation uint64, session *browserSession) {
	<-session.process.Wait()
	m.mu.Lock()
	if m.session == session {
		session.closeConnection()
		if m.state != StateStopping {
			m.session = nil
			m.tabs = make(map[string]*managedTab)
			m.tabOrder = nil
			m.activeTabID = ""
			m.state = StateStopped
			m.status = Status{
				State:     StateStopped,
				Available: m.status.Available,
				Browser:   m.status.Browser,
				Message:   "浏览器已关闭",
				UpdatedAt: m.now(),
			}
			m.mu.Unlock()
			m.publishChange()
			return
		}
	}
	m.mu.Unlock()
}
