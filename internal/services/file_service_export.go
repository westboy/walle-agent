package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"walle-agent/internal/lifecycle"
	workspacepkg "walle-agent/internal/workspace"
)

const (
	maxExportBytes       = 200 << 20
	exportCopyBufferSize = 128 << 10
)

var (
	errWorkspaceFilePathInvalid   = errors.New("路径无效")
	errWorkspaceDirectoryChanged  = errors.New("工作区目录已变化，请重新打开项目")
	errWorkspaceFileNotFound      = errors.New("文件不存在")
	errWorkspaceFileType          = errors.New("该文件类型不支持在聊天卡片中直接打开，请在右侧文件树中定位后自行核对")
	errWorkspaceFileOpenFailed    = errors.New("打开文件失败")
	errWorkspaceFileRevealFailed  = errors.New("定位文件失败")
	errWorkspaceFileOpenUnsafe    = errors.New("当前平台暂不支持安全地打开工作区文件，请在文件管理器中手动打开")
	errWorkspaceFileRevealUnsafe  = errors.New("当前平台暂不支持安全地定位工作区文件，请在文件管理器中手动打开")
	errWorkspaceOperationCanceled = errors.New("已取消")

	errExportTargetAbsolutePath = errors.New("导出目标必须是用户选择的绝对路径")
	errExportTargetInvalid      = errors.New("导出目标无效")
	errExportTargetUnwritable   = errors.New("目标不可写")
	errExportCanceled           = errors.New("导出已取消")
	errExportTooLarge           = errors.New("文件超过 200 MiB，无法导出")
	errExportFailed             = errors.New("导出失败")
	errExportRenameFailed       = errors.New("导出失败：目标可能被占用，请关闭后重试或换文件名")

	errWorkspaceFileIdentityMismatch = errors.New("工作区文件身份已变化")
)

// fileServicePublicError 对调用方仅暴露固定中文类别，同时保留底层错误链供 errors.Is 与脱敏诊断使用。
type fileServicePublicError struct {
	category error
	cause    error
}

func (e *fileServicePublicError) Error() string { return e.category.Error() }

func (e *fileServicePublicError) Unwrap() error { return e.cause }

func (e *fileServicePublicError) Is(target error) bool { return errors.Is(e.category, target) }

func newFileServicePublicError(category, cause error) error {
	return &fileServicePublicError{category: category, cause: cause}
}

type workspaceRegularFile struct {
	root         *os.Root
	relativePath string
	absolutePath string
	file         *os.File
	held         *os.File
	info         os.FileInfo
}

func (f *workspaceRegularFile) close() error {
	var heldErr error
	if f.held != nil {
		heldErr = f.held.Close()
	}
	return errors.Join(f.file.Close(), f.root.Close(), heldErr)
}

// OpenWorkspaceFile 用系统默认关联程序打开主工作区内受支持格式的普通文件。
func (s *FileService) OpenWorkspaceFile(conversationID, path string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return classifyWorkspaceOperationError(err)
	}
	defer op.Done()

	asset, err := s.openWorkspaceRegularFile(op.Context, conversationID, path)
	if err != nil {
		return err
	}
	defer asset.close()

	if !isDefaultOpenWorkspaceExtension(asset.relativePath) {
		return newFileServicePublicError(errWorkspaceFileType, errWorkspaceFileType)
	}
	if err := op.Context.Err(); err != nil {
		return newFileServicePublicError(errWorkspaceOperationCanceled, err)
	}
	opener := s.openFileDefaultApp
	if opener == nil {
		opener = openLocalFileDefaultApp
	}
	if err := opener(asset.root.Name(), asset.absolutePath); err != nil {
		if errors.Is(err, errWorkspaceFileOpenUnsafe) {
			return newFileServicePublicError(errWorkspaceFileOpenUnsafe, err)
		}
		return newFileServicePublicError(errWorkspaceFileOpenFailed, err)
	}
	return nil
}

// RevealWorkspaceFile 在系统文件管理器中定位主工作区内的普通文件，不受默认打开格式白名单限制。
func (s *FileService) RevealWorkspaceFile(conversationID, path string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return classifyWorkspaceOperationError(err)
	}
	defer op.Done()

	asset, err := s.openWorkspaceRegularFile(op.Context, conversationID, path)
	if err != nil {
		return err
	}
	defer asset.close()

	if err := op.Context.Err(); err != nil {
		return newFileServicePublicError(errWorkspaceOperationCanceled, err)
	}
	reveal := s.revealFile
	if reveal == nil {
		reveal = revealLocalFile
	}
	if err := reveal(asset.root.Name(), asset.absolutePath); err != nil {
		if errors.Is(err, errWorkspaceFileRevealUnsafe) {
			return newFileServicePublicError(errWorkspaceFileRevealUnsafe, err)
		}
		return newFileServicePublicError(errWorkspaceFileRevealFailed, err)
	}
	return nil
}

