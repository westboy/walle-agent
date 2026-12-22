package provider

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"strings"
	"testing"
)

func TestAttachmentImageCapability(t *testing.T) {
	for _, c := range []struct {
		input ModelMeta
		want  string
	}{
		{ModelMeta{}, "unknown"},
		{ModelMeta{Capabilities: []string{"vision"}}, "supported"},
		{ModelMeta{InputModalities: []string{"text"}}, "unsupported"},
		{ModelMeta{InputModalities: []string{"text", "image"}, ImageOverride: "deny"}, "unsupported"},
		{ModelMeta{InputModalities: []string{"text"}, ImageOverride: "allow"}, "supported"},
	} {
		if got := c.input.ImageSupport(); got != c.want {
			t.Fatalf("%+v = %s", c.input, got)
		}
	}
}
func TestImageBudgetUsesPixelsNotBase64(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1024, 768))); err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString(buf.Bytes())
	wire := func(data string) usagePreparation {
		body, _ := json.Marshal(map[string]any{"model": "m", "messages": []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + data}}}}}})
		req, _ := http.NewRequest("POST", "https://example.invalid", bytes.NewReader(body))
		p, err := inspectModelRequest(req, ModelMeta{})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	a, b := wire(b64), wire(b64+strings.Repeat("A", 100000))
	if *a.context.EstimatedInput != *b.context.EstimatedInput || *a.context.EstimatedInput > 2000 || *a.context.EstimatedInput < 1000 {
		t.Fatal(*a.context.EstimatedInput, *b.context.EstimatedInput)
	}
}

func TestRegistryAttachmentImageSupportUsesCurrentModelMetadata(t *testing.T) {
	registry, _ := newReasoningTestRegistry(t, []ModelMeta{
		{ID: "vision", InputModalities: []string{"text", "image"}},
		{ID: "text", InputModalities: []string{"text"}},
	}, make(chan map[string]any, 1))
	for model, want := range map[string]string{"vision": "supported", "text": "unsupported"} {
		got, err := registry.AttachmentImageSupport("p", model)
		if err != nil || got != want {
			t.Fatalf("AttachmentImageSupport(%q) = %q, %v, want %q", model, got, err, want)
		}
	}
	if _, err := registry.AttachmentImageSupport("p", "missing"); err == nil {
		t.Fatal("missing model accepted")
	}
}
