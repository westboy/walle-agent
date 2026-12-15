package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"walle-agent/internal/storage"

	"github.com/google/uuid"
)

var errFileChanged = errors.New("文件与写入回执不一致")

// UndoConflict 表示当前文件已不能安全撤销，路径只用于当前会话提示。
type UndoConflict struct {
	Path, Code string
}

func (c *UndoConflict) Error() string {
	switch c.Code {
	case "conflict":
		return c.Path + " 在最后一次受管写入后又有修改。为保留这些改动，本次未撤销。"
	case "missing":
		return c.Path + " 已移动或删除，本次未撤销。"
	default:
		return c.Path + " 无法安全读取，请检查文件类型和访问权限。本次未撤销。"
	}
}

func undoBlocker(root *os.Root, path, hash string) string {
	if root == nil {
		return "unverified"
	}
	err := checkWrittenFile(root, path, hash)
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errFileChanged):
		return "conflict"
	case errors.Is(err, os.ErrNotExist):
		return "missing"
	default:
		return "unverified"
	}
}

// SnapshotConflicts 只核对已登记路径，磁盘上的后续内容绝不成为新的可信版本。
func SnapshotConflicts(dir string, expected map[string]string) map[string]string {
	if len(expected) == 0 {
		return nil
	}
	var root *os.Root
	if dir != "" {
		root, _ = os.OpenRoot(dir)
		if root != nil {
			defer root.Close()
		}
	}
	conflicts := make(map[string]string)
	for path, hash := range expected {
		if code := undoBlocker(root, path, hash); code != "" {
			conflicts[path] = code
		}
	}
	return conflicts
}

// UndoFiles 先核验整组文件，再逐一移开本轮写入。只恢复批准的文件，不移除目录。
func UndoFiles(root *os.Root, files []storage.FileUndo, commit func() error) error {
	for _, file := range files {
		if code := undoBlocker(root, file.Path, file.AfterHash); code != "" {
			return &UndoConflict{Path: file.Path, Code: code}
		}
	}
	// 暂存当前版本，直到整组恢复成功。发生冲突时保留其他进程刚写入的内容。
	type stagedFile struct {
		file     storage.FileUndo
		backup   string
		restored bool
	}
	staged := make([]stagedFile, 0, len(files))
	rollback := func(cause error) error {
		for i := len(staged) - 1; i >= 0; i-- {
			s := staged[i]
			if s.restored {
				sum := sha256.Sum256(s.file.Original)
				if checkWrittenFile(root, s.file.Path, hex.EncodeToString(sum[:])) == nil {
					_ = root.Remove(s.file.Path)
				}
			}
			if _, err := root.Lstat(s.file.Path); !errors.Is(err, os.ErrNotExist) || root.Rename(s.backup, s.file.Path) != nil {
				cause = errors.Join(cause, fmt.Errorf("请核对保留的文件 %s", s.backup))
			}
		}
		return cause
	}
	for _, file := range files {
		backup := filepath.Join(filepath.Dir(file.Path), ".walle-undo-"+uuid.NewString())
		if err := root.Rename(file.Path, backup); err != nil {
			return rollback(fmt.Errorf("%s 无法撤销，请检查文件是否被占用", file.Path))
		}
		staged = append(staged, stagedFile{file: file, backup: backup})
		if code := undoBlocker(root, backup, file.AfterHash); code != "" {
			return rollback(&UndoConflict{Path: file.Path, Code: code})
		}
	}
	for i := range staged {
		s := &staged[i]
		if s.file.Created {
			continue
		}
		info, err := root.Lstat(s.backup)
		if err != nil {
			return rollback(err)
		}
		// O_EXCL 确保核验后新出现的同名文件不会被覆盖。
		f, err := root.OpenFile(s.file.Path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			return rollback(fmt.Errorf("无法恢复 %s", s.file.Path))
		}
		s.restored = true
		_, err = f.Write(s.file.Original)
		if err == nil {
			err = f.Sync()
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return rollback(fmt.Errorf("写入 %s 失败", s.file.Path))
		}
	}
	if err := commit(); err != nil {
		return rollback(fmt.Errorf("撤销状态保存失败: %w", err))
	}
	var cleanup error
	for _, s := range staged {
		if checkWrittenFile(root, s.backup, s.file.AfterHash) != nil || root.Remove(s.backup) != nil {
			cleanup = errors.Join(cleanup, fmt.Errorf("撤销已生效，请检查暂存文件 %s", s.backup))
		}
	}
	return cleanup
}

func checkWrittenFile(root *os.Root, path, hash string) error {
	if !filepath.IsLocal(path) || filepath.ToSlash(filepath.Clean(path)) != filepath.ToSlash(path) || path == "." {
		return os.ErrInvalid
	}
	for parent := filepath.Dir(path); parent != "."; parent = filepath.Dir(parent) {
		info, err := root.Lstat(parent)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return os.ErrInvalid
		}
	}
	info, err := root.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return os.ErrInvalid
	}
	if info.Size() > 512<<10 {
		return errFileChanged
	}
	f, err := root.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, (512<<10)+1)); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != hash {
		return errFileChanged
	}
	return nil
}
