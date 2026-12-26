// Package hostprobe 探测宿主机 CLI 的可执行性与版本，只保存脱敏后的能力事实。
package hostprobe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	availableTTL   = 5 * time.Minute
	unavailableTTL = 60 * time.Second
	probeTimeout   = 1500 * time.Millisecond
	probeBatchTime = 8 * time.Second
	probeParallel  = 4
	maxProbeOutput = 4096
)

// ErrExecutableUnavailable 表示白名单内工具的所有候选均确认不存在。
var ErrExecutableUnavailable = errors.New("所需 CLI 不可用")

// Status 是宿主机 CLI 的探测状态。
type Status string

const (
	// StatusUnknown 表示尚未探测或探测被取消。
	StatusUnknown Status = "unknown"
	// StatusAvailable 表示已定位且版本命令成功。
	StatusAvailable Status = "available"
	// StatusUnavailable 表示所有候选均未定位。
	StatusUnavailable Status = "unavailable"
	// StatusDegraded 表示已定位但版本命令失败或超时。
	StatusDegraded Status = "degraded"
)

// Entry 是可注入提示和 API 的单个工具能力，不包含宿主路径或原始输出。
type Entry struct {
	Name        string    `json:"name"`
	DisplayName string    `json:"displayName"`
	Category    string    `json:"category"`
	Status      Status    `json:"status"`
	Version     string    `json:"version,omitempty"`
	CheckedAt   time.Time `json:"checkedAt"`
	Stale       bool      `json:"stale"`
}

// Snapshot 是某一时刻的宿主 CLI 能力快照。
type Snapshot struct {
	GeneratedAt time.Time `json:"generatedAt"`
	Entries     []Entry   `json:"entries"`
}

type toolSpec struct {
	name        string
	displayName string
	category    string
	candidates  []string
	args        []string
	platforms   []string
	core        bool
}

type cachedEntry struct {
	entry Entry
	until time.Time
}

type probeCall struct {
	done       chan struct{}
	entry      Entry
	generation uint64
}

// Probe 管理白名单探测、进程内缓存和异步任务；取消后不缓存未完成结果。
type Probe struct {
	lookPath   func(string) (string, error)
	runCommand func(context.Context, string, []string) ([]byte, error)
	now        func() time.Time

	mu         sync.Mutex
	cache      map[string]cachedEntry
	calls      map[string]*probeCall
	generation uint64
	started    bool
	stopped    bool
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
	operations sync.WaitGroup
	done       chan struct{}
}

// New 创建尚未启动的探针；Start 之前只允许查询空快照或做执行前 LookPath。
func New() *Probe {
	return &Probe{
		lookPath:   exec.LookPath,
		runCommand: runVersionCommand,
		now:        time.Now,
		cache:      make(map[string]cachedEntry),
		calls:      make(map[string]*probeCall),
	}
}

// Start 异步探测当前平台核心 CLI，重复调用幂等。
func (p *Probe) Start(parent context.Context) {
	if parent == nil {
		parent = context.Background()
	}
	p.mu.Lock()
	if p.started || p.stopped {
		p.mu.Unlock()
		return
	}
	p.ctx, p.cancel = context.WithCancel(parent)
	p.started = true
	p.mu.Unlock()
	p.Schedule(CoreToolNames())
}

// Stop 取消并等待全部异步探测；重复调用幂等。
func (p *Probe) Stop() {
	p.mu.Lock()
	if p.stopped {
		done := p.done
		p.mu.Unlock()
		if done != nil {
			<-done
		}
		return
	}
	p.stopped = true
	if p.cancel != nil {
		p.cancel()
	}
	done := make(chan struct{})
	p.done = done
	p.mu.Unlock()
	go func() {
		p.operations.Wait()
		p.wg.Wait()
		close(done)
	}()
	<-done
}

// Schedule 按需补探工具；任务复用探针生命周期，不阻塞调用方。
func (p *Probe) Schedule(names []string) {
	p.schedule(func() []string { return names })
}

// ScheduleResolver 在异步任务中解析项目所需工具，避免绑定工作区时同步扫描。
func (p *Probe) ScheduleResolver(resolve func() []string) {
	if resolve == nil {
		return
	}
	p.schedule(resolve)
}

func (p *Probe) schedule(resolve func() []string) {
	p.mu.Lock()
	if !p.started || p.stopped || p.ctx == nil {
		p.mu.Unlock()
		return
	}
	p.wg.Add(1)
	p.mu.Unlock()
	go func() {
		defer p.wg.Done()
		p.EnsureMany(p.ctx, resolve())
	}()
}