// ExportWorkspaceFile 将主工作区内已核验的普通文件流式复制到用户选择的绝对目标路径。
func (s *FileService) ExportWorkspaceFile(conversationID, path, targetPath string) error {
	if err := validateExportTargetPath(targetPath); err != nil {
		return err
	}
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return newFileServicePublicError(errExportCanceled, err)
	}
	defer op.Done()
	return s.exportWorkspaceFile(op.Context, conversationID, path, targetPath)
}

func (s *FileService) exportWorkspaceFile(ctx context.Context, conversationID, path, targetPath string) error {
	if err := validateExportTargetPath(targetPath); err != nil {
		return err
	}
	asset, err := s.openWorkspaceRegularFile(ctx, conversationID, path)
	if err != nil {
		if errors.Is(err, errWorkspaceOperationCanceled) {
			return newFileServicePublicError(errExportCanceled, err)
		}
		return err
	}
	defer asset.close()

	if err := ctx.Err(); err != nil {
		return newFileServicePublicError(errExportCanceled, err)
	}
	if asset.info.Size() > maxExportBytes {
		return newFileServicePublicError(errExportTooLarge, errExportTooLarge)
	}

	finalMode := asset.info.Mode()
	targetInfo, err := os.Stat(targetPath)
	if err == nil {
		if !targetInfo.Mode().IsRegular() {
			return newFileServicePublicError(errExportTargetUnwritable, errExportTargetUnwritable)
		}
		if os.SameFile(asset.info, targetInfo) || sameExportPath(asset.absolutePath, targetPath) {
			return nil
		}
		finalMode = targetInfo.Mode()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return newFileServicePublicError(errExportTargetUnwritable, err)
	}

	if err := ctx.Err(); err != nil {
		return newFileServicePublicError(errExportCanceled, err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(targetPath), ".walle-export-*")
	if err != nil {
		return newFileServicePublicError(errExportTargetUnwritable, err)
	}
	tmpPath := tmp.Name()
	tmpClosed := false
	defer func() {
		if !tmpClosed {
			_ = tmp.Close()
		}
		_ = os.Remove(tmpPath)
	}()

	written, copyErr := copyExportFile(ctx, tmp, io.LimitReader(asset.file, maxExportBytes+1))
	if copyErr != nil {
		if errors.Is(copyErr, context.Canceled) || errors.Is(copyErr, context.DeadlineExceeded) {
			return newFileServicePublicError(errExportCanceled, copyErr)
		}
		return newFileServicePublicError(errExportFailed, copyErr)
	}
	if written > maxExportBytes {
		return newFileServicePublicError(errExportTooLarge, errExportTooLarge)
	}
	if err := ctx.Err(); err != nil {
		return newFileServicePublicError(errExportCanceled, err)
	}

	syncErr := tmp.Sync()
	chmodErr := tmp.Chmod(finalMode.Perm())
	closeErr := tmp.Close()
	tmpClosed = true
	if err := errors.Join(syncErr, chmodErr, closeErr); err != nil {
		return newFileServicePublicError(errExportTargetUnwritable, err)
	}
	if err := ctx.Err(); err != nil {
		return newFileServicePublicError(errExportCanceled, err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		if runtime.GOOS == "windows" {
			return newFileServicePublicError(errExportRenameFailed, err)
		}
		return newFileServicePublicError(errExportTargetUnwritable, err)
	}
	return nil
}

func (s *FileService) openWorkspaceRegularFile(ctx context.Context, conversationID, path string) (*workspaceRegularFile, error) {
	if strings.TrimSpace(conversationID) == "" || strings.ContainsRune(path, '\x00') || filepath.IsAbs(path) || !filepath.IsLocal(path) {
		return nil, newFileServicePublicError(errWorkspaceFilePathInvalid, errWorkspaceFilePathInvalid)
	}
	if err := ctx.Err(); err != nil {
		return nil, newFileServicePublicError(errWorkspaceOperationCanceled, err)
	}

	root, relativePath, _, err := s.openPathAtRoot(ctx, conversationID, string(workspacepkg.RootPrimary), path)
	if err != nil {
		return nil, classifyWorkspaceRootError(err)
	}
	closeRoot := func(err error) (*workspaceRegularFile, error) {
		_ = root.Close()
		return nil, err
	}

	info, err := lstatRegularFileAsset(root, relativePath)
	if err != nil {
		return closeRoot(classifyWorkspaceFileStatError(err))
	}
	file, err := root.Open(relativePath)
	if err != nil {
		return closeRoot(classifyWorkspaceFileStatError(err))
	}
	openedInfo, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return closeRoot(classifyWorkspaceFileStatError(err))
	}
	if !openedInfo.Mode().IsRegular() {
		_ = file.Close()
		return closeRoot(newFileServicePublicError(errWorkspaceFileType, errWorkspaceFileType))
	}
	if !os.SameFile(info, openedInfo) {
		_ = file.Close()
		return closeRoot(newFileServicePublicError(errWorkspaceFilePathInvalid, errWorkspaceFileIdentityMismatch))
	}

	absolutePath := filepath.Join(root.Name(), filepath.FromSlash(relativePath))
	currentInfo, err := os.Stat(absolutePath)
	if err != nil {
		_ = file.Close()
		return closeRoot(classifyWorkspaceFileStatError(err))
	}
	if !currentInfo.Mode().IsRegular() || !os.SameFile(openedInfo, currentInfo) {
		_ = file.Close()
		return closeRoot(newFileServicePublicError(errWorkspaceFilePathInvalid, errWorkspaceFileIdentityMismatch))
	}
	hold := s.holdFileHandle
	if hold == nil {
		hold = holdWorkspaceFileHandle
	}
	held, err := hold(absolutePath)
	if err != nil {
		_ = file.Close()
		return closeRoot(classifyWorkspaceFileStatError(err))
	}
	if held != nil {
		heldInfo, statErr := held.Stat()
		if statErr != nil {
			_ = held.Close()
			_ = file.Close()
			return closeRoot(classifyWorkspaceFileStatError(statErr))
		}
		if !heldInfo.Mode().IsRegular() || !os.SameFile(openedInfo, heldInfo) {
			_ = held.Close()
			_ = file.Close()
			return closeRoot(newFileServicePublicError(errWorkspaceFilePathInvalid, errWorkspaceFileIdentityMismatch))
		}
	}
	return &workspaceRegularFile{
		root: root, relativePath: relativePath, absolutePath: absolutePath, file: file, held: held, info: openedInfo,
	}, nil
}

func classifyWorkspaceOperationError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, lifecycle.ErrStopping) {
		return newFileServicePublicError(errWorkspaceOperationCanceled, err)
	}
	return newFileServicePublicError(errWorkspaceFilePathInvalid, err)
}

