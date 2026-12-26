package storage

import (
	"path/filepath"
	"runtime"
	"strings"
)

// IsTaskInternalArtifactPath 识别工作区根下由应用保留的 staging、撤销和恢复路径。
// 判定只依赖规范化后的相对路径，不接受模型声明，也不按文件内容或普通扩展名猜测。
func IsTaskInternalArtifactPath(path string) bool {
	if path == "" {
		return false
	}
	cleaned := filepath.Clean(filepath.FromSlash(path))
	if !filepath.IsLocal(cleaned) {
		return false
	}
	normalized := filepath.ToSlash(cleaned)
	if runtime.GOOS == "windows" {
		normalized = strings.ToLower(normalized)
	}
	if normalized == ".walle" || strings.HasPrefix(normalized, ".walle/") {
		return true
	}
	// `.walle-*` 文件规则只作用于工作区根；嵌套目录中的同名文件仍可能是真实交付物。
	if strings.Contains(normalized, "/") || !strings.HasPrefix(normalized, ".walle-") {
		return false
	}
	return strings.HasSuffix(normalized, ".patch") ||
		strings.HasPrefix(normalized, ".walle-write-") && strings.HasSuffix(normalized, ".tmp") ||
		strings.HasPrefix(normalized, ".walle-undo-")
}
