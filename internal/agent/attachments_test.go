package agent

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
)

func TestDecodeAttachmentValidatesContentAndBounds(t *testing.T) {
	encode := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	for _, c := range []struct{ name, data string }{
		{"bad.png", encode("not an image")}, {"bad.txt", encode("a\x00b")}, {"blank.md", encode("   ")},
		{"..\\path.txt", encode("sample")}, {"empty.txt", ""}, {"fake.pdf", encode("pdf")},
		{"large.txt", encode(strings.Repeat("a", maxTextBytes+1))},
	} {
		if _, _, err := DecodeAttachment(c.name, c.data); err == nil {
			t.Errorf("accepted %s", c.name)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 750, 600)), nil); err != nil {
		t.Fatal(err)
	}
	data := base64.StdEncoding.EncodeToString(buf.Bytes())
	info, got, err := DecodeAttachment("测试.jpg", data)
	if err != nil || info.MediaType != "image/jpeg" || info.Height != 600 || !bytes.Equal(got, buf.Bytes()) {
		t.Fatal(info, err)
	}
	input := &schema.Message{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		{Type: schema.ChatMessagePartTypeText, Text: "测试"},
		{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &data, MIMEType: info.MediaType}}},
	}}
	if count := estimateTokens([]*schema.Message{input}); count != 4+2+1024 {
		t.Fatalf("context estimate %d", count)
	}
}
