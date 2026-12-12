package services

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

var errInvalidWorkspaceTarget = errors.New("不支持的工作区打开方式")

// OpenWorkspaceTarget 使用系统默认程序或终端打开当前会话的有效工作区。
func (s *FileService) OpenWorkspaceTarget(conversationID, target string) error {
	target = strings.TrimSpace(target)
	switch target {
	case "zed", "explorer", "terminal", "git_bash":
	default:
		return errInvalidWorkspaceTarget
	}

	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	workspace, err := s.resolveWorkspace(op.Context, conversationID)
	if err != nil {
		return err
	}
	opener := s.openTarget
	if opener == nil {
		opener = openWorkspaceTarget
	}
	if err := opener(workspace, target); err != nil {
		return fmt.Errorf("打开工作区失败: %w", err)
	}
	return nil
}

func startWorkspaceProcess(workspace, name string, args ...string) error {
	command := exec.Command(name, args...)
	command.Dir = workspace
	if err := command.Start(); err != nil {
		return err
	}
	return command.Process.Release()
}
