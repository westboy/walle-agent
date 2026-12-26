package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"walle-agent/internal/hostprobe"
)

const (
	maxProjectScanDepth   = 4
	maxProjectScanEntries = 12000
	maxProjectProfiles    = 40
	maxProjectScripts     = 16
)

var (
	// ErrInvalidProjectDirectory 表示命令执行目录不在已授权工作区内。
	ErrInvalidProjectDirectory = errors.New("命令执行目录不在已授权工作区内")
	// ErrPackageManagerMismatch 表示命令使用的包管理器与项目声明冲突。
	ErrPackageManagerMismatch = errors.New("命令使用的包管理器与项目声明冲突")
)

// ProjectProfile 描述一个已识别项目的执行事实，用于提示注入与 Shell 前置校验。
type ProjectProfile struct {
	Path                   string
	Kind                   string
	PackageManager         string
	PackageManagerEvidence string
	Scripts                []string
	Commands               []string
	Markers                []string
	Warnings               []string
}

// ProjectDetection 是有边界的工作区项目扫描结果。
type ProjectDetection struct {
	Profiles    []ProjectProfile
	Truncated   bool
	GeneratedAt time.Time
	Git         *ProjectGitSummary
	TopLevel    []string
	KeyPaths    []string
	Degraded    []string
	MapStatus   *ProjectMapStatus
	Host        *hostprobe.Snapshot
}

// RequiredHostTools 返回项目标记对应的宿主机 CLI 白名单工具，用于绑定项目后补探。
func RequiredHostTools(detection ProjectDetection) []string {
	names := make([]string, 0)
	seen := make(map[string]bool)
	add := func(values ...string) {
		for _, value := range values {
			if value == "" || seen[value] {
				continue
			}
			seen[value] = true
			names = append(names, value)
		}
	}
	for _, profile := range detection.Profiles {
		switch profile.Kind {
		case "node":
			add("node")
			add(profile.PackageManager)
		case "go":
			add("go")
		case "rust":
			add("cargo")
		case "python":
			add("python")
		case "maven":
			add("java", "mvn")
		case "gradle":
			add("java", "gradle")
		case "make":
			add("make")
		case "task":
			add("task")
		case "docker", "docker-compose":
			add("docker")
		case "ruby":
			add("ruby", "bundle")
		case "php":
			add("php", "composer")
		}
	}
	return names
}

type projectRootFS struct {
	root *os.Root
}

func (f projectRootFS) Open(name string) (fs.File, error) {
	return f.root.Open(name)
}

type packageManifest struct {
	Name           string            `json:"name"`
	PackageManager string            `json:"packageManager"`
	Scripts        map[string]string `json:"scripts"`
}

type projectMarker struct {
	Name     string
	Kind     string
	Commands []string
}

var genericProjectMarkers = []projectMarker{
	{Name: "go.mod", Kind: "go", Commands: []string{"go build ./...", "go vet ./...", "go test ./..."}},
	{Name: "go.work", Kind: "go", Commands: []string{"go build ./...", "go vet ./...", "go test ./..."}},
	{Name: "Cargo.toml", Kind: "rust", Commands: []string{"cargo build", "cargo test", "cargo clippy"}},
	{Name: "pyproject.toml", Kind: "python"},
	{Name: "requirements.txt", Kind: "python"},
	{Name: "Pipfile", Kind: "python"},
	{Name: "pom.xml", Kind: "maven", Commands: []string{"mvn test"}},
	{Name: "build.gradle", Kind: "gradle", Commands: []string{"./gradlew test"}},
	{Name: "build.gradle.kts", Kind: "gradle", Commands: []string{"./gradlew test"}},
	{Name: "Makefile", Kind: "make", Commands: []string{"make"}},
	{Name: "Taskfile.yml", Kind: "task", Commands: []string{"task --list"}},
	{Name: "Dockerfile", Kind: "docker", Commands: []string{"docker build ."}},
	{Name: "compose.yaml", Kind: "docker-compose", Commands: []string{"docker compose config"}},
	{Name: "docker-compose.yml", Kind: "docker-compose", Commands: []string{"docker compose config"}},
	{Name: "Gemfile", Kind: "ruby", Commands: []string{"bundle install", "bundle exec rake"}},
	{Name: "composer.json", Kind: "php", Commands: []string{"composer install"}},
}

