// Package storage 提供附件对象存储、SQLite 元数据与迁移能力。
package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	// AttachmentProviderSQLite 仅用于迁移期间的旧 BLOB 行。
	AttachmentProviderSQLite = "sqlite"
	// AttachmentProviderLocal 表示字节保存在用户配置的本地目录。
	AttachmentProviderLocal = "local"
)

var (
	// ErrAttachmentObjectNotFound 表示对象字节或所属目录不存在。
	ErrAttachmentObjectNotFound = errors.New("附件对象不存在")
	// ErrAttachmentObjectCorrupt 表示对象大小或 SHA-256 与元数据不一致。
	ErrAttachmentObjectCorrupt = errors.New("附件对象校验失败")
	// ErrAttachmentStorageProvider 表示当前版本尚未启用所选存储后端。
	ErrAttachmentStorageProvider = errors.New("附件存储类型不支持")
)

// StoredAttachment 是存储后端返回的不可变对象身份，不含宿主路径。
type StoredAttachment struct {
	Key    string
	Size   int64
	SHA256 string
}

// AttachmentStore 隔离附件字节的写入、读取、校验和删除。
// provider 与 root 由每条附件记录携带，切换配置不会使旧附件失去读取位置。
type AttachmentStore interface {
	Put(ctx context.Context, provider, root string, reader io.Reader, expectedSize int64) (StoredAttachment, error)
	Open(ctx context.Context, provider, root, key string) (io.ReadCloser, error)
	Stat(ctx context.Context, provider, root, key string) (StoredAttachment, error)
	Delete(ctx context.Context, provider, root, key string) error
	Check(ctx context.Context, provider, root string) error
}

// LocalAttachmentStore 使用内容寻址文件保存附件；相同内容自然去重。
type LocalAttachmentStore struct{}

// NewLocalAttachmentStore 创建本地附件存储。
func NewLocalAttachmentStore() *LocalAttachmentStore { return &LocalAttachmentStore{} }

// Check 验证目录可写，不创建业务对象。
func (s *LocalAttachmentStore) Check(ctx context.Context, provider, root string) error {
	if err := requireLocalProvider(provider); err != nil {
		return err
	}
	normalized, err := normalizeLocalRoot(root, "", true)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.CreateTemp(normalized, ".walle-attachment-check-*")
	if err != nil {
		return fmt.Errorf("创建附件目录测试文件: %w", err)
	}
	name := file.Name()
	closeErr := file.Close()
	removeErr := os.Remove(name)
	if closeErr != nil {
		return fmt.Errorf("关闭附件目录测试文件: %w", closeErr)
	}
	if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
		return fmt.Errorf("清理附件目录测试文件: %w", removeErr)
	}
	return nil
}

