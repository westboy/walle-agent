//go:build windows

package services

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestDetectWorkspaceCodeEditorsReturnsExistingExecutables(t *testing.T) {
	editors := detectWorkspaceCodeEditors()
	for _, editor := range editors {
		t.Logf("detected code editor %s (%s)", editor.ID, editor.Label)
		if editor.ID == "" || editor.Label == "" {
			t.Fatalf("detected editor missing identity: %+v", editor)
		}
		info, err := os.Stat(editor.Executable)
		if err != nil || info.IsDir() {
			t.Fatalf("detected editor %q executable %q is not a file: %v", editor.ID, editor.Executable, err)
		}
	}
}

func TestParseWindowsDisplayIcon(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{name: "bare path", value: `F:\developer\GoLand 2025.2.0.1\bin\goland64.exe`, want: `F:\developer\GoLand 2025.2.0.1\bin\goland64.exe`},
		{name: "quoted path with index", value: `"F:\soft\Zed\Zed.exe",0`, want: `F:\soft\Zed\Zed.exe`},
		{name: "quoted path", value: `"F:\soft\Zed\Zed.exe"`, want: `F:\soft\Zed\Zed.exe`},
		{name: "unquoted path with index", value: `C:\Program Files\App\app.exe,12`, want: `C:\Program Files\App\app.exe`},
		{name: "empty", value: " ", want: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := parseWindowsDisplayIcon(test.value); got != test.want {
				t.Fatalf("parseWindowsDisplayIcon(%q) = %q, want %q", test.value, got, test.want)
			}
		})
	}
}

func TestMatchWindowsCodeEditorSpecPrefersSpecificDisplayNames(t *testing.T) {
	tests := []struct {
		displayName string
		wantID      string
		wantMatch   bool
	}{
		{displayName: "Microsoft Visual Studio Code Insiders", wantID: "vscode-insiders", wantMatch: true},
		{displayName: "Microsoft Visual Studio Code (User)", wantID: "vscode", wantMatch: true},
		{displayName: "GoLand 2025.2.0.1", wantID: "goland", wantMatch: true},
		{displayName: "IntelliJ IDEA 2025.3.1", wantID: "idea", wantMatch: true},
		{displayName: "WebStorm", wantID: "webstorm", wantMatch: true},
		{displayName: "Zed", wantID: "zed", wantMatch: true},
		{displayName: "Kimi Code 1.7.1"},
		{displayName: "ZCode 4.2.0"},
		{displayName: "StepCode 1.0.5"},
		{displayName: "JetBrains Toolbox"},
	}
	for _, test := range tests {
		t.Run(test.displayName, func(t *testing.T) {
			spec, ok := matchWindowsCodeEditorSpec(test.displayName)
			if ok != test.wantMatch || (ok && spec.ID != test.wantID) {
				t.Fatalf("matchWindowsCodeEditorSpec(%q) = (%q, %v), want (%q, %v)", test.displayName, spec.ID, ok, test.wantID, test.wantMatch)
			}
		})
	}
}

func TestMatchWindowsCodeEditorsMergesRegistryPathAndInstallLocation(t *testing.T) {
	exists := map[string]bool{
		`F:\developer\GoLand 2025.2.0.1\bin\goland64.exe`:                  true,
		`C:\Users\dev\AppData\Local\Programs\cursor\Cursor.exe`:            true,
		`C:\Users\dev\AppData\Local\Programs\Microsoft VS Code\Code.exe`:   true,
		`C:\Program Files\JetBrains\IntelliJ IDEA 2025.3.1\bin\idea64.exe`: true,
	}
	programs := []windowsCodeEditorRegistryEntry{
		{DisplayName: "GoLand 2025.2.0.1", DisplayIcon: `F:\developer\GoLand 2025.2.0.1\bin\goland64.exe`},
		{DisplayName: "IntelliJ IDEA 2025.3.1", InstallLocation: `C:\Program Files\JetBrains\IntelliJ IDEA 2025.3.1`},
		{DisplayName: "Cursor", InstallLocation: `C:\Users\dev\AppData\Local\Programs\cursor`},
		{DisplayName: "Kimi Code 1.7.1", DisplayIcon: `C:\Program Files\Kimi Code\kimi.exe`},
		{DisplayName: "Zed", DisplayIcon: `F:\soft\Zed\Zed.exe`},
	}
	lookPath := func(name string) (string, error) {
		if name == "code.cmd" {
			return `C:\Users\dev\AppData\Local\Programs\Microsoft VS Code\bin\code.cmd`, nil
		}
		return "", exec.ErrNotFound
	}

	editors := matchWindowsCodeEditors(programs, func(path string) bool { return exists[path] }, lookPath)
	want := []struct {
		id         string
		label      string
		executable string
	}{
		{id: "vscode", label: "Visual Studio Code", executable: `C:\Users\dev\AppData\Local\Programs\Microsoft VS Code\Code.exe`},
		{id: "cursor", label: "Cursor", executable: `C:\Users\dev\AppData\Local\Programs\cursor\Cursor.exe`},
		{id: "goland", label: "GoLand", executable: `F:\developer\GoLand 2025.2.0.1\bin\goland64.exe`},
		{id: "idea", label: "IntelliJ IDEA", executable: `C:\Program Files\JetBrains\IntelliJ IDEA 2025.3.1\bin\idea64.exe`},
	}
	if len(editors) != len(want) {
		t.Fatalf("detected editors = %+v, want %d entries", editors, len(want))
	}
	for index, expected := range want {
		got := editors[index]
		if got.ID != expected.id || got.Label != expected.label || got.Executable != expected.executable || got.IconPath != expected.executable {
			t.Fatalf("detected editor[%d] = %+v, want %+v", index, got, expected)
		}
	}
}