// Refresh 绕过缓存重探全部当前平台工具，供用户手动刷新。
func (p *Probe) Refresh(ctx context.Context) Snapshot {
	if ctx == nil {
		ctx = context.Background()
	}
	p.mu.Lock()
	p.generation++
	p.cache = make(map[string]cachedEntry)
	p.mu.Unlock()
	return p.EnsureMany(ctx, p.ToolNames())
}

// EnsureMany 有界并发探测指定工具，并返回当前快照。
func (p *Probe) EnsureMany(ctx context.Context, names []string) Snapshot {
	if ctx == nil {
		ctx = context.Background()
	}
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return p.Snapshot()
	}
	p.operations.Add(1)
	p.mu.Unlock()
	defer p.operations.Done()
	names = p.filterNames(names)
	ctx, cancel := context.WithTimeout(ctx, probeBatchTime)
	defer cancel()
	jobs := make(chan string)
	var workers sync.WaitGroup
	for i := 0; i < probeParallel && i < len(names); i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for name := range jobs {
				p.Ensure(ctx, name)
			}
		}()
	}
	for _, name := range names {
		select {
		case jobs <- name:
		case <-ctx.Done():
			close(jobs)
			workers.Wait()
			return p.Snapshot()
		}
	}
	close(jobs)
	workers.Wait()
	return p.Snapshot()
}

// Ensure 探测单个白名单工具；同工具同代并发调用合并为一次真实探测。
func (p *Probe) Ensure(ctx context.Context, name string) Entry {
	if ctx == nil {
		ctx = context.Background()
	}
	tool, ok := p.findTool(name)
	if !ok {
		return Entry{Name: name, Status: StatusUnknown}
	}
	name = tool.name
	now := p.now()
	p.mu.Lock()
	if cached, ok := p.cache[name]; ok && now.Before(cached.until) {
		entry := cached.entry
		entry.Stale = false
		p.mu.Unlock()
		return entry
	}
	if call := p.calls[name]; call != nil && call.generation == p.generation {
		p.mu.Unlock()
		select {
		case <-call.done:
			return call.entry
		case <-ctx.Done():
			return Entry{Name: name, DisplayName: tool.displayName, Category: tool.category, Status: StatusUnknown}
		}
	}
	call := &probeCall{done: make(chan struct{}), generation: p.generation}
	p.calls[name] = call
	p.mu.Unlock()

	entry := p.probeOne(ctx, tool)
	p.mu.Lock()
	if p.generation == call.generation && entry.Status != StatusUnknown {
		entry.Stale = false
		p.cache[name] = cachedEntry{entry: entry, until: p.now().Add(ttlForStatus(entry.Status))}
	}
	call.entry = entry
	if current := p.calls[name]; current == call {
		delete(p.calls, name)
	}
	close(call.done)
	p.mu.Unlock()
	return entry
}

// Snapshot 返回当前缓存事实；过期结果保留并标记 stale，未探测项为 unknown。
func (p *Probe) Snapshot() Snapshot {
	now := p.now()
	result := Snapshot{GeneratedAt: now, Entries: make([]Entry, 0)}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, tool := range currentCatalog() {
		entry := Entry{Name: tool.name, DisplayName: tool.displayName, Category: tool.category, Status: StatusUnknown}
		if cached, ok := p.cache[tool.name]; ok {
			entry = cached.entry
			entry.Stale = !now.Before(cached.until)
		}
		result.Entries = append(result.Entries, entry)
	}
	return result
}

// CheckExecutable 在 Shell 启动前快速复核已知工具；未知命令和不确定结果不阻断。
func (p *Probe) CheckExecutable(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	tool, ok := p.findTool(name)
	if !ok {
		return nil
	}
	uncertain := false
	for _, candidate := range tool.candidates {
		if _, err := p.lookPath(candidate); err == nil {
			return nil
		} else if !errors.Is(err, exec.ErrNotFound) && !errors.Is(err, os.ErrNotExist) {
			uncertain = true
		}
	}
	if uncertain {
		return nil
	}
	return fmt.Errorf("%w: %s；请先安装或将其加入 PATH", ErrExecutableUnavailable, tool.displayName)
}

// ToolNames 返回当前平台白名单工具名。
func (p *Probe) ToolNames() []string {
	names := make([]string, 0)
	for _, tool := range currentCatalog() {
		names = append(names, tool.name)
	}
	return names
}

// CoreToolNames 返回当前平台启动时探测的核心工具名。
func CoreToolNames() []string {
	names := make([]string, 0)
	for _, tool := range currentCatalog() {
		if tool.core {
			names = append(names, tool.name)
		}
	}
	return names
}

