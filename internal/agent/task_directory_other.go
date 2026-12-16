//go:build !windows && !linux && !darwin

package agent

import workspacepkg "walle-agent/internal/workspace"

func taskDirectoryIdentity(path string) (string, error) {
	return workspacepkg.DirectoryIdentity(path)
}
