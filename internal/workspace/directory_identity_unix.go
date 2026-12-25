//go:build linux || darwin

package workspace

import (
	"fmt"
	"os"
	"syscall"
)

// DirectoryIdentity 返回 Unix 目录的设备号和 inode 身份。
func DirectoryIdentity(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	return directoryIdentityFromFile(file)
}

func directoryIdentityFromFile(file *os.File) (string, error) {
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() {
		return "", fmt.Errorf("路径不是目录: %w", ErrWorkspaceNotDirectory)
	}
	if !ok {
		return "", fmt.Errorf("无法核验目录身份")
	}
	return fmt.Sprintf("unix:%x:%x", stat.Dev, stat.Ino), nil
}
