//go:build windows

package secret

import (
	"os"
	"strings"
	"testing"

	"github.com/danieljoos/wincred"
)

func TestWindowsProviderKeyRoundTrip(t *testing.T) {
	if os.Getenv("WALLE_TEST_REAL_KEYRING") != "1" {
		t.Skip("set WALLE_TEST_REAL_KEYRING=1 to test the real Windows Credential Manager")
	}
	const providerID = "windows-keyring-roundtrip-test"
	t.Cleanup(func() { _ = DeleteProviderKey(providerID) })
	value := strings.Repeat("oauth-secret-", 1000)
	if err := SetProviderKey(providerID, value); err != nil {
		t.Fatalf("set large provider key: %v", err)
	}
	got, err := GetProviderKey(providerID)
	if err != nil {
		t.Fatalf("get large provider key: %v", err)
	}
	if got != value {
		t.Fatal("large provider key did not round trip")
	}
}

func TestWindowsCleanOrphanedProviderCredentials(t *testing.T) {
	if os.Getenv("WALLE_CLEAN_ORPHANED_KEYRING") != "1" {
		t.Skip("set WALLE_CLEAN_ORPHANED_KEYRING=1 to clean orphaned walle provider credentials")
	}
	keep := make(map[string]struct{})
	for _, id := range strings.Split(os.Getenv("WALLE_KEEP_PROVIDER_IDS"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			keep[id] = struct{}{}
		}
	}
	if len(keep) == 0 {
		t.Fatal("WALLE_KEEP_PROVIDER_IDS must list the provider IDs that must be preserved")
	}
	credentials, err := wincred.List()
	if err != nil {
		t.Fatalf("list credentials: %v", err)
	}
	const prefix = "walle:provider/"
	deleted := 0
	for _, credential := range credentials {
		if !strings.HasPrefix(credential.TargetName, prefix) {
			continue
		}
		providerID := strings.SplitN(strings.TrimPrefix(credential.TargetName, prefix), "/", 2)[0]
		if _, ok := keep[providerID]; ok {
			continue
		}
		generic := &wincred.GenericCredential{Credential: *credential}
		if err := generic.Delete(); err != nil {
			t.Fatalf("delete orphaned credential for provider %s: %v", providerID, err)
		}
		deleted++
	}
	t.Logf("deleted %d orphaned walle provider credentials", deleted)
}
