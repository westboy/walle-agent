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
	case "editor", "explorer", "terminal", "git_bash":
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

// OpenWorkspaceInCodeEditor 使用本机探测到的代码编辑器打开当前会话的有效工作区。
// editorID 必须是 GetWorkspaceExternalApps 返回的代码编辑器 ID，后端按探测结果重新解析可执行文件。
func (s *FileService) OpenWorkspaceInCodeEditor(conversationID, editorID string) error {
	editorID = strings.TrimSpace(editorID)
	if editorID == "" {
		return fmt.Errorf("%w: 缺少代码编辑器标识", errCodeEditorNotFound)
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
	opener := s.openCodeEditor
	if opener == nil {
		opener = openWorkspaceCodeEditor
	}
	if err := opener(workspace, editorID); err != nil {
		return fmt.Errorf("打开工作区失败: %w", err)
	}
	return nil
}

// GetWorkspaceExternalApps 返回当前系统注册的默认文本编辑器、终端、推荐代码编辑器和更多编辑器候选。
func (s *FileService) GetWorkspaceExternalApps(conversationID string) (*WorkspaceExternalAppsDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	workspace, err := s.resolveWorkspace(op.Context, conversationID)
	if err != nil {
		return nil, err
	}
	resolve := s.externalApps
	if resolve == nil {
		resolve = detectWorkspaceExternalApps
	}
	apps := resolve()
	dto := WorkspaceExternalAppsDTO{Editor: apps.Editor, Terminal: apps.Terminal}
	detectKinds := s.projectKinds
	if detectKinds == nil {
		detectKinds = workspaceProjectKinds
	}
	recommended, language, recommendedOK := recommendWorkspaceCodeEditor(apps.Editors, detectKinds(workspace))
	if recommendedOK {
		editorDTO := s.codeEditorDTO(recommended, language)
		dto.CodeEditor = &editorDTO
		dto.CodeEditors = append(dto.CodeEditors, editorDTO)
	}
	for _, editor := range apps.Editors {
		if recommendedOK && editor.ID == recommended.ID {
			continue
		}
		dto.CodeEditors = append(dto.CodeEditors, s.codeEditorDTO(editor, ""))
	}
	return &dto, nil
}

func (s *FileService) codeEditorDTO(editor workspaceCodeEditor, language string) WorkspaceCodeEditorDTO {
	return WorkspaceCodeEditorDTO{
		ID:       editor.ID,
		Label:    editor.Label,
		Icon:     s.codeEditorIconFor(editor),
		Language: language,
	}
}

func (s *FileService) codeEditorIconFor(editor workspaceCodeEditor) string {
	if s.codeEditorIcon != nil {
		return s.codeEditorIcon(editor)
	}
	return workspaceCodeEditorIcon(editor)
}

func startWorkspaceProcess(workspace, name string, args ...string) error {
	command := exec.Command(name, args...)
	command.Dir = workspace
	if err := command.Start(); err != nil {
		return err
	}
	return command.Process.Release()
}
