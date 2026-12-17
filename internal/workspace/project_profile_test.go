package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeProjectFixture(t *testing.T, root, relative, content string) {
	t.Helper()
	target := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDetectProjectsFindsNestedNodeToolchain(t *testing.T) {
	root := t.TempDir()
	writeProjectFixture(t, root, "go.mod", "module demo\n\ngo 1.26\n")
	writeProjectFixture(t, root, "frontend/package.json", `{"name":"web","packageManager":"pnpm@12.11.2","scripts":{"build":"vite build","test":"vitest","dev":"vite"}}`)
	writeProjectFixture(t, root, "frontend/pnpm-lock.yaml", "lockfileVersion: '9.0'\n")
	writeProjectFixture(t, root, "frontend/node_modules/ignored/package.json", `{"name":"ignored"}`)

	detection, err := DetectProjects(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(detection.Profiles) != 2 {
		t.Fatalf("profiles = %+v, want go and node", detection.Profiles)
	}
	var node *ProjectProfile
	for i := range detection.Profiles {
		if detection.Profiles[i].Kind == "node" {
			node = &detection.Profiles[i]
		}
	}
	if node == nil {
		t.Fatalf("node profile missing: %+v", detection.Profiles)
	}
	if node.Path != "frontend" || node.PackageManager != "pnpm" || node.PackageManagerEvidence != "package.json.packageManager" {
		t.Fatalf("unexpected node profile: %+v", *node)
	}
	if strings.Join(node.Scripts, ",") != "build,test,dev" {
		t.Fatalf("scripts = %v", node.Scripts)
	}
	context := FormatProjectContext(detection)
	for _, want := range []string{"frontend", "pnpm", "package.json.packageManager", "build", "test"} {
		if !strings.Contains(context, want) {
			t.Fatalf("project context missing %q:\n%s", want, context)
		}
	}
	if strings.Contains(context, "node_modules") {
		t.Fatalf("dependency directory leaked into context:\n%s", context)
	}
}

func TestDetectProjectsDoesNotGuessAmbiguousPackageManager(t *testing.T) {
	root := t.TempDir()
	writeProjectFixture(t, root, "package.json", `{"name":"ambiguous"}`)
	writeProjectFixture(t, root, "pnpm-lock.yaml", "lockfileVersion: '9.0'\n")
	writeProjectFixture(t, root, "package-lock.json", `{"lockfileVersion":3}`)

	detection, err := DetectProjects(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(detection.Profiles) != 1 {
		t.Fatalf("profiles = %+v", detection.Profiles)
	}
	profile := detection.Profiles[0]
	if profile.PackageManager != "" {
		t.Fatalf("ambiguous package manager = %q, want empty", profile.PackageManager)
	}
	if !strings.Contains(strings.Join(profile.Warnings, " "), "多个包管理器锁文件") {
		t.Fatalf("warnings = %v", profile.Warnings)
	}
}

func TestDetectProjectsUsesSingleLockfile(t *testing.T) {
	for _, tc := range []struct {
		lockfile string
		want     string
	}{
		{lockfile: "pnpm-lock.yaml", want: "pnpm"},
		{lockfile: "yarn.lock", want: "yarn"},
		{lockfile: "bun.lock", want: "bun"},
		{lockfile: "package-lock.json", want: "npm"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			root := t.TempDir()
			writeProjectFixture(t, root, "package.json", `{"name":"demo"}`)
			writeProjectFixture(t, root, tc.lockfile, "{}\n")
			detection, err := DetectProjects(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(detection.Profiles) != 1 || detection.Profiles[0].PackageManager != tc.want {
				t.Fatalf("profiles = %+v, want %s", detection.Profiles, tc.want)
			}
		})
	}
}

func TestResolveProjectDirectoryRejectsOutsidePaths(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "frontend"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, cwd := range []string{outside, "../outside", "frontend/../../outside"} {
		if _, err := ResolveProjectDirectory(root, cwd); !errors.Is(err, ErrInvalidProjectDirectory) {
			t.Fatalf("ResolveProjectDirectory(%q) error = %v", cwd, err)
		}
	}
	resolved, err := ResolveProjectDirectory(root, "frontend")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(resolved) != "frontend" {
		t.Fatalf("resolved = %q", resolved)
	}
}

func TestValidateShellCommandRejectsPackageManagerMismatch(t *testing.T) {
	root := t.TempDir()
	writeProjectFixture(t, root, "frontend/package.json", `{"name":"web","packageManager":"pnpm@12.11.2"}`)
	writeProjectFixture(t, root, "frontend/pnpm-lock.yaml", "lockfileVersion: '9.0'\n")
	frontend := filepath.Join(root, "frontend")

	err := ValidateShellCommand(root, frontend, "npm run build")
	if !errors.Is(err, ErrPackageManagerMismatch) {
		t.Fatalf("error = %v, want package manager mismatch", err)
	}
	for _, want := range []string{"pnpm", "frontend", "pnpm run build"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("mismatch error missing %q: %v", want, err)
		}
	}
	for _, command := range []string{"pnpm run build", "npm --version", "echo npm run build"} {
		if err := ValidateShellCommand(root, frontend, command); err != nil {
			t.Fatalf("ValidateShellCommand(%q) = %v", command, err)
		}
	}
}

func TestValidateShellCommandTracksExplicitDirectories(t *testing.T) {
	root := t.TempDir()
	writeProjectFixture(t, root, "frontend/package.json", `{"name":"web","packageManager":"pnpm@12.11.2"}`)
	writeProjectFixture(t, root, "frontend/pnpm-lock.yaml", "lockfileVersion: '9.0'\n")

	for _, command := range []string{"pnpm --dir frontend build", "pnpm -C frontend test", "pnpm run build --dir script-argument"} {
		if err := ValidateShellCommand(root, root, command); err != nil {
			t.Fatalf("ValidateShellCommand(%q) = %v", command, err)
		}
	}
	for _, command := range []string{"cd frontend && npm run build", "npm --dir frontend run build"} {
		if err := ValidateShellCommand(root, root, command); !errors.Is(err, ErrPackageManagerMismatch) {
			t.Fatalf("ValidateShellCommand(%q) = %v, want mismatch", command, err)
		}
	}
	if err := ValidateShellCommand(root, root, "npm --dir ../outside run build"); !errors.Is(err, ErrInvalidProjectDirectory) {
		t.Fatalf("outside target error = %v", err)
	}
}

func TestValidateShellCommandSuggestionUsesSingleProjectDirectory(t *testing.T) {
	root := t.TempDir()
	writeProjectFixture(t, root, "frontend/package.json", `{"name":"web","packageManager":"pnpm@12.11.2"}`)
	writeProjectFixture(t, root, "frontend/pnpm-lock.yaml", "lockfileVersion: '9.0'\n")

	for _, command := range []string{
		"npm --dir frontend run build",
		"npm --prefix frontend run build",
		"cd frontend && npm run build",
	} {
		err := ValidateShellCommand(root, root, command)
		if !errors.Is(err, ErrPackageManagerMismatch) {
			t.Fatalf("ValidateShellCommand(%q) = %v, want mismatch", command, err)
		}
		wantSuffix := `请在 cwd="frontend" 下执行 "pnpm run build"`
		if !strings.HasSuffix(err.Error(), wantSuffix) {
			t.Fatalf("ValidateShellCommand(%q) suggestion = %q, want suffix %q", command, err.Error(), wantSuffix)
		}
	}
}

func TestValidateFullAccessShellCommandAllowsHostDirectory(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	command := `cd "` + filepath.ToSlash(outside) + `" && npm run build`
	if err := ValidateFullAccessShellCommand(root, root, command); err != nil {
		t.Fatalf("full access host directory should remain available: %v", err)
	}
	if err := ValidateShellCommand(root, root, command); !errors.Is(err, ErrInvalidProjectDirectory) {
		t.Fatalf("normal shell host directory error = %v", err)
	}
}

func TestValidateShellCommandAllowsUnknownProject(t *testing.T) {
	root := t.TempDir()
	if err := ValidateShellCommand(root, root, "npm run build"); err != nil {
		t.Fatalf("unknown project should not guess package manager: %v", err)
	}
}
