package browser

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func ensureProfileDir(root string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", newBrowserError(ErrStartFailed, "browser_profile_invalid", "受管浏览器配置目录无效", fmt.Errorf("empty profile root"))
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return "", newBrowserError(ErrStartFailed, "browser_profile_invalid", "受管浏览器配置目录无效", err)
	}
	if err := ensurePrivateDirectory(absoluteRoot); err != nil {
		return "", newBrowserError(ErrStartFailed, "browser_profile_invalid", "受管浏览器配置目录不可用", err)
	}
	profileDir := filepath.Join(absoluteRoot, "profile")
	if err := ensurePrivateDirectory(profileDir); err != nil {
		return "", newBrowserError(ErrStartFailed, "browser_profile_invalid", "受管浏览器配置目录不可用", err)
	}
	return profileDir, nil
}

func ensurePrivateDirectory(path string) error {
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("directory is a symbolic link")
		}
		if !info.IsDir() {
			return fmt.Errorf("target is not a directory")
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return err
	}
	if err := os.Mkdir(path, 0o700); err != nil && !os.IsExist(err) {
		return err
	}
	info, err = os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("directory identity verification failed")
	}
	return nil
}
