// Package provider 统一模型请求与上下文预算的图片估算口径。
package provider

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strings"

	_ "golang.org/x/image/webp"
)

// EstimateImageTokens 是本地容量估算，按 512 像素分块，实际用量只取供应商回执。
// 仅解码图片头，避免工具循环反复展开整幅图。
func EstimateImageTokens(encoded string) int {
	cfg, _, err := image.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded)))
	if err != nil {
		return 2048
	}
	return 256 * ((cfg.Width + 511) / 512) * ((cfg.Height + 511) / 512)
}

func estimateWireMessages(raw json.RawMessage) (int, string) {
	const textSource = "serialized_weighted_chars"
	if !bytes.Contains(raw, []byte(`"image_url"`)) {
		return EstimateTextTokens(string(raw)), textSource
	}
	var messages []struct{ Content json.RawMessage }
	if err := json.Unmarshal(raw, &messages); err != nil {
		return EstimateTextTokens(string(raw)), textSource
	}
	total := EstimateTextTokens(string(raw))
	source := textSource
	for _, message := range messages {
		var parts []struct {
			Type  string
			Image struct{ URL string } `json:"image_url"`
		}
		if len(message.Content) == 0 || message.Content[0] != '[' || json.Unmarshal(message.Content, &parts) != nil {
			continue
		}
		for _, part := range parts {
			if part.Type != "image_url" {
				continue
			}
			// Base64 是偶数长度的 ASCII，扣掉文本估算中对应的部分，保留其余请求开销。
			if _, data, ok := strings.Cut(part.Image.URL, ";base64,"); ok {
				total += EstimateImageTokens(data) - len(data)/2
			} else {
				total += 2048
			}
			source = "image_tiles"
		}
	}
	return total, source
}
