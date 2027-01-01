package agent

import "testing"

func TestFullAccessEvidenceDigestBindsModelScope(t *testing.T) {
	base := FullAccessScope{
		ConversationID: "conversation", ProjectID: "project", Workspace: "workspace",
		ModelRef: "provider::model", PresetID: "standard", Endpoint: "https://example.invalid/v1",
		ModelRevision: "revision-1", ReasoningEffort: "high",
	}
	want := base.EvidenceDigest()
	cases := []struct {
		name   string
		mutate func(*FullAccessScope)
	}{
		{name: "model", mutate: func(s *FullAccessScope) { s.ModelRef = "provider::other" }},
		{name: "preset", mutate: func(s *FullAccessScope) { s.PresetID = "auto" }},
		{name: "endpoint", mutate: func(s *FullAccessScope) { s.Endpoint = "https://other.invalid/v1" }},
		{name: "model revision", mutate: func(s *FullAccessScope) { s.ModelRevision = "revision-2" }},
		{name: "reasoning", mutate: func(s *FullAccessScope) { s.ReasoningEffort = "low" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			changed := base
			tc.mutate(&changed)
			if got := changed.EvidenceDigest(); got == want {
				t.Fatal("model scope change must invalidate full access evidence")
			}
		})
	}
}
