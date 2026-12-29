package app

import (
	"bytes"
	"fmt"
	"image"
	"image/png"

	"golang.org/x/image/draw"
)

const defaultSystemTrayIconSize = 16

// renderSystemTrayIcon 先按 Windows 小图标尺寸高质量缩放品牌图，避免 Wails 创建
// HICON 时把 512px 源图直接降采样到 16px。系统缩放只处理已经适配目标尺寸的图像，
// 因而能保留品牌图的抗锯齿边缘和颜色层次，而不是依赖会显生硬的像素画。
func renderSystemTrayIcon(size int) ([]byte, error) {
	if size <= 0 {
		return nil, fmt.Errorf("system tray icon size must be positive: %d", size)
	}

	source, err := png.Decode(bytes.NewReader(appIcon))
	if err != nil {
		return nil, fmt.Errorf("decode system tray icon source: %w", err)
	}
	target := image.NewNRGBA(image.Rect(0, 0, size, size))
	draw.CatmullRom.Scale(target, target.Bounds(), source, source.Bounds(), draw.Src, nil)

	var buf bytes.Buffer
	if err := png.Encode(&buf, target); err != nil {
		return nil, fmt.Errorf("encode system tray icon: %w", err)
	}
	return buf.Bytes(), nil
}
