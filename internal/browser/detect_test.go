package browser

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestExecutableCandidatesWindowsUseFixedLocations(t *testing.T) {
	values := map[string]string{
		"ProgramFiles":      `C:\Program Files`,
		"ProgramFiles(x86)": `C:\Program Files (x86)`,
		"LocalAppData":      `C:\Users\tester\AppData\Local`,
	}
	candidates := executableCandidates("windows", func(key string) string { return values[key] })
	if len(candidates) == 0 {
		t.Fatal("expected Windows browser candidates")
	}
	want := filepath.Join(`C:\Program Files`, "Microsoft", "Edge", "Application", "msedge.exe")
	if candidates[0].name != "Microsoft Edge" || candidates[0].path != want {
		t.Fatalf("first candidate = %+v, want Edge at %q", candidates[0], want)
	}
	for _, candidate := range candidates {
		if !filepath.IsAbs(candidate.path) && !strings.HasPrefix(candidate.path, `C:\`) {
			t.Fatalf("candidate is not absolute: %+v", candidate)
		}
	}
}

func TestExecutableCandidatesWithoutEnvironmentStayEmpty(t *testing.T) {
	if candidates := executableCandidates("windows", func(string) string { return "" }); len(candidates) != 0 {
		t.Fatalf("candidates = %+v, want none", candidates)
	}
	if candidates := executableCandidates("darwin", func(string) string { return "" }); len(candidates) != 3 {
		t.Fatalf("darwin candidates = %+v, want only system Applications", candidates)
	}
}
