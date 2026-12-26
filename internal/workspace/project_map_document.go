package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	// ProjectMapSchemaVersion 是项目地图 JSON 的当前结构版本。
	ProjectMapSchemaVersion = 1
	// ProjectMapStaleAfter 是持久化地图的最大新鲜期。
	ProjectMapStaleAfter = 5 * time.Minute
	// ProjectMapPersistToWorkspaceSetting 控制是否额外写入项目 .walle/context。
	ProjectMapPersistToWorkspaceSetting = "project.mapPersistToWorkspace"
	// ProjectMapExperimentSetting 控制 project_map 的 A/B 分流。
	ProjectMapExperimentSetting = "project.mapExperiment"

	// ProjectMapVariantDefault 表示未启用实验的本地 Run。
	ProjectMapVariantDefault = "default"
	// ProjectMapVariantTreatment 表示启用 project_map 的实验组。
	ProjectMapVariantTreatment = "treatment"
	// ProjectMapVariantControl 表示关闭 project_map 的对照组。
	ProjectMapVariantControl = "control"
)

// ProjectMapGitFact 是持久化地图使用的最小 Git 事实。
type ProjectMapGitFact struct {
	Available      bool   `json:"available"`
	Branch         string `json:"branch,omitempty"`
	Head           string `json:"head,omitempty"`
	Detached       bool   `json:"detached,omitempty"`
	DirtyCount     int    `json:"dirty_count,omitempty"`
	DirtyKnown     bool   `json:"dirty_known,omitempty"`
	DirtyTruncated bool   `json:"dirty_truncated,omitempty"`
	Submodule      bool   `json:"submodule,omitempty"`
}

// ProjectMapScanFact 描述一次有界扫描的深度、条目和降级状态。
type ProjectMapScanFact struct {
	Root       string `json:"root"`
	Depth      int    `json:"depth"`
	Entries    int    `json:"entries"`
	Truncated  bool   `json:"truncated"`
	DurationMS int64  `json:"duration_ms"`
}

// ProjectMapLinkFact 只保存链接分类，不保存链接目标路径。
type ProjectMapLinkFact struct {
	Path           string `json:"path"`
	Classification string `json:"classification"`
}

// ProjectMapDocument 是项目地图的机器可读事实来源，不包含宿主路径或文件正文。
type ProjectMapDocument struct {
	SchemaVersion       int                  `json:"schema_version"`
	GeneratedAt         time.Time            `json:"generated_at"`
	WorkspaceKey        string               `json:"workspace_key"`
	Git                 ProjectMapGitFact    `json:"git"`
	Scan                ProjectMapScanFact   `json:"scan"`
	Projects            []ProjectMapProject  `json:"projects"`
	Directories         []string             `json:"directories"`
	Links               []ProjectMapLinkFact `json:"links"`
	Entrypoints         []string             `json:"entrypoints"`
	Ignored             []string             `json:"ignored"`
	DirectorySignatures map[string]string    `json:"directory_signatures,omitempty"`
}

// ProjectMapStatus 是提示和界面使用的安全地图状态，不暴露宿主路径。
type ProjectMapStatus struct {
	Exists       bool
	GeneratedAt  time.Time
	Stale        bool
	Truncated    bool
	Location     string
	WorkspaceKey string
}

// ProjectMapWorkspaceKey 将稳定目录身份转换为不包含宿主路径的缓存键。
func ProjectMapWorkspaceKey(identity string) string {
	sum := sha256.Sum256([]byte(identity))
	return "sha256:" + hex.EncodeToString(sum[:16])
}

func projectMapDirectoryKey(key string) string {
	return strings.ReplaceAll(key, ":", "-")
}

// ProjectMapPersistEnabled 解析项目内持久化开关；缺省关闭。
func ProjectMapPersistEnabled(value string) bool {
	return strings.TrimSpace(value) == "1"
}

// ResolveProjectContextVariant 按设置和稳定工作区身份确定实验组。
func ResolveProjectContextVariant(identity, mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "treatment":
		return ProjectMapVariantTreatment
	case "control":
		return ProjectMapVariantControl
	case "auto":
		sum := sha256.Sum256([]byte(identity))
		if sum[0]%2 == 0 {
			return ProjectMapVariantTreatment
		}
		return ProjectMapVariantControl
	default:
		return ProjectMapVariantDefault
	}
}

