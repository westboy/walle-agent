package skills

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// MaxImportBytes 是单个技能导入文件（.zip 或 SKILL.md）允许的最大字节数。
const MaxImportBytes = 8 << 20

const (
	maxSkillMarkdownBytes = 256 << 10 // SKILL.md 正文与 frontmatter 上限，避免异常文件撑爆系统提示。
	maxSkillFiles         = 200       // 技能包条目数上限。
	maxSkillFileBytes     = 4 << 20   // 技能包单文件解压后上限。
	maxSkillTotalBytes    = 16 << 20  // 技能包累计解压后上限。
	maxSkillNameLength    = 64        // Claude 标准要求 name 最长 64 个字符。
)

// 导入与删除的哨兵错误。
var (
	ErrSkillExists          = errors.New("已存在同名技能")
	ErrSkillNotFound        = errors.New("技能不存在")
	ErrBuiltinSkillReadOnly = errors.New("内置技能不可删除")
	ErrInvalidSkillPackage  = errors.New("技能包无效")
	ErrSkillStorage         = errors.New("保存技能失败")
)

func importError(detail string) error {
	return fmt.Errorf("%w：%s", ErrInvalidSkillPackage, detail)
}

// isWindowsReservedName 判断路径组件或技能名是否为 Windows 保留设备名（CON/PRN/AUX/NUL/COM1-9/LPT1-9）。
func isWindowsReservedName(name string) bool {
	stem := name
	if i := strings.IndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	upper := strings.ToUpper(stem)
	switch upper {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(upper) == 4 && (strings.HasPrefix(upper, "COM") || strings.HasPrefix(upper, "LPT")) {
		return upper[3] >= '1' && upper[3] <= '9'
	}
	return false
}

// validZipRelPath 校验已 path.Clean 的 ZIP 相对路径：拒绝 Windows 尾随点/空格别名、保留设备名、非法字符与控制字符。
func validZipRelPath(clean string) bool {
	if !isLocalCleanPath(clean) {
		return false
	}
	for _, seg := range strings.Split(clean, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		if strings.ContainsAny(seg, "<>:\"|?*") || strings.HasPrefix(seg, " ") || strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
			return false
		}
		for _, r := range seg {
			if r < 0x20 || r == 0x7f {
				return false
			}
		}
		if isWindowsReservedName(seg) {
			return false
		}
	}
	return true
}

// validImportName 按 Claude skill 命名规则校验导入技能 name：小写字母/数字/连字符，以字母或数字开头，最长 64。
func validImportName(name string) bool {
	if len(name) == 0 || len(name) > maxSkillNameLength || isWindowsReservedName(name) {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLower && !isDigit {
			return false
		}
		if !isLower && !isDigit && c != '-' {
			return false
		}
	}
	return true
}

// cleanupStaleImports 在启动加载前清理崩溃或断电遗留的 .import-* 暂存目录。
func cleanupStaleImports(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), ".import-") {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

// Import 导入标准 Claude skill 目录包（.zip）或单个 SKILL.md，写入用户级技能目录并重载注册表。
// 同名技能（任意作用域）已存在时拒绝覆盖，需先删除。
func (r *Registry) Import(filename string, data []byte) (*Skill, error) {
	r.opMu.Lock()
	defer r.opMu.Unlock()
	userDir, projectDir := r.dirs()
	if len(data) == 0 {
		return nil, importError("技能包为空")
	}
	if len(data) > MaxImportBytes {
		return nil, importError("技能包不能超过 8 MiB")
	}
	if userDir == "" {
		return nil, &skillError{msg: "未配置用户技能目录", causes: []error{ErrSkillStorage}}
	}
	var (
		files map[string][]byte
		err   error
	)
	switch ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename))); ext {
	case ".zip":
		files, err = readSkillZip(data)
	case ".md", ".markdown":
		files = map[string][]byte{"SKILL.md": data}
	default:
		return nil, importError("仅支持导入 .zip 技能包或 SKILL.md 文件")
	}
	if err != nil {
		return nil, err
	}
	raw, ok := files["SKILL.md"]
	if !ok {
		return nil, importError("压缩包内未找到 SKILL.md")
	}
	if len(raw) > maxSkillMarkdownBytes {
		return nil, importError("SKILL.md 不能超过 256 KiB")
	}
	skill, err := parseSkill(string(raw), ScopeUser, "")
	if err != nil {
		return nil, importError("SKILL.md 解析失败：" + err.Error())
	}
	if !validImportName(skill.Name) {
		return nil, importError("技能名称只能包含小写字母、数字和连字符，且以字母或数字开头，最长 64 个字符")
	}
	if strings.TrimSpace(skill.Content) == "" {
		return nil, importError("SKILL.md 缺少正文内容")
	}

	r.mu.RLock()
	_, exists := r.byName[skill.Name]
	r.mu.RUnlock()
	if exists {
		return nil, fmt.Errorf("%w：%s", ErrSkillExists, skill.Name)
	}

	if err := os.MkdirAll(userDir, 0o755); err != nil {
		return nil, &skillError{msg: "无法创建用户技能目录，请检查数据目录权限", causes: []error{ErrSkillStorage, err}}
	}
	target := filepath.Join(userDir, skill.Name)
	if _, err := os.Lstat(target); err == nil {
		return nil, fmt.Errorf("%w：%s", ErrSkillExists, skill.Name)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, &skillError{msg: "无法检查用户技能目录，请检查数据目录权限", causes: []error{ErrSkillStorage, err}}
	}

	tmpDir, err := os.MkdirTemp(userDir, ".import-*")
	if err != nil {
		return nil, &skillError{msg: "无法创建技能临时目录，请检查数据目录权限", causes: []error{ErrSkillStorage, err}}
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	if err := writeSkillFiles(tmpDir, files); err != nil {
		return nil, err
	}
	if err := os.Rename(tmpDir, target); err != nil {
		return nil, &skillError{msg: "无法保存技能目录，请检查数据目录权限或是否存在同名目录", causes: []error{ErrSkillStorage, err}}
	}
	cleanup = false

	r.mu.Lock()
	delete(r.disabled, skill.Name)
	r.mu.Unlock()
	if err := r.reload(userDir, projectDir); err != nil {
		_ = os.RemoveAll(target)
		_ = r.reload(userDir, projectDir)
		return nil, &skillError{msg: "重新加载技能失败，已回滚本次导入", causes: []error{ErrSkillStorage, err}}
	}
	imported, err := r.get(skill.Name)
	if err != nil || imported.Scope != ScopeUser || imported.Path != filepath.Join(target, "SKILL.md") {
		_ = os.RemoveAll(target)
		_ = r.reload(userDir, projectDir)
		return nil, &skillError{msg: "技能导入校验失败，已回滚本次导入", causes: []error{ErrInvalidSkillPackage}}
	}
	return imported, nil
}