// Availability 聚合候选工具状态；任一可用即可用，否则任一降级即降级。
func Availability(snapshot Snapshot, names ...string) Status {
	if len(names) == 0 {
		return StatusUnknown
	}
	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		wanted[name] = true
	}
	found := make(map[string]Status)
	for _, entry := range snapshot.Entries {
		if wanted[entry.Name] {
			status := entry.Status
			if entry.Stale {
				status = StatusUnknown
			}
			found[entry.Name] = status
		}
	}
	unknown := false
	degraded := false
	for _, name := range names {
		switch found[name] {
		case StatusAvailable:
			return StatusAvailable
		case StatusDegraded:
			degraded = true
		case StatusUnavailable:
		default:
			unknown = true
		}
	}
	if degraded {
		return StatusDegraded
	}
	if unknown {
		return StatusUnknown
	}
	return StatusUnavailable
}

// FormatSummary 生成常驻运行环境简报使用的紧凑核心工具状态。
func FormatSummary(snapshot Snapshot) string {
	byName := make(map[string]Status, len(snapshot.Entries))
	for _, entry := range snapshot.Entries {
		if entry.Stale {
			continue
		}
		byName[entry.Name] = entry.Status
	}
	parts := make([]string, 0, 8)
	for _, name := range CoreToolNames() {
		status := byName[name]
		if status == StatusUnknown || status == "" {
			continue
		}
		symbol := "?"
		switch status {
		case StatusAvailable:
			symbol = "✓"
		case StatusUnavailable:
			symbol = "✗"
		case StatusDegraded:
			symbol = "!"
		}
		parts = append(parts, name+symbol)
	}
	if len(parts) == 0 {
		return ""
	}
	return "host: " + strings.Join(parts, " ")
}

func (p *Probe) probeOne(ctx context.Context, tool toolSpec) Entry {
	entry := Entry{Name: tool.name, DisplayName: tool.displayName, Category: tool.category, Status: StatusUnknown}
	located := false
	uncertain := false
	for _, candidate := range tool.candidates {
		program, err := p.lookPath(candidate)
		if err != nil {
			if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
				continue
			}
			uncertain = true
			continue
		}
		located = true
		probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
		output, runErr := p.runCommand(probeCtx, program, tool.args)
		cancel()
		if ctx.Err() != nil {
			return entry
		}
		if runErr == nil {
			entry.Status = StatusAvailable
			entry.Version = extractVersion(output)
			entry.CheckedAt = p.now().UTC()
			return entry
		}
		if errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled) {
			if probeCtx.Err() != nil {
				entry.Status = StatusDegraded
				entry.CheckedAt = p.now().UTC()
				continue
			}
		}
	}
	entry.CheckedAt = p.now().UTC()
	switch {
	case located:
		entry.Status = StatusDegraded
	case uncertain:
		entry.Status = StatusUnknown
	default:
		entry.Status = StatusUnavailable
	}
	return entry
}

func (p *Probe) filterNames(names []string) []string {
	seen := make(map[string]bool)
	result := make([]string, 0, len(names))
	for _, name := range names {
		tool, ok := p.findTool(name)
		if !ok || seen[tool.name] {
			continue
		}
		seen[tool.name] = true
		result = append(result, tool.name)
	}
	return result
}

func (p *Probe) findTool(name string) (toolSpec, bool) {
	name = normalizeExecutable(name)
	for _, tool := range currentCatalog() {
		if tool.name == name {
			return tool, true
		}
		for _, candidate := range tool.candidates {
			if candidate == name {
				return tool, true
			}
		}
	}
	return toolSpec{}, false
}

