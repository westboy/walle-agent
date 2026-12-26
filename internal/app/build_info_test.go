package app

import (
	"runtime"
	"runtime/debug"
	"testing"
)

func TestCurrentBuildInfoPrefersInjectedValues(t *testing.T) {
	previousVersion, previousCommit, previousDate := version, commit, buildDate
	t.Cleanup(func() {
		version, commit, buildDate = previousVersion, previousCommit, previousDate
	})
	version = "9.8.7"
	commit = "1234567890abcdef"
	buildDate = "2026-12-26T08:00:00Z"

	info := CurrentBuildInfo()
	if info.AppName != "walle" || info.Version != version || info.Commit != "1234567890ab" || info.BuildDate != buildDate {
		t.Fatalf("build info = %+v", info)
	}
	if info.GOOS != runtime.GOOS || info.GOARCH != runtime.GOARCH || info.GoVersion != runtime.Version() {
		t.Fatalf("platform info = %+v", info)
	}
}

func TestResolveBuildInfoUsesDebugVCSFallback(t *testing.T) {
	debugInfo := &debug.BuildInfo{
		Main: debug.Module{Version: "v1.2.3"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "abcdef1234567890"},
		},
	}
	info := resolveBuildInfo("dev", "", "", debugInfo)
	if info.Version != "v1.2.3" || info.Commit != "abcdef123456" || info.BuildDate != "" {
		t.Fatalf("fallback build info = %+v", info)
	}
}

func TestResolveBuildInfoOmitsUnknownCommitAndDate(t *testing.T) {
	info := resolveBuildInfo("", "", "", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}})
	if info.Version != "dev" || info.Commit != "" || info.BuildDate != "" {
		t.Fatalf("development build info = %+v", info)
	}
}

func TestCurrentRuntimeInfoIncludesProgressSchema(t *testing.T) {
	info := currentRuntimeInfo()
	if info.AppName != "walle" || info.ProgressSchema != "ordered/v2" || info.CurrentDate != "" {
		t.Fatalf("runtime info = %+v", info)
	}
}
