package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const frontendEntry = "index.html"

// LoadFrontendAssets 解析 GUI 前端资源：优先显式覆盖，其次安装资源，最后回退到仓库开发目录。
// 正式安装包只读取 resources/frontend；开发环境允许读取当前目录的 frontend/dist。
func LoadFrontendAssets() (fs.FS, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve executable: %w", err)
	}
	workingDir, err := os.Getwd()
	if err != nil {
		workingDir = ""
	}
	return resolveFrontendAssets(
		executable,
		workingDir,
		runtime.GOOS,
		strings.TrimSpace(os.Getenv("WALLE_FRONTEND_DIR")),
		strings.TrimSpace(os.Getenv("WALLE_RESOURCES_DIR")),
	)
}

func resolveFrontendAssets(executable, workingDir, goos, overrideDir, resourcesDir string) (fs.FS, error) {
	candidates := make([]string, 0, 8)
	if overrideDir != "" {
		candidates = append(candidates, overrideDir)
	}
	if resourcesDir != "" {
		candidates = append(candidates, filepath.Join(resourcesDir, "frontend"))
	}
	candidates = append(candidates, frontendAssetCandidates(executable, workingDir, goos)...)

	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		cleaned := filepath.Clean(candidate)
		if _, ok := seen[cleaned]; ok {
			continue
		}
		seen[cleaned] = struct{}{}
		if !isFrontendAssetDir(cleaned) {
			continue
		}
		return os.DirFS(cleaned), nil
	}
	return nil, errors.New("未找到前端资源：请先执行 pnpm --dir frontend build，或检查 resources/frontend 是否完整；也可用 WALLE_FRONTEND_DIR 指定资源目录")
}

func frontendAssetCandidates(executable, workingDir, goos string) []string {
	exeDir := filepath.Dir(executable)
	candidates := []string{
		filepath.Join(exeDir, "resources", "frontend"),
		filepath.Join(exeDir, "frontend", "dist"),
	}
	switch goos {
	case "darwin":
		candidates = append(candidates, filepath.Join(exeDir, "..", "Resources", "frontend"))
	case "linux":
		candidates = append(candidates,
			filepath.Join(exeDir, "..", "lib", "walle", "resources", "frontend"),
			filepath.Join(exeDir, "..", "share", "walle", "resources", "frontend"),
		)
	}
	if workingDir != "" {
		candidates = append(candidates, filepath.Join(workingDir, "frontend", "dist"))
	}
	return candidates
}

func isFrontendAssetDir(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	entry, err := os.Stat(filepath.Join(dir, frontendEntry))
	return err == nil && entry.Mode().IsRegular()
}
