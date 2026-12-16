package workitem

import (
	"testing"

	"walle-agent/internal/storage"
)

func TestDecideTaskWorkspaceReconciliation(t *testing.T) {
	tests := []struct {
		name  string
		facts storage.TaskWorkspaceReconciliationFacts
		want  storage.TaskWorkspaceReconciliationDecision
	}{
		{
			name: "active run adopts content drift",
			facts: storage.TaskWorkspaceReconciliationFacts{
				State: storage.ConversationTaskRunning, ActiveRunID: "run-new", ExpectedActiveRunID: "run-new",
				Revision: 8, ExpectedRevision: 8,
			},
			want: storage.TaskWorkspaceReconciliationDecision{Allowed: true, State: storage.ConversationTaskRunning},
		},
		{
			name: "waiting approval adopts content drift",
			facts: storage.TaskWorkspaceReconciliationFacts{
				State: storage.ConversationTaskWaitingApproval, ActiveRunID: "run-new", ExpectedActiveRunID: "run-new",
				Revision: 8, ExpectedRevision: 8,
			},
			want: storage.TaskWorkspaceReconciliationDecision{Allowed: true, State: storage.ConversationTaskWaitingApproval},
		},
		{
			name: "completed task rejected",
			facts: storage.TaskWorkspaceReconciliationFacts{
				State: storage.ConversationTaskCompleted, ActiveRunID: "run-new", ExpectedActiveRunID: "run-new",
				Revision: 8, ExpectedRevision: 8,
			},
		},
		{
			name: "ended task rejected",
			facts: storage.TaskWorkspaceReconciliationFacts{
				State: storage.ConversationTaskEnded, ActiveRunID: "run-new", ExpectedActiveRunID: "run-new",
				Revision: 8, ExpectedRevision: 8,
			},
		},
		{
			name: "manual recheck restores ready",
			facts: storage.TaskWorkspaceReconciliationFacts{
				State: storage.ConversationTaskNeedsReview, StopReason: storage.RunStopScopeChanged,
				Revision: 8, ExpectedRevision: 8,
			},
			want: storage.TaskWorkspaceReconciliationDecision{Allowed: true, State: storage.ConversationTaskReady},
		},
		{
			name: "unknown effect remains blocking",
			facts: storage.TaskWorkspaceReconciliationFacts{
				State: storage.ConversationTaskNeedsReview, StopReason: storage.RunStopScopeChanged, UnknownEffect: true,
				Revision: 8, ExpectedRevision: 8,
			},
			want: storage.TaskWorkspaceReconciliationDecision{Allowed: true, State: storage.ConversationTaskNeedsReview, StopReason: storage.RunStopUnknownEffect},
		},
		{
			name: "stale revision rejected",
			facts: storage.TaskWorkspaceReconciliationFacts{
				State: storage.ConversationTaskNeedsReview, StopReason: storage.RunStopScopeChanged,
				Revision: 9, ExpectedRevision: 8,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DecideTaskWorkspaceReconciliation(tt.facts); got != tt.want {
				t.Fatalf("decision = %+v, want %+v", got, tt.want)
			}
		})
	}
}
