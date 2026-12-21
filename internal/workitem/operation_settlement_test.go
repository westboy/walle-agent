package workitem

import (
	"testing"
	"time"

	"walle-agent/internal/storage"
)

func settlementFixture() storage.TaskSettlementFacts {
	now := time.Now().UTC()
	rejected := storage.TaskOperation{ID: "rejected", TaskID: "task", RunID: "run-1", ToolName: "file_write", Scope: "/repo", WorkItemID: "item", TargetPath: "a.txt", Status: storage.TaskOperationFailed, NotStarted: true, AttemptID: "attempt-1", ResultRevision: 2}
	replacement := storage.TaskOperation{ID: "replacement", TaskID: "task", RunID: "run-1", ToolName: "file_write", Scope: "/repo", WorkItemID: "item", TargetPath: "a.txt", Status: storage.TaskOperationSucceeded, AttemptID: "attempt-2", ResultRevision: 3}
	return storage.TaskSettlementFacts{
		TaskSource: storage.ConversationTaskSourceChat, TaskWorkspacePath: "/repo", TaskWorkspaceIdentity: "root", TaskRevision: 3,
		Operations: []storage.TaskOperation{rejected, replacement},
		Attempts: []storage.TaskOperationAttemptFact{
			{ID: "attempt-1", OperationID: "rejected", RunID: "run-1", Scope: "/repo", WorkspaceIdentity: "root", TaskRevision: 1, CreatedAt: now},
			{ID: "attempt-2", OperationID: "replacement", RunID: "run-1", Scope: "/repo", WorkspaceIdentity: "root", TaskRevision: 2, CreatedAt: now},
		},
		Resolutions: []storage.TaskOperationResolutionFact{
			{OperationID: "rejected", Decision: "failed", RunID: "run-1", AttemptID: "attempt-1", TaskRevision: 2, CreatedAt: now},
			{OperationID: "replacement", Decision: "succeeded", RunID: "run-1", AttemptID: "attempt-2", TaskRevision: 3, CreatedAt: now},
		},
	}
}

func TestDecideTaskSettlementAutoSupersede(t *testing.T) {
	facts := settlementFixture()
	facts.Request = storage.TaskSettlementRequest{Kind: storage.TaskSettlementAutoSupersede, RejectedOperationID: "rejected", ReplacementOperationID: "replacement"}
	decision := DecideTaskSettlement(facts)
	if !decision.Allowed || decision.RejectedResultRevision != 2 || decision.ReplacementResultRevision != 3 {
		t.Fatalf("decision = %+v", decision)
	}
}

func TestDecideTaskSettlementRejectsInvalidEvidence(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*storage.TaskSettlementFacts)
	}{
		{name: "空工作项", mutate: func(f *storage.TaskSettlementFacts) { f.Operations[0].WorkItemID = "" }},
		{name: "空路径", mutate: func(f *storage.TaskSettlementFacts) { f.Operations[0].TargetPath = "" }},
		{name: "错误主根", mutate: func(f *storage.TaskSettlementFacts) { f.Attempts[0].WorkspaceIdentity = "other" }},
		{name: "写冲突", mutate: func(f *storage.TaskSettlementFacts) { f.Operations[0].ConflictVersion = "v1" }},
		{name: "过期成功", mutate: func(f *storage.TaskSettlementFacts) { f.Operations[1].EvidenceStale = true }},
		{name: "错误决策", mutate: func(f *storage.TaskSettlementFacts) { f.Resolutions[1].Decision = "failed" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			facts := settlementFixture()
			facts.Request = storage.TaskSettlementRequest{Kind: storage.TaskSettlementAutoSupersede, RejectedOperationID: "rejected", ReplacementOperationID: "replacement"}
			tt.mutate(&facts)
			if decision := DecideTaskSettlement(facts); decision.Allowed {
				t.Fatalf("invalid evidence allowed: %+v", decision)
			}
		})
	}
}

func TestDecideTaskSettlementRequiresFirstSuccess(t *testing.T) {
	facts := settlementFixture()
	earlier := facts.Operations[1]
	earlier.ID, earlier.AttemptID, earlier.ResultRevision = "earlier", "attempt-3", 3
	later := earlier
	later.ID, later.AttemptID, later.ResultRevision = "later", "attempt-4", 4
	facts.Operations = append(facts.Operations, earlier, later)
	facts.Attempts = append(facts.Attempts,
		storage.TaskOperationAttemptFact{ID: "attempt-3", OperationID: "earlier", RunID: "run-1", Scope: "/repo", WorkspaceIdentity: "root", TaskRevision: 2},
		storage.TaskOperationAttemptFact{ID: "attempt-4", OperationID: "later", RunID: "run-1", Scope: "/repo", WorkspaceIdentity: "root", TaskRevision: 3})
	facts.Resolutions = append(facts.Resolutions,
		storage.TaskOperationResolutionFact{OperationID: "earlier", Decision: "succeeded", AttemptID: "attempt-3", TaskRevision: 3},
		storage.TaskOperationResolutionFact{OperationID: "later", Decision: "succeeded", AttemptID: "attempt-4", TaskRevision: 4})
	facts.Request = storage.TaskSettlementRequest{Kind: storage.TaskSettlementAutoSupersede, RejectedOperationID: "rejected", ReplacementOperationID: "later"}
	if decision := DecideTaskSettlement(facts); decision.Allowed {
		t.Fatalf("later success bypassed first success: %+v", decision)
	}
}