func classifyWorkspaceRootError(err error) error {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return newFileServicePublicError(errWorkspaceOperationCanceled, err)
	case errors.Is(err, workspacepkg.ErrWorkspaceIdentityInvalid), errors.Is(err, workspacepkg.ErrWorkspaceUnbound), errors.Is(err, fs.ErrNotExist):
		return newFileServicePublicError(errWorkspaceDirectoryChanged, err)
	default:
		return newFileServicePublicError(errWorkspaceFilePathInvalid, err)
	}
}

func classifyWorkspaceFileStatError(err error) error {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return newFileServicePublicError(errWorkspaceOperationCanceled, err)
	case errors.Is(err, fs.ErrNotExist):
		return newFileServicePublicError(errWorkspaceFileNotFound, err)
	case errors.Is(err, errUnsafeFileAsset):
		return newFileServicePublicError(errWorkspaceFilePathInvalid, err)
	case errors.Is(err, errInvalidFileAsset):
		return newFileServicePublicError(errWorkspaceFileType, err)
	default:
		return newFileServicePublicError(errWorkspaceFilePathInvalid, err)
	}
}

func isDefaultOpenWorkspaceExtension(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".docx", ".xlsx", ".pdf", ".pptx", ".odt", ".ods", ".odp":
		return true
	default:
		return false
	}
}

func validateExportTargetPath(targetPath string) error {
	if strings.ContainsRune(targetPath, '\x00') {
		return newFileServicePublicError(errExportTargetInvalid, errExportTargetInvalid)
	}
	if strings.TrimSpace(targetPath) == "" || !filepath.IsAbs(targetPath) {
		return newFileServicePublicError(errExportTargetAbsolutePath, errExportTargetAbsolutePath)
	}
	return nil
}

func sameExportPath(sourcePath, targetPath string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	return strings.EqualFold(filepath.Clean(sourcePath), filepath.Clean(targetPath))
}

func copyExportFile(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buffer := make([]byte, exportCopyBufferSize)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		readCount, readErr := src.Read(buffer)
		if readCount > 0 {
			if err := ctx.Err(); err != nil {
				return written, err
			}
			writeCount, writeErr := dst.Write(buffer[:readCount])
			written += int64(writeCount)
			if writeErr != nil {
				return written, writeErr
			}
			if writeCount != readCount {
				return written, io.ErrShortWrite
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return written, ctx.Err()
			}
			return written, readErr
		}
	}
}

// startDetachedProcess 启动短生命周期系统调用进程，并由后台 Wait 回收而不把输出接入应用日志。
func startDetachedProcess(command *exec.Cmd) error {
	command.Stdin = nil
	command.Stdout = nil
	command.Stderr = nil
	if err := command.Start(); err != nil {
		return fmt.Errorf("启动系统程序失败: %w", err)
	}
	go func() { _ = command.Wait() }()
	return nil
}
