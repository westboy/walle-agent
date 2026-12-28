//go:build darwin

package services

import (
	"os"
	"path/filepath"
)

// darwinCodeEditorSpec 描述 macOS 上按应用包名探测的代码编辑器。
type darwinCodeEditorSpec struct {
	ID       string
	Label    string
	AppNames []string
}

var darwinCodeEditorSpecs = []darwinCodeEditorSpec{
	{ID: "vscode", Label: "Visual Studio Code", AppNames: []string{"Visual Studio Code.app"}},
	{ID: "vscode-insiders", Label: "Visual Studio Code Insiders", AppNames: []string{"Visual Studio Code - Insiders.app"}},
	{ID: "cursor", Label: "Cursor", AppNames: []string{"Cursor.app"}},
	{ID: "windsurf", Label: "Windsurf", AppNames: []string{"Windsurf.app"}},
	{ID: "trae", Label: "Trae", AppNames: []string{"Trae.app"}},
	{ID: "zed", Label: "Zed", AppNames: []string{"Zed.app"}},
	{ID: "sublime", Label: "Sublime Text", AppNames: []string{"Sublime Text.app"}},
	{ID: "vscodium", Label: "VSCodium", AppNames: []string{"VSCodium.app"}},
	{ID: "goland", Label: "GoLand", AppNames: []string{"GoLand.app"}},
	{ID: "idea", Label: "IntelliJ IDEA", AppNames: []string{"IntelliJ IDEA.app", "IntelliJ IDEA CE.app"}},
	{ID: "webstorm", Label: "WebStorm", AppNames: []string{"WebStorm.app"}},
	{ID: "pycharm", Label: "PyCharm", AppNames: []string{"PyCharm.app", "PyCharm CE.app"}},
	{ID: "phpstorm", Label: "PhpStorm", AppNames: []string{"PhpStorm.app"}},
	{ID: "clion", Label: "CLion", AppNames: []string{"CLion.app"}},
	{ID: "rider", Label: "Rider", AppNames: []string{"Rider.app"}},
	{ID: "rustrover", Label: "RustRover", AppNames: []string{"RustRover.app"}},
	{ID: "datagrip", Label: "DataGrip", AppNames: []string{"DataGrip.app"}},
}

// detectWorkspaceCodeEditors 在系统与用户应用目录内按固定应用名探测代码编辑器。
func detectWorkspaceCodeEditors() []workspaceCodeEditor {
	roots := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, "Applications"))
	}
	editors := make([]workspaceCodeEditor, 0, len(darwinCodeEditorSpecs))
	for _, spec := range darwinCodeEditorSpecs {
		if app := darwinCodeEditorApp(spec, roots); app != "" {
			editors = append(editors, workspaceCodeEditor{ID: spec.ID, Label: spec.Label, Executable: "open", Args: []string{"-a", app}, IconPath: app})
		}
	}
	return normalizeWorkspaceCodeEditors(editors)
}

func darwinCodeEditorApp(spec darwinCodeEditorSpec, roots []string) string {
	for _, root := range roots {
		for _, name := range spec.AppNames {
			app := filepath.Join(root, name)
			if info, err := os.Stat(app); err == nil && info.IsDir() {
				return app
			}
		}
	}
	return ""
}