// NewProjectMapDocument 将扫描结果转换为可持久化事实，不复制链接目标或文件正文。
func NewProjectMapDocument(identity string, options ProjectMapOptions, result ProjectMapResult) ProjectMapDocument {
	document := ProjectMapDocument{
		SchemaVersion: ProjectMapSchemaVersion,
		GeneratedAt:   result.GeneratedAt,
		WorkspaceKey:  ProjectMapWorkspaceKey(identity),
		Git: ProjectMapGitFact{
			Available:      options.GitHead != "",
			Branch:         options.GitBranch,
			Head:           shortGitHead(options.GitHead),
			Detached:       options.GitDetached,
			DirtyCount:     options.GitDirtyCount,
			DirtyKnown:     options.GitDirtyKnown,
			DirtyTruncated: options.GitDirtyTruncated,
			Submodule:      options.GitSubmodule,
		},
		Scan: ProjectMapScanFact{
			Root:       options.DisplayRoot,
			Depth:      options.Depth,
			Entries:    result.Entries,
			Truncated:  result.Truncated,
			DurationMS: result.DurationMS,
		},
		Projects:            append([]ProjectMapProject(nil), result.Projects...),
		Entrypoints:         append([]string(nil), result.Entrypoints...),
		Ignored:             []string{".git", ".walle", "dependencies", "build outputs", "secrets", "binary files"},
		DirectorySignatures: make(map[string]string, len(result.directorySignatures)),
	}
	for dir, signature := range result.directorySignatures {
		document.DirectorySignatures[dir] = signature
	}
	for _, node := range result.Nodes {
		switch node.Kind {
		case "dir":
			document.Directories = append(document.Directories, node.Path)
		case "link":
			classification := "unavailable target (not indexed)"
			if parts := strings.SplitN(node.Label, " -> ", 2); len(parts) == 2 {
				classification = parts[1]
			}
			document.Links = append(document.Links, ProjectMapLinkFact{Path: node.Path, Classification: classification})
		}
	}
	sort.Strings(document.Directories)
	sort.Slice(document.Links, func(i, j int) bool { return document.Links[i].Path < document.Links[j].Path })
	return document
}

// RenderProjectMapMarkdown 从 JSON 事实生成带新鲜度和截断标记的人类可读副本。
func RenderProjectMapMarkdown(document ProjectMapDocument) string {
	var builder strings.Builder
	builder.WriteString("# walle 项目地图\n\n")
	builder.WriteString("> 自动生成，请勿手改。生成时间：")
	builder.WriteString(document.GeneratedAt.Format("2006-01-02 15:04"))
	builder.WriteString("\n>\n")
	freshness := "fresh"
	if time.Since(document.GeneratedAt) > ProjectMapStaleAfter {
		freshness = "stale"
	}
	fmt.Fprintf(&builder, "> 新鲜度：%s\n>\n", freshness)
	if document.Git.Available {
		ref := strings.TrimSpace(document.Git.Branch)
		if document.Git.Detached || ref == "" {
			ref = "detached"
		}
		fmt.Fprintf(&builder, "> Git：%s@%s", ref, document.Git.Head)
		if document.Git.DirtyKnown {
			dirty := fmt.Sprintf("%d", document.Git.DirtyCount)
			if document.Git.DirtyTruncated {
				dirty += "+"
			}
			fmt.Fprintf(&builder, "（dirty: %s）", dirty)
		}
		builder.WriteString("\n>\n")
	}
	scanState := "未截断"
	if document.Scan.Truncated {
		scanState = "已截断"
	}
	fmt.Fprintf(&builder, "> 扫描：%s；条目：%d；深度：%d\n\n", scanState, document.Scan.Entries, document.Scan.Depth)
	if len(document.Projects) > 0 {
		builder.WriteString("## 项目\n")
		for _, project := range document.Projects {
			fmt.Fprintf(&builder, "- `%s`：%s", project.Path, project.Kind)
			if project.PackageManager != "" {
				fmt.Fprintf(&builder, " / %s", project.PackageManager)
			}
			builder.WriteByte('\n')
		}
		builder.WriteByte('\n')
	}
	if len(document.Entrypoints) > 0 {
		builder.WriteString("## 关键入口\n")
		for _, entrypoint := range document.Entrypoints {
			fmt.Fprintf(&builder, "- `%s`\n", entrypoint)
		}
		builder.WriteByte('\n')
	}
	if len(document.Links) > 0 {
		builder.WriteString("## 链接分类\n")
		for _, link := range document.Links {
			fmt.Fprintf(&builder, "- `%s`：%s\n", link.Path, link.Classification)
		}
		builder.WriteByte('\n')
	}
	builder.WriteString("## 目录地图\n\n```text\n")
	for _, directory := range document.Directories {
		builder.WriteString(directory)
		builder.WriteByte('\n')
	}
	builder.WriteString("```\n")
	return builder.String()
}
