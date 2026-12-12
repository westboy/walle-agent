//go:build windows

package services

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func openWorkspaceTarget(workspace, target string) error {
	switch target {
	case "zed":
		path, err := findZedWindows()
		if err != nil {
			return err
		}
		return startWorkspaceProcess(workspace, path, workspace)
	case "explorer":
		return startWorkspaceProcess(workspace, "explorer.exe", workspace)
	case "terminal":
		if path, err := exec.LookPath("wt.exe"); err == nil {
			return startWorkspaceProcess(workspace, path, "-d", workspace)
		}
		return startWorkspaceProcess(workspace, "cmd.exe", "/k")
	case "git_bash":
		path, err := findGitBashWindows()
		if err != nil {
			return err
		}
		if strings.EqualFold(filepath.Base(path), "bash.exe") {
			return startWorkspaceProcess(workspace, path, "--login", "-i")
		}
		return startWorkspaceProcess(workspace, path, "--no-cd")
	default:
		return errInvalidWorkspaceTarget
	}
}

func findZedWindows() (string, error) {
	if path, err := exec.LookPath("zed.exe"); err == nil {
		return path, nil
	}
	candidates := []string{
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Zed", "zed.exe"),
		filepath.Join(os.Getenv("APPDATA"), "Zed", "zed.exe"),
	}
	for _, path := range candidates {
		if path == "" {
			continue
		}
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}
	return "", fmt.Errorf("未找到 Zed，请先安装或加入 PATH")
}

func findGitBashWindows() (string, error) {
	for _, name := range []string{"git-bash.exe", "bash.exe"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	roots := []string{
		os.Getenv("ProgramFiles"),
		os.Getenv("ProgramFiles(x86)"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs"),
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		for _, relative := range []string{
			filepath.Join("Git", "git-bash.exe"),
			filepath.Join("Git", "bin", "bash.exe"),
		} {
			path := filepath.Join(root, relative)
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				return path, nil
			}
		}
	}
	return "", fmt.Errorf("未找到 Git Bash，请先安装 Git for Windows")
}
