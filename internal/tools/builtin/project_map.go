package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"walle-agent/internal/gitdiff"
	"walle-agent/internal/provider"
	"walle-agent/internal/tools"
	workspacepkg "walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

const projectMapDisabledNotice = "项目上下文增强已关闭，本次未执行 project_map。"

type projectMapInput struct {
	Offset       int    `json:"offset,omitempty" jsonschema_description:"节点起点（默认 0）；按 next_offset 续查，扫描范围不变，目录变化后从 0 重查"`
	Path         string `json:"path" jsonschema_description:"授权工作区相对目录；显式只读附加根可使用绝对路径，宿主外部路径不支持"`
	Depth        int    `json:"depth" jsonschema_description:"递归深度（默认 2，允许 1..4）"`
	MaxTokens    int    `json:"max_tokens" jsonschema_description:"输出 token 预算（默认 1200，允许 256..4000）"`
	IncludeFiles *bool  `json:"include_files" jsonschema_description:"是否显示文件节点（默认 true）"`
	FollowLinks  *bool  `json:"follow_links" jsonschema_description:"是否跟随同一授权根内的安全目录链接（默认 false；外部、循环和失效链接永不跟随）"`
}

// NewProjectMap 创建按需项目地图工具（低风险、无副作用）。
func NewProjectMap(workspace string) (tool.InvokableTool, error) {
	return NewProjectMapWithGate(workspace, nil)
}

// NewProjectMapWithGate 创建带项目上下文开关的项目地图工具；设置读取失败由调用方按开启降级。
func NewProjectMapWithGate(workspace string, enabled func(context.Context) bool) (tool.InvokableTool, error) {
	return NewProjectMapWithGateAndCache(workspace, enabled, workspacepkg.NewProjectMapCache())
}

// NewProjectMapWithGateAndCache 创建带项目上下文开关和共享缓存的地图工具。
func NewProjectMapWithGateAndCache(workspace string, enabled func(context.Context) bool, cache *workspacepkg.ProjectMapCache) (tool.InvokableTool, error) {
	if cache == nil {
		cache = workspacepkg.NewProjectMapCache()
	}
	invokable, err := utils.InferTool("project_map", "按需返回有预算的项目目录地图、项目标记和关键入口，只读取目录元数据，不读取文件正文。截断不代表路径不存在，按提示续查或使用 dir_list；地图仅用于定位，修改前仍须读取真实文件；不支持宿主外部路径。", func(ctx context.Context, in projectMapInput) (string, error) {
		if enabled != nil && !enabled(ctx) {
			return projectMapDisabledNotice, nil
		}
		options, err := normalizeProjectMapInput(in)
		if err != nil {
			return "", err
		}
		target, err := tools.OpenFileToolPath(ctx, "project_map", workspace, options.Path)
		if err != nil {
			return "", err
		}
		defer target.Close()
		identity, err := workspacepkg.DirectoryIdentityFromRoot(target.Root)
		if err != nil {
			return "", errors.New("项目地图暂不可用，请稍后重试或使用 dir_list")
		}
		rootPath := filepath.ToSlash(target.Relative)
		if rootPath == "" {
			rootPath = "."
		}
		displayRoot := strings.TrimSuffix(target.DisplayPath(target.Relative), "/.")
		if displayRoot == "" {
			displayRoot = "."
		}
		options.Path = rootPath
		options.DisplayRoot = displayRoot
		options.WorkspaceIdentity = identity
		options.Estimate = provider.EstimateTextTokens

		gitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		gitContext, gitErr := gitdiff.ReadContext(gitCtx, target.Root.Name())
		cancel()
		if gitErr != nil {
			options.GitDegraded = true
		} else if gitContext.Available {
			options.GitBranch = gitContext.Branch
			options.GitHead = gitContext.Head
			options.GitDetached = gitContext.Detached
		}

		source := workspacepkg.ProjectMapSource{
			Root: target.Root,
			FS:   tools.ObserveWorkspaceFS(ctx, target.Root.FS()),
		}
		var result workspacepkg.ProjectMapResult
		if tools.HasWorkspaceObserver(ctx) {
			options.CacheState = workspacepkg.ProjectMapCacheBypassed
			result, err = workspacepkg.ScanProjectMap(ctx, source, options)
		} else {
			result, err = cache.Get(ctx, source, options)
		}
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if errors.Is(err, workspacepkg.ErrProjectMapInvalid) {
				return "", err
			}
			return "", errors.New("项目地图暂不可用，请稍后重试或使用 dir_list")
		}
		return result.Text, nil
	})
	if err != nil {
		return nil, err
	}
	return invokable, nil
}

// ValidateProjectMapInput 在审批与 Hook 前纯校验 project_map 参数，不访问工作区。
func ValidateProjectMapInput(_ context.Context, raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
		return errors.New("project_map 参数必须是 JSON 对象")
	}
	var input projectMapInput
	if err := json.Unmarshal([]byte(trimmed), &input); err != nil {
		return errors.New("project_map 参数 JSON 无效")
	}
	_, err := normalizeProjectMapInput(input)
	return err
}

func normalizeProjectMapInput(input projectMapInput) (workspacepkg.ProjectMapOptions, error) {
	if input.Offset < 0 {
		return workspacepkg.ProjectMapOptions{}, errors.New("project_map 的 offset 不能为负数")
	}
	depth := input.Depth
	if depth == 0 {
		depth = workspacepkg.DefaultProjectMapDepth
	}
	if depth < 1 || depth > workspacepkg.MaxProjectMapDepth {
		return workspacepkg.ProjectMapOptions{}, errors.New("project_map 的 depth 必须为 1..4")
	}
	maxTokens := input.MaxTokens
	if maxTokens == 0 {
		maxTokens = workspacepkg.DefaultProjectMapTokens
	}
	if maxTokens < workspacepkg.MinProjectMapTokens || maxTokens > workspacepkg.MaxProjectMapTokens {
		return workspacepkg.ProjectMapOptions{}, errors.New("project_map 的 max_tokens 必须为 256..4000")
	}
	path := strings.TrimSpace(input.Path)
	if path == "" {
		path = "."
	}
	includeFiles := true
	if input.IncludeFiles != nil {
		includeFiles = *input.IncludeFiles
	}
	followLinks := false
	if input.FollowLinks != nil {
		followLinks = *input.FollowLinks
	}
	return workspacepkg.ProjectMapOptions{
		Path: path, Offset: input.Offset, Depth: depth, MaxTokens: maxTokens, IncludeFiles: includeFiles, FollowLinks: followLinks,
	}, nil
}
