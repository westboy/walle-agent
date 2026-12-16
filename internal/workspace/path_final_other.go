//go:build !windows

package workspace

import "path/filepath"

func resolveFinalPath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
