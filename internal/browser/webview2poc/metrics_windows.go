//go:build windows

package webview2poc

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type processMemoryCounters struct {
	cb                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

type processSample struct {
	pids     []uint32
	working  uint64
	cpuTicks uint64
}

var procGetProcessMemoryInfo = windows.NewLazySystemDLL("psapi.dll").NewProc("GetProcessMemoryInfo")

// Metrics 采样活动标签所属 WebView2 浏览器进程树的内存与 CPU，不记录进程路径或命令行。
func (h *Host) Metrics(ctx context.Context) (Metrics, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	page, err := h.activePage()
	if err != nil {
		return Metrics{}, err
	}
	page.opMu.RLock()
	defer page.opMu.RUnlock()
	h.mu.Lock()
	startDuration := h.startDuration
	h.mu.Unlock()
	page.mu.Lock()
	if page.closed || page.webview == nil {
		page.mu.Unlock()
		return Metrics{}, ErrPageNotFound
	}
	webview := page.webview
	page.mu.Unlock()

	var processID uint32
	if err := h.uiCall(func() error {
		var err error
		processID, err = webview.getBrowserProcessID()
		return err
	}); err != nil {
		return Metrics{}, fmt.Errorf("读取 WebView2 浏览器进程: %w", err)
	}
	if processID == 0 {
		return Metrics{}, errors.New("WebView2 未返回浏览器进程标识")
	}

	first, err := sampleWebView2Processes(processID)
	if err != nil {
		return Metrics{}, err
	}
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return Metrics{}, ctx.Err()
	}
	second, err := sampleWebView2Processes(processID)
	if err != nil {
		return Metrics{}, err
	}
	wallSeconds := 0.5
	cpuSeconds := 0.0
	if second.cpuTicks >= first.cpuTicks {
		cpuSeconds = float64(second.cpuTicks-first.cpuTicks) / 10_000_000
	}
	cpuPercent := 0.0
	if wallSeconds > 0 && runtime.NumCPU() > 0 {
		cpuPercent = cpuSeconds / wallSeconds * 100 / float64(runtime.NumCPU())
	}
	return Metrics{
		StartDurationMS:  startDuration.Milliseconds(),
		BrowserProcessID: processID,
		ProcessCount:     len(second.pids),
		WorkingSetBytes:  second.working,
		CPUPercent:       cpuPercent,
	}, nil
}

func sampleWebView2Processes(root uint32) (processSample, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return processSample{}, fmt.Errorf("创建进程快照: %w", err)
	}
	defer windows.CloseHandle(snapshot)

	parents := make(map[uint32]uint32)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	if err := windows.Process32First(snapshot, &entry); err != nil {
		return processSample{}, fmt.Errorf("读取进程列表: %w", err)
	}
	for {
		parents[entry.ProcessID] = entry.ParentProcessID
		if err := windows.Process32Next(snapshot, &entry); err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				break
			}
			return processSample{}, fmt.Errorf("遍历进程列表: %w", err)
		}
	}

	queue := []uint32{root}
	seen := map[uint32]bool{root: true}
	sample := processSample{}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		sample.pids = append(sample.pids, pid)
		for child, parent := range parents {
			if parent == pid && !seen[child] {
				seen[child] = true
				queue = append(queue, child)
			}
		}
		handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
		if err != nil {
			continue
		}
		var creation, exit, kernel, user windows.Filetime
		if err := windows.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err == nil {
			sample.cpuTicks += filetimeTicks(kernel) + filetimeTicks(user)
		}
		counters := processMemoryCounters{cb: uint32(unsafe.Sizeof(processMemoryCounters{}))}
		ret, _, _ := procGetProcessMemoryInfo.Call(uintptr(handle), uintptr(unsafe.Pointer(&counters)))
		if ret != 0 {
			sample.working += uint64(counters.WorkingSetSize)
		}
		_ = windows.CloseHandle(handle)
	}
	return sample, nil
}

func filetimeTicks(value windows.Filetime) uint64 {
	return uint64(value.HighDateTime)<<32 | uint64(value.LowDateTime)
}
