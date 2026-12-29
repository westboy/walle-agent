package services

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	companionDesktopStateUnsupported  = "unsupported"
	companionDesktopStateUnauthorized = "unauthorized"
	companionDesktopStatePaused       = "paused"
	companionDesktopStateObserving    = "observing"
	companionDesktopStateUnavailable  = "unavailable"
)

var companionDesktopPollInterval = time.Second

var errCompanionDesktopUnsupported = errors.New("当前平台暂不支持前台状态观察")

// CompanionDesktopObservationDTO 只暴露前台观察的授权与运行状态，不包含窗口标题、进程名、截图或任何桌面内容。
type CompanionDesktopObservationDTO struct {
	Supported      bool   `json:"supported"`
	Authorized     bool   `json:"authorized"`
	Observing      bool   `json:"observing"`
	OtherAppActive bool   `json:"otherAppActive"`
	State          string `json:"state"`
	Message        string `json:"message"`
	UpdatedAt      string `json:"updatedAt"`
}

type companionDesktopRuntime struct {
	loopMu sync.Mutex
	mu     sync.Mutex

	observer   func() (bool, error)
	changed    func(CompanionDesktopObservationDTO)
	authorized bool
	visible    bool
	probing    bool
	generation uint64
	stop       chan struct{}
	done       chan struct{}
	state      CompanionDesktopObservationDTO
}

// ConfigureCompanionDesktop 注入平台探针与状态通知；授权只保存在当前进程内，不写入设置存储。
//
//wails:ignore
func (s *CompanionService) ConfigureCompanionDesktop(observer func() (bool, error), changed func(CompanionDesktopObservationDTO)) {
	d := &s.desktop
	d.mu.Lock()
	defer d.mu.Unlock()
	d.observer = observer
	d.changed = changed
	d.state = CompanionDesktopObservationDTO{
		Supported: companionDesktopPlatformSupported,
		State:     companionDesktopStateUnauthorized,
		Message:   "未授权。授权仅本次运行有效。",
	}
}

// GetDesktopObservation 返回当前前台观察状态；伙伴可见且已授权时执行一次轻量只读探针。
func (s *CompanionService) GetDesktopObservation() (CompanionDesktopObservationDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return CompanionDesktopObservationDTO{}, err
	}
	defer op.Done()
	s.desktop.poll()
	s.desktop.mu.Lock()
	defer s.desktop.mu.Unlock()
	return s.desktop.stateLocked(), nil
}

// SetDesktopObservationAuthorized 开启或撤回本次运行授权；不支持的平台不会进入授权状态。
func (s *CompanionService) SetDesktopObservationAuthorized(authorized bool) (CompanionDesktopObservationDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return CompanionDesktopObservationDTO{}, err
	}
	defer op.Done()

	d := &s.desktop
	d.mu.Lock()
	if authorized && !companionDesktopPlatformSupported {
		d.authorized = false
		d.visible = false
		state, changed, callback := d.commitLocked(d.baseStateLocked())
		d.mu.Unlock()
		d.syncLoop()
		if changed && callback != nil {
			callback(state)
		}
		return state, nil
	}
	d.authorized = authorized
	d.mu.Unlock()

	d.syncLoop()
	if authorized {
		d.poll()
	}
	d.mu.Lock()
	state := d.stateLocked()
	if !d.activeLocked() {
		state, changed, callback := d.commitLocked(d.baseStateLocked())
		d.mu.Unlock()
		if changed && callback != nil {
			callback(state)
		}
		return state, nil
	}
	d.mu.Unlock()
	return state, nil
}

// SetCompanionDesktopVisible 同步伙伴窗口可见性；隐藏只暂停观察，不撤回本次运行授权。
//
//wails:ignore
func (s *CompanionService) SetCompanionDesktopVisible(visible bool) {
	d := &s.desktop
	d.mu.Lock()
	if d.visible == visible {
		d.mu.Unlock()
		return
	}
	d.visible = visible
	d.mu.Unlock()

	d.syncLoop()
	if visible {
		d.poll()
		return
	}
	d.mu.Lock()
	state, changed, callback := d.commitLocked(d.baseStateLocked())
	d.mu.Unlock()
	if changed && callback != nil {
		callback(state)
	}
}

// RevokeDesktopObservation 在关闭伙伴或应用退出时撤回授权并停止所有前台探针。
//
//wails:ignore
func (s *CompanionService) RevokeDesktopObservation() {
	d := &s.desktop
	d.mu.Lock()
	d.authorized = false
	d.visible = false
	state, changed, callback := d.commitLocked(d.baseStateLocked())
	d.mu.Unlock()
	d.syncLoop()
	if changed && callback != nil {
		callback(state)
	}
}

