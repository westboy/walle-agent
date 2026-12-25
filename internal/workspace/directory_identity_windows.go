package workspace

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// DirectoryIdentity 返回 Windows 目录的卷序列号和文件索引身份。
func DirectoryIdentity(path string) (string, error) {
	dir, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	return directoryIdentityFromFile(dir)
}

func directoryIdentityFromFile(dir *os.File) (string, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(dir.Fd()), &info); err != nil {
		return "", err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return "", fmt.Errorf("路径不是目录: %w", ErrWorkspaceNotDirectory)
	}
	return fmt.Sprintf("windows:%x:%x:%x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow), nil
}
