package secret

import "testing"

func TestProviderKeyRoundTrip(t *testing.T) {
	t.Setenv("WALLE_INSECURE_MEM_KEYRING", "1")

	if err := SetProviderKey("p1", "sk-test-123"); err != nil {
		t.Fatalf("set: %v", err)
	}
	got, err := GetProviderKey("p1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got != "sk-test-123" {
		t.Fatalf("unexpected key: %q", got)
	}

	// 未设置的 Provider 返回空串而非错误
	empty, err := GetProviderKey("nonexistent")
	if err != nil {
		t.Fatalf("get nonexistent: %v", err)
	}
	if empty != "" {
		t.Fatalf("expected empty, got %q", empty)
	}

	if err := DeleteProviderKey("p1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	after, err := GetProviderKey("p1")
	if err != nil {
		t.Fatalf("get after delete: %v", err)
	}
	if after != "" {
		t.Fatalf("expected empty after delete, got %q", after)
	}
}
