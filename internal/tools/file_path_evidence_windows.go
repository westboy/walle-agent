package tools

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

func openedFilePath(file *os.File) (string, error) {
	conn, err := file.SyscallConn()
	if err != nil {
		return "", err
	}
	var path string
	var pathErr error
	err = conn.Control(func(fd uintptr) {
		buf := make([]uint16, 256)
		for {
			n, err := windows.GetFinalPathNameByHandle(windows.Handle(fd), &buf[0], uint32(len(buf)), 0)
			if err != nil {
				pathErr = err
				return
			}
			if n < uint32(len(buf)) {
				path = windows.UTF16ToString(buf[:n])
				return
			}
			buf = make([]uint16, n+1)
		}
	})
	if err != nil {
		return "", err
	}
	if pathErr != nil {
		return "", pathErr
	}
	if unc, ok := strings.CutPrefix(path, `\\?\UNC\`); ok {
		path = `\\` + unc
	} else {
		path = strings.TrimPrefix(path, `\\?\`)
	}
	if !regularHostPath(path) {
		return "", fmt.Errorf("无法核验已打开的宿主路径")
	}
	return path, nil
}
