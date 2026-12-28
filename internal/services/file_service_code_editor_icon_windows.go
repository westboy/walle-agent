//go:build windows

package services

import (
	"errors"
	"fmt"
	"image"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	shgfiIcon        = 0x000000100
	shgfiLargeIcon   = 0x000000000
	dibRgbColors     = 0
	biRgb            = 0
	maxIconDimension = 512
)

var (
	shell32SHGetFileInfoW   = windows.NewLazySystemDLL("shell32.dll").NewProc("SHGetFileInfoW")
	user32GetIconInfo       = windows.NewLazySystemDLL("user32.dll").NewProc("GetIconInfo")
	user32DestroyIcon       = windows.NewLazySystemDLL("user32.dll").NewProc("DestroyIcon")
	gdi32GetObjectW         = windows.NewLazySystemDLL("gdi32.dll").NewProc("GetObjectW")
	gdi32CreateCompatibleDC = windows.NewLazySystemDLL("gdi32.dll").NewProc("CreateCompatibleDC")
	gdi32DeleteDC           = windows.NewLazySystemDLL("gdi32.dll").NewProc("DeleteDC")
	gdi32GetDIBits          = windows.NewLazySystemDLL("gdi32.dll").NewProc("GetDIBits")
	gdi32DeleteObject       = windows.NewLazySystemDLL("gdi32.dll").NewProc("DeleteObject")
)

// shFileInfo 对应 Win32 SHFILEINFOW，用于从可执行文件取得大图标句柄。
type shFileInfo struct {
	hIcon         windows.Handle
	iIcon         int32
	dwAttributes  uint32
	szDisplayName [260]uint16
	szTypeName    [80]uint16
}

// iconInfo 对应 Win32 ICONINFO，暴露图标彩色位图句柄。
type iconInfo struct {
	fIcon    int32
	xHotspot uint32
	yHotspot uint32
	hbmMask  windows.Handle
	hbmColor windows.Handle
}

// windowsBitmap 对应 Win32 BITMAP，用于读取彩色位图尺寸。
type windowsBitmap struct {
	bmType       int32
	bmWidth      int32
	bmHeight     int32
	bmWidthBytes int32
	bmPlanes     uint16
	bmBitsPixel  uint16
	bmBits       uintptr
}

// windowsBitmapInfoHeader 对应 Win32 BITMAPINFOHEADER，GetDIBits 请求 32 位自上而下像素。
type windowsBitmapInfoHeader struct {
	biSize          uint32
	biWidth         int32
	biHeight        int32
	biPlanes        uint16
	biBitCount      uint16
	biCompression   uint32
	biSizeImage     uint32
	biXPelsPerMeter int32
	biYPelsPerMeter int32
	biClrUsed       uint32
	biClrImportant  uint32
}

type windowsRGBQuad struct {
	blue     byte
	green    byte
	red      byte
	reserved byte
}

// windowsBitmapInfo 对应 Win32 BITMAPINFO；32 位像素只用到头部，保留一个颜色表项对齐结构尺寸。
type windowsBitmapInfo struct {
	bmiHeader windowsBitmapInfoHeader
	bmiColors [1]windowsRGBQuad
}

// readWorkspaceCodeEditorIcon 从可执行文件提取系统显示的大图标并编码为 data URL。
func readWorkspaceCodeEditorIcon(editor workspaceCodeEditor) string {
	if editor.IconPath == "" {
		return ""
	}
	icon, err := windowsExecutableIcon(editor.IconPath)
	if err != nil {
		return ""
	}
	return codeEditorIconDataURL(icon)
}

func windowsExecutableIcon(path string) (image.Image, error) {
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var fileInfo shFileInfo
	result, _, _ := shell32SHGetFileInfoW.Call(
		uintptr(unsafe.Pointer(pathPtr)),
		0,
		uintptr(unsafe.Pointer(&fileInfo)),
		unsafe.Sizeof(fileInfo),
		shgfiIcon|shgfiLargeIcon,
	)
	if result == 0 || fileInfo.hIcon == 0 {
		return nil, fmt.Errorf("SHGetFileInfoW 未返回图标: %s", path)
	}
	defer user32DestroyIcon.Call(uintptr(fileInfo.hIcon))

	var info iconInfo
	if ok, _, _ := user32GetIconInfo.Call(uintptr(fileInfo.hIcon), uintptr(unsafe.Pointer(&info))); ok == 0 {
		return nil, errors.New("GetIconInfo 失败")
	}
	defer gdi32DeleteObject.Call(uintptr(info.hbmMask))
	if info.hbmColor == 0 {
		return nil, errors.New("图标没有彩色位图")
	}
	defer gdi32DeleteObject.Call(uintptr(info.hbmColor))

	var bitmap windowsBitmap
	if got, _, _ := gdi32GetObjectW.Call(uintptr(info.hbmColor), unsafe.Sizeof(bitmap), uintptr(unsafe.Pointer(&bitmap))); got == 0 {
		return nil, errors.New("GetObjectW 失败")
	}
	width, height := int(bitmap.bmWidth), int(bitmap.bmHeight)
	if width <= 0 || height <= 0 || width > maxIconDimension || height > maxIconDimension {
		return nil, fmt.Errorf("图标尺寸异常: %dx%d", width, height)
	}
	hdc, _, _ := gdi32CreateCompatibleDC.Call(0)
	if hdc == 0 {
		return nil, errors.New("CreateCompatibleDC 失败")
	}
	defer gdi32DeleteDC.Call(hdc)

	header := windowsBitmapInfo{bmiHeader: windowsBitmapInfoHeader{
		biSize:        uint32(unsafe.Sizeof(windowsBitmapInfoHeader{})),
		biWidth:       int32(width),
		biHeight:      int32(height),
		biPlanes:      1,
		biBitCount:    32,
		biCompression: biRgb,
	}}
	pixels := make([]byte, width*height*4)
	if lines, _, _ := gdi32GetDIBits.Call(hdc, uintptr(info.hbmColor), 0, uintptr(height), uintptr(unsafe.Pointer(&pixels[0])), uintptr(unsafe.Pointer(&header)), dibRgbColors); lines == 0 {
		return nil, errors.New("GetDIBits 失败")
	}
	// GetDIBits 返回自下而上的 BGRA 行，转换为 image.NRGBA 的 RGBA 自上而下像素。
	icon := image.NewNRGBA(image.Rect(0, 0, width, height))
	hasAlpha := false
	for y := 0; y < height; y++ {
		source := (height - 1 - y) * width * 4
		target := y * icon.Stride
		for x := 0; x < width; x++ {
			blue, green, red, alpha := pixels[source+x*4], pixels[source+x*4+1], pixels[source+x*4+2], pixels[source+x*4+3]
			icon.Pix[target+x*4] = red
			icon.Pix[target+x*4+1] = green
			icon.Pix[target+x*4+2] = blue
			icon.Pix[target+x*4+3] = alpha
			if alpha != 0 {
				hasAlpha = true
			}
		}
	}
	if !hasAlpha {
		// 缺少 alpha 通道的旧式图标按不透明处理，避免整张图透明不可见。
		for index := 3; index < len(icon.Pix); index += 4 {
			icon.Pix[index] = 0xff
		}
	}
	return icon, nil
}