// Put 先写临时文件并校验大小和哈希，再原子提交到内容寻址路径。
func (s *LocalAttachmentStore) Put(ctx context.Context, provider, root string, reader io.Reader, expectedSize int64) (StoredAttachment, error) {
	if err := requireLocalProvider(provider); err != nil {
		return StoredAttachment{}, err
	}
	if reader == nil || expectedSize < 0 {
		return StoredAttachment{}, errors.New("附件内容或大小无效")
	}
	normalized, err := normalizeLocalRoot(root, "", true)
	if err != nil {
		return StoredAttachment{}, err
	}
	temp, err := os.CreateTemp(normalized, ".walle-attachment-*")
	if err != nil {
		return StoredAttachment{}, fmt.Errorf("创建附件临时文件: %w", err)
	}
	tempName := temp.Name()
	committed := false
	defer func() {
		_ = temp.Close()
		if !committed {
			_ = os.Remove(tempName)
		}
	}()

	hash := sha256.New()
	written, err := io.Copy(io.MultiWriter(temp, hash), &contextReader{ctx: ctx, reader: reader})
	if err != nil {
		return StoredAttachment{}, fmt.Errorf("写入附件临时文件: %w", err)
	}
	if written != expectedSize {
		return StoredAttachment{}, fmt.Errorf("%w: 期望 %d 字节，实际 %d 字节", ErrAttachmentObjectCorrupt, expectedSize, written)
	}
	if err := temp.Sync(); err != nil {
		return StoredAttachment{}, fmt.Errorf("同步附件临时文件: %w", err)
	}
	if err := temp.Close(); err != nil {
		return StoredAttachment{}, fmt.Errorf("关闭附件临时文件: %w", err)
	}

	key := hex.EncodeToString(hash.Sum(nil))
	object := StoredAttachment{Key: key, Size: written, SHA256: key}
	target, err := localObjectPath(normalized, key)
	if err != nil {
		return StoredAttachment{}, err
	}
	if _, err := os.Lstat(target); err == nil {
		if _, err := verifyLocalObject(ctx, target, object.Size, object.SHA256); err != nil {
			return StoredAttachment{}, err
		}
		return object, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return StoredAttachment{}, fmt.Errorf("检查附件对象: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return StoredAttachment{}, fmt.Errorf("创建附件对象目录: %w", err)
	}
	if err := os.Rename(tempName, target); err != nil {
		// Windows 同名目标可能由并发写入提交；仅在同哈希时复用。
		if _, statErr := os.Lstat(target); statErr == nil {
			if _, verifyErr := verifyLocalObject(ctx, target, object.Size, object.SHA256); verifyErr == nil {
				return object, nil
			}
		}
		return StoredAttachment{}, fmt.Errorf("提交附件对象: %w", err)
	}
	committed = true
	return object, nil
}

// Open 打开附件对象；调用方负责关闭返回的读取流。
func (s *LocalAttachmentStore) Open(ctx context.Context, provider, root, key string) (io.ReadCloser, error) {
	if err := requireLocalProvider(provider); err != nil {
		return nil, err
	}
	normalized, err := normalizeLocalRoot(root, "", false)
	if err != nil {
		return nil, err
	}
	path, err := localObjectPath(normalized, key)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrAttachmentObjectNotFound, key)
	}
	if err != nil {
		return nil, fmt.Errorf("检查附件对象: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: 对象不是普通文件", ErrAttachmentObjectCorrupt)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开附件对象: %w", err)
	}
	return file, nil
}

// Stat 重新计算对象哈希，避免只信任文件大小。
func (s *LocalAttachmentStore) Stat(ctx context.Context, provider, root, key string) (StoredAttachment, error) {
	if err := requireLocalProvider(provider); err != nil {
		return StoredAttachment{}, err
	}
	normalized, err := normalizeLocalRoot(root, "", false)
	if err != nil {
		return StoredAttachment{}, err
	}
	path, err := localObjectPath(normalized, key)
	if err != nil {
		return StoredAttachment{}, err
	}
	return verifyLocalObject(ctx, path, -1, key)
}

// Delete 删除单个对象；不存在时视为已删除。
func (s *LocalAttachmentStore) Delete(ctx context.Context, provider, root, key string) error {
	if err := requireLocalProvider(provider); err != nil {
		return err
	}
	normalized, err := normalizeLocalRoot(root, "", false)
	if errors.Is(err, ErrAttachmentObjectNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	path, err := localObjectPath(normalized, key)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("删除附件对象: %w", err)
	}
	_ = os.Remove(filepath.Dir(path))
	return nil
}

