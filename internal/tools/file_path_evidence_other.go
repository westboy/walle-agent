//go:build !windows

package tools

import (
	"os"
	"path/filepath"
)

func openedFilePath(file *os.File) (string, error) {
	return filepath.EvalSymlinks(file.Name())
}