func normalizeExecutable(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if index := strings.LastIndexAny(name, `/\`); index >= 0 {
		name = name[index+1:]
	}
	for _, suffix := range []string{".exe", ".cmd", ".bat", ".com"} {
		name = strings.TrimSuffix(name, suffix)
	}
	return name
}

func ttlForStatus(status Status) time.Duration {
	if status == StatusUnavailable {
		return unavailableTTL
	}
	return availableTTL
}

var versionPattern = regexp.MustCompile(`[vV]?[0-9]+(?:\.[0-9]+){1,3}(?:[-+][0-9A-Za-z._-]+)?`)

func extractVersion(output []byte) string {
	text := strings.TrimSpace(string(output))
	if index := strings.IndexAny(text, "\r\n"); index >= 0 {
		text = text[:index]
	}
	return versionPattern.FindString(text)
}

func currentCatalog() []toolSpec {
	result := make([]toolSpec, 0)
	for _, tool := range catalog {
		if len(tool.platforms) == 0 || containsString(tool.platforms, runtime.GOOS) {
			result = append(result, tool)
		}
	}
	return result
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

var catalog = []toolSpec{
	{name: "git", displayName: "Git", category: "版本控制", candidates: []string{"git"}, args: []string{"--version"}, core: true},
	{name: "go", displayName: "Go", category: "语言运行时", candidates: []string{"go"}, args: []string{"version"}, core: true},
	{name: "node", displayName: "Node.js", category: "语言运行时", candidates: []string{"node"}, args: []string{"--version"}, core: true},
	{name: "python", displayName: "Python", category: "语言运行时", candidates: []string{"python", "python3", "py"}, args: []string{"--version"}, core: true},
	{name: "pnpm", displayName: "pnpm", category: "包管理器", candidates: []string{"pnpm"}, args: []string{"--version"}},
	{name: "npm", displayName: "npm", category: "包管理器", candidates: []string{"npm"}, args: []string{"--version"}},
	{name: "yarn", displayName: "Yarn", category: "包管理器", candidates: []string{"yarn"}, args: []string{"--version"}},
	{name: "bun", displayName: "Bun", category: "包管理器", candidates: []string{"bun"}, args: []string{"--version"}},
	{name: "cargo", displayName: "Cargo", category: "语言工具", candidates: []string{"cargo"}, args: []string{"--version"}},
	{name: "rustc", displayName: "Rust 编译器", category: "语言工具", candidates: []string{"rustc"}, args: []string{"--version"}},
	{name: "java", displayName: "Java", category: "语言运行时", candidates: []string{"java"}, args: []string{"-version"}},
	{name: "mvn", displayName: "Maven", category: "构建工具", candidates: []string{"mvn"}, args: []string{"--version"}},
	{name: "gradle", displayName: "Gradle", category: "构建工具", candidates: []string{"gradle"}, args: []string{"--version"}},
	{name: "pip", displayName: "pip", category: "包管理器", candidates: []string{"pip", "pip3"}, args: []string{"--version"}},
	{name: "uv", displayName: "uv", category: "包管理器", candidates: []string{"uv"}, args: []string{"--version"}},
	{name: "make", displayName: "Make", category: "构建工具", candidates: []string{"make"}, args: []string{"--version"}},
	{name: "task", displayName: "Task", category: "构建工具", candidates: []string{"task"}, args: []string{"--version"}},
	{name: "docker", displayName: "Docker", category: "容器工具", candidates: []string{"docker"}, args: []string{"--version"}},
	{name: "ruby", displayName: "Ruby", category: "语言运行时", candidates: []string{"ruby"}, args: []string{"--version"}},
	{name: "bundle", displayName: "Bundler", category: "包管理器", candidates: []string{"bundle"}, args: []string{"--version"}},
	{name: "php", displayName: "PHP", category: "语言运行时", candidates: []string{"php"}, args: []string{"--version"}},
	{name: "composer", displayName: "Composer", category: "包管理器", candidates: []string{"composer"}, args: []string{"--version"}},
	{name: "sh", displayName: "POSIX Shell", category: "Shell", candidates: []string{"sh"}, args: []string{"--version"}, platforms: []string{"darwin", "linux"}, core: true},
	{name: "bash", displayName: "Bash", category: "Shell", candidates: []string{"bash"}, args: []string{"--version"}, platforms: []string{"darwin", "linux"}, core: true},
	{name: "zsh", displayName: "Zsh", category: "Shell", candidates: []string{"zsh"}, args: []string{"--version"}, platforms: []string{"darwin", "linux"}, core: true},
	{name: "powershell", displayName: "PowerShell", category: "Shell", candidates: []string{"powershell"}, args: []string{"-NoProfile", "-Command", "$PSVersionTable.PSVersion.ToString()"}, platforms: []string{"windows"}, core: true},
	{name: "pwsh", displayName: "PowerShell Core", category: "Shell", candidates: []string{"pwsh"}, args: []string{"-NoProfile", "-Command", "$PSVersionTable.PSVersion.ToString()"}, core: true},
	{name: "cmd", displayName: "命令提示符", category: "Shell", candidates: []string{"cmd"}, args: []string{"/c", "ver"}, platforms: []string{"windows"}, core: true},
}

type limitedBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := maxProbeOutput - len(b.buf)
	if remaining <= 0 {
		return len(p), nil
	}
	if len(p) > remaining {
		b.buf = append(b.buf, p[:remaining]...)
		return len(p), nil
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func (b *limitedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf...)
}

func runVersionCommand(ctx context.Context, program string, args []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.WaitDelay = 200 * time.Millisecond
	output := &limitedBuffer{}
	cmd.Stdout = output
	cmd.Stderr = output
	err := cmd.Run()
	return output.Bytes(), err
}
