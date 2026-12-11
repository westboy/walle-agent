//go:build windows

package tools

import (
	"errors"
	"fmt"
	"os/exec"
	"unsafe"

	"golang.org/x/sys/windows"
)

func configureManagedCommand(*exec.Cmd) {}

func terminateManagedCommand(cmd *exec.Cmd) error {
	if cmd.Process == nil || cmd.ProcessState != nil && cmd.ProcessState.Exited() {
		return nil
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return fmt.Errorf("enumerate processes: %w", err)
	}
	defer windows.CloseHandle(snapshot)
	children := make(map[uint32][]uint32)
	root := uint32(cmd.Process.Pid)
	rootExists := false
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	if err := windows.Process32First(snapshot, &entry); err != nil {
		return fmt.Errorf("read first process: %w", err)
	}
	for {
		children[entry.ParentProcessID] = append(children[entry.ParentProcessID], entry.ProcessID)
		rootExists = rootExists || entry.ProcessID == root
		if err := windows.Process32Next(snapshot, &entry); err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				break
			}
			return fmt.Errorf("read next process: %w", err)
		}
	}
	if !rootExists {
		return nil
	}
	visited := make(map[uint32]bool)
	var result error
	var terminate func(uint32)
	terminate = func(pid uint32) {
		if visited[pid] {
			return
		}
		visited[pid] = true
		for _, child := range children[pid] {
			terminate(child)
		}
		handle, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
		if err != nil {
			if !errors.Is(err, windows.ERROR_NOT_FOUND) {
				result = errors.Join(result, fmt.Errorf("open process %d: %w", pid, err))
			}
			return
		}
		if err := windows.TerminateProcess(handle, 1); err != nil {
			result = errors.Join(result, fmt.Errorf("terminate process %d: %w", pid, err))
		}
		if err := windows.CloseHandle(handle); err != nil {
			result = errors.Join(result, fmt.Errorf("close process %d handle: %w", pid, err))
		}
	}
	terminate(root)
	return result
}
