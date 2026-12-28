package services

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	workspacepkg "walle-agent/internal/workspace"
)

// errCodeEditorNotFound 表示请求的代码编辑器未在本机探测结果中，或当前没有可用的代码编辑器。
var errCodeEditorNotFound = errors.New("未找到可用的代码编辑器")

// workspaceCodeEditor 描述本机探测到的一个代码编辑器及其启动方式。
// 可执行文件、启动参数与图标来源只保留在后端，前端只持有稳定 ID、显示名和图标 data URL。
type workspaceCodeEditor struct {
	ID         string
	Label      string
	Executable string
	Args       []string
	IconPath   string
}

// workspaceExternalApps 是本机外部应用探测结果，供 GetWorkspaceExternalApps 裁剪为前端 DTO。
type workspaceExternalApps struct {
	Editor   string
	Terminal string
	Editors  []workspaceCodeEditor
}

// maxWorkspaceCodeEditors 限制探测结果数量，避免极端安装环境下排序与图标提取开销过大。
const maxWorkspaceCodeEditors = 8

// workspaceCodeEditorOrder 定义常见代码编辑器的展示优先级，未列出的编辑器按探测顺序排在后面。
var workspaceCodeEditorOrder = []string{
	"vscode", "cursor", "vscode-insiders",
	"goland", "idea", "webstorm", "pycharm", "phpstorm", "clion", "rider", "rustrover", "datagrip",
	"zed", "windsurf", "trae", "sublime", "vscodium",
}

// genericCodeEditorPreferences 是语言无关的通用编辑器偏好顺序，排在语言专属 IDE 之后。
var genericCodeEditorPreferences = []string{"vscode", "cursor", "vscode-insiders", "zed", "sublime", "vscodium", "windsurf", "trae"}

// workspaceProjectLanguage 描述项目标记类型对应的语言展示名与首选编辑器 ID。
type workspaceProjectLanguage struct {
	Label   string
	Editors []string
}

// workspaceProjectLanguages 把项目标记类型映射到界面展示的语言名和语言专属 IDE。
var workspaceProjectLanguages = map[string]workspaceProjectLanguage{
	"go":     {Label: "Go", Editors: []string{"goland"}},
	"rust":   {Label: "Rust", Editors: []string{"rustrover"}},
	"python": {Label: "Python", Editors: []string{"pycharm"}},
	"maven":  {Label: "Java", Editors: []string{"idea"}},
	"gradle": {Label: "Java", Editors: []string{"idea"}},
	"node":   {Label: "Node.js", Editors: []string{"webstorm"}},
	"php":    {Label: "PHP", Editors: []string{"phpstorm"}},
	"ruby":   {Label: "Ruby"},
}

// normalizeWorkspaceCodeEditors 去重、按优先级排序并限制数量，保证推荐顺序稳定。
func normalizeWorkspaceCodeEditors(editors []workspaceCodeEditor) []workspaceCodeEditor {
	seen := make(map[string]bool, len(editors))
	unique := make([]workspaceCodeEditor, 0, len(editors))
	for _, editor := range editors {
		if editor.ID == "" || editor.Label == "" || editor.Executable == "" || seen[editor.ID] {
			continue
		}
		seen[editor.ID] = true
		unique = append(unique, editor)
	}
	rank := make(map[string]int, len(workspaceCodeEditorOrder))
	for index, id := range workspaceCodeEditorOrder {
		rank[id] = index
	}
	sort.SliceStable(unique, func(left, right int) bool {
		leftRank, leftKnown := rank[unique[left].ID]
		rightRank, rightKnown := rank[unique[right].ID]
		if leftKnown != rightKnown {
			return leftKnown
		}
		return leftKnown && leftRank < rightRank
	})
	if len(unique) > maxWorkspaceCodeEditors {
		unique = unique[:maxWorkspaceCodeEditors]
	}
	return unique
}

// findWorkspaceCodeEditor 按稳定 ID 查找探测结果，拒绝前端传入任意启动命令。
func findWorkspaceCodeEditor(editors []workspaceCodeEditor, id string) (workspaceCodeEditor, bool) {
	for _, editor := range editors {
		if editor.ID == id {
			return editor, true
		}
	}
	return workspaceCodeEditor{}, false
}

func findWorkspaceCodeEditorByPreference(editors []workspaceCodeEditor, ids []string) (workspaceCodeEditor, bool) {
	for _, id := range ids {
		if editor, ok := findWorkspaceCodeEditor(editors, id); ok {
			return editor, true
		}
	}
	return workspaceCodeEditor{}, false
}

// recommendWorkspaceCodeEditor 按项目类型推荐一个已安装的代码编辑器，并返回推荐依据的语言名。
// 语言专属 IDE 优先，其次通用编辑器；没有可用语言标记时按通用优先级兜底，此时语言为空。
func recommendWorkspaceCodeEditor(editors []workspaceCodeEditor, kinds []string) (workspaceCodeEditor, string, bool) {
	if len(editors) == 0 {
		return workspaceCodeEditor{}, "", false
	}
	for _, kind := range kinds {
		language, ok := workspaceProjectLanguages[kind]
		if !ok {
			continue
		}
		if editor, found := findWorkspaceCodeEditorByPreference(editors, language.Editors); found {
			return editor, language.Label, true
		}
		if editor, found := findWorkspaceCodeEditorByPreference(editors, genericCodeEditorPreferences); found {
			return editor, language.Label, true
		}
	}
	return editors[0], "", true
}

// workspaceProjectKinds 返回工作区内的项目类型，根目录标记优先，供编辑器推荐使用。
func workspaceProjectKinds(workspace string) []string {
	detection, err := workspacepkg.DetectProjects(workspace)
	if err != nil {
		return nil
	}
	profiles := append([]workspacepkg.ProjectProfile(nil), detection.Profiles...)
	sort.SliceStable(profiles, func(left, right int) bool {
		return projectProfileDepth(profiles[left].Path) < projectProfileDepth(profiles[right].Path)
	})
	kinds := make([]string, 0, len(profiles))
	for _, profile := range profiles {
		kinds = append(kinds, profile.Kind)
	}
	return kinds
}

func projectProfileDepth(path string) int {
	if path == "" || path == "." {
		return 0
	}
	return strings.Count(path, "/") + 1
}

// workspaceCodeEditorIconCache 缓存已提取的图标 data URL，避免每次打开目录菜单都读取应用图标。
var workspaceCodeEditorIconCache sync.Map

// workspaceCodeEditorIcon 返回编辑器图标 data URL；无法提取时返回空字符串，由界面回退到通用图标。
func workspaceCodeEditorIcon(editor workspaceCodeEditor) string {
	if editor.IconPath == "" {
		return ""
	}
	key := editor.ID + "\x00" + editor.IconPath
	if cached, ok := workspaceCodeEditorIconCache.Load(key); ok {
		return cached.(string)
	}
	icon := readWorkspaceCodeEditorIcon(editor)
	workspaceCodeEditorIconCache.Store(key, icon)
	return icon
}

// openWorkspaceCodeEditor 重新探测代码编辑器后打开工作区，编辑器必须在本次探测结果中。
func openWorkspaceCodeEditor(workspace, editorID string) error {
	editor, ok := findWorkspaceCodeEditor(detectWorkspaceCodeEditors(), editorID)
	if !ok {
		return fmt.Errorf("%w: %s", errCodeEditorNotFound, editorID)
	}
	args := append(append([]string(nil), editor.Args...), workspace)
	return startWorkspaceProcess(workspace, editor.Executable, args...)
}
