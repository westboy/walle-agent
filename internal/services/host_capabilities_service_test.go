package services

import (
	"strings"
	"testing"

	"walle-agent/internal/hostprobe"
)

func TestHostCapabilitiesAPIReturnsUnknownBeforeRefresh(t *testing.T) {
	service := NewConfigService(nil, nil, nil, nil)
	service.ConfigureHostCapabilities(hostprobe.New())
	result, err := service.GetHostCapabilities()
	if err != nil {
		t.Fatal(err)
	}
	if result.GeneratedAt.IsZero() || len(result.Tools) == 0 {
		t.Fatalf("empty capability snapshot: %+v", result)
	}
	for _, tool := range result.Tools {
		if tool.Status != string(hostprobe.StatusUnknown) {
			t.Fatalf("tool %q status = %q before refresh", tool.Name, tool.Status)
		}
	}
}

func TestRefreshHostCapabilitiesReturnsOnlySafeFacts(t *testing.T) {
	service := NewConfigService(nil, nil, nil, nil)
	service.ConfigureHostCapabilities(hostprobe.New())
	result, err := service.RefreshHostCapabilities()
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Tools) == 0 {
		t.Fatal("refresh returned no tools")
	}
	counts := make(map[string]int)
	for _, tool := range result.Tools {
		counts[tool.Status]++
		switch tool.Status {
		case string(hostprobe.StatusAvailable), string(hostprobe.StatusUnavailable), string(hostprobe.StatusDegraded), string(hostprobe.StatusUnknown):
		default:
			t.Fatalf("tool %q has invalid status %q", tool.Name, tool.Status)
		}
		if strings.ContainsAny(tool.Version, `/\`) || strings.Contains(tool.Version, "secret") {
			t.Fatalf("tool %q leaked raw version output %q", tool.Name, tool.Version)
		}
	}
	t.Logf("host capability refresh: tools=%d available=%d unavailable=%d degraded=%d unknown=%d", len(result.Tools), counts["available"], counts["unavailable"], counts["degraded"], counts["unknown"])
}

func TestHostCapabilitiesAPIRequiresProbe(t *testing.T) {
	service := NewConfigService(nil, nil, nil, nil)
	if _, err := service.GetHostCapabilities(); err == nil {
		t.Fatal("missing probe was accepted")
	}
	if _, err := service.RefreshHostCapabilities(); err == nil {
		t.Fatal("refresh without probe was accepted")
	}
}
