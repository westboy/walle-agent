package app

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestResolveFrontendAssetsInstalledWindowsLayout(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "walle.exe")
	writeFrontendEntry(t, filepath.Join(root, "resources", "frontend"))

	assets, err := resolveFrontendAssets(executable, "", "windows", "", "")
	if err != nil {
		t.Fatal(err)
	}
	assertFrontendEntry(t, assets)
}

func TestResolveFrontendAssetsMacOSAppLayout(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "Walle.app", "Contents", "MacOS", "walle")
	writeFrontendEntry(t, filepath.Join(root, "Walle.app", "Contents", "Resources", "frontend"))

	assets, err := resolveFrontendAssets(executable, "", "darwin", "", "")
	if err != nil {
		t.Fatal(err)
	}
	assertFrontendEntry(t, assets)
}

func TestResolveFrontendAssetsLinuxInstallLayout(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "usr", "bin", "walle")
	writeFrontendEntry(t, filepath.Join(root, "usr", "lib", "walle", "resources", "frontend"))

	assets, err := resolveFrontendAssets(executable, "", "linux", "", "")
	if err != nil {
		t.Fatal(err)
	}
	assertFrontendEntry(t, assets)
}

func TestResolveFrontendAssetsPrefersInstalledResourcesOverDevFallback(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "bin", "walle")
	writeFrontendEntry(t, filepath.Join(root, "bin", "resources", "frontend"))
	writeFrontendEntry(t, filepath.Join(root, "repo", "frontend", "dist"))

	assets, err := resolveFrontendAssets(executable, filepath.Join(root, "repo"), "linux", "", "")
	if err != nil {
		t.Fatal(err)
	}
	assertFrontendEntry(t, assets)
}

func TestResolveFrontendAssetsDevFallback(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "tmp-build", "walle")
	workingDir := filepath.Join(root, "repo")
	writeFrontendEntry(t, filepath.Join(workingDir, "frontend", "dist"))

	assets, err := resolveFrontendAssets(executable, workingDir, "windows", "", "")
	if err != nil {
		t.Fatal(err)
	}
	assertFrontendEntry(t, assets)
}

func TestResolveFrontendAssetsExplicitOverride(t *testing.T) {
	root := t.TempDir()
	override := filepath.Join(root, "custom-frontend")
	writeFrontendEntry(t, override)

	assets, err := resolveFrontendAssets(filepath.Join(root, "walle.exe"), "", "windows", override, "")
	if err != nil {
		t.Fatal(err)
	}
	assertFrontendEntry(t, assets)
}

func TestResolveFrontendAssetsMissing(t *testing.T) {
	root := t.TempDir()
	if _, err := resolveFrontendAssets(filepath.Join(root, "walle.exe"), root, "windows", "", ""); err == nil {
		t.Fatal("expected missing frontend assets error")
	}
}

func writeFrontendEntry(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, frontendEntry), []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertFrontendEntry(t *testing.T, assets fs.FS) {
	t.Helper()
	data, err := fs.ReadFile(assets, frontendEntry)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "<html></html>" {
		t.Fatalf("unexpected frontend entry: %q", data)
	}
}
