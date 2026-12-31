package workitem

import (
	"runtime"
	"strings"
	"testing"

	"walle-agent/internal/storage"
)

func rebaseSettlementFacts() storage.TaskSettlementFacts {
	facts := settlementFixture()
	facts.Operations[0].ConflictVersion = strings.Repeat("a", 64)
	facts.Operations[1].KeyVersion = 2
	facts.Request = storage.TaskSettlementRequest{
		Kind: storage.TaskSettlementAutoSupersede, RejectedOperationID: "rejected", ReplacementOperationID: "replacement",
	}
	return facts
}

func TestSameRebaseTargetSettlesWithoutWorkItemMatch(t *testing.T) {
	cases := []struct {
		name                  string
		rejectedItem, newItem string
	}{
		{name: "原空现空", rejectedItem: "", newItem: ""},
		{name: "原空现非空", rejectedItem: "", newItem: "item-a"},
		{name: "原非空现空", rejectedItem: "item-a", newItem: ""},
		{name: "原A现B", rejectedItem: "item-a", newItem: "item-b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			facts := rebaseSettlementFacts()
			facts.Operations[0].WorkItemID = tc.rejectedItem
			facts.Operations[1].WorkItemID = tc.newItem
			decision := DecideTaskSettlement(facts)
			if !decision.Allowed || decision.RejectedResultRevision != 2 || decision.ReplacementResultRevision != 3 {
				t.Fatalf("same-path rebase decision = %+v, want allowed with revision 2 -> 3", decision)
			}
		})
	}
}

func TestSameRebaseTargetRejectsCrossPathCrossScopeAndOverwrite(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(rejected, replacement *storage.TaskOperation)
		want   bool
	}{
		{name: "同路径点段与反斜杠规范化", mutate: func(_, rep *storage.TaskOperation) { rep.TargetPath = `.\sub\..\a.txt` }, want: true},
		{name: "同路径不同大小写", mutate: func(_, rep *storage.TaskOperation) { rep.TargetPath = "./A.txt" }, want: runtime.GOOS == "windows"},
		{name: "跨路径", mutate: func(_, rep *storage.TaskOperation) { rep.TargetPath = "b.txt" }},
		{name: "跨scope", mutate: func(_, rep *storage.TaskOperation) { rep.Scope = "/other-repo" }},
		{name: "空scope", mutate: func(_, rep *storage.TaskOperation) { rep.Scope = "" }},
		{name: "全量覆盖无noOp", mutate: func(_, rep *storage.TaskOperation) { rep.KeyVersion = 0; rep.Evidence = `{"path":"a.txt"}` }},
		{name: "追加覆盖无noOp", mutate: func(_, rep *storage.TaskOperation) { rep.KeyVersion = 1; rep.Evidence = `{"path":"a.txt"}` }},
		{name: "全量覆盖但noOp放行", mutate: func(_, rep *storage.TaskOperation) { rep.KeyVersion = 0; rep.Evidence = `{"noOp":true}` }, want: true},
		{name: "替代行证据过期", mutate: func(_, rep *storage.TaskOperation) { rep.EvidenceStale = true }},
		{name: "原行证据过期", mutate: func(rej, _ *storage.TaskOperation) { rej.EvidenceStale = true }},
		{name: "unverified冲突不自动结算", mutate: func(rej, _ *storage.TaskOperation) { rej.ConflictVersion = "unverified" }},
		{name: "非冲突行走普通替代规则", mutate: func(rej, _ *storage.TaskOperation) { rej.ConflictVersion = "" }},
		{name: "越界目标路径", mutate: func(_, rep *storage.TaskOperation) { rep.TargetPath = "../a.txt" }},
		{name: "越界反斜杠目标路径", mutate: func(_, rep *storage.TaskOperation) { rep.TargetPath = `..\a.txt` }},
		{name: "工具名不一致", mutate: func(_, rep *storage.TaskOperation) { rep.ToolName = "shell_exec" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			facts := rebaseSettlementFacts()
			rejected := facts.Operations[0]
			replacement := facts.Operations[1]
			tc.mutate(&rejected, &replacement)
			if got := sameRebaseTarget(rejected, replacement); got != tc.want {
				t.Fatalf("sameRebaseTarget = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSameRebaseTargetPicksFirstQualifiedSuccess(t *testing.T) {
	facts := rebaseSettlementFacts()
	first := facts.Operations[1]
	later := first
	later.ID = "replacement-later"
	later.AttemptID = "attempt-later"
	later.ResultRevision = 5
	// 故意把更晚的成功放在切片前面，验证选择依据是 ResultRevision 最小而不是切片顺序。
	facts.Operations = append(facts.Operations, later)
	facts.Operations[1], facts.Operations[2] = facts.Operations[2], facts.Operations[1]
	facts.Attempts = append(facts.Attempts, storage.TaskOperationAttemptFact{
		ID: "attempt-later", OperationID: later.ID, RunID: later.RunID, Scope: later.Scope, WorkspaceIdentity: "root", TaskRevision: 4,
	})
	facts.Resolutions = append(facts.Resolutions, storage.TaskOperationResolutionFact{
		OperationID: later.ID, Decision: "succeeded", RunID: later.RunID, AttemptID: later.AttemptID, TaskRevision: 5,
	})

	// 首个合格成功是 replacement（ResultRevision=3）：指定它可替代，指定更晚的 later 不允许。
	if decision := DecideTaskSettlement(facts); !decision.Allowed || decision.ReplacementOperationID != first.ID {
		t.Fatalf("first qualified success decision = %+v", decision)
	}
	facts.Request.ReplacementOperationID = later.ID
	if decision := DecideTaskSettlement(facts); decision.Allowed {
		t.Fatalf("later success must not replace first qualified success: %+v", decision)
	}
}
