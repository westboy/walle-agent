//go:build !unix && !windows

package browser

import "os/exec"

type processState struct{}

func prepareProcess(cmd *exec.Cmd) (*processState, error) { return &processState{}, nil }

func (s *processState) attach(cmd *exec.Cmd) error { return nil }

func (s *processState) terminate(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func (s *processState) close() {}
