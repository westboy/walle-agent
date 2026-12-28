//go:build darwin

package services

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sort"
)

// readWorkspaceCodeEditorIcon 从 .app 包的 icns 资源中提取图标。
func readWorkspaceCodeEditorIcon(editor workspaceCodeEditor) string {
	if editor.IconPath == "" {
		return ""
	}
	resource := darwinIconResource(editor.IconPath)
	if resource == "" {
		return ""
	}
	data, err := os.ReadFile(resource)
	if err != nil {
		return ""
	}
	return codeEditorIconDataURL(icnsIconImage(data))
}

// darwinIconResource 优先使用 AppIcon.icns，缺失时取 Resources 下任意 icns。
func darwinIconResource(app string) string {
	resources := filepath.Join(app, "Contents", "Resources")
	preferred := filepath.Join(resources, "AppIcon.icns")
	if info, err := os.Stat(preferred); err == nil && !info.IsDir() {
		return preferred
	}
	matches, _ := filepath.Glob(filepath.Join(resources, "*.icns"))
	if len(matches) == 0 {
		return ""
	}
	sort.Strings(matches)
	return matches[0]
}

// icnsIconImage 从 icns 容器中选择接近 128 像素的内嵌 PNG 图标，兼顾清晰度与体积。
func icnsIconImage(data []byte) image.Image {
	if len(data) < 8 || string(data[:4]) != "icns" {
		return nil
	}
	var best image.Image
	bestDistance := 0
	for offset := 8; offset+8 <= len(data); {
		length := int(binary.BigEndian.Uint32(data[offset+4 : offset+8]))
		if length < 8 || offset+length > len(data) {
			break
		}
		payload := data[offset+8 : offset+length]
		offset += length
		if len(payload) < len(pngSignature) || !bytes.HasPrefix(payload, pngSignature) {
			continue
		}
		icon, err := png.Decode(bytes.NewReader(payload))
		if err != nil {
			continue
		}
		size := icon.Bounds().Dx()
		if size < codeEditorIconSize {
			continue
		}
		distance := size - 128
		if distance < 0 {
			distance = -distance
		}
		if best == nil || distance < bestDistance {
			best, bestDistance = icon, distance
		}
	}
	return best
}
