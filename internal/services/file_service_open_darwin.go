//go:build darwin

package services

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func openWorkspaceTarget(workspace, target string) error {
	switch target {
	case "editor":
		bundleID, _, err := defaultDarwinApp("public.plain-text")
		if err != nil {
			return fmt.Errorf("未找到系统默认文本编辑器: %w", err)
		}
		return startWorkspaceProcess(workspace, "open", "-b", bundleID, workspace)
	case "explorer":
		return startWorkspaceProcess(workspace, "open", workspace)
	case "terminal":
		return startWorkspaceProcess(workspace, "open", "-a", "Terminal", workspace)
	case "git_bash":
		return fmt.Errorf("Git Bash 仅支持 Windows")
	default:
		return errInvalidWorkspaceTarget
	}
}

func workspaceExternalApps() WorkspaceExternalAppsDTO {
	_, editor, _ := defaultDarwinApp("public.plain-text")
	return WorkspaceExternalAppsDTO{Editor: editor, Terminal: "Terminal"}
}

func defaultDarwinApp(contentType string) (string, string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	plistPath := filepath.Join(home, "Library", "Preferences", "com.apple.LaunchServices", "com.apple.launchservices.secure")
	output, err := exec.Command("plutil", "-convert", "json", "-o", "-", plistPath).Output()
	if err != nil {
		return "", "", err
	}
	var payload struct {
		LSHandlers []struct {
			LSHandlerContentType string `json:"LSHandlerContentType"`
			LSHandlerRoleAll     string `json:"LSHandlerRoleAll"`
		} `json:"LSHandlers"`
	}
	if err := json.Unmarshal(output, &payload); err != nil {
		return "", "", err
	}
	bundleID := ""
	for _, handler := range payload.LSHandlers {
		if handler.LSHandlerContentType == contentType && handler.LSHandlerRoleAll != "" {
			bundleID = handler.LSHandlerRoleAll
			break
		}
	}
	if bundleID == "" {
		return "", "", fmt.Errorf("未注册 %s 的默认应用", contentType)
	}
	label := filepath.Base(bundleID)
	if output, err := exec.Command("mdfind", fmt.Sprintf("kMDItemCFBundleIdentifier == '%s'", bundleID)).Output(); err == nil {
		if appPath := strings.TrimSpace(strings.SplitN(string(output), "\n", 2)[0]); appPath != "" {
			label = strings.TrimSuffix(filepath.Base(appPath), ".app")
		}
	}
	return bundleID, label, nil
}
