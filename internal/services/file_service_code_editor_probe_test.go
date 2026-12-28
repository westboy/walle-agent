//go:build windows

package services

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"path/filepath"
	"strings"
	"testing"
)

// TestWindowsDetectedCodeEditorsExtractAppIcons 校验本机探测到的代码编辑器都能提取出 32×32 PNG 图标。
// 提取失败只记录日志，界面会回退到内置图标，因此这里不把缺少图标视为失败。
func TestWindowsDetectedCodeEditorsExtractAppIcons(t *testing.T) {
	editors := detectWorkspaceCodeEditors()
	if len(editors) == 0 {
		t.Skip("本机未探测到代码编辑器")
	}
	for _, editor := range editors {
		icon := readWorkspaceCodeEditorIcon(editor)
		if icon == "" {
			t.Logf("editor %s 未提取到图标，界面回退内置图标", editor.ID)
			continue
		}
		if !strings.HasPrefix(icon, "data:image/png;base64,") {
			t.Fatalf("editor %s icon = %q, want PNG data URL", editor.ID, icon)
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(icon, "data:image/png;base64,"))
		if err != nil {
			t.Fatalf("editor %s icon base64: %v", editor.ID, err)
		}
		config, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("editor %s icon png: %v", editor.ID, err)
		}
		if config.Width != codeEditorIconSize || config.Height != codeEditorIconSize {
			t.Fatalf("editor %s icon size = %dx%d, want %d", editor.ID, config.Width, config.Height, codeEditorIconSize)
		}
	}
}

// TestWorkspaceProjectKindsRecommendsInstalledEditor 校验仓库根的项目类型能推荐到本机已安装的编辑器。
func TestWorkspaceProjectKindsRecommendsInstalledEditor(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	kinds := workspaceProjectKinds(root)
	if len(kinds) == 0 {
		t.Skip("仓库根未检测到项目标记")
	}
	editors := detectWorkspaceCodeEditors()
	if len(editors) == 0 {
		t.Skip("本机未探测到代码编辑器")
	}
	editor, _, ok := recommendWorkspaceCodeEditor(editors, kinds)
	if !ok {
		t.Fatal("recommendWorkspaceCodeEditor returned no editor")
	}
	if _, found := findWorkspaceCodeEditor(editors, editor.ID); !found {
		t.Fatalf("recommended editor %q is not installed", editor.ID)
	}
}