func TestWindowsCodeEditorIconExtractsExecutableIcon(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	icon := readWorkspaceCodeEditorIcon(workspaceCodeEditor{ID: "test-editor", Label: "Test", Executable: executable, IconPath: executable})
	if !strings.HasPrefix(icon, "data:image/png;base64,") {
		t.Fatalf("icon = %q, want PNG data URL", icon)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(icon, "data:image/png;base64,"))
	if err != nil {
		t.Fatalf("icon base64: %v", err)
	}
	config, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("icon png: %v", err)
	}
	if config.Width != codeEditorIconSize || config.Height != codeEditorIconSize {
		t.Fatalf("icon size = %dx%d, want %d", config.Width, config.Height, codeEditorIconSize)
	}
	if icon := readWorkspaceCodeEditorIcon(workspaceCodeEditor{ID: "missing", Label: "Missing", Executable: executable}); icon != "" {
		t.Fatalf("icon without source = %q, want empty", icon)
	}
}

func TestMatchWindowsCodeEditorsCapsMenuEntries(t *testing.T) {
	programs := []windowsCodeEditorRegistryEntry{
		{DisplayName: "Microsoft Visual Studio Code (User)", DisplayIcon: `C:\VSCode\Code.exe`},
		{DisplayName: "Cursor", DisplayIcon: `C:\Cursor\Cursor.exe`},
		{DisplayName: "GoLand 2025.2.0.1", DisplayIcon: `F:\developer\GoLand 2025.2.0.1\bin\goland64.exe`},
		{DisplayName: "IntelliJ IDEA 2025.3.1", DisplayIcon: `F:\soft\IntelliJ IDEA 2025.3.1\bin\idea64.exe`},
		{DisplayName: "WebStorm", DisplayIcon: `E:\jetbrains-toolbox\data\WebStorm\bin\webstorm64.exe`},
		{DisplayName: "PyCharm 2025.1", DisplayIcon: `F:\soft\PyCharm 2025.1\bin\pycharm64.exe`},
		{DisplayName: "DataGrip 2025.1.3", DisplayIcon: `F:\soft\DataGrip 2025.1.3\bin\datagrip64.exe`},
		{DisplayName: "Zed", DisplayIcon: `F:\soft\Zed\Zed.exe`},
		{DisplayName: "Sublime Text", DisplayIcon: `F:\soft\Sublime Text\sublime_text.exe`},
	}
	exists := func(path string) bool {
		return strings.HasPrefix(path, `F:\`) || strings.HasPrefix(path, `E:\`) || strings.HasPrefix(path, `C:\VSCode\`) || strings.HasPrefix(path, `C:\Cursor\`)
	}
	editors := matchWindowsCodeEditors(programs, exists, func(string) (string, error) {
		return "", exec.ErrNotFound
	})
	want := []string{"vscode", "cursor", "goland", "idea", "webstorm", "pycharm", "datagrip", "zed"}
	if len(editors) != len(want) {
		t.Fatalf("detected editors = %+v, want %d entries", editors, len(want))
	}
	for index, id := range want {
		if editors[index].ID != id {
			t.Fatalf("detected editor[%d] = %q, want %q", index, editors[index].ID, id)
		}
	}
}