func TestDecideTaskSettlementRejectsShellSuccessAcrossWorkItems(t *testing.T) {
	now := time.Now().UTC()
	failed := storage.TaskOperation{ID: "failed-shell", TaskID: "task", RunID: "run-1", ToolName: "shell_exec", OperationKey: "same-command", Scope: "/repo", WorkItemID: "item-a", Status: storage.TaskOperationFailed, AttemptID: "attempt-1", ResultRevision: 2}
	succeeded := storage.TaskOperation{ID: "success-shell", TaskID: "task", RunID: "run-1", ToolName: "shell_exec", OperationKey: "same-command", Scope: "/repo", WorkItemID: "item-b", Status: storage.TaskOperationSucceeded, AttemptID: "attempt-2", ResultRevision: 3}
	facts := storage.TaskSettlementFacts{
		TaskSource: storage.ConversationTaskSourceChat, TaskWorkspacePath: "/repo", TaskWorkspaceIdentity: "root",
		Operations: []storage.TaskOperation{failed, succeeded},
		Attempts: []storage.TaskOperationAttemptFact{
			{ID: "attempt-1", OperationID: failed.ID, RunID: failed.RunID, Scope: "/repo", WorkspaceIdentity: "root", TaskRevision: 1, CreatedAt: now},
			{ID: "attempt-2", OperationID: succeeded.ID, RunID: succeeded.RunID, Scope: "/repo", WorkspaceIdentity: "root", TaskRevision: 2, CreatedAt: now},
		},
		Resolutions: []storage.TaskOperationResolutionFact{
			{OperationID: failed.ID, Decision: "failed", AttemptID: "attempt-1", TaskRevision: 2, CreatedAt: now},
			{OperationID: succeeded.ID, Decision: "succeeded", AttemptID: "attempt-2", TaskRevision: 3, CreatedAt: now},
		},
		Request: storage.TaskSettlementRequest{Kind: storage.TaskSettlementExplicitSupersede, RejectedOperationID: failed.ID},
	}
	if decision := DecideTaskSettlement(facts); decision.Allowed {
		t.Fatalf("cross-work-item shell settlement = %+v", decision)
	}
}

func TestDecideTaskSettlementAllowsSameKeyShellSuccess(t *testing.T) {
	now := time.Now().UTC()
	failed := storage.TaskOperation{ID: "failed-shell", TaskID: "task", RunID: "run-1", ToolName: "shell_exec", OperationKey: "same-command", Scope: "/repo", WorkItemID: "item-a", Status: storage.TaskOperationFailed, AttemptID: "attempt-1", ResultRevision: 2}
	succeeded := storage.TaskOperation{ID: "success-shell", TaskID: "task", RunID: "run-1", ToolName: "shell_exec", OperationKey: "same-command", Scope: "/repo", WorkItemID: "item-a", Status: storage.TaskOperationSucceeded, AttemptID: "attempt-2", ResultRevision: 3}
	facts := storage.TaskSettlementFacts{
		TaskSource: storage.ConversationTaskSourceChat, TaskWorkspacePath: "/repo", TaskWorkspaceIdentity: "root",
		Operations: []storage.TaskOperation{failed, succeeded},
		Attempts: []storage.TaskOperationAttemptFact{
			{ID: "attempt-1", OperationID: failed.ID, RunID: failed.RunID, Scope: "/repo", WorkspaceIdentity: "root", TaskRevision: 1, CreatedAt: now},
			{ID: "attempt-2", OperationID: succeeded.ID, RunID: succeeded.RunID, Scope: "/repo", WorkspaceIdentity: "root", TaskRevision: 2, CreatedAt: now},
		},
		Resolutions: []storage.TaskOperationResolutionFact{
			{OperationID: failed.ID, Decision: "failed", AttemptID: "attempt-1", TaskRevision: 2, CreatedAt: now},
			{OperationID: succeeded.ID, Decision: "succeeded", AttemptID: "attempt-2", TaskRevision: 3, CreatedAt: now},
		},
		Request: storage.TaskSettlementRequest{Kind: storage.TaskSettlementAutoSupersede, RejectedOperationID: failed.ID, ReplacementOperationID: succeeded.ID},
	}
	decision := DecideTaskSettlement(facts)
	if !decision.Allowed || decision.ReplacementOperationID != succeeded.ID || decision.ReplacementResultRevision != 3 {
		t.Fatalf("same-key shell settlement = %+v", decision)
	}
}

func TestDecideTaskSettlementCorrectAndAccept(t *testing.T) {
	t.Run("跨路径纠正", func(t *testing.T) {
		facts := settlementFixture()
		facts.Operations[1].TargetPath = "b.txt"
		facts.Request = storage.TaskSettlementRequest{Kind: storage.TaskSettlementCorrect, RejectedOperationID: "rejected", RejectedResultRevision: 2, ReplacementOperationID: "replacement", ReplacementResultRevision: 3}
		if decision := DecideTaskSettlement(facts); !decision.Allowed {
			t.Fatalf("correction rejected: %+v", decision)
		}
	})
	t.Run("接受未执行拒绝", func(t *testing.T) {
		facts := settlementFixture()
		facts.Request = storage.TaskSettlementRequest{Kind: storage.TaskSettlementAcceptFailure, RejectedOperationID: "rejected"}
		if decision := DecideTaskSettlement(facts); !decision.Allowed {
			t.Fatalf("accept rejected: %+v", decision)
		}
		facts.Operations[1].RetryOf = "rejected"
		if decision := DecideTaskSettlement(facts); decision.Allowed {
			t.Fatalf("accept ignored later retry: %+v", decision)
		}
	})
}