func writeSkillFiles(dir string, files map[string][]byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return &skillError{msg: "无法写入技能目录，请检查数据目录权限", causes: []error{ErrSkillStorage, err}}
	}
	defer root.Close()
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if parent := path.Dir(name); parent != "." {
			if err := root.MkdirAll(parent, 0o755); err != nil {
				return &skillError{msg: "无法写入技能目录，请检查数据目录权限", causes: []error{ErrSkillStorage, err}}
			}
		}
		f, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return &skillError{msg: "无法写入技能目录，请检查数据目录权限", causes: []error{ErrSkillStorage, err}}
		}
		_, writeErr := f.Write(files[name])
		closeErr := f.Close()
		if writeErr != nil || closeErr != nil {
			cause := writeErr
			if cause == nil {
				cause = closeErr
			}
			return &skillError{msg: "无法写入技能目录，请检查数据目录权限", causes: []error{ErrSkillStorage, cause}}
		}
	}
	return nil
}

// readSkillZip 在内存中读取技能 ZIP，返回以技能根目录为基准的相对路径文件集合（含 SKILL.md）。
// 不落盘解压临时文件、拒绝符号链接/特殊文件/路径穿越，并对条目数、单文件与总解压字节设限。
func readSkillZip(data []byte) (map[string][]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, importError("不是有效的 ZIP 文件")
	}
	type zipEntry struct {
		rel string
		f   *zip.File
	}
	var entries []zipEntry
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		if name == "" || !utf8.ValidString(name) || strings.ContainsRune(name, 0) || strings.HasPrefix(name, "/") || strings.Contains(name, ":") {
			return nil, importError("压缩包包含非法路径")
		}
		for _, seg := range strings.Split(name, "/") {
			if seg == ".." {
				return nil, importError("压缩包包含非法路径")
			}
		}
		clean := path.Clean(name)
		if clean == "." {
			continue
		}
		if strings.HasSuffix(name, "/") || f.FileInfo().IsDir() {
			continue
		}
		if strings.HasPrefix(clean, "__MACOSX/") || path.Base(clean) == ".DS_Store" {
			continue
		}
		mode := f.Mode()
		if mode&(os.ModeSymlink|os.ModeNamedPipe|os.ModeSocket|os.ModeDevice|os.ModeCharDevice|os.ModeIrregular) != 0 {
			return nil, importError("技能包不能包含符号链接或特殊文件")
		}
		if !validZipRelPath(clean) {
			return nil, importError("压缩包包含非法路径")
		}
		entries = append(entries, zipEntry{rel: clean, f: f})
		if len(entries) > maxSkillFiles {
			return nil, importError("技能包文件数量超过上限 200 个")
		}
	}
	if len(entries) == 0 {
		return nil, importError("压缩包内未找到 SKILL.md")
	}
	var skillPaths []string
	for _, e := range entries {
		base := path.Base(e.rel)
		if base != "SKILL.md" {
			if strings.EqualFold(base, "SKILL.md") {
				return nil, importError("技能文件必须命名为 SKILL.md")
			}
			continue
		}
		skillPaths = append(skillPaths, e.rel)
	}
	if len(skillPaths) == 0 {
		return nil, importError("压缩包内未找到 SKILL.md")
	}
	if len(skillPaths) > 1 {
		return nil, importError("压缩包内只能包含一个 SKILL.md")
	}
	// 标准 Claude skill 目录包：SKILL.md 直接位于压缩包根目录，或位于唯一的顶层文件夹内。
	prefix := ""
	if skillPaths[0] != "SKILL.md" {
		dir := path.Dir(skillPaths[0])
		if strings.Contains(dir, "/") {
			return nil, importError("SKILL.md 必须位于压缩包根目录或单个顶层技能文件夹内")
		}
		prefix = dir + "/"
	}
	files := make(map[string][]byte, len(entries))
	seenLower := make(map[string]struct{}, len(entries))
	total := int64(0)
	for _, e := range entries {
		if prefix != "" {
			if !strings.HasPrefix(e.rel, prefix) {
				return nil, importError("压缩包包含技能文件夹之外的文件")
			}
		}
		rel := strings.TrimPrefix(e.rel, prefix)
		if !validZipRelPath(rel) || strings.Contains(rel, ":") {
			return nil, importError("压缩包包含非法路径")
		}
		// Windows 文件系统大小写不敏感：仅大小写不同的路径会互相覆盖，必须按折叠后键判重。
		lowerRel := strings.ToLower(rel)
		if _, dup := seenLower[lowerRel]; dup {
			return nil, importError("压缩包包含重复文件路径")
		}
		seenLower[lowerRel] = struct{}{}
		if _, dup := files[rel]; dup {
			return nil, importError("压缩包包含重复文件路径")
		}
		if e.f.UncompressedSize64 > maxSkillFileBytes {
			return nil, importError("技能包内单个文件解压后不能超过 4 MiB")
		}
		rc, err := e.f.Open()
		if err != nil {
			return nil, importError("技能包文件无法读取")
		}
		content, readErr := io.ReadAll(io.LimitReader(rc, maxSkillFileBytes+1))
		_ = rc.Close()
		if readErr != nil {
			return nil, importError("技能包文件无法读取")
		}
		if len(content) > maxSkillFileBytes {
			return nil, importError("技能包内单个文件解压后不能超过 4 MiB")
		}
		total += int64(len(content))
		if total > maxSkillTotalBytes {
			return nil, importError("技能包解压后总大小不能超过 16 MiB")
		}
		files[rel] = content
	}
	return files, nil
}

