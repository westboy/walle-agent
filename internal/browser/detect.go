package browser

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type executableCandidate struct {
	name string
	path string
}

type detectedExecutable struct {
	Name string
	Path string
}

func detectExecutable() (detectedExecutable, error) {
	for _, candidate := range executableCandidates(runtime.GOOS, os.Getenv) {
		resolved, err := filepath.EvalSymlinks(candidate.path)
		if err != nil {
			continue
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		return detectedExecutable{Name: candidate.name, Path: resolved}, nil
	}
	return detectedExecutable{}, unavailableExecutableError(nil)
}

func executableCandidates(goos string, getenv func(string) string) []executableCandidate {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	var candidates []executableCandidate
	add := func(name, path string) {
		path = strings.TrimSpace(path)
		if path == "" {
			return
		}
		for _, existing := range candidates {
			if existing.path == path {
				return
			}
		}
		candidates = append(candidates, executableCandidate{name: name, path: path})
	}

	switch goos {
	case "windows":
		programFiles := getenv("ProgramFiles")
		programFilesX86 := getenv("ProgramFiles(x86)")
		localAppData := getenv("LocalAppData")
		for _, root := range []string{programFiles, programFilesX86, localAppData} {
			if strings.TrimSpace(root) == "" {
				continue
			}
			add("Microsoft Edge", filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"))
		}
		for _, root := range []string{programFiles, programFilesX86, localAppData} {
			if strings.TrimSpace(root) == "" {
				continue
			}
			add("Google Chrome", filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"))
		}
		for _, root := range []string{programFiles, programFilesX86, localAppData} {
			if strings.TrimSpace(root) == "" {
				continue
			}
			add("Chromium", filepath.Join(root, "Chromium", "Application", "chrome.exe"))
		}
	case "darwin":
		roots := []string{"/Applications"}
		if home := strings.TrimSpace(getenv("HOME")); home != "" {
			roots = append(roots, filepath.Join(home, "Applications"))
		}
		for _, root := range roots {
			add("Microsoft Edge", filepath.Join(root, "Microsoft Edge.app", "Contents", "MacOS", "Microsoft Edge"))
			add("Google Chrome", filepath.Join(root, "Google Chrome.app", "Contents", "MacOS", "Google Chrome"))
			add("Chromium", filepath.Join(root, "Chromium.app", "Contents", "MacOS", "Chromium"))
		}
	case "linux":
		for _, path := range []string{
			"/usr/bin/microsoft-edge",
			"/usr/bin/microsoft-edge-stable",
			"/opt/microsoft/msedge/msedge",
		} {
			add("Microsoft Edge", path)
		}
		for _, path := range []string{
			"/usr/bin/google-chrome",
			"/usr/bin/google-chrome-stable",
			"/opt/google/chrome/google-chrome",
		} {
			add("Google Chrome", path)
		}
		for _, path := range []string{
			"/usr/bin/chromium",
			"/usr/bin/chromium-browser",
			"/snap/bin/chromium",
			"/var/lib/flatpak/app/org.chromium.Chromium/current/active/export/bin/org.chromium.Chromium",
		} {
			add("Chromium", path)
		}
	}
	return candidates
}

func unavailableExecutableError(cause error) error {
	if cause == nil {
		cause = fmt.Errorf("no supported browser executable found")
	}
	return newBrowserError(
		ErrUnavailable,
		"browser_unavailable",
		"未检测到 Microsoft Edge 或 Google Chrome，受管浏览器暂不可用",
		cause,
	)
}