func (d *companionDesktopRuntime) stateLocked() CompanionDesktopObservationDTO {
	if d.state.State == "" {
		d.state = CompanionDesktopObservationDTO{
			Supported: companionDesktopPlatformSupported,
			State:     companionDesktopStateUnauthorized,
			Message:   "未授权。授权仅本次运行有效。",
		}
	}
	return d.state
}

func (d *companionDesktopRuntime) baseStateLocked() CompanionDesktopObservationDTO {
	state := CompanionDesktopObservationDTO{
		Supported:  companionDesktopPlatformSupported,
		Authorized: d.authorized,
	}
	switch {
	case !companionDesktopPlatformSupported:
		state.State = companionDesktopStateUnsupported
		state.Message = "当前平台暂不支持前台状态观察。"
	case !d.authorized:
		state.State = companionDesktopStateUnauthorized
		state.Message = "未授权。授权仅本次运行有效。"
	case !d.visible:
		state.State = companionDesktopStatePaused
		state.Message = "已暂停。小瓦隐藏时不会观察前台。"
	default:
		state.State = companionDesktopStateUnavailable
		state.Message = "前台状态观察暂不可用。"
	}
	return state
}

func (d *companionDesktopRuntime) activeLocked() bool {
	return companionDesktopPlatformSupported && d.authorized && d.visible && d.stop != nil
}

func (d *companionDesktopRuntime) commitLocked(next CompanionDesktopObservationDTO) (CompanionDesktopObservationDTO, bool, func(CompanionDesktopObservationDTO)) {
	current := d.stateLocked()
	if companionDesktopSignature(current) == companionDesktopSignature(next) {
		d.state = current
		return current, false, nil
	}
	next.UpdatedAt = time.Now().Format(time.RFC3339Nano)
	d.state = next
	return next, true, d.changed
}

func companionDesktopSignature(state CompanionDesktopObservationDTO) string {
	// UpdatedAt 只记录可见状态变化，避免每秒轮询都打扰界面。
	return state.State + "|" + state.Message + "|" + boolKey(state.Supported) + "|" + boolKey(state.Authorized) + "|" + boolKey(state.Observing) + "|" + boolKey(state.OtherAppActive)
}

func boolKey(value bool) string {
	if value {
		return "1"
	}
	return "0"
}

func (d *companionDesktopRuntime) syncLoop() {
	d.loopMu.Lock()
	defer d.loopMu.Unlock()

	d.mu.Lock()
	active := companionDesktopPlatformSupported && d.authorized && d.visible
	if active && d.stop == nil {
		d.generation++
		stop := make(chan struct{})
		done := make(chan struct{})
		d.stop, d.done = stop, done
		go d.run(stop, done)
		d.mu.Unlock()
		return
	}
	if !active && d.stop != nil {
		close(d.stop)
		done := d.done
		d.stop, d.done = nil, nil
		d.generation++
		d.mu.Unlock()
		if done != nil {
			<-done
		}
		return
	}
	d.mu.Unlock()
}

func (d *companionDesktopRuntime) run(stop <-chan struct{}, done chan<- struct{}) {
	ticker := time.NewTicker(companionDesktopPollInterval)
	defer ticker.Stop()
	defer close(done)
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			d.poll()
		}
	}
}

func (d *companionDesktopRuntime) poll() {
	d.mu.Lock()
	if !d.activeLocked() || d.probing {
		d.mu.Unlock()
		return
	}
	d.probing = true
	generation := d.generation
	observer := d.observer
	d.mu.Unlock()

	var otherAppActive bool
	var err error
	if observer == nil {
		err = errCompanionDesktopUnsupported
	} else {
		otherAppActive, err = observer()
	}

	d.mu.Lock()
	d.probing = false
	if generation != d.generation || !d.activeLocked() {
		d.mu.Unlock()
		return
	}
	next := d.baseStateLocked()
	if err != nil {
		next.State = companionDesktopStateUnavailable
		next.Message = "前台状态观察暂不可用。"
	} else {
		next.State = companionDesktopStateObserving
		next.Observing = true
		next.OtherAppActive = otherAppActive
		if otherAppActive {
			next.Message = "正在观察：其他应用在前台。"
		} else {
			next.Message = "正在观察：其他应用不在前台。"
		}
	}
	state, changed, callback := d.commitLocked(next)
	d.mu.Unlock()
	if changed && callback != nil {
		callback(state)
	}
}
