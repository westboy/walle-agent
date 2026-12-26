package builtin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveSearchExecutableEnvironmentOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rg-test")
	if err := os.WriteFile(path, []byte("test"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALLE_RG_PATH", path)
	if got := resolveSearchExecutable("WALLE_RG_PATH", "rg", "rg.exe"); got != path {
		t.Fatalf("resolved executable = %q, want %q", got, path)
	}
}

func TestResolveBundledSearchExecutablePortableLayout(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "bin", "walle")
	tool := filepath.Join(root, "bin", "resources", "bin", "linux-amd64", "rg")
	writeSearchTool(t, tool)
	if got := resolveBundledSearchExecutable(executable, "linux", "amd64", "rg"); got != tool {
		t.Fatalf("resolved executable = %q, want %q", got, tool)
	}
}

func TestResolveBundledSearchExecutableLegacyLayout(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "bin", "walle")
	tool := filepath.Join(root, "bin", "search-tools", "linux-amd64", "rg")
	writeSearchTool(t, tool)
	if got := resolveBundledSearchExecutable(executable, "linux", "amd64", "rg"); got != tool {
		t.Fatalf("resolved executable = %q, want legacy %q", got, tool)
	}
}

func TestResolveBundledSearchExecutablePrefersResourcesBinOverLegacy(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "walle")
	current := filepath.Join(root, "resources", "bin", "linux-amd64", "rg")
	writeSearchTool(t, current)
	writeSearchTool(t, filepath.Join(root, "search-tools", "linux-amd64", "rg"))
	if got := resolveBundledSearchExecutable(executable, "linux", "amd64", "rg"); got != current {
		t.Fatalf("resolved executable = %q, want current %q", got, current)
	}
}

func TestResolveBundledSearchExecutableDarwinAppLayout(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "Walle.app", "Contents", "MacOS", "walle")
	tool := filepath.Join(root, "Walle.app", "Contents", "Resources", "bin", "darwin-arm64", "rg")
	writeSearchTool(t, tool)
	if got := resolveBundledSearchExecutable(executable, "darwin", "arm64", "rg"); got != tool {
		t.Fatalf("resolved executable = %q, want %q", got, tool)
	}
}

func TestResolveBundledSearchExecutableLinuxInstallLayout(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "usr", "local", "bin", "walle")
	tool := filepath.Join(root, "usr", "local", "lib", "walle", "resources", "bin", "linux-amd64", "fd")
	writeSearchTool(t, tool)
	if got := resolveBundledSearchExecutable(executable, "linux", "amd64", "fd"); got != tool {
		t.Fatalf("resolved executable = %q, want %q", got, tool)
	}
}

func TestResolveBundledSearchExecutablePrefersApplicationDirectory(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "walle")
	localTool := filepath.Join(root, "rg")
	writeSearchTool(t, localTool)
	writeSearchTool(t, filepath.Join(root, "resources", "bin", "windows-amd64", "rg.exe"))
	if got := resolveBundledSearchExecutable(executable, "windows", "amd64", "rg", "rg.exe"); got != localTool {
		t.Fatalf("resolved executable = %q, want application-local %q", got, localTool)
	}
}

func writeSearchTool(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("test"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestParseRipgrepMatches(t *testing.T) {
	root := t.TempDir()
	absolute := filepath.Join(root, "src", "util.go")
	input := absolute + "\x003:\tfunc Add\n" +
		filepath.Join("dir", "data.go") + "\x007:\tsecond match\n"
	matches, limited, err := parseRipgrepMatches(strings.NewReader(input), root, filepath.ToSlash)
	if err != nil {
		t.Fatal(err)
	}
	if limited {
		t.Fatal("small result must not be marked truncated")
	}
	want := []string{"src/util.go:3:func Add", "dir/data.go:7:second match"}
	if len(matches) != len(want) {
		t.Fatalf("matches = %#v, want %#v", matches, want)
	}
	for index := range want {
		if matches[index] != want[index] {
			t.Fatalf("matches[%d] = %q, want %q", index, matches[index], want[index])
		}
	}
}

func TestRipgrepArgsPreserveWorkspaceSearchSemantics(t *testing.T) {
	args := strings.Join(ripgrepArgs(filepath.Join("work", "src"), "func Add", "*.go"), " ")
	for _, want := range []string{"--no-config", "--no-ignore", "--hidden", "--null", "--max-filesize=1M", "--glob *.go", "--regexp func Add"} {
		if !strings.Contains(args, want) {
			t.Fatalf("ripgrep args missing %q: %s", want, args)
		}
	}
}

func TestRenderFDTree(t *testing.T) {
	root := newFDNode("workspace", true)
	root.insert("src/util.go", false)
	root.insert("src/nested/data.txt", false)
	root.insert("README.md", false)
	var output strings.Builder
	renderFDTree(&output, root, "")
	want := "  README.md\n  src/\n    nested/\n      data.txt\n    util.go\n"
	if output.String() != want {
		t.Fatalf("tree = %q, want %q", output.String(), want)
	}
}

func TestParseRealRipgrepOutput(t *testing.T) {
	executable := resolveSearchExecutable("WALLE_RG_PATH", "rg", "rg.exe")
	if executable == "" {
		t.Skip("ripgrep is not available")
	}
	workspace := setupWorkspace(t)
	command := exec.Command(executable, ripgrepArgs(filepath.Join(workspace, "."), "func Add", "")...)
	command.Dir = workspace
	output, err := command.Output()
	if err != nil {
		t.Fatalf("ripgrep failed: %v\n%s", err, output)
	}
	matches, limited, err := parseRipgrepMatches(strings.NewReader(string(output)), workspace, filepath.ToSlash)
	if err != nil {
		t.Fatal(err)
	}
	if limited || len(matches) != 1 || !strings.Contains(matches[0], "src/util.go:3") {
		t.Fatalf("matches = %#v, limited = %v, raw = %q, hex = %x", matches, limited, output, output)
	}
}

func TestGrepExternalIntegration(t *testing.T) {
	if resolveSearchExecutable("WALLE_RG_PATH", "rg", "rg.exe") == "" {
		t.Skip("ripgrep is not available")
	}
	workspace := setupWorkspace(t)
	grepTool, err := NewGrep(workspace)
	if err != nil {
		t.Fatal(err)
	}
	output, err := invoke(t, grepTool, `{"pattern":"func Add"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, "src/util.go:3") {
		t.Fatalf("unexpected external grep output: %s", output)
	}
}

func TestDirListExternalIntegration(t *testing.T) {
	if resolveSearchExecutable("WALLE_FD_PATH", "fd", "fd.exe", "fdfind", "fdfind.exe") == "" {
		t.Skip("fd is not available")
	}
	workspace := setupWorkspace(t)
	dirList, err := NewDirList(workspace)
	if err != nil {
		t.Fatal(err)
	}
	output, err := invoke(t, dirList, `{"path":".","depth":2}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"src/", "util.go", "go.mod", "README.md"} {
		if !strings.Contains(output, want) {
			t.Fatalf("dir_list missing %q in:\n%s", want, output)
		}
	}
}
