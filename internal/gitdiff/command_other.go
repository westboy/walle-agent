//go:build !windows

package gitdiff

import "os/exec"

func configureReadProcess(*exec.Cmd) {}
