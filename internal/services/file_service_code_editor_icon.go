package services

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"

	"golang.org/x/image/draw"
)

// codeEditorIconSize 是目录菜单图标的像素边长，统一尺寸便于缓存并控制 data URL 体积。
const codeEditorIconSize = 32

// pngSignature 用于在 icns 等容器中识别内嵌 PNG 数据。
var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// codeEditorIconDataURL 把提取到的图标缩放到菜单尺寸并编码为 PNG data URL。
func codeEditorIconDataURL(source image.Image) string {
	if source == nil {
		return ""
	}
	bounds := source.Bounds()
	if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
		return ""
	}
	target := image.NewNRGBA(image.Rect(0, 0, codeEditorIconSize, codeEditorIconSize))
	draw.CatmullRom.Scale(target, target.Bounds(), source, bounds, draw.Over, nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, target); err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

// codeEditorPNGDataURL 解码 PNG 字节后统一缩放编码，避免直接透传超大图标。
func codeEditorPNGDataURL(data []byte) string {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return ""
	}
	return codeEditorIconDataURL(img)
}
