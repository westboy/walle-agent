package workspace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"walle-agent/internal/gitdiff"
)

const (
	projectMapExploreDebounce = 5 * time.Second
	projectMapDataDirectory   = "project-context"
	projectMapJSONName        = "project-map.json"
	projectMapMarkdownName    = "project-map.md"
	projectMapWorkspaceDir    = ".walle/context"
)

type projectMapExploreJob struct {
	runMu     sync.Mutex
	timer     *time.Timer
	cancel    context.CancelFunc
	cancelled bool
}

// ProjectMapExplorer 以有界、串行和可取消的方式刷新持久化项目地图。
type ProjectMapExplorer struct {
	dataDir  string
	cache    *ProjectMapCache
	estimate func(string) int
	onError  func(error)

	mu      sync.Mutex
	jobs    map[string]*projectMapExploreJob
	stopped bool
	rootCtx context.Context
	cancel  context.CancelFunc
	workers sync.WaitGroup
}

// NewProjectMapExplorer 创建后台探索器；estimate 由应用层注入统一 token 估算器。
func NewProjectMapExplorer(dataDir string, cache *ProjectMapCache, estimate func(string) int) *ProjectMapExplorer {
	if cache == nil {
		cache = NewProjectMapCache()
	}
	if estimate == nil {
		estimate = func(text string) int { return len([]rune(text)) }
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &ProjectMapExplorer{
		dataDir: dataDir, cache: cache, estimate: estimate,
		jobs: make(map[string]*projectMapExploreJob), rootCtx: ctx, cancel: cancel,
	}
}

// SetErrorHandler 注册后台探索失败的安全诊断出口；不得记录原始路径、参数或内容。
func (e *ProjectMapExplorer) SetErrorHandler(handler func(error)) {
	e.onError = handler
}

// Schedule 防抖调度一次后台探索；force 仅由显式刷新入口使用。
func (e *ProjectMapExplorer) Schedule(_ context.Context, workspace string, persistToWorkspace, force bool) error {
	canonical, _, identity, err := CanonicalizeDirectoryWithIdentity(workspace)
	if err != nil {
		return err
	}
	key := ProjectMapWorkspaceKey(identity)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stopped {
		return nil
	}
	job := e.jobs[key]
	if job == nil {
		job = &projectMapExploreJob{}
		e.jobs[key] = job
	}
	job.cancelled = false
	if job.timer != nil {
		job.timer.Stop()
		job.timer = nil
	}
	if force {
		e.startLocked(key, canonical, identity, persistToWorkspace, true)
		return nil
	}
	job.timer = time.AfterFunc(projectMapExploreDebounce, func() {
		e.start(key, canonical, identity, persistToWorkspace, false)
	})
	return nil
}

// Refresh 同步刷新指定工作区，供手动操作使用。
func (e *ProjectMapExplorer) Refresh(ctx context.Context, workspace string, persistToWorkspace bool) (ProjectMapStatus, error) {
	canonical, _, identity, err := CanonicalizeDirectoryWithIdentity(workspace)
	if err != nil {
		return ProjectMapStatus{}, err
	}
	if err := ctx.Err(); err != nil {
		return ProjectMapStatus{}, err
	}
	key := ProjectMapWorkspaceKey(identity)
	e.mu.Lock()
	if e.stopped {
		e.mu.Unlock()
		return ProjectMapStatus{}, ErrProjectMapUnavailable
	}
	job := e.jobs[key]
	if job == nil {
		job = &projectMapExploreJob{}
		e.jobs[key] = job
	}
	job.cancelled = false
	if job.timer != nil {
		job.timer.Stop()
		job.timer = nil
	}
	e.mu.Unlock()
	if err := e.execute(key, canonical, identity, persistToWorkspace, true); err != nil {
		return ProjectMapStatus{}, err
	}
	return e.Status(context.Background(), canonical)
}

// Cancel 取消指定工作区的防抖和在途探索。
func (e *ProjectMapExplorer) Cancel(workspace string) {
	_, _, identity, err := CanonicalizeDirectoryWithIdentity(workspace)
	if err == nil {
		e.CancelIdentity(identity)
	}
}

// CancelIdentity 按项目已保存的稳定身份取消任务，避免目录被替换后取消到错误工作区。
func (e *ProjectMapExplorer) CancelIdentity(identity string) {
	if identity == "" {
		return
	}
	e.cancelKey(ProjectMapWorkspaceKey(identity))
}

func (e *ProjectMapExplorer) cancelKey(key string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	job := e.jobs[key]
	if job == nil {
		return
	}
	job.cancelled = true
	if job.timer != nil {
		job.timer.Stop()
		job.timer = nil
	}
	if job.cancel != nil {
		job.cancel()
	}
}

// Stop 停止接收新任务并等待所有已启动探索收尾。
func (e *ProjectMapExplorer) Stop() {
	e.mu.Lock()
	if e.stopped {
		e.mu.Unlock()
		return
	}
	e.stopped = true
	e.cancel()
	for key, job := range e.jobs {
		job.cancelled = true
		if job.timer != nil {
			job.timer.Stop()
			job.timer = nil
		}
		if job.cancel != nil {
			job.cancel()
		}
		delete(e.jobs, key)
	}
	e.mu.Unlock()
	e.workers.Wait()
}

func (e *ProjectMapExplorer) start(key, canonical, identity string, persist, force bool) {
	e.mu.Lock()
	if e.stopped {
		e.mu.Unlock()
		return
	}
	e.startLocked(key, canonical, identity, persist, force)
	e.mu.Unlock()
}

func (e *ProjectMapExplorer) startLocked(key, canonical, identity string, persist, force bool) {
	job := e.jobs[key]
	if job == nil || job.cancelled || e.stopped {
		return
	}
	e.workers.Add(1)
	go func() {
		defer e.workers.Done()
		if err := e.execute(key, canonical, identity, persist, force); err != nil && e.onError != nil {
			e.onError(err)
		}
	}()
}

func (e *ProjectMapExplorer) execute(key, canonical, identity string, persist, force bool) error {
	e.mu.Lock()
	job := e.jobs[key]
	if job == nil || job.cancelled || e.stopped {
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()
	job.runMu.Lock()
	defer job.runMu.Unlock()
	e.mu.Lock()
	if job.cancelled || e.stopped {
		e.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(e.rootCtx)
	job.cancel = cancel
	e.mu.Unlock()
	defer func() {
		cancel()
		e.mu.Lock()
		if job.cancel != nil {
			job.cancel = nil
		}
		e.mu.Unlock()
	}()
	return e.scan(ctx, canonical, identity, persist, force)
}

func (e *ProjectMapExplorer) scan(ctx context.Context, workspace, expectedIdentity string, persistToWorkspace, force bool) error {
	scanCtx, cancel := context.WithTimeout(ctx, projectMapScanTimeout)
	defer cancel()
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	identity, err := DirectoryIdentityFromRoot(root)
	if err != nil {
		return err
	}
	if expectedIdentity != "" && identity != expectedIdentity {
		return ErrWorkspaceIdentityInvalid
	}
	options := ProjectMapOptions{
		Path: ".", DisplayRoot: ".", WorkspaceIdentity: identity,
		Depth: 3, MaxTokens: MaxProjectMapTokens, IncludeFiles: true, FollowLinks: false,
		CacheState: ProjectMapCacheMiss, Estimate: e.estimate,
	}
	gitContext, gitErr := gitdiff.ReadProjectContext(scanCtx, workspace)
	if gitErr != nil {
		options.GitDegraded = true
	} else if gitContext.Available {
		options.GitBranch = gitContext.Branch
		options.GitHead = gitContext.Head
		options.GitDetached = gitContext.Detached
		options.GitDirtyCount = gitContext.DirtyCount
		options.GitDirtyKnown = gitContext.DirtyKnown
		options.GitDirtyTruncated = gitContext.DirtyTruncated
		options.GitSubmodule = gitContext.Submodule
	}
	source := ProjectMapSource{Root: root, FS: root.FS()}
	var result ProjectMapResult
	if force {
		options.CacheState = ProjectMapCacheMiss
		result, err = e.cache.Refresh(scanCtx, source, options)
	} else {
		result, err = e.cache.Get(scanCtx, source, options)
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	document := NewProjectMapDocument(identity, options, result)
	jsonData, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	markdown := []byte(RenderProjectMapMarkdown(document))
	dataRoot, err := openProjectMapDataRoot(filepath.Join(e.dataDir, projectMapDataDirectory, projectMapDirectoryKey(document.WorkspaceKey)))
	if err != nil {
		return err
	}
	err = writeProjectMapPair(dataRoot, jsonData, markdown)
	closeErr := dataRoot.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if persistToWorkspace {
		workspaceRoot, err := openProjectMapWorkspaceRoot(workspace)
		if err != nil {
			return err
		}
		err = writeProjectMapPair(workspaceRoot, jsonData, markdown)
		closeErr = workspaceRoot.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

// Status 读取持久化地图的安全元数据，不扫描目录。
func (e *ProjectMapExplorer) Status(_ context.Context, workspace string) (ProjectMapStatus, error) {
	canonical, _, identity, err := CanonicalizeDirectoryWithIdentity(workspace)
	if err != nil {
		return ProjectMapStatus{}, err
	}
	key := ProjectMapWorkspaceKey(identity)
	document, location, err := e.loadDocument(canonical, key)
	if errors.Is(err, fs.ErrNotExist) {
		return ProjectMapStatus{WorkspaceKey: key}, nil
	}
	if err != nil {
		return ProjectMapStatus{}, err
	}
	return projectMapStatusFromDocument(document, location), nil
}

// Stale 在 Status 基础上复核目录指纹和 Git HEAD，供后台巡检使用。
func (e *ProjectMapExplorer) Stale(ctx context.Context, workspace string) (bool, error) {
	status, err := e.Status(ctx, workspace)
	if err != nil || !status.Exists {
		return !status.Exists, err
	}
	if status.Stale {
		return true, nil
	}
	canonical, _, identity, err := CanonicalizeDirectoryWithIdentity(workspace)
	if err != nil {
		return true, err
	}
	document, _, err := e.loadDocument(canonical, ProjectMapWorkspaceKey(identity))
	if err != nil {
		return true, err
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return true, err
	}
	defer root.Close()
	source := ProjectMapSource{Root: root, FS: root.FS()}
	valid, err := projectMapCacheSignaturesValid(ctx, source, document.DirectorySignatures)
	if err != nil {
		return true, err
	}
	if !valid {
		return true, nil
	}
	if document.Git.Available {
		gitContext, gitErr := gitdiff.ReadContext(ctx, canonical)
		if gitErr != nil {
			return true, nil
		}
		if !gitContext.Available || shortGitHead(gitContext.Head) != document.Git.Head {
			return true, nil
		}
	}
	return false, nil
}

func (e *ProjectMapExplorer) loadDocument(workspace, key string) (ProjectMapDocument, string, error) {
	dataPath := filepath.Join(e.dataDir, projectMapDataDirectory, projectMapDirectoryKey(key), projectMapJSONName)
	document, err := readProjectMapDocument(dataPath)
	if err == nil && validProjectMapDocument(document, key) {
		return document, "app_data", nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return ProjectMapDocument{}, "", err
	}
	workspaceRoot, err := openExistingProjectMapWorkspaceRoot(workspace)
	if err != nil {
		return ProjectMapDocument{}, "", err
	}
	if workspaceRoot == nil {
		return ProjectMapDocument{}, "", fs.ErrNotExist
	}
	defer workspaceRoot.Close()
	file, err := workspaceRoot.Open(projectMapJSONName)
	if err != nil {
		return ProjectMapDocument{}, "", err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 4*1024*1024+1))
	if err != nil {
		return ProjectMapDocument{}, "", err
	}
	if len(data) > 4*1024*1024 {
		return ProjectMapDocument{}, "", fmt.Errorf("项目地图文件过大")
	}
	document = ProjectMapDocument{}
	if err := json.Unmarshal(data, &document); err != nil {
		return ProjectMapDocument{}, "", err
	}
	if !validProjectMapDocument(document, key) {
		return ProjectMapDocument{}, "", fs.ErrNotExist
	}
	return document, projectMapWorkspaceDir + "/" + projectMapMarkdownName, nil
}

func validProjectMapDocument(document ProjectMapDocument, key string) bool {
	return document.SchemaVersion == ProjectMapSchemaVersion &&
		document.WorkspaceKey == key && !document.GeneratedAt.IsZero()
}

func projectMapStatusFromDocument(document ProjectMapDocument, location string) ProjectMapStatus {
	return ProjectMapStatus{
		Exists:       true,
		GeneratedAt:  document.GeneratedAt,
		Stale:        time.Since(document.GeneratedAt) > ProjectMapStaleAfter,
		Truncated:    document.Scan.Truncated,
		Location:     location,
		WorkspaceKey: document.WorkspaceKey,
	}
}

func readProjectMapDocument(path string) (ProjectMapDocument, error) {
	file, err := os.Open(path)
	if err != nil {
		return ProjectMapDocument{}, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 4*1024*1024+1))
	if err != nil {
		return ProjectMapDocument{}, err
	}
	if len(data) > 4*1024*1024 {
		return ProjectMapDocument{}, fmt.Errorf("项目地图文件过大")
	}
	var document ProjectMapDocument
	if err := json.Unmarshal(data, &document); err != nil {
		return ProjectMapDocument{}, err
	}
	return document, nil
}

func openProjectMapDataRoot(dir string) (*os.Root, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return os.OpenRoot(dir)
}

func openProjectMapWorkspaceRoot(workspace string) (*os.Root, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	if err := ensureProjectMapDirectory(root, ".walle"); err != nil {
		root.Close()
		return nil, err
	}
	walleRoot, err := root.OpenRoot(".walle")
	if err != nil {
		root.Close()
		return nil, err
	}
	if err := ensureProjectMapDirectory(walleRoot, "context"); err != nil {
		walleRoot.Close()
		root.Close()
		return nil, err
	}
	contextRoot, err := walleRoot.OpenRoot("context")
	walleRoot.Close()
	root.Close()
	return contextRoot, err
}

func openExistingProjectMapWorkspaceRoot(workspace string) (*os.Root, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(".walle")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, nil
	}
	walleRoot, err := root.OpenRoot(".walle")
	if err != nil {
		return nil, err
	}
	defer walleRoot.Close()
	info, err = walleRoot.Lstat("context")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, nil
	}
	return walleRoot.OpenRoot("context")
}

func ensureProjectMapDirectory(root *os.Root, name string) error {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		if err := root.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		info, err = root.Lstat(name)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("项目地图目录不安全")
	}
	return nil
}

func writeProjectMapPair(root *os.Root, jsonData, markdown []byte) error {
	jsonTemp, err := createProjectMapTemp(root, projectMapJSONName, jsonData)
	if err != nil {
		return err
	}
	defer root.Remove(jsonTemp)
	markdownTemp, err := createProjectMapTemp(root, projectMapMarkdownName, markdown)
	if err != nil {
		return err
	}
	defer root.Remove(markdownTemp)

	backups := make(map[string]string, 2)
	for _, target := range []string{projectMapJSONName, projectMapMarkdownName} {
		if _, err := root.Lstat(target); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			rollbackErr := rollbackProjectMapPair(root, nil, backups)
			if rollbackErr != nil {
				return fmt.Errorf("准备项目地图备份失败: %w（回滚失败: %v）", err, rollbackErr)
			}
			return err
		}
		backup := "." + target + ".backup-" + randomProjectMapSuffix()
		if err := root.Rename(target, backup); err != nil {
			rollbackErr := rollbackProjectMapPair(root, nil, backups)
			if rollbackErr != nil {
				return fmt.Errorf("准备项目地图备份失败: %w（回滚失败: %v）", err, rollbackErr)
			}
			return err
		}
		backups[target] = backup
	}
	installed := make([]string, 0, 2)
	for _, item := range []struct{ temp, target string }{{jsonTemp, projectMapJSONName}, {markdownTemp, projectMapMarkdownName}} {
		if err := root.Rename(item.temp, item.target); err != nil {
			rollbackErr := rollbackProjectMapPair(root, installed, backups)
			if rollbackErr != nil {
				return fmt.Errorf("写入项目地图失败: %w（回滚失败: %v）", err, rollbackErr)
			}
			return err
		}
		installed = append(installed, item.target)
	}
	for _, backup := range backups {
		_ = root.Remove(backup)
	}
	return nil
}

func rollbackProjectMapPair(root *os.Root, installed []string, backups map[string]string) error {
	var firstErr error
	for _, target := range installed {
		if err := root.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) && firstErr == nil {
			firstErr = err
		}
	}
	for target, backup := range backups {
		if err := root.Rename(backup, target); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func createProjectMapTemp(root *os.Root, target string, data []byte) (string, error) {
	name := "." + target + ".tmp-" + randomProjectMapSuffix()
	file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		root.Remove(name)
		return "", err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		root.Remove(name)
		return "", err
	}
	if err := file.Close(); err != nil {
		root.Remove(name)
		return "", err
	}
	return name, nil
}

func randomProjectMapSuffix() string {
	var value [8]byte
	if _, err := rand.Read(value[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(value[:])
}
