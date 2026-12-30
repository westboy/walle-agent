//go:build unix

package browser

import (
	"errors"
	"os/exec"
	"syscall"
)

type processState struct{}

func prepareProcess(cmd *exec.Cmd) (*processState, error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	return &processState{}, nil
}

func (s *processState) attach(cmd *exec.Cmd) error { return nil }

func (s *processState) terminate(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err != nil && !errors.Is(err, syscall.ESRCH) {
		_ = cmd.Process.Kill()
	}
}

func (s *processState) close() {}
