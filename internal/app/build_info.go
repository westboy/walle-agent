package app

import (
	"runtime"
	"runtime/debug"
	"strings"

	"walle-agent/internal/agent"
)

var (
	version   = "dev"
	commit    = ""
	buildDate = ""
)

// BuildInfo 是 GUI 与 CLI 共用的可核验构建事实。
type BuildInfo struct {
	AppName   string
	Version   string
	Commit    string
	BuildDate string
	GOOS      string
	GOARCH    string
	GoVersion string
}

// CurrentBuildInfo 返回构建时注入信息，并在开发构建中回退到 Go 嵌入的模块与 VCS 信息。
func CurrentBuildInfo() BuildInfo {
	info, _ := debug.ReadBuildInfo()
	return resolveBuildInfo(version, commit, buildDate, info)
}

func resolveBuildInfo(version, commit, buildDate string, info *debug.BuildInfo) BuildInfo {
	result := BuildInfo{
		AppName:   "walle",
		Version:   strings.TrimSpace(version),
		Commit:    normalizeBuildCommit(commit),
		BuildDate: strings.TrimSpace(buildDate),
		GOOS:      runtime.GOOS,
		GOARCH:    runtime.GOARCH,
		GoVersion: runtime.Version(),
	}
	if info != nil {
		if result.Version == "" || result.Version == "dev" {
			if moduleVersion := strings.TrimSpace(info.Main.Version); moduleVersion != "" && moduleVersion != "(devel)" {
				result.Version = moduleVersion
			}
		}
		if result.Commit == "" {
			for _, setting := range info.Settings {
				if setting.Key == "vcs.revision" {
					result.Commit = normalizeBuildCommit(setting.Value)
					break
				}
			}
		}
	}
	if result.Version == "" {
		result.Version = "dev"
	}
	return result
}

func normalizeBuildCommit(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 12 {
		value = value[:12]
	}
	return value
}

func currentRuntimeInfo() agent.RuntimeInfo {
	info := CurrentBuildInfo()
	return agent.RuntimeInfo{
		AppName:        info.AppName,
		Version:        info.Version,
		Commit:         info.Commit,
		BuildDate:      info.BuildDate,
		GOOS:           info.GOOS,
		GOARCH:         info.GOARCH,
		GoVersion:      info.GoVersion,
		ProgressSchema: "ordered/v2",
	}
}
