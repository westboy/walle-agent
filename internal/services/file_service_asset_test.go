package services

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/image/bmp"
)

func TestFileServiceReadFileAsset(t *testing.T) {
	t.Run("返回 PNG 元数据与完整 Base64 内容", func(t *testing.T) {
		workspace := newFileTestWorkspace(t)
		data := fileAssetTestPNG(t, 3, 2)
		writeFileTestFile(t, filepath.Join(workspace, "nested", "pixel.png"), string(data))

		asset, err := NewFileService(workspace).ReadFileAsset(fileTestConversationID, "nested/pixel.png")
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := base64.StdEncoding.DecodeString(asset.Data)
		if err != nil {
			t.Fatal(err)
		}
		if asset.Path != "nested/pixel.png" || asset.ContentType != "image/png" || asset.TotalSize != int64(len(data)) {
			t.Fatalf("unexpected asset metadata: %+v", asset)
		}
		if asset.Width != 3 || asset.Height != 2 {
			t.Fatalf("dimensions = %dx%d, want 3x2", asset.Width, asset.Height)
		}
		if !bytes.Equal(decoded, data) {
			t.Fatal("asset bytes changed during preview read")
		}
	})

	t.Run("SVG 保留完整源码供前端消毒预览", func(t *testing.T) {
		workspace := newFileTestWorkspace(t)
		source := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 4 4"><script>alert(1)</script><rect width="4" height="4"/></svg>`
		writeFileTestFile(t, filepath.Join(workspace, "vector.SVG"), source)

		asset, err := NewFileService(workspace).ReadFileAsset(fileTestConversationID, "vector.SVG")
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := base64.StdEncoding.DecodeString(asset.Data)
		if err != nil {
			t.Fatal(err)
		}
		if asset.ContentType != "image/svg+xml" || string(decoded) != source {
			t.Fatalf("SVG preview asset = %+v, decoded %q", asset, decoded)
		}
	})
}

func TestFileServiceReadFileAssetFormats(t *testing.T) {
	imageData := image.NewRGBA(image.Rect(0, 0, 2, 3))
	imageData.Set(0, 0, color.RGBA{R: 255, A: 255})
	var jpegData, gifData, bmpData bytes.Buffer
	if err := jpeg.Encode(&jpegData, imageData, nil); err != nil {
		t.Fatal(err)
	}
	if err := gif.Encode(&gifData, imageData, nil); err != nil {
		t.Fatal(err)
	}
	if err := bmp.Encode(&bmpData, imageData); err != nil {
		t.Fatal(err)
	}
	webpData, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name        string
		contentType string
		width       int
		height      int
		data        []byte
	}{
		{name: "png", contentType: "image/png", width: 2, height: 3, data: fileAssetTestPNG(t, 2, 3)},
		{name: "jpg", contentType: "image/jpeg", width: 2, height: 3, data: jpegData.Bytes()},
		{name: "gif", contentType: "image/gif", width: 2, height: 3, data: gifData.Bytes()},
		{name: "bmp", contentType: "image/bmp", width: 2, height: 3, data: bmpData.Bytes()},
		{name: "webp", contentType: "image/webp", width: 1, height: 1, data: webpData},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			workspace := newFileTestWorkspace(t)
			writeFileTestFile(t, filepath.Join(workspace, "asset."+testCase.name), string(testCase.data))
			asset, err := NewFileService(workspace).ReadFileAsset(fileTestConversationID, "asset."+testCase.name)
			if err != nil {
				t.Fatal(err)
			}
			if asset.ContentType != testCase.contentType || asset.Width != testCase.width || asset.Height != testCase.height {
				t.Fatalf("asset = %+v, want %s %dx%d", asset, testCase.contentType, testCase.width, testCase.height)
			}
		})
	}
}

func TestFileServiceReadFileAssetRejectsSymlink(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	data := fileAssetTestPNG(t, 1, 1)
	writeFileTestFile(t, filepath.Join(workspace, "real.png"), string(data))
	if err := os.Symlink("real.png", filepath.Join(workspace, "linked.png")); err != nil {
		t.Skipf("无法创建符号链接: %v", err)
	}
	_, err := NewFileService(workspace).ReadFileAsset(fileTestConversationID, "linked.png")
	if !errors.Is(err, errUnsafeFileAsset) {
		t.Fatalf("symlink asset error = %v, want errUnsafeFileAsset", err)
	}
}

func TestFileServiceReadFileAssetRejectsExcessiveDimensions(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(workspace, "huge.png"), string(fileAssetTestPNGHeader(10_000, 2_001)))
	_, err := NewFileService(workspace).ReadFileAsset(fileTestConversationID, "huge.png")
	if !errors.Is(err, errFileAssetTooLarge) {
		t.Fatalf("dimension limit error = %v, want errFileAssetTooLarge", err)
	}
}

func TestFileServiceReadFileAssetRejectsUnsupportedContent(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(workspace, "notes.txt"), "not an image")
	writeFileTestFile(t, filepath.Join(workspace, "broken.png"), "not a png")
	if err := os.Mkdir(filepath.Join(workspace, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	svc := NewFileService(workspace)

	for _, path := range []string{"notes.txt", "broken.png", "folder"} {
		if _, err := svc.ReadFileAsset(fileTestConversationID, path); err == nil {
			t.Fatalf("ReadFileAsset(%q) should reject unsupported content", path)
		}
	}
	if _, err := svc.ReadFileAsset(fileTestConversationID, "../outside.png"); err == nil {
		t.Fatal("path traversal must be rejected")
	}
}

func TestFileServiceReadFileAssetRejectsOversizedFile(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	path := filepath.Join(workspace, "large.png")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(maxFileAssetBytes + 1); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	_, err = NewFileService(workspace).ReadFileAsset(fileTestConversationID, "large.png")
	if !errors.Is(err, errFileAssetTooLarge) {
		t.Fatalf("oversized asset error = %v, want errFileAssetTooLarge", err)
	}
}

func fileAssetTestPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 40), G: uint8(y * 40), B: 120, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func fileAssetTestPNGHeader(width, height int) []byte {
	var buffer bytes.Buffer
	buffer.Write([]byte("\x89PNG\r\n\x1a\n"))
	chunk := make([]byte, 25)
	binary.BigEndian.PutUint32(chunk[0:4], 13)
	copy(chunk[4:8], "IHDR")
	binary.BigEndian.PutUint32(chunk[8:12], uint32(width))
	binary.BigEndian.PutUint32(chunk[12:16], uint32(height))
	chunk[16] = 8
	chunk[17] = 6
	binary.BigEndian.PutUint32(chunk[21:25], crc32.ChecksumIEEE(chunk[4:21]))
	buffer.Write(chunk)
	return buffer.Bytes()
}
