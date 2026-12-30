package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"walle-agent/internal/lifecycle"
)

func TestServicesRejectWhenStopping(t *testing.T) {
	manager := lifecycle.New()
	manager.BeginStop(context.Background())
	tests := []struct {
		name string
		call func() error
	}{
		{name: "chat delete conversation", call: func() error { return (&ChatService{lifecycle: manager}).DeleteConversation("c") }},
		{name: "chat message progress", call: func() error {
			_, err := (&ChatService{lifecycle: manager}).GetMessageProgress("c", "r", "m")
			return err
		}},
		{name: "chat observability", call: func() error {
			_, err := (&ChatService{lifecycle: manager}).GetConversationObservability("c", "r", "m")
			return err
		}},
		{name: "config save provider", call: func() error { _, err := (&ConfigService{lifecycle: manager}).SaveProvider(ProviderInput{}); return err }},
		{name: "browser status", call: func() error { _, err := (&BrowserService{lifecycle: manager}).GetStatus(); return err }},
		{name: "browser start", call: func() error { _, err := (&BrowserService{lifecycle: manager}).Start(); return err }},
		{name: "browser stop", call: func() error { _, err := (&BrowserService{lifecycle: manager}).Stop(); return err }},
		{name: "browser workspace", call: func() error { _, err := (&BrowserService{lifecycle: manager}).GetWorkspace(); return err }},
		{name: "browser open tab", call: func() error { _, err := (&BrowserService{lifecycle: manager}).OpenTab("example.com"); return err }},
		{name: "browser activate tab", call: func() error { _, err := (&BrowserService{lifecycle: manager}).ActivateTab("tab-1"); return err }},
		{name: "browser close tab", call: func() error { _, err := (&BrowserService{lifecycle: manager}).CloseTab("tab-1"); return err }},
		{name: "browser navigate", call: func() error {
			_, err := (&BrowserService{lifecycle: manager}).Navigate("tab-1", "example.com")
			return err
		}},
		{name: "browser reload", call: func() error { _, err := (&BrowserService{lifecycle: manager}).Reload("tab-1"); return err }},
		{name: "browser back", call: func() error { _, err := (&BrowserService{lifecycle: manager}).GoBack("tab-1"); return err }},
		{name: "browser read page", call: func() error { _, err := (&BrowserService{lifecycle: manager}).ReadPage("tab-1"); return err }},
		{name: "config setting", call: func() error { return (&ConfigService{lifecycle: manager}).SetSetting("k", "v") }},
		{name: "artifact save", call: func() error {
			_, err := (&ArtifactService{lifecycle: manager}).SaveNew("c", "title", "markdown", "text")
			return err
		}},
		{name: "memory delete", call: func() error { return (&MemoryService{lifecycle: manager}).DeleteMemory("m") }},
		{name: "skill enable", call: func() error { return (&SkillService{lifecycle: manager}).SetEnabled("s", true) }},
		{name: "skill import", call: func() error {
			_, err := (&SkillService{lifecycle: manager}).ImportSkill("SKILL.md", "")
			return err
		}},
		{name: "skill delete", call: func() error { return (&SkillService{lifecycle: manager}).DeleteSkill("s") }},
		{name: "plugin enable", call: func() error { return (&PluginService{lifecycle: manager}).SetPluginEnabled("p", true) }},
		{name: "file list", call: func() error { _, err := (&FileService{lifecycle: manager}).ListDirectory("c", "."); return err }},
		{name: "file external apps", call: func() error { _, err := (&FileService{lifecycle: manager}).GetWorkspaceExternalApps("c"); return err }},
		{name: "file open workspace", call: func() error { return (&FileService{lifecycle: manager}).OpenWorkspaceTarget("c", "editor") }},
		{name: "file git changes", call: func() error { _, err := (&FileService{lifecycle: manager}).GitChanges("c"); return err }},
		{name: "file git context", call: func() error { _, err := (&FileService{lifecycle: manager}).GitContext("c"); return err }},
		{name: "usage prices", call: func() error { _, err := (&UsageService{lifecycle: manager}).ListPrices(); return err }},
		{name: "usage summary", call: func() error {
			_, err := (&UsageService{lifecycle: manager}).Summary(time.Time{}, time.Time{})
			return err
		}},
		{name: "run detail", call: func() error { _, err := (&RunResultService{lifecycle: manager}).GetRunDetail("c", "r"); return err }},
		{name: "progress details", call: func() error {
			_, err := (&RunResultService{lifecycle: manager}).GetProgressToolDetails("c", "r", "m", "b")
			return err
		}},
		{name: "mcp list", call: func() error { _, err := (&MCPService{lifecycle: manager}).ListServers(); return err }},
		{name: "im channels", call: func() error { _, err := (&IMService{lifecycle: manager}).ListChannels(); return err }},
		{name: "compare adopt", call: func() error {
			_, err := (&CompareService{lifecycle: manager}).AdoptComparison("c", "shadow")
			return err
		}},
		{name: "goal list", call: func() error { _, err := (&GoalService{lifecycle: manager}).List("c"); return err }},
		{name: "task list", call: func() error { _, err := (&TaskService{lifecycle: manager}).ListTasks(""); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.call(); !errors.Is(err, lifecycle.ErrStopping) {
				t.Fatalf("error = %v, want lifecycle.ErrStopping", err)
			}
		})
	}
}
