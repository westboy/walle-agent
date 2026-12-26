package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"walle-agent/internal/gitdiff"
	"walle-agent/internal/hostprobe"
)

const (
	projectContextHeader      = "## 项目执行上下文（自动检测）"
	projectContextInstruction = "以下事实来自工作区标记文件，优先于猜测。shell_exec 的 cwd 必须是工作区相对目录；进入子项目时设置 cwd，不要依赖 cd 猜目录。包管理器命令必须使用下方检测值；验证前先读取对应目录的 AGENTS.md 或 README。"
	projectBudgetMarker       = "- 注意：项目简报已按预算裁剪；需要时用 dir_list 定向检查。"
)

// ProjectGitSummary 是项目简报使用的最小 Git 事实，不包含文件名或宿主路径。
type ProjectGitSummary struct {
	Available      bool
	Branch         string
	Head           string
	Detached       bool
	DirtyCount     int
	DirtyKnown     bool
	DirtyTruncated bool
	Submodule      bool
}

type projectBriefLine struct {
	text    string
	compact string
}

// DetectProjectBrief 在项目工具链检测结果上补充 Git、顶层目录和关键路径事实。
func DetectProjectBrief(ctx context.Context, workspace string) (ProjectDetection, error) {
	if err := ctx.Err(); err != nil {
		return ProjectDetection{}, err
	}
	detection, err := DetectProjects(workspace)
	if err != nil {
		return ProjectDetection{}, err
	}
	canonical, _, err := CanonicalizeDirectory(workspace)
	if err != nil {
		return ProjectDetection{}, err
	}
	detection.GeneratedAt = time.Now()
	detection.TopLevel, detection.KeyPaths = collectProjectBriefPaths(canonical)
	if hasProjectGitMarker(canonical) {
		gitContext, gitErr := gitdiff.ReadProjectContext(ctx, canonical)
		if gitErr != nil {
			detection.Degraded = append(detection.Degraded, "Git 信息暂不可用，已省略 Git 段")
		} else if gitContext.Available {
			detection.Git = &ProjectGitSummary{
				Available:      true,
				Branch:         gitContext.Branch,
				Head:           gitContext.Head,
				Detached:       gitContext.Detached,
				DirtyCount:     gitContext.DirtyCount,
				DirtyKnown:     gitContext.DirtyKnown,
				DirtyTruncated: gitContext.DirtyTruncated,
				Submodule:      gitContext.Submodule,
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return ProjectDetection{}, err
	}
	return detection, nil
}

// FormatProjectContextWithBudget 按优先级生成项目简报，并在超预算时保留完整行和截断标记。
func FormatProjectContextWithBudget(detection ProjectDetection, maxTokens int, estimate func(string) int) string {
	if estimate == nil {
		estimate = func(text string) int { return len([]rune(text)) }
	}
	lines := make([]projectBriefLine, 0, len(detection.Profiles)+8)
	hasFacts := detection.Git != nil && detection.Git.Available || len(detection.TopLevel) > 0 || len(detection.KeyPaths) > 0 || len(detection.Degraded) > 0 || detection.Truncated || detection.MapStatus != nil && detection.MapStatus.Exists
	if detection.Git != nil && detection.Git.Available {
		lines = append(lines, projectBriefLine{text: formatProjectGitSummary(*detection.Git)})
	}
	if !detection.GeneratedAt.IsZero() && (hasFacts || len(detection.Profiles) > 0) {
		scanState := "complete"
		if detection.Truncated {
			scanState = "truncated"
		}
		lines = append(lines, projectBriefLine{text: fmt.Sprintf("freshness: %s；scan: %s", detection.GeneratedAt.Format(time.RFC3339), scanState)})
	}
	if len(detection.Profiles) == 0 {
		lines = append(lines, projectBriefLine{text: "未识别到已知项目标记。执行构建或测试前先检查目录内容，不要默认使用 npm 或其他包管理器。"})
	}
	for _, profile := range detection.Profiles {
		full, compact := formatProjectProfileLine(profile)
		lines = append(lines, projectBriefLine{text: full, compact: compact})
		if detection.Host != nil {
			if warning := formatHostCapabilityWarning(profile, *detection.Host); warning != "" {
				lines = append(lines, projectBriefLine{text: "  - 注意：" + warning})
			}
		}
		for _, warning := range profile.Warnings {
			lines = append(lines, projectBriefLine{text: "  - 注意：" + warning})
		}
	}
	if len(detection.TopLevel) > 0 {
		lines = append(lines, projectBriefLine{text: "top-level: " + strings.Join(detection.TopLevel, ", ")})
	}
	if len(detection.KeyPaths) > 0 {
		lines = append(lines, projectBriefLine{text: "key paths: " + strings.Join(detection.KeyPaths, ", ")})
	}
	if detection.MapStatus != nil && detection.MapStatus.Exists {
		location := strings.TrimSpace(detection.MapStatus.Location)
		if location == "" || location == "app_data" {
			location = "应用数据目录"
		}
		state := "fresh"
		if detection.MapStatus.Stale {
			state = "stale"
		}
		lines = append(lines, projectBriefLine{text: fmt.Sprintf("项目地图：%s（生成于 %s，%s；按需调用 project_map）", location, detection.MapStatus.GeneratedAt.Format(time.RFC3339), state)})
	}
	for _, degraded := range detection.Degraded {
		lines = append(lines, projectBriefLine{text: "- 注意：" + degraded})
	}
	if detection.Truncated {
		lines = append(lines, projectBriefLine{text: "- 注意：项目扫描已达到上限，结果可能不完整；需要时用 dir_list 定向检查。"})
	}

	base := projectContextHeader
	if hasFacts || len(detection.Profiles) > 0 {
		base += "\n" + projectContextInstruction
	}
	full := base
	for _, line := range lines {
		full += "\n" + line.text
	}
	if maxTokens <= 0 || estimate(full) <= maxTokens {
		return strings.TrimSpace(full)
	}
	if estimate(base+"\n"+projectBudgetMarker) > maxTokens {
		if estimate(projectContextHeader+"\n"+projectBudgetMarker) <= maxTokens {
			return projectContextHeader + "\n" + projectBudgetMarker
		}
		if estimate(projectContextHeader) <= maxTokens {
			return projectContextHeader
		}
		return ""
	}
	current := base
	for _, line := range lines {
		candidate := line.text
		if estimate(current+"\n"+candidate+"\n"+projectBudgetMarker) > maxTokens && line.compact != "" {
			candidate = line.compact
		}
		if estimate(current+"\n"+candidate+"\n"+projectBudgetMarker) > maxTokens {
			break
		}
		current += "\n" + candidate
	}
	return strings.TrimSpace(current + "\n" + projectBudgetMarker)
}

func formatProjectGitSummary(git ProjectGitSummary) string {
	ref := strings.TrimSpace(git.Branch)
	if git.Detached || ref == "" {
		ref = "detached"
	}
	if head := shortGitHead(git.Head); head != "" {
		ref += "@" + head
	}
	dirty := "unknown"
	if git.DirtyKnown {
		dirty = fmt.Sprintf("%d", git.DirtyCount)
		if git.DirtyTruncated {
			dirty += "+"
		}
	}
	line := fmt.Sprintf("git: %s (dirty: %s)", ref, dirty)
	if git.Submodule {
		line += "；submodule"
	}
	return line
}

func shortGitHead(head string) string {
	head = strings.TrimSpace(head)
	if len(head) > 12 {
		head = head[:12]
	}
	return head
}

func formatProjectProfileLine(profile ProjectProfile) (full, compact string) {
	var builder strings.Builder
	fmt.Fprintf(&builder, "- 路径 %q：%s", profile.Path, profile.Kind)
	if profile.PackageManager != "" {
		fmt.Fprintf(&builder, "；包管理器 `%s`（%s）", profile.PackageManager, profile.PackageManagerEvidence)
	} else if profile.Kind == "node" {
		builder.WriteString("；包管理器未声明，需先确认锁文件或 packageManager")
	}
	compact = builder.String()
	full = compact
	if len(profile.Scripts) > 0 {
		full += "；脚本 `" + strings.Join(profile.Scripts, "`, `") + "`"
	}
	if len(profile.Commands) > 0 {
		full += "；常用命令 `" + strings.Join(profile.Commands, "`, `") + "`"
	}
	return full, compact
}

func formatHostCapabilityWarning(profile ProjectProfile, snapshot hostprobe.Snapshot) string {
	names := projectHostRequirement(profile)
	if len(names) == 0 {
		return ""
	}
	missing := make([]string, 0)
	degraded := make([]string, 0)
	for _, name := range names {
		switch hostprobe.Availability(snapshot, name) {
		case hostprobe.StatusUnavailable:
			missing = append(missing, name)
		case hostprobe.StatusDegraded:
			degraded = append(degraded, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Sprintf("未找到 %s 可执行文件；不要声称可以运行相关命令。", strings.Join(missing, "/"))
	}
	if len(degraded) > 0 {
		return fmt.Sprintf("%s 已定位但版本探测失败；执行前需复核可用性。", strings.Join(degraded, "/"))
	}
	return ""
}

func projectHostRequirement(profile ProjectProfile) []string {
	switch profile.Kind {
	case "node":
		names := []string{"node"}
		if profile.PackageManager != "" {
			names = append(names, profile.PackageManager)
		}
		return names
	case "go":
		return []string{"go"}
	case "rust":
		return []string{"cargo"}
	case "python":
		return []string{"python"}
	case "maven":
		return []string{"java", "mvn"}
	case "gradle":
		for _, command := range profile.Commands {
			if strings.HasPrefix(command, "./gradlew") || strings.HasPrefix(command, "gradlew") {
				return nil
			}
		}
		return []string{"java", "gradle"}
	case "make":
		return []string{"make"}
	case "task":
		return []string{"task"}
	case "docker", "docker-compose":
		return []string{"docker"}
	case "ruby":
		return []string{"ruby", "bundle"}
	case "php":
		return []string{"php", "composer"}
	default:
		return nil
	}
}

func collectProjectBriefPaths(root string) (topLevel, keyPaths []string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, nil
	}
	for _, entry := range entries {
		if !entry.IsDir() || skipProjectBriefDir(entry.Name()) {
			continue
		}
		topLevel = append(topLevel, entry.Name()+"/")
		if len(topLevel) >= 12 {
			break
		}
	}
	sort.Strings(topLevel)
	for _, candidate := range projectBriefKeyPaths {
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(candidate)))
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		keyPath := candidate
		if info.IsDir() {
			keyPath += "/"
		}
		keyPaths = append(keyPaths, keyPath)
		if len(keyPaths) >= 20 {
			break
		}
	}
	return topLevel, keyPaths
}

var projectBriefKeyPaths = []string{
	"AGENTS.md", "CLAUDE.md", ".rule", "CONTRIBUTING.md", "README.md", "README.rst", "README.txt",
	"docs", "go.mod", "go.work", "package.json", "pnpm-lock.yaml", "Cargo.toml", "pyproject.toml",
	"requirements.txt", "pom.xml", "build.gradle", "build.gradle.kts", "Makefile", "Taskfile.yml",
	"frontend", "src", "app", "pages", "internal", "server", "api", "tests", "test", "scripts", "assets", "cmd",
}

func skipProjectBriefDir(name string) bool {
	if name == ".rule" {
		return false
	}
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case "node_modules", "vendor", "dist", "build", "bin", "target", "coverage", "venv", ".venv", "Pods", "DerivedData", ".walle":
		return true
	default:
		return false
	}
}

func hasProjectGitMarker(workspace string) bool {
	current := workspace
	for {
		if _, err := os.Stat(filepath.Join(current, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(current)
		if parent == current {
			return false
		}
		current = parent
	}
}
