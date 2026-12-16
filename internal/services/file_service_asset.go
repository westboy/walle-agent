package services

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	workspacepkg "walle-agent/internal/workspace"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
)

const (
	maxFileAssetBytes  = 20 << 20
	maxFileAssetPixels = 20_000_000
)

var (
	errFileAssetTooLarge = errors.New("图片超过 20 MiB 或 2000 万像素，无法预览")
	errInvalidFileAsset  = errors.New("文件不是受支持的 PNG、JPEG、GIF、WebP、BMP 或 SVG 图片")
	errUnsafeFileAsset   = errors.New("图片路径包含符号链接，无法预览")
)

// FileAssetDTO 返回受会话根约束的完整图片资源，Data 为 Base64 编码的原始字节。
type FileAssetDTO struct {
	Path        string `json:"path"`
	RootID      string `json:"rootId,omitempty"`
	ContentType string `json:"contentType"`
	Data        string `json:"data"`
	TotalSize   int64  `json:"totalSize"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
}

// ReadFileAsset 读取主工作区内受支持图片的完整资源，避免把二进制内容送入文本分页接口。
func (s *FileService) ReadFileAsset(conversationID, path string) (FileAssetDTO, error) {
	return s.ReadFileAssetAtRoot(conversationID, string(workspacepkg.RootPrimary), path)
}

// ReadFileAssetAtRoot 读取指定主根或只读附加根内的图片资源，并保留同一套目录身份复核。
func (s *FileService) ReadFileAssetAtRoot(conversationID, rootID, path string) (FileAssetDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return FileAssetDTO{}, err
	}
	defer op.Done()
	return s.readFileAssetAtRoot(op.Context, conversationID, rootID, path)
}

func (s *FileService) readFileAssetAtRoot(ctx context.Context, conversationID, rootID, path string) (FileAssetDTO, error) {
	root, relPath, resolvedRootID, err := s.openPathAtRoot(ctx, conversationID, rootID, path)
	if err != nil {
		return FileAssetDTO{}, err
	}
	defer root.Close()

	info, err := lstatRegularFileAsset(root, relPath)
	if err != nil {
		return FileAssetDTO{}, fmt.Errorf("读取图片 %q: %w", path, err)
	}
	file, err := root.Open(relPath)
	if err != nil {
		return FileAssetDTO{}, fmt.Errorf("打开图片 %q: %w", path, err)
	}
	defer file.Close()

	openedInfo, err := file.Stat()
	if err != nil {
		return FileAssetDTO{}, fmt.Errorf("读取图片 %q 的属性: %w", path, err)
	}
	if !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) {
		return FileAssetDTO{}, fmt.Errorf("读取图片 %q: %w", path, errUnsafeFileAsset)
	}
	info = openedInfo
	if info.Size() <= 0 {
		return FileAssetDTO{}, fmt.Errorf("读取图片 %q: %w", path, errInvalidFileAsset)
	}
	if info.Size() > maxFileAssetBytes {
		return FileAssetDTO{}, fmt.Errorf("读取图片 %q: %w", path, errFileAssetTooLarge)
	}

	data, err := io.ReadAll(io.LimitReader(file, maxFileAssetBytes+1))
	if err != nil {
		return FileAssetDTO{}, fmt.Errorf("读取图片 %q: %w", path, err)
	}
	if len(data) == 0 || len(data) > maxFileAssetBytes {
		return FileAssetDTO{}, fmt.Errorf("读取图片 %q: %w", path, errFileAssetTooLarge)
	}

	dto := FileAssetDTO{
		Path:      relPath,
		RootID:    resolvedRootID,
		TotalSize: int64(len(data)),
	}
	if strings.EqualFold(filepath.Ext(relPath), ".svg") {
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return FileAssetDTO{}, fmt.Errorf("读取图片 %q: %w", path, errInvalidFileAsset)
		}
		dto.ContentType = "image/svg+xml"
		dto.Data = base64.StdEncoding.EncodeToString(data)
		return dto, nil
	}

	contentType := http.DetectContentType(data)
	switch contentType {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp":
	default:
		return FileAssetDTO{}, fmt.Errorf("读取图片 %q: %w", path, errInvalidFileAsset)
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 {
		return FileAssetDTO{}, fmt.Errorf("读取图片 %q: %w", path, errInvalidFileAsset)
	}
	if cfg.Width > maxFileAssetPixels/cfg.Height {
		return FileAssetDTO{}, fmt.Errorf("读取图片 %q: %w", path, errFileAssetTooLarge)
	}
	if format == "jpeg" {
		contentType = "image/jpeg"
	} else {
		contentType = "image/" + format
	}
	dto.ContentType = contentType
	dto.Data = base64.StdEncoding.EncodeToString(data)
	dto.Width = cfg.Width
	dto.Height = cfg.Height
	return dto, nil
}

// lstatRegularFileAsset 逐级拒绝链接，避免把工作区内符号链接当作普通图片透明跟随。
func lstatRegularFileAsset(root *os.Root, relative string) (os.FileInfo, error) {
	cleaned := path.Clean(filepath.ToSlash(relative))
	if cleaned == "." {
		return nil, errUnsafeFileAsset
	}
	current := ""
	for _, part := range strings.Split(cleaned, "/") {
		current = path.Join(current, part)
		info, err := root.Lstat(current)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errUnsafeFileAsset
		}
	}
	info, err := root.Lstat(cleaned)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errInvalidFileAsset
	}
	return info, nil
}