func (r *Registry) get(name string) (*Skill, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.byName[name]
	if !ok {
		return nil, fmt.Errorf("%w：%s", ErrSkillNotFound, name)
	}
	cp := *s
	cp.Resources = resourceListCopy(s.Resources)
	cp.Enabled = !r.disabled[name]
	return &cp, nil
}

// Delete 删除用户级或项目级技能目录（含资源文件）；内置技能拒绝删除。删除后重载以恢复下层同名技能。
func (r *Registry) Delete(name string) error {
	r.opMu.Lock()
	defer r.opMu.Unlock()
	userDir, projectDir := r.dirs()
	r.mu.RLock()
	s, ok := r.byName[name]
	r.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w：%s", ErrSkillNotFound, name)
	}
	if s.Scope == ScopeBuiltin {
		return fmt.Errorf("%w：%s", ErrBuiltinSkillReadOnly, name)
	}
	rootDir := userDir
	if s.Scope == ScopeProject {
		rootDir = projectDir
	}
	if rootDir == "" {
		return &skillError{msg: "技能目录未配置，无法删除", causes: []error{ErrSkillStorage}}
	}
	rel, err := filepath.Rel(rootDir, filepath.Dir(s.Path))
	// loadDir 只扫描一级子目录，因此相对路径必须是单一安全目录名。
	if err != nil || rel == "." || rel == ".." || !filepath.IsLocal(rel) || strings.ContainsAny(rel, `/\`) {
		return &skillError{msg: "技能目录无效，无法删除", causes: []error{ErrSkillStorage}}
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return &skillError{msg: "无法打开技能目录，请检查目录权限", causes: []error{ErrSkillStorage, err}}
	}
	removeErr := root.RemoveAll(rel)
	_ = root.Close()
	if removeErr != nil {
		return &skillError{msg: "无法删除技能目录，请检查目录权限", causes: []error{ErrSkillStorage, removeErr}}
	}
	r.mu.Lock()
	delete(r.disabled, name)
	r.mu.Unlock()
	if err := r.reload(userDir, projectDir); err != nil {
		return &skillError{msg: "重新加载技能失败", causes: []error{ErrSkillStorage, err}}
	}
	return nil
}