// DetectProjects 在受限深度和条目数内发现工作区中的常见项目标记。
func DetectProjects(workspace string) (ProjectDetection, error) {
	canonical, _, err := CanonicalizeDirectory(workspace)
	if err != nil {
		return ProjectDetection{}, err
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return ProjectDetection{}, fmt.Errorf("open project scan root: %w", err)
	}
	defer root.Close()

	result := ProjectDetection{}
	scanned := 0
	err = fs.WalkDir(projectRootFS{root: root}, ".", func(rel string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			result.Truncated = true
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		scanned++
		if scanned > maxProjectScanEntries {
			result.Truncated = true
			return fs.SkipAll
		}
		if rel != "." && entry.IsDir() {
			if skipProjectScanDir(entry.Name()) || projectScanDepth(rel) > maxProjectScanDepth {
				return fs.SkipDir
			}
		}
		if !entry.IsDir() {
			return nil
		}
		profiles, detectErr := detectProjectProfiles(root, rel)
		if detectErr != nil {
			return detectErr
		}
		for _, profile := range profiles {
			result.Profiles = append(result.Profiles, profile)
			if len(result.Profiles) >= maxProjectProfiles {
				result.Truncated = true
				return fs.SkipAll
			}
		}
		return nil
	})
	sort.Slice(result.Profiles, func(i, j int) bool {
		if result.Profiles[i].Path == result.Profiles[j].Path {
			return result.Profiles[i].Kind < result.Profiles[j].Kind
		}
		return result.Profiles[i].Path < result.Profiles[j].Path
	})
	return result, err
}

// DetectProjectAt 返回目录自身或最近父目录中的项目画像，供单次命令校验使用。
func DetectProjectAt(workspace, dir string) ([]ProjectProfile, error) {
	canonicalWorkspace, _, err := CanonicalizeDirectory(workspace)
	if err != nil {
		return nil, err
	}
	canonicalInput, _, err := CanonicalizeDirectory(dir)
	if err != nil {
		return nil, err
	}
	relativeInput, err := filepath.Rel(canonicalWorkspace, canonicalInput)
	if err != nil || !filepath.IsLocal(relativeInput) {
		return nil, fmt.Errorf("%w: 目录不在工作区内", ErrInvalidProjectDirectory)
	}
	canonicalDir, err := ResolveProjectDirectory(canonicalWorkspace, relativeInput)
	if err != nil {
		return nil, err
	}
	for current := canonicalDir; ; current = filepath.Dir(current) {
		root, openErr := os.OpenRoot(current)
		if openErr != nil {
			return nil, fmt.Errorf("open project directory: %w", openErr)
		}
		profiles, detectErr := detectProjectProfiles(root, ".")
		closeErr := root.Close()
		if detectErr != nil {
			return nil, detectErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if len(profiles) > 0 {
			relative, relErr := RelativeProjectPath(canonicalWorkspace, current)
			if relErr != nil {
				return nil, relErr
			}
			for i := range profiles {
				profiles[i].Path = relative
			}
			return profiles, nil
		}
		if current == canonicalWorkspace {
			break
		}
	}
	return nil, nil
}

// ResolveProjectDirectory 将工作区相对目录解析为规范路径，并拒绝越界和符号链接逃逸。
func ResolveProjectDirectory(workspace, cwd string) (string, error) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		cwd = "."
	}
	if filepath.IsAbs(cwd) {
		return "", fmt.Errorf("%w: cwd 必须是相对路径", ErrInvalidProjectDirectory)
	}
	cwd = filepath.FromSlash(cwd)
	if !filepath.IsLocal(cwd) {
		return "", fmt.Errorf("%w: cwd 不能超出工作区", ErrInvalidProjectDirectory)
	}
	canonicalWorkspace, _, err := CanonicalizeDirectory(workspace)
	if err != nil {
		return "", err
	}
	canonicalDir, _, err := CanonicalizeDirectory(filepath.Join(canonicalWorkspace, cwd))
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidProjectDirectory, err)
	}
	relative, err := filepath.Rel(canonicalWorkspace, canonicalDir)
	if err != nil || !filepath.IsLocal(relative) {
		return "", fmt.Errorf("%w: 目录链接或路径超出工作区", ErrInvalidProjectDirectory)
	}
	return canonicalDir, nil
}

// RelativeProjectPath 返回可用于提示与命令上下文的工作区相对路径。
func RelativeProjectPath(workspace, dir string) (string, error) {
	canonicalWorkspace, _, err := CanonicalizeDirectory(workspace)
	if err != nil {
		return "", err
	}
	canonicalDir, _, err := CanonicalizeDirectory(dir)
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(canonicalWorkspace, canonicalDir)
	if err != nil || !filepath.IsLocal(relative) {
		return "", fmt.Errorf("%w: 目录不在工作区内", ErrInvalidProjectDirectory)
	}
	if relative == "." {
		return ".", nil
	}
	return filepath.ToSlash(relative), nil
}

// FormatProjectContext 将检测结果压缩为稳定的系统提示片段。
func FormatProjectContext(detection ProjectDetection) string {
	return FormatProjectContextWithBudget(detection, 0, nil)
}