// Prune 只清理临时文件和没有任何数据库引用的内容寻址对象。
// 不按修改时间删除文件，历史附件不会因轮次或时间过期。
func (s *LocalAttachmentStore) Prune(ctx context.Context, root string, referenced func(string) (bool, error)) (int, error) {
	normalized, err := normalizeLocalRoot(root, "", false)
	if errors.Is(err, ErrAttachmentObjectNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	removed := 0
	err = filepath.WalkDir(normalized, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if strings.HasPrefix(entry.Name(), ".walle-attachment-") {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("清理附件临时文件: %w", err)
			}
			removed++
			return nil
		}
		rel, err := filepath.Rel(normalized, path)
		if err != nil {
			return err
		}
		parts := strings.Split(rel, string(filepath.Separator))
		if len(parts) != 2 || !validAttachmentKey(parts[1]) || parts[0] != parts[1][:2] {
			return nil
		}
		keep, err := referenced(parts[1])
		if err != nil {
			return err
		}
		if keep {
			return nil
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("清理无引用附件对象: %w", err)
		}
		removed++
		_ = os.Remove(filepath.Dir(path))
		return nil
	})
	return removed, err
}

func requireLocalProvider(provider string) error {
	if provider != AttachmentProviderLocal {
		return fmt.Errorf("%w: %s", ErrAttachmentStorageProvider, provider)
	}
	return nil
}

func normalizeLocalRoot(root, baseDir string, create bool) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", errors.New("附件目录不能为空")
	}
	if root == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("解析用户主目录: %w", err)
		}
		root = home
	} else if strings.HasPrefix(root, "~/") || strings.HasPrefix(root, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("解析用户主目录: %w", err)
		}
		root = filepath.Join(home, root[2:])
	}
	if !filepath.IsAbs(root) {
		if baseDir == "" {
			return "", errors.New("附件目录必须是绝对路径")
		}
		root = filepath.Join(baseDir, root)
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("解析附件目录: %w", err)
	}
	if create {
		if err := os.MkdirAll(absolute, 0o700); err != nil {
			return "", fmt.Errorf("创建附件目录: %w", err)
		}
	}
	info, err := os.Lstat(absolute)
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%w: 附件目录不存在", ErrAttachmentObjectNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("检查附件目录: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", errors.New("附件目录不能是符号链接或非目录")
	}
	canonical, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", fmt.Errorf("规范化附件目录: %w", err)
	}
	return canonical, nil
}

func localObjectPath(root, key string) (string, error) {
	if !validAttachmentKey(key) {
		return "", fmt.Errorf("%w: 对象标识无效", ErrAttachmentObjectCorrupt)
	}
	return filepath.Join(root, key[:2], key), nil
}

func validAttachmentKey(key string) bool {
	if len(key) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(key)
	return err == nil && key == strings.ToLower(key)
}

func verifyLocalObject(ctx context.Context, path string, expectedSize int64, expectedHash string) (StoredAttachment, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return StoredAttachment{}, fmt.Errorf("%w: %s", ErrAttachmentObjectNotFound, filepath.Base(path))
	}
	if err != nil {
		return StoredAttachment{}, fmt.Errorf("检查附件对象: %w", err)
	}
	if !info.Mode().IsRegular() {
		return StoredAttachment{}, fmt.Errorf("%w: 对象不是普通文件", ErrAttachmentObjectCorrupt)
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return StoredAttachment{}, fmt.Errorf("%w: %s", ErrAttachmentObjectNotFound, filepath.Base(path))
	}
	if err != nil {
		return StoredAttachment{}, fmt.Errorf("打开附件对象: %w", err)
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, &contextReader{ctx: ctx, reader: file})
	if err != nil {
		return StoredAttachment{}, fmt.Errorf("读取附件对象: %w", err)
	}
	actualHash := hex.EncodeToString(hash.Sum(nil))
	if expectedSize >= 0 && size != expectedSize {
		return StoredAttachment{}, fmt.Errorf("%w: 大小不一致", ErrAttachmentObjectCorrupt)
	}
	if expectedHash != "" && actualHash != expectedHash {
		return StoredAttachment{}, fmt.Errorf("%w: 哈希不一致", ErrAttachmentObjectCorrupt)
	}
	return StoredAttachment{Key: actualHash, Size: size, SHA256: actualHash}, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}
