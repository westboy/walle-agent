package secret

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
)

func TestTestBinaryUsesMemoryKeyring(t *testing.T) {
	if os.Getenv("WALLE_TEST_REAL_KEYRING") == "1" {
		t.Skip("real keyring integration mode is explicit")
	}
	if !useMem {
		t.Fatal("test binaries must not write to the real OS keyring")
	}
}

func TestProviderKeyRoundTrip(t *testing.T) {
	useMemoryKeyring(t)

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

func TestProviderLargeKeyRoundTripUsesChunks(t *testing.T) {
	useMemoryKeyring(t)
	value := strings.Repeat("oauth-secret-", 1000)
	if len(value) <= maxKeyringValueBytes {
		t.Fatalf("fixture is too small: %d", len(value))
	}
	if err := SetProviderKey("large", value); err != nil {
		t.Fatalf("set large key: %v", err)
	}
	got, err := GetProviderKey("large")
	if err != nil {
		t.Fatalf("get large key: %v", err)
	}
	if got != value {
		t.Fatal("large key did not round trip")
	}

	chunks := 0
	memMu.RLock()
	for key, stored := range memStore {
		if !strings.HasPrefix(key, serviceName+"|"+providerAccount("large")) {
			continue
		}
		if len(stored) > maxKeyringValueBytes {
			t.Fatalf("keyring entry exceeds platform limit: %d", len(stored))
		}
		if strings.Contains(key, "/chunks/") {
			chunks++
		}
	}
	memMu.RUnlock()
	if chunks < 2 {
		t.Fatalf("expected multiple chunks, got %d", chunks)
	}

	if err := DeleteProviderKey("large"); err != nil {
		t.Fatalf("delete large key: %v", err)
	}
	memMu.RLock()
	defer memMu.RUnlock()
	for key := range memStore {
		if strings.HasPrefix(key, serviceName+"|"+providerAccount("large")) {
			t.Fatalf("chunk leaked after delete: %s", key)
		}
	}
}

func TestProviderLargeKeyReplacementCleansOldChunks(t *testing.T) {
	useMemoryKeyring(t)
	first := strings.Repeat("first-secret-", 1000)
	second := strings.Repeat("second-secret-", 1000)
	if err := SetProviderKey("rotate", first); err != nil {
		t.Fatal(err)
	}
	raw, err := keyringGet(serviceName, providerAccount("rotate"))
	if err != nil {
		t.Fatal(err)
	}
	oldManifest, chunked, err := parseChunkManifest(raw)
	if err != nil || !chunked {
		t.Fatalf("expected chunk manifest, got %q, %v", raw, err)
	}
	if err := SetProviderKey("rotate", second); err != nil {
		t.Fatal(err)
	}
	got, err := GetProviderKey("rotate")
	if err != nil || got != second {
		t.Fatalf("replacement did not round trip: %v", err)
	}
	if _, err := keyringGet(serviceName, chunkAccount(providerAccount("rotate"), oldManifest.generation, 0)); err == nil {
		t.Fatal("old chunks were not cleaned after replacement")
	}

	if err := SetProviderKey("rotate", "small"); err != nil {
		t.Fatal(err)
	}
	got, err = GetProviderKey("rotate")
	if err != nil || got != "small" {
		t.Fatalf("small replacement did not round trip: %v", err)
	}
	memMu.RLock()
	defer memMu.RUnlock()
	for key := range memStore {
		if strings.Contains(key, providerAccount("rotate")+"/chunks/") {
			t.Fatalf("chunk leaked after small replacement: %s", key)
		}
	}
}

func TestProviderLargeKeyDetectsCorruptChunk(t *testing.T) {
	useMemoryKeyring(t)
	value := strings.Repeat("corrupt-secret-", 1000)
	if err := SetProviderKey("corrupt", value); err != nil {
		t.Fatal(err)
	}
	raw, err := keyringGet(serviceName, providerAccount("corrupt"))
	if err != nil {
		t.Fatal(err)
	}
	manifest, chunked, err := parseChunkManifest(raw)
	if err != nil || !chunked {
		t.Fatalf("expected chunk manifest, got %q, %v", raw, err)
	}
	if err := keyringSet(serviceName, chunkAccount(providerAccount("corrupt"), manifest.generation, 0), "corrupt"); err != nil {
		t.Fatal(err)
	}
	if _, err := GetProviderKey("corrupt"); err == nil {
		t.Fatal("expected corrupt chunk to be rejected")
	}
	if err := DeleteProviderKey("corrupt"); err != nil {
		t.Fatalf("delete corrupt key: %v", err)
	}
}

func useMemoryKeyring(t *testing.T) {
	t.Helper()
	previous := useMem
	useMem = true
	memMu.Lock()
	memStore = map[string]string{}
	memMu.Unlock()
	t.Cleanup(func() {
		useMem = previous
		memMu.Lock()
		memStore = map[string]string{}
		memMu.Unlock()
	})
}

func TestProviderSameLargeValueUsesIndependentChunkGeneration(t *testing.T) {
	useMemoryKeyring(t)
	value := strings.Repeat("same-secret-", 1000)
	if err := SetProviderKey("same", value); err != nil {
		t.Fatal(err)
	}
	raw, err := keyringGet(serviceName, providerAccount("same"))
	if err != nil {
		t.Fatal(err)
	}
	before, _, err := parseChunkManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetProviderKey("same", value); err != nil {
		t.Fatal(err)
	}
	raw, err = keyringGet(serviceName, providerAccount("same"))
	if err != nil {
		t.Fatal(err)
	}
	after, _, err := parseChunkManifest(raw)
	if err != nil || before.generation == after.generation {
		t.Fatalf("rewriting a value must not reuse live chunks: %v", err)
	}
	if before.digest != after.digest {
		t.Fatal("same value changed its integrity digest")
	}
	got, err := GetProviderKey("same")
	if err != nil || got != value {
		t.Fatalf("rewritten value is unreadable: %v", err)
	}
	if _, err := keyringGet(serviceName, chunkAccount(providerAccount("same"), before.generation, 0)); err == nil {
		t.Fatal("old generation was not cleaned")
	}
}

func TestProviderChunkedRotationDoesNotExposePartialValues(t *testing.T) {
	useMemoryKeyring(t)
	first, second := strings.Repeat("first-", 1000), strings.Repeat("second-", 1000)
	if err := SetProviderKey("concurrent", first); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func(writer bool) {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				if writer {
					value := first
					if i%2 == 0 {
						value = second
					}
					if err := SetProviderKey("concurrent", value); err != nil {
						errs <- err
						return
					}
				} else {
					got, err := GetProviderKey("concurrent")
					if err != nil || got != first && got != second {
						errs <- fmt.Errorf("partial chunked value observed: %v", err)
						return
					}
				}
			}
		}(worker%2 == 0)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
