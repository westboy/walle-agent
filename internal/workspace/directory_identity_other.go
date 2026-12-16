//go:build !windows && !linux && !darwin

package workspace

import (
	"fmt"
	"os"
)

// DirectoryIdentity 在无法稳定核验目录身份的平台上拒绝使用。
func DirectoryIdentity(string) (string, error) {
	return "", fmt.Errorf("当前平台无法核验目录身份")
}

func directoryIdentityFromFile(*os.File) (string, error) {
	return "", fmt.Errorf("当前平台无法核验目录身份")
}
