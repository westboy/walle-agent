package agent

import (
	"context"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool/utils"
)

func TestToolAvailabilitySeparatesUnregisteredFromFilteredTools(t *testing.T) {
	registry := tools.NewRegistry()
	for _, name := range []string{"shell_exec", "file_read", "web_fetch"} {
		implementation, err := utils.InferTool(name, "availability test", func(context.Context, struct{}) (string, error) {
			return "ok", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.Register(tools.Entry{Name: name, Tool: implementation}); err != nil {
			t.Fatal(err)
		}
	}

	unbound := newToolAvailability(registry, false)
	bound := newToolAvailability(registry, true)
	for _, test := range []struct {
		name string
		got  storage.RunStopReason
		want storage.RunStopReason
	}{
		{name: "not_registered", got: unbound.classify("not_registered")},
		{name: "shell_exec", got: unbound.classify("shell_exec"), want: storage.RunStopWorkspaceUnbound},
		{name: "file_read", got: unbound.classify("file_read"), want: storage.RunStopWorkspaceUnbound},
		{name: "web_fetch", got: unbound.classify("web_fetch"), want: storage.RunStopCapabilityUnavailable},
		{name: "shell_exec", got: bound.classify("shell_exec"), want: storage.RunStopCapabilityUnavailable},
	} {
		if test.got != test.want {
			t.Fatalf("classify(%q) = %q, want %q", test.name, test.got, test.want)
		}
	}
}
