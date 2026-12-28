//go:build linux

package services

import "os/exec"

// linuxCodeEditorSpec 描述 Linux 上按 PATH 命令探测的代码编辑器。
type linuxCodeEditorSpec struct {
	ID    string
	Label string
	Names []string
}

var linuxCodeEditorSpecs = []linuxCodeEditorSpec{
	{ID: "vscode", Label: "Visual Studio Code", Names: []string{"code"}},
	{ID: "vscode-insiders", Label: "Visual Studio Code Insiders", Names: []string{"code-insiders"}},
	{ID: "cursor", Label: "Cursor", Names: []string{"cursor"}},
	{ID: "windsurf", Label: "Windsurf", Names: []string{"windsurf"}},
	{ID: "trae", Label: "Trae", Names: []string{"trae"}},
	{ID: "zed", Label: "Zed", Names: []string{"zed", "zed-editor"}},
	{ID: "sublime", Label: "Sublime Text", Names: []string{"subl", "sublime_text"}},
	{ID: "vscodium", Label: "VSCodium", Names: []string{"codium"}},
	{ID: "goland", Label: "GoLand", Names: []string{"goland", "goland64"}},
	{ID: "idea", Label: "IntelliJ IDEA", Names: []string{"idea", "idea64", "intellij-idea-community", "intellij-idea-ultimate"}},
	{ID: "webstorm", Label: "WebStorm", Names: []string{"webstorm"}},
	{ID: "pycharm", Label: "PyCharm", Names: []string{"pycharm", "pycharm64"}},
	{ID: "phpstorm", Label: "PhpStorm", Names: []string{"phpstorm"}},
	{ID: "clion", Label: "CLion", Names: []string{"clion"}},
	{ID: "rider", Label: "Rider", Names: []string{"rider"}},
	{ID: "rustrover", Label: "RustRover", Names: []string{"rustrover"}},
	{ID: "datagrip", Label: "DataGrip", Names: []string{"datagrip"}},
}

// detectWorkspaceCodeEditors 在 PATH 内按固定命令名探测代码编辑器。
func detectWorkspaceCodeEditors() []workspaceCodeEditor {
	editors := make([]workspaceCodeEditor, 0, len(linuxCodeEditorSpecs))
	for _, spec := range linuxCodeEditorSpecs {
		for _, name := range spec.Names {
			path, err := exec.LookPath(name)
			if err != nil {
				continue
			}
			editors = append(editors, workspaceCodeEditor{ID: spec.ID, Label: spec.Label, Executable: path, IconPath: path})
			break
		}
	}
	return normalizeWorkspaceCodeEditors(editors)
}
