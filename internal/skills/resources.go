package skills

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	maxSkillResourceReadBytes = 1 << 20 // 单次 load_skill(file=...) 读取上限，避免资源文件撑爆上下文。
	maxListedResources        = 200     // 资源清单条目上限，避免异常技能目录产生过长提示。
	maxResourceDepth          = 8       // 资源目录递归深度上限。
)

// cleanResourcePath 规范化技能内资源相对路径；拒绝绝对路径、盘符、盘符流、NUL 与任何 `..` 段。
func cleanResourcePath(rel string) (string, error) {
	raw := strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	if raw == "" {
		return "", errors.New("请提供技能资源相对路径")
	}
	if strings.ContainsRune(raw, 0) || strings.HasPrefix(raw, "/") || strings.Contains(raw, ":") {
		return "", errors.New("技能资源路径无效")
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return "", errors.New("技能资源路径无效")
		}
	}
	clean := path.Clean(raw)
	if !isLocalCleanPath(clean) {
		return "", errors.New("技能资源路径无效")
	}
	return clean, nil
}

// isLocalCleanPath 判断已 path.Clean 的正斜杠相对路径是否停留在当前目录树内。
func isLocalCleanPath(clean string) bool {
	if clean == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "/") ||
		strings.HasPrefix(clean, "../") || strings.Contains(clean, ":") || strings.ContainsRune(clean, 0) {
		return false
	}
	return true
}

func isUTF8Text(data []byte) bool {
	return utf8.Valid(data) && bytes.IndexByte(data, 0) < 0
}

func listEmbedResources(dir string) []string {
	var out []string
	_ = fs.WalkDir(builtinFS, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(p, dir+"/")
		if rel == "SKILL.md" || rel == p {
			return nil
		}
		if len(out) < maxListedResources {
			out = append(out, rel)
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func listDiskResources(dir string) []string {
	var out []string
	var walk func(absDir, relDir string, depth int)
	walk = func(absDir, relDir string, depth int) {
		if depth > maxResourceDepth || len(out) >= maxListedResources {
			return
		}
		entries, err := os.ReadDir(absDir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if len(out) >= maxListedResources {
				return
			}
			// 不跟随符号链接，避免资源清单引用技能目录之外的文件。
			if e.Type()&os.ModeSymlink != 0 {
				continue
			}
			rel := e.Name()
			if relDir != "" {
				rel = relDir + "/" + rel
			}
			if e.IsDir() {
				walk(filepath.Join(absDir, e.Name()), rel, depth+1)
				continue
			}
			if !e.Type().IsRegular() {
				continue
			}
			if rel == "SKILL.md" {
				continue
			}
			out = append(out, rel)
		}
	}
	walk(dir, "", 0)
	sort.Strings(out)
	return out
}

func readEmbedFile(name string, limit int64) ([]byte, error) {
	data, err := fs.ReadFile(builtinFS, name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errors.New("技能资源不存在")
		}
		return nil, &skillError{msg: "读取技能资源失败", causes: []error{err}}
	}
	if int64(len(data)) > limit {
		return nil, errors.New("技能资源超过 1 MiB，无法直接加载")
	}
	return data, nil
}

func readDiskResource(dir, rel string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, &skillError{msg: "打开技能目录失败", causes: []error{err}}
	}
	defer root.Close()
	// 先 Stat 判断常规文件，避免手工目录中的 FIFO/设备文件在 Open/Read 时阻塞。
	info, err := root.Stat(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errors.New("技能资源不存在")
		}
		return nil, &skillError{msg: "读取技能资源失败", causes: []error{err}}
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("技能资源不存在")
	}
	if info.Size() > limit {
		return nil, errors.New("技能资源超过 1 MiB，无法直接加载")
	}
	f, err := root.Open(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errors.New("技能资源不存在")
		}
		return nil, &skillError{msg: "读取技能资源失败", causes: []error{err}}
	}
	defer f.Close()
	if opened, statErr := f.Stat(); statErr != nil || !opened.Mode().IsRegular() {
		return nil, errors.New("技能资源不存在")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, &skillError{msg: "读取技能资源失败", causes: []error{err}}
	}
	if int64(len(data)) > limit {
		return nil, errors.New("技能资源超过 1 MiB，无法直接加载")
	}
	return data, nil
}

// skillError 保留底层错误链供诊断，同时 Error() 只返回固定脱敏文案，避免把宿主路径暴露到前端。
type skillError struct {
	msg    string
	causes []error
}

func (e *skillError) Error() string   { return e.msg }
func (e *skillError) Unwrap() []error { return e.causes }

func resourceListCopy(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	return append([]string(nil), in...)
}