func detectProjectProfiles(root *os.Root, relativeDir string) ([]ProjectProfile, error) {
	profiles := make([]ProjectProfile, 0)
	kindIndex := make(map[string]int)
	addProfile := func(profile ProjectProfile) {
		if index, exists := kindIndex[profile.Kind]; exists {
			profiles[index].Markers = appendUniqueStrings(profiles[index].Markers, profile.Markers...)
			profiles[index].Commands = appendUniqueStrings(profiles[index].Commands, profile.Commands...)
			profiles[index].Warnings = appendUniqueStrings(profiles[index].Warnings, profile.Warnings...)
			return
		}
		kindIndex[profile.Kind] = len(profiles)
		profiles = append(profiles, profile)
	}

	manifestPath := path.Join(relativeDir, "package.json")
	if _, err := root.Stat(manifestPath); err == nil {
		profile := ProjectProfile{
			Path:     filepath.ToSlash(relativeDir),
			Kind:     "node",
			Markers:  []string{"package.json"},
			Warnings: []string{},
		}
		data, readErr := root.ReadFile(manifestPath)
		if readErr != nil {
			profile.Warnings = append(profile.Warnings, "package.json 无法读取，包管理器未确认")
		} else {
			var manifest packageManifest
			if err := json.Unmarshal(data, &manifest); err != nil {
				profile.Warnings = append(profile.Warnings, "package.json 无法解析，包管理器未确认")
			} else {
				profile.Scripts = orderedScriptNames(manifest.Scripts)
				if declared := normalizePackageManager(manifest.PackageManager); declared != "" {
					profile.PackageManager = declared
					profile.PackageManagerEvidence = "package.json.packageManager"
				} else if strings.TrimSpace(manifest.PackageManager) != "" {
					profile.Warnings = append(profile.Warnings, "packageManager 声明不受支持，已忽略")
				}
			}
		}

		lockfiles := []struct {
			Name string
			PM   string
		}{
			{Name: "pnpm-lock.yaml", PM: "pnpm"},
			{Name: "yarn.lock", PM: "yarn"},
			{Name: "bun.lock", PM: "bun"},
			{Name: "bun.lockb", PM: "bun"},
			{Name: "package-lock.json", PM: "npm"},
			{Name: "npm-shrinkwrap.json", PM: "npm"},
		}
		foundPMs := make([]string, 0)
		for _, lockfile := range lockfiles {
			if _, err := root.Stat(path.Join(relativeDir, lockfile.Name)); err != nil {
				continue
			}
			profile.Markers = append(profile.Markers, lockfile.Name)
			foundPMs = appendUniqueStrings(foundPMs, lockfile.PM)
		}
		if profile.PackageManager == "" {
			switch {
			case len(foundPMs) == 1:
				profile.PackageManager = foundPMs[0]
				profile.PackageManagerEvidence = profile.Markers[len(profile.Markers)-1]
				for _, marker := range profile.Markers {
					if packageManagerForLockfile(marker) == profile.PackageManager {
						profile.PackageManagerEvidence = marker
						break
					}
				}
			case len(foundPMs) > 1:
				profile.Warnings = append(profile.Warnings, "发现多个包管理器锁文件，需先确认应保留哪一个")
			}
		} else if len(foundPMs) == 1 && foundPMs[0] != profile.PackageManager {
			profile.Warnings = append(profile.Warnings, "packageManager 与锁文件不一致，以 packageManager 为准并建议清理旧锁文件")
		}
		addProfile(profile)
	}

	for _, marker := range genericProjectMarkers {
		if _, err := root.Stat(path.Join(relativeDir, marker.Name)); err != nil {
			continue
		}
		addProfile(ProjectProfile{
			Path:     filepath.ToSlash(relativeDir),
			Kind:     marker.Kind,
			Markers:  []string{marker.Name},
			Commands: marker.Commands,
		})
	}
	return profiles, nil
}

func normalizePackageManager(value string) string {
	name, _, _ := strings.Cut(strings.TrimSpace(value), "@")
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "pnpm", "npm", "yarn", "bun":
		return strings.ToLower(strings.TrimSpace(name))
	default:
		return ""
	}
}

func packageManagerForLockfile(name string) string {
	switch name {
	case "pnpm-lock.yaml":
		return "pnpm"
	case "yarn.lock":
		return "yarn"
	case "bun.lock", "bun.lockb":
		return "bun"
	case "package-lock.json", "npm-shrinkwrap.json":
		return "npm"
	default:
		return ""
	}
}

func orderedScriptNames(scripts map[string]string) []string {
	if len(scripts) == 0 {
		return nil
	}
	preferred := []string{"build", "test", "lint", "typecheck", "check", "dev"}
	names := make([]string, 0, len(scripts))
	seen := make(map[string]bool)
	for _, name := range preferred {
		if _, exists := scripts[name]; exists && !seen[name] {
			names = append(names, name)
			seen[name] = true
		}
	}
	var rest []string
	for name := range scripts {
		if !seen[name] {
			rest = append(rest, name)
		}
	}
	sort.Strings(rest)
	names = append(names, rest...)
	if len(names) > maxProjectScripts {
		names = names[:maxProjectScripts]
	}
	return names
}

func skipProjectScanDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case "node_modules", "vendor", "dist", "build", "target", "coverage", "venv", ".venv", "Pods", "DerivedData":
		return true
	default:
		return false
	}
}

func projectScanDepth(relativeDir string) int {
	return strings.Count(relativeDir, "/") + 1
}

func appendUniqueStrings(values []string, additions ...string) []string {
	seen := make(map[string]bool, len(values)+len(additions))
	for _, value := range values {
		seen[value] = true
	}
	for _, value := range additions {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		values = append(values, value)
	}
	return values
}
