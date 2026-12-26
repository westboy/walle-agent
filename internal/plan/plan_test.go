package plan

import (
	"reflect"
	"testing"
)

func TestDecodeValidatesStructuredPlan(t *testing.T) {
	valid := []byte(`{
		"goal":"交付功能",
		"dependencies":["src/main.go"],
		"writePaths":["src/new.go"],
		"renames":[{"from":"old.go","to":"new.go"}],
		"steps":[{"title":"实现","description":"完成代码"}],
		"validations":[{"id":"v1","name":"测试","action":"go test ./...","expected":"通过"}],
		"questions":["确认发布目标"]
	}`)
	structured, err := Decode(valid)
	if err != nil {
		t.Fatal(err)
	}
	if structured.Goal != "交付功能" || len(structured.Steps) != 1 || len(structured.Validations) != 1 {
		t.Fatalf("unexpected structured plan: %+v", structured)
	}
	if got := structured.RelevantPaths(); !reflect.DeepEqual(got, []string{"new.go", "old.go", "src/main.go", "src/new.go"}) {
		t.Fatalf("relevant paths = %v", got)
	}
	if body := structured.Body(); body == "" {
		t.Fatal("plan body is empty")
	}
}

func TestDecodeRejectsInvalidStructureAndPaths(t *testing.T) {
	tests := map[string]string{
		"unknown field":        `{"goal":"x","writePaths":["a"],"steps":[{"title":"s"}],"validations":[{"id":"v","name":"n","action":"a","expected":"e"}],"extra":1}`,
		"absolute path":        `{"goal":"x","writePaths":["/a"],"steps":[{"title":"s"}],"validations":[{"id":"v","name":"n","action":"a","expected":"e"}]}`,
		"parent path":          `{"goal":"x","writePaths":["../a"],"steps":[{"title":"s"}],"validations":[{"id":"v","name":"n","action":"a","expected":"e"}]}`,
		"missing goal":         `{"writePaths":["a"],"steps":[{"title":"s"}],"validations":[{"id":"v","name":"n","action":"a","expected":"e"}]}`,
		"duplicate validation": `{"goal":"x","writePaths":["a"],"steps":[{"title":"s"}],"validations":[{"id":"v","name":"n","action":"a","expected":"e"},{"id":"v","name":"n2","action":"a","expected":"e"}]}`,
		"trailing json":        `{"goal":"x","writePaths":["a"],"steps":[{"title":"s"}],"validations":[{"id":"v","name":"n","action":"a","expected":"e"}]} {}`,
	}
	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := Decode([]byte(raw)); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestReadOnlyWhitelistOnlyNarrowsFixedCapabilities(t *testing.T) {
	if got := ReadOnlyWhitelist([]string{"*"}); !reflect.DeepEqual(got, []string{"file_read", "dir_list", "grep", "project_map"}) {
		t.Fatalf("wildcard whitelist = %v", got)
	}
	if got := ReadOnlyWhitelist([]string{"file_*", "web_fetch", "shell_exec"}); !reflect.DeepEqual(got, []string{"file_read"}) {
		t.Fatalf("narrowed whitelist = %v", got)
	}
	if got := ReadOnlyWhitelist([]string{"shell_exec"}); len(got) != 0 {
		t.Fatalf("write capability leaked into plan mode: %v", got)
	}
	if got := ReadOnlyWhitelist(nil); len(got) != 0 {
		t.Fatalf("empty request must stay empty: %v", got)
	}
}

func TestConfigSnapshotValidationAndDrift(t *testing.T) {
	base := ConfigSnapshot{
		ModelRef: "p::m", ProviderID: "p", ModelID: "m", EndpointID: "endpoint",
		PresetID: "standard", PermissionMode: "balanced", WorkspacePath: "workspace", WorkspaceMode: "bound",
		Tools: []ToolSnapshot{{Name: "file_write", Identity: "file_write", Version: "1", Risk: "high"}},
	}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	current := base
	current.Tools = append([]ToolSnapshot(nil), base.Tools...)
	current.Tools[0].Version = "2"
	changes, err := VerifyConfig(&base, &current)
	if err != nil || len(changes) != 1 || changes[0].Kind != "tool" {
		t.Fatalf("config drift = %+v, %v", changes, err)
	}
	secret := base
	secret.EndpointID = ""
	if err := secret.Validate(); err == nil {
		t.Fatal("missing endpoint must be rejected")
	}
}

func TestConfigSnapshotKeepsLegacyApprovalOnlyForSamePreset(t *testing.T) {
	previous := ConfigSnapshot{
		ModelRef: "p::m", ProviderID: "p", ModelID: "m", EndpointID: "endpoint",
		PresetID: "standard", PermissionMode: "auto", ApprovalMode: "auto",
		WorkspacePath: "workspace", WorkspaceMode: "bound",
	}
	samePreset := ConfigSnapshot{PresetID: "standard", PermissionMode: "balanced"}
	if err := samePreset.RetainApprovalForSamePreset(&previous); err != nil {
		t.Fatal(err)
	}
	if samePreset.PermissionMode != "auto" || samePreset.ApprovalMode != "auto" {
		t.Fatalf("legacy refinement changed an explicit approval: %+v", samePreset)
	}
	differentPreset := ConfigSnapshot{PresetID: "minimal", PermissionMode: "strict"}
	if err := differentPreset.RetainApprovalForSamePreset(&previous); err != nil {
		t.Fatal(err)
	}
	if differentPreset.PermissionMode != "strict" || differentPreset.ApprovalMode != "" {
		t.Fatalf("legacy refinement expanded a different preset's approval: %+v", differentPreset)
	}
	current := previous
	current.ApprovalMode = ""
	changes, err := VerifyConfig(&previous, &current)
	if err != nil || len(changes) != 1 || changes[0].Path != "approvalMode" {
		t.Fatalf("override drift = %+v, %v", changes, err)
	}
}

func TestPlanAdmissionAndTerminalDecisions(t *testing.T) {
	for _, status := range []string{"draft", "refining", "awaiting", "confirmed", "needs_update", "interrupted", "done", "cancelled", "unknown"} {
		want := status == "awaiting" || status == "needs_update" || status == "interrupted"
		if got := CanRefine(status); got != want {
			t.Errorf("CanRefine(%q) = %v, want %v", status, got, want)
		}
	}
	for _, tt := range []struct {
		runStatus string
		stopping  bool
		want      string
	}{{"failed", false, "needs_update"}, {"done", false, "needs_update"}, {"cancelled", false, "interrupted"}, {"failed", true, "interrupted"}} {
		if got := GenerationFailureStatus(tt.runStatus, tt.stopping); got != tt.want {
			t.Errorf("GenerationFailureStatus(%q, %v) = %q, want %q", tt.runStatus, tt.stopping, got, tt.want)
		}
	}
	for _, tt := range []struct{ runStatus, want string }{{"done", "done"}, {"cancelled", "cancelled"}, {"failed", "needs_update"}, {"interrupted", "needs_update"}, {"running", "needs_update"}} {
		if got := ImplementationStatus(tt.runStatus); got != tt.want {
			t.Errorf("ImplementationStatus(%q) = %q, want %q", tt.runStatus, got, tt.want)
		}
	}
}

func TestTransitionAllowedFollowsPlanStateMachine(t *testing.T) {
	allowed := [][2]string{{"draft", "awaiting"}, {"refining", "needs_update"}, {"awaiting", "confirmed"}, {"confirmed", "done"}, {"interrupted", "refining"}}
	for _, pair := range allowed {
		if !TransitionAllowed(pair[0], pair[1]) {
			t.Fatalf("expected transition %s -> %s", pair[0], pair[1])
		}
	}
	rejected := [][2]string{{"done", "refining"}, {"cancelled", "confirmed"}, {"awaiting", "done"}, {"draft", "confirmed"}}
	for _, pair := range rejected {
		if TransitionAllowed(pair[0], pair[1]) {
			t.Fatalf("unexpected transition %s -> %s", pair[0], pair[1])
		}
	}
}
