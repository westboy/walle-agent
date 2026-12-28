package services

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeWorkspaceCodeEditorsOrdersAndDeduplicates(t *testing.T) {
	editors := []workspaceCodeEditor{
		{ID: "sublime", Label: "Sublime Text", Executable: `C:\Sublime\sublime_text.exe`},
		{ID: "goland", Label: "GoLand", Executable: `C:\GoLand\bin\goland64.exe`},
		{ID: "goland", Label: "GoLand 第二份", Executable: `D:\GoLand\bin\goland64.exe`},
		{ID: "vscode", Label: "Visual Studio Code", Executable: `C:\VSCode\Code.exe`},
		{ID: "zed", Label: "Zed", Executable: `C:\Zed\Zed.exe`},
		{ID: "idea", Label: "IntelliJ IDEA", Executable: `C:\IDEA\bin\idea64.exe`},
		{ID: "webstorm", Label: "WebStorm", Executable: `C:\WebStorm\bin\webstorm64.exe`},
		{ID: "pycharm", Label: "PyCharm", Executable: `C:\PyCharm\bin\pycharm64.exe`},
		{ID: "", Label: "空标识", Executable: `C:\Empty\app.exe`},
		{ID: "no-executable", Label: "缺少可执行文件"},
	}

	got := normalizeWorkspaceCodeEditors(editors)
	want := []string{"vscode", "goland", "idea", "webstorm", "pycharm", "zed", "sublime"}
	if len(got) != len(want) {
		t.Fatalf("normalized editors = %+v, want %d entries", got, len(want))
	}
	for index, id := range want {
		if got[index].ID != id {
			t.Fatalf("normalized editor[%d] = %q, want %q", index, got[index].ID, id)
		}
	}
	if got[1].Executable != `C:\GoLand\bin\goland64.exe` {
		t.Fatalf("duplicate editor kept %q, want first detection", got[1].Executable)
	}
}

func TestNormalizeWorkspaceCodeEditorsCapsLongLists(t *testing.T) {
	ids := []string{"vscode", "cursor", "goland", "idea", "webstorm", "pycharm", "datagrip", "zed", "sublime"}
	editors := make([]workspaceCodeEditor, 0, len(ids))
	for _, id := range ids {
		editors = append(editors, workspaceCodeEditor{ID: id, Label: id, Executable: `C:\Editor\app.exe`})
	}

	got := normalizeWorkspaceCodeEditors(editors)
	want := []string{"vscode", "cursor", "goland", "idea", "webstorm", "pycharm", "datagrip", "zed"}
	if len(got) != len(want) {
		t.Fatalf("normalized editors = %+v, want %d entries", got, len(want))
	}
	for index, id := range want {
		if got[index].ID != id {
			t.Fatalf("normalized editor[%d] = %q, want %q", index, got[index].ID, id)
		}
	}
}

func TestRecommendWorkspaceCodeEditorPrefersLanguageIDE(t *testing.T) {
	editors := []workspaceCodeEditor{
		{ID: "vscode", Label: "Visual Studio Code", Executable: "code"},
		{ID: "goland", Label: "GoLand", Executable: "goland"},
		{ID: "webstorm", Label: "WebStorm", Executable: "webstorm"},
	}

	editor, language, ok := recommendWorkspaceCodeEditor(editors, []string{"go", "node"})
	if !ok || editor.ID != "goland" || language != "Go" {
		t.Fatalf("go recommendation = (%+v, %q, %v), want goland/Go", editor, language, ok)
	}

	editor, language, ok = recommendWorkspaceCodeEditor(editors, []string{"node"})
	if !ok || editor.ID != "webstorm" || language != "Node.js" {
		t.Fatalf("node recommendation = (%+v, %q, %v), want webstorm/Node.js", editor, language, ok)
	}
}

func TestRecommendWorkspaceCodeEditorUsesGenericEditorForLanguage(t *testing.T) {
	editors := []workspaceCodeEditor{
		{ID: "vscode", Label: "Visual Studio Code", Executable: "code"},
		{ID: "zed", Label: "Zed", Executable: "zed"},
	}

	editor, language, ok := recommendWorkspaceCodeEditor(editors, []string{"python"})
	if !ok || editor.ID != "vscode" || language != "Python" {
		t.Fatalf("python recommendation = (%+v, %q, %v), want vscode/Python", editor, language, ok)
	}
}

func TestRecommendWorkspaceCodeEditorSkipsNonLanguageKinds(t *testing.T) {
	editors := []workspaceCodeEditor{
		{ID: "webstorm", Label: "WebStorm", Executable: "webstorm"},
		{ID: "goland", Label: "GoLand", Executable: "goland"},
	}

	editor, language, ok := recommendWorkspaceCodeEditor(editors, []string{"task", "node"})
	if !ok || editor.ID != "webstorm" || language != "Node.js" {
		t.Fatalf("recommendation = (%+v, %q, %v), want webstorm/Node.js", editor, language, ok)
	}
}

func TestRecommendWorkspaceCodeEditorFallsBackToGeneralPriority(t *testing.T) {
	editors := []workspaceCodeEditor{
		{ID: "goland", Label: "GoLand", Executable: "goland"},
		{ID: "zed", Label: "Zed", Executable: "zed"},
	}

	editor, language, ok := recommendWorkspaceCodeEditor(editors, nil)
	if !ok || editor.ID != "goland" || language != "" {
		t.Fatalf("fallback recommendation = (%+v, %q, %v), want goland/empty", editor, language, ok)
	}
	if _, _, ok := recommendWorkspaceCodeEditor(nil, []string{"go"}); ok {
		t.Fatal("recommendWorkspaceCodeEditor accepted an empty editor list")
	}
}

func TestWorkspaceProjectKindsOrdersRootMarkersFirst(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/demo\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "frontend"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "frontend", "package.json"), []byte(`{"name":"frontend"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	kinds := workspaceProjectKinds(root)
	if len(kinds) < 2 || kinds[0] != "go" || kinds[1] != "node" {
		t.Fatalf("workspaceProjectKinds = %v, want root go before nested node", kinds)
	}
}

func TestWorkspaceCodeEditorIconSkipsMissingSource(t *testing.T) {
	if icon := workspaceCodeEditorIcon(workspaceCodeEditor{ID: "goland", Label: "GoLand", Executable: "goland"}); icon != "" {
		t.Fatalf("icon without source = %q, want empty", icon)
	}
}

func TestFindWorkspaceCodeEditorRejectsUnknownID(t *testing.T) {
	editors := []workspaceCodeEditor{{ID: "goland", Label: "GoLand", Executable: `C:\GoLand\bin\goland64.exe`}}
	if editor, ok := findWorkspaceCodeEditor(editors, "goland"); !ok || editor.Label != "GoLand" {
		t.Fatalf("findWorkspaceCodeEditor(goland) = (%+v, %v)", editor, ok)
	}
	if _, ok := findWorkspaceCodeEditor(editors, "vscode"); ok {
		t.Fatal("findWorkspaceCodeEditor accepted an editor outside the detection result")
	}
}

func TestOpenWorkspaceCodeEditorRejectsUnknownEditor(t *testing.T) {
	if err := openWorkspaceCodeEditor(t.TempDir(), "unknown-editor-id"); !errors.Is(err, errCodeEditorNotFound) {
		t.Fatalf("openWorkspaceCodeEditor error = %v, want errCodeEditorNotFound", err)
	}
}
