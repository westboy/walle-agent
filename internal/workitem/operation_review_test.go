package workitem

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/storage"
)

func reviewFailureFacts(tool string, notStarted bool, conflict string, count int) storage.TaskOperationReviewFacts {
	facts := storage.TaskOperationReviewFacts{TaskSource: storage.ConversationTaskSourceChat, CurrentRunID: "run"}
	builder := circuitTestBuilder{facts: &facts, rev: 0}
	for i := 0; i < count; i++ {
		builder.failure("op-"+string(rune('a'+i)), "same-key", tool, "run", notStarted, conflict)
	}
	return facts
}

type circuitTestBuilder struct {
	facts *storage.TaskOperationReviewFacts
	rev   int64
}

func (b *circuitTestBuilder) nextRev() int64 {
	b.rev++
	return b.rev
}

func (b *circuitTestBuilder) failure(opID, key, tool, runID string, notStarted bool, conflict string) {
	attemptRev := b.nextRev()
	resultRev := b.nextRev()
	attemptID := fmt.Sprintf("attempt-%s-%d", opID, resultRev)
	b.facts.Operations = append(b.facts.Operations, storage.TaskOperation{
		ID: opID, TaskID: "task", RunID: runID, OperationKey: key, ToolName: tool,
		Status: storage.TaskOperationFailed, AttemptID: attemptID, ResultRevision: resultRev,
		NotStarted: notStarted, ConflictVersion: conflict,
	})
	b.facts.Attempts = append(b.facts.Attempts, storage.TaskOperationAttemptFact{
		ID: attemptID, OperationID: opID, RunID: runID, TaskRevision: attemptRev,
		NotStarted: notStarted, ConflictVersion: conflict, CreatedAt: time.Unix(attemptRev, 0).UTC(),
	})
	b.facts.Resolutions = append(b.facts.Resolutions, storage.TaskOperationResolutionFact{
		OperationID: opID, Decision: string(storage.TaskOperationFailed), AttemptID: attemptID,
		TaskRevision: resultRev, CreatedAt: time.Unix(resultRev, 0).UTC(),
	})
}

func (b *circuitTestBuilder) outcome(opID, key, tool, runID, decision string, notStarted bool) {
	attemptRev := b.nextRev()
	resultRev := b.nextRev()
	attemptID := fmt.Sprintf("attempt-%s-%d", opID, resultRev)
	b.facts.Operations = append(b.facts.Operations, storage.TaskOperation{
		ID: opID, TaskID: "task", RunID: runID, OperationKey: key, ToolName: tool,
		Status: storage.TaskOperationStatus(decision), AttemptID: attemptID, ResultRevision: resultRev,
	})
	b.facts.Attempts = append(b.facts.Attempts, storage.TaskOperationAttemptFact{
		ID: attemptID, OperationID: opID, RunID: runID, TaskRevision: attemptRev,
		NotStarted: notStarted, CreatedAt: time.Unix(attemptRev, 0).UTC(),
	})
	b.facts.Resolutions = append(b.facts.Resolutions, storage.TaskOperationResolutionFact{
		OperationID: opID, Decision: decision, AttemptID: attemptID,
		TaskRevision: resultRev, CreatedAt: time.Unix(resultRev, 0).UTC(),
	})
}

func (b *circuitTestBuilder) settle(opID, decision, attemptID string) {
	rev := b.nextRev()
	b.facts.Resolutions = append(b.facts.Resolutions, storage.TaskOperationResolutionFact{
		OperationID: opID, Decision: decision, AttemptID: attemptID, RunID: "settlement-run",
		TaskRevision: rev, CreatedAt: time.Unix(rev, 0).UTC(),
	})
}

func (b *circuitTestBuilder) item(itemID, status string, deleted bool) {
	rev := b.nextRev()
	b.facts.ItemRevisions = append(b.facts.ItemRevisions, storage.TaskItemProgressFact{
		ItemID: itemID, Status: status, Revision: rev, Deleted: deleted,
	})
}

func assertNoCircuit(t *testing.T, facts storage.TaskOperationReviewFacts) storage.TaskOperationReviewDecision {
	t.Helper()
	decision := DecideTaskOperationReview(facts)
	if decision.CircuitBreaker != storage.RunFailureNone {
		t.Fatalf("expected no circuit, got %+v", decision)
	}
	return decision
}

func TestTaskOperationCircuitBreakerCountsAcrossRowsInCurrentRun(t *testing.T) {
	facts := reviewFailureFacts("shell_exec", false, "", 3)
	facts.Resolutions = append(facts.Resolutions, facts.Resolutions[0])
	decision := DecideTaskOperationReview(facts)
	if decision.CircuitBreaker != storage.RunFailureOperationFailedRepeated || !decision.DispatchBlocked ||
		!decision.AllowSupplement || decision.Settled || decision.Blocker == "" ||
		decision.RecoveryKind != "inspect_failure" || decision.ReasonCode != string(decision.CircuitBreaker) {
		t.Fatalf("general circuit decision = %+v, want explicit recovery", decision)
	}
}

func TestTaskOperationCircuitBreakerDoesNotInheritPriorRunFailures(t *testing.T) {
	facts := reviewFailureFacts("shell_exec", false, "", 3)
	facts.Operations[1].RunID = "run-2"
	facts.Attempts[1].RunID = "run-2"
	decision := DecideTaskOperationReview(facts)
	if decision.CircuitBreaker != storage.RunFailureNone || decision.DispatchBlocked {
		t.Fatalf("prior run failure must not trigger current circuit: %+v", decision)
	}
}

func TestTaskOperationCircuitBreakerUsesAttemptFactsForReusedRow(t *testing.T) {
	facts := reviewFailureFacts("file_write", true, "", 3)
	// 操作行复用后当前行的 RunID 指向另一个 Run，Attempt 快照仍归属当前 Run。
	facts.Operations[0].RunID = "run-other"
	facts.Operations[0].AttemptID = "attempt-latest-other"
	decision := DecideTaskOperationReview(facts)
	if decision.CircuitBreaker != storage.RunFailureWriteRejectedRepeated || !decision.AllowSupplement {
		t.Fatalf("reused row write circuit = %+v", decision)
	}
	// 其中一次不是无冲突写前拒绝，应归类为通用失败。
	facts.Attempts[1].ConflictVersion = "version-1"
	decision = DecideTaskOperationReview(facts)
	if decision.CircuitBreaker != storage.RunFailureOperationFailedRepeated {
		t.Fatalf("conflict attempt must classify as general circuit: %+v", decision)
	}
	// 当前行 NotStarted 改成 false 也不能覆盖 Attempt 快照；只改当前行字段不影响分类。
	facts.Attempts[1].ConflictVersion = ""
	facts.Operations[0].NotStarted = false
	decision = DecideTaskOperationReview(facts)
	if decision.CircuitBreaker != storage.RunFailureWriteRejectedRepeated {
		t.Fatalf("current row NotStarted must not override attempt snapshot: %+v", decision)
	}
}

func TestTaskOperationCircuitBreakerResetsAfterEffectiveSuccess(t *testing.T) {
	facts := reviewFailureFacts("file_write", true, "", 5)
	builder := circuitTestBuilder{facts: &facts, rev: 10}
	builder.outcome("other-key", "different-key", "shell_exec", "run", string(storage.TaskOperationSucceeded), false)
	// 进展后同键再失败 1~2 次不熔断（写前拒绝自身的 verify_write 投影允许保留，不触发熔断）。
	builder.failure("f1", "same-key", "file_write", "run", true, "")
	builder.failure("f2", "same-key", "file_write", "run", true, "")
	assertNoCircuit(t, facts)
	// 再补第 3 次后重新熔断。
	builder.failure("f3", "same-key", "file_write", "run", true, "")
	decision := DecideTaskOperationReview(facts)
	if decision.CircuitBreaker != storage.RunFailureWriteRejectedRepeated {
		t.Fatalf("expected circuit after 3 post-progress failures: %+v", decision)
	}
}

func TestTaskOperationCircuitBreakerResetsOnWorkItemTransitions(t *testing.T) {
	for _, nextStatus := range []string{"in_progress", "completed"} {
		facts := storage.TaskOperationReviewFacts{TaskSource: storage.ConversationTaskSourceChat, CurrentRunID: "run"}
		b := circuitTestBuilder{facts: &facts}
		b.item("item-1", "pending", false)
		b.failure("a1", "key-a", "shell_exec", "run", false, "")
		b.failure("a2", "key-a", "shell_exec", "run", false, "")
		b.failure("a3", "key-a", "shell_exec", "run", false, "")
		b.item("item-1", nextStatus, false)
		assertNoCircuit(t, facts)
	}
}

func TestTaskOperationCircuitBreakerIgnoresNonProgressItemChanges(t *testing.T) {
	// 在已完成项上验证 completed -> pending 回退不解除熔断。
	rollback := storage.TaskOperationReviewFacts{TaskSource: storage.ConversationTaskSourceChat, CurrentRunID: "run"}
	rb := circuitTestBuilder{facts: &rollback}
	rb.item("done-item", "completed", false)
	rb.failure("a1", "key-a", "shell_exec", "run", false, "")
	rb.failure("a2", "key-a", "shell_exec", "run", false, "")
	rb.failure("a3", "key-a", "shell_exec", "run", false, "")
	rb.item("done-item", "pending", false)
	if d := DecideTaskOperationReview(rollback); d.CircuitBreaker != storage.RunFailureOperationFailedRepeated {
		t.Fatalf("completed->pending rollback must not clear circuit: %+v", d)
	}

	// 单独的删除与非状态修订序列不得解除熔断。
	stay := storage.TaskOperationReviewFacts{TaskSource: storage.ConversationTaskSourceChat, CurrentRunID: "run"}
	sb := circuitTestBuilder{facts: &stay}
	sb.item("item-1", "in_progress", false)
	sb.failure("a1", "key-a", "shell_exec", "run", false, "")
	sb.failure("a2", "key-a", "shell_exec", "run", false, "")
	sb.failure("a3", "key-a", "shell_exec", "run", false, "")
	sb.item("item-1", "in_progress", false)
	sb.item("item-2", "pending", false) // 非首个新建 pending 项也不是状态转入
	sb.item("item-1", "in_progress", true)
	if d := DecideTaskOperationReview(stay); d.CircuitBreaker != storage.RunFailureOperationFailedRepeated {
		t.Fatalf("same-status/edit/delete must not clear circuit: %+v", d)
	}
}

func TestTaskOperationCircuitBreakerFirstChecklistCreationProgress(t *testing.T) {
	facts := storage.TaskOperationReviewFacts{TaskSource: storage.ConversationTaskSourceChat, CurrentRunID: "run"}
	b := circuitTestBuilder{facts: &facts}
	b.failure("a1", "key-a", "shell_exec", "run", false, "")
	b.failure("a2", "key-a", "shell_exec", "run", false, "")
	b.failure("a3", "key-a", "shell_exec", "run", false, "")
	b.item("item-1", "pending", false)
	assertNoCircuit(t, facts)
}

func TestTaskOperationCircuitBreakerInterleavedNonAdjacentFailures(t *testing.T) {
	facts := storage.TaskOperationReviewFacts{TaskSource: storage.ConversationTaskSourceChat, CurrentRunID: "run"}
	b := circuitTestBuilder{facts: &facts}
	for _, key := range []string{"A", "C", "A", "C"} {
		b.failure("fail-"+key+"-"+string(rune('0'+b.rev)), key, "shell_exec", "run", false, "")
	}
	assertNoCircuit(t, facts)
	b.failure("fail-A-5", "A", "shell_exec", "run", false, "")
	d := DecideTaskOperationReview(facts)
	if d.CircuitBreaker != storage.RunFailureOperationFailedRepeated || d.CircuitBreaker != d.FailureCode {
		t.Fatalf("interleaved A/C failures must accumulate A to threshold: %+v", d)
	}
	// B 的失败不清除 A，B 的成功才清。
	facts2 := reviewFailureFacts("shell_exec", false, "", 2)
	b2 := circuitTestBuilder{facts: &facts2, rev: 6}
	b2.failure("b-fail", "key-b", "shell_exec", "run", false, "")
	b2.failure("a-3", "same-key", "shell_exec", "run", false, "")
	if d2 := DecideTaskOperationReview(facts2); d2.CircuitBreaker != storage.RunFailureOperationFailedRepeated {
		t.Fatalf("other key failure must not break key streak: %+v", d2)
	}
}

func TestTaskOperationCircuitBreakerWindowAndCurrentRunFiltering(t *testing.T) {
	// U9：旧 Run 7 次失败不进入新 Run，且不修改历史输入。
	history := reviewFailureFacts("shell_exec", false, "", 7)
	for i := range history.Attempts {
		history.Attempts[i].RunID = "run-1"
	}
	history.CurrentRunID = "run-2"
	if len(history.Resolutions) != 7 {
		t.Fatal("input resolutions mutated")
	}
	assertNoCircuit(t, history)

	// U10：非当前 Run 失败交错不打断当前 Run 计数也不加料。
	interleaved := reviewFailureFacts("shell_exec", false, "", 2)
	b := circuitTestBuilder{facts: &interleaved, rev: 4}
	b.failure("old-run", "same-key", "shell_exec", "run-1", false, "")
	b.failure("cur-3", "same-key", "shell_exec", "run", false, "")
	interleaved.CurrentRunID = "run"
	if d := DecideTaskOperationReview(interleaved); d.CircuitBreaker != storage.RunFailureOperationFailedRepeated {
		t.Fatalf("interleaved non-current failure altered current streak: %+v", d)
	}

	// U17：空 CurrentRunID 纯函数直接不熔断。
	emptyWindow := reviewFailureFacts("shell_exec", false, "", 5)
	emptyWindow.CurrentRunID = ""
	assertNoCircuit(t, emptyWindow)

	// U15：非结果类决议与普通 unknown 穿插不计数也不重置（未收尾 pending 按 I2 硬阻塞优先测试）。
	otherDecision := reviewFailureFacts("shell_exec", false, "", 2)
	otherDecision.Resolutions = append(otherDecision.Resolutions, storage.TaskOperationResolutionFact{
		OperationID: "a", Decision: string(storage.TaskOperationNoRetryRequired), TaskRevision: 5, CreatedAt: time.Unix(5, 0).UTC(),
	})
	bm := circuitTestBuilder{facts: &otherDecision, rev: 5}
	bm.failure("cur-3", "same-key", "shell_exec", "run", false, "")
	if d := DecideTaskOperationReview(otherDecision); d.CircuitBreaker != storage.RunFailureOperationFailedRepeated {
		t.Fatalf("non-outcome resolution changed streak outcome: %+v", d)
	}
	// 单独验证普通 unknown 穿插（不含 pending 硬阻塞）也不打断。
	unknownMixed := reviewFailureFacts("shell_exec", false, "", 2)
	unknownMixed.Operations = append(unknownMixed.Operations, storage.TaskOperation{ID: "u", OperationKey: "same-key", ToolName: "shell_exec", Status: storage.TaskOperationUnknown})
	bu := circuitTestBuilder{facts: &unknownMixed, rev: 6}
	bu.failure("cur-3", "same-key", "shell_exec", "run", false, "")
	if d := DecideTaskOperationReview(unknownMixed); d.CircuitBreaker != storage.RunFailureOperationFailedRepeated {
		t.Fatalf("ordinary unknown must be ignored in circuit streak: %+v", d)
	}
}

func TestTaskOperationCircuitBreakerKeySettlementScope(t *testing.T) {
	facts := reviewFailureFacts("file_write", true, "", 3)
	// 另一个写键 C 也有 3 次未进展失败。
	b := circuitTestBuilder{facts: &facts, rev: 6}
	for i := 0; i < 3; i++ {
		b.failure(fmt.Sprintf("c-%d", i), "other-write-key", "file_write", "run", true, "")
	}
	// accepted_failure（AttemptID 为空、RunID 为另一结算 Run）只清被拒键 A，不影响键 C。
	aOps := []string{}
	cOps := []string{}
	for _, op := range facts.Operations {
		switch op.OperationKey {
		case "same-key":
			aOps = append(aOps, op.ID)
		case "other-write-key":
			cOps = append(cOps, op.ID)
		}
	}
	for _, id := range aOps {
		b.settle(id, string(storage.TaskOperationAcceptedFailure), "")
	}
	d := DecideTaskOperationReview(facts)
	if d.CircuitBreaker != storage.RunFailureWriteRejectedRepeated {
		t.Fatalf("unrelated key C should remain circuit-breaker after A settled: %+v", d)
	}
	// 再结算 C 后全部解除。
	for _, id := range cOps {
		b.settle(id, string(storage.TaskOperationAcceptedFailure), "")
	}
	assertNoCircuit(t, facts)

	// U12：自动替代共享 replacement AttemptID，多条不同被拒 OperationID 的决议不被丢弃或折叠。
	shared := storage.TaskOperationReviewFacts{TaskSource: storage.ConversationTaskSourceChat, CurrentRunID: "run"}
	sb := circuitTestBuilder{facts: &shared}
	for i := 0; i < 3; i++ {
		sb.failure(fmt.Sprintf("a%d", i), "key-a", "file_write", "run", true, "")
	}
	for i := 0; i < 3; i++ {
		sb.failure(fmt.Sprintf("b%d", i), "key-b", "file_write", "run", true, "")
	}
	// 替换成功结果先产生进展，但随后若又失败仍能验证被折叠与否；这里单独构造不依赖 succeeded 的纯结算视图：
	replacementAttempt := "replacement-attempt-shared"
	shared.Attempts = append(shared.Attempts, storage.TaskOperationAttemptFact{
		ID: replacementAttempt, OperationID: "replacement-op", RunID: "run", TaskRevision: sb.rev + 1, CreatedAt: time.Unix(sb.rev+1, 0).UTC(),
	})
	shared.Operations = append(shared.Operations, storage.TaskOperation{ID: "replacement-op", OperationKey: "replacement", ToolName: "file_write", Status: storage.TaskOperationSucceeded})
	for _, id := range []string{"a0", "a1", "a2", "b0", "b1", "b2"} {
		// superseded 不依赖 Attempt 归属校验（Attempt.OperationID=replacement-op 与 operation_id 不同也必须保留）。
		sb.settle(id, string(storage.TaskOperationSuperseded), replacementAttempt)
	}
	assertNoCircuit(t, shared)

	// 即使同一操作行有多条被拒键外的失败，只部分结算 a0 对应键 A 仍剩余其它 A 失败？同键共享计数：
	// 再测同一键有两条失败、另一键有三次，结算其中一键的多行时按被拒 OperationID 定位键。
}

func TestTaskOperationCircuitBreakerDedupLegacyAndHardBlockPriority(t *testing.T) {
	// U13：重复追加相同 failed 决议与结算决议保持幂等。
	facts := reviewFailureFacts("shell_exec", false, "", 3)
	facts.Resolutions = append(facts.Resolutions, facts.Resolutions[0], facts.Resolutions[1])
	if d := DecideTaskOperationReview(facts); d.CircuitBreaker != storage.RunFailureOperationFailedRepeated {
		t.Fatalf("duplicate resolution rows inflated/changed circuit: %+v", d)
	}
	// 只有 2 次失败 + 1 条重复决议，不得被重复计数凑成 3 次。
	two := reviewFailureFacts("shell_exec", false, "", 2)
	two.Resolutions = append(two.Resolutions, two.Resolutions[0])
	assertNoCircuit(t, two)

	// U14：旧数据无 resolution.AttemptID 且 ResultRevision 已被复用改变时跳过，不用最新 Attempt 猜测。
	legacy := reviewFailureFacts("file_write", true, "", 2)
	legacy.Attempts = append(legacy.Attempts, storage.TaskOperationAttemptFact{
		ID: "attempt-old-legacy", OperationID: "a", RunID: "run", TaskRevision: 1, NotStarted: true,
	})
	legacy.Resolutions = append(legacy.Resolutions, storage.TaskOperationResolutionFact{
		OperationID: "a", Decision: string(storage.TaskOperationFailed), AttemptID: "",
		TaskRevision: legacy.Operations[0].ResultRevision, CreatedAt: time.Now().UTC(),
	})
	assertNoCircuit(t, legacy)
	// 其中一条 Attempt 关联指向不属于该 operation 的 Attempt 也跳过。
	mismatched := reviewFailureFacts("shell_exec", false, "", 3)
	mismatched.Resolutions[2].AttemptID = mismatched.Attempts[0].ID // 属于 op a 而非 op c
	assertNoCircuit(t, mismatched)

	// U16：硬阻塞优先于熔断。
	hard := reviewFailureFacts("file_write", true, "", 3)
	hard.Operations = append(hard.Operations, storage.TaskOperation{
		ID: "pending-op", OperationKey: "other", ToolName: "shell_exec", Status: storage.TaskOperationPending,
	})
	hd := DecideTaskOperationReview(hard)
	if hd.CircuitBreaker != storage.RunFailureNone || !hd.DispatchBlocked || hd.Settled || hd.AllowSupplement ||
		hd.RecoveryKind != "review_operations" || hd.ReasonCode != string(storage.RunFailureOperationUnknown) {
		t.Fatalf("hard block priority violated: %+v", hd)
	}

	// U19：首次建清单锁存——建项、删光、重建不再算首次进展。
	locked := storage.TaskOperationReviewFacts{TaskSource: storage.ConversationTaskSourceChat, CurrentRunID: "run"}
	lb := circuitTestBuilder{facts: &locked}
	lb.item("i1", "pending", false)
	lb.item("i1", "pending", true)
	lb.item("i2", "pending", false)
	lb.failure("a1", "same-key", "shell_exec", "run", false, "")
	lb.failure("a2", "same-key", "shell_exec", "run", false, "")
	lb.failure("a3", "same-key", "shell_exec", "run", false, "")
	if d := DecideTaskOperationReview(locked); d.CircuitBreaker != storage.RunFailureOperationFailedRepeated {
		t.Fatalf("delete-all + recreate must not count as first checklist progress: %+v", d)
	}

	// U20：非首个新建项直接为 in_progress 也不算状态转入。
	nonFirst := storage.TaskOperationReviewFacts{TaskSource: storage.ConversationTaskSourceChat, CurrentRunID: "run"}
	nb := circuitTestBuilder{facts: &nonFirst}
	nb.item("i1", "pending", false)
	nb.failure("a1", "same-key", "shell_exec", "run", false, "")
	nb.failure("a2", "same-key", "shell_exec", "run", false, "")
	nb.item("i2", "in_progress", false)
	nb.failure("a3", "same-key", "shell_exec", "run", false, "")
	if d := DecideTaskOperationReview(nonFirst); d.CircuitBreaker != storage.RunFailureOperationFailedRepeated {
		t.Fatalf("non-first newly created in_progress item must not count as transition: %+v", d)
	}
}

func TestTaskOperationCircuitBreakerPriorityBetweenCategories(t *testing.T) {
	facts := storage.TaskOperationReviewFacts{TaskSource: storage.ConversationTaskSourceChat, CurrentRunID: "run"}
	b := circuitTestBuilder{facts: &facts}
	for i := 0; i < 3; i++ {
		b.failure(fmt.Sprintf("w-%d", i), "write-key", "file_write", "run", true, "")
	}
	if d := DecideTaskOperationReview(facts); d.CircuitBreaker != storage.RunFailureWriteRejectedRepeated {
		t.Fatalf("all write rejections must be write_rejected_repeated: %+v", d)
	}
	for i := 0; i < 3; i++ {
		b.failure(fmt.Sprintf("s-%d", i), "shell-key", "shell_exec", "run", false, "")
	}
	// 两类同时命中时优先 operation_failed_repeated。
	if d := DecideTaskOperationReview(facts); d.CircuitBreaker != storage.RunFailureOperationFailedRepeated {
		t.Fatalf("mixed categories must prefer general circuit: %+v", d)
	}
}

func TestTaskOperationCircuitBreakerDoesNotLatchAfterReset(t *testing.T) {
	facts := reviewFailureFacts("shell_exec", false, "", 3)
	b := circuitTestBuilder{facts: &facts, rev: 6}
	b.outcome("z", "same-key", "shell_exec", "run", string(storage.TaskOperationSucceeded), false)
	if decision := DecideTaskOperationReview(facts); decision.CircuitBreaker != storage.RunFailureNone {
		t.Fatalf("circuit stayed latched after reset: %+v", decision)
	}
}

func TestKnownShellFailureDoesNotBlockCompletion(t *testing.T) {
	facts := reviewFailureFacts("shell_exec", false, "", 1)
	decision := DecideTaskOperationReview(facts)
	if !decision.Settled || decision.DispatchBlocked || decision.Blocker != "" {
		t.Fatalf("known shell failure blocked completion: %+v", decision)
	}
}

func TestKnownDocumentRenderFailureDoesNotBlockCompletion(t *testing.T) {
	for _, notStarted := range []bool{false, true} {
		facts := reviewFailureFacts("document_render", notStarted, "", 1)
		decision := DecideTaskOperationReview(facts)
		if !decision.Settled || !decision.HasKnownFailures || decision.DispatchBlocked || decision.Blocker != "" || decision.RecoveryKind != "" {
			t.Fatalf("known document failure blocked completion (notStarted=%v): %+v", notStarted, decision)
		}
	}
}

func TestDocumentRenderFailuresTriggerGeneralCircuitBreaker(t *testing.T) {
	decision := DecideTaskOperationReview(reviewFailureFacts("document_render", false, "", 3))
	if decision.CircuitBreaker != storage.RunFailureOperationFailedRepeated || !decision.DispatchBlocked || !decision.AllowSupplement || decision.RecoveryKind != "inspect_failure" {
		t.Fatalf("document circuit decision = %+v", decision)
	}
}

func TestDocumentRenderUnknownStillBlocksWhenReviewRequired(t *testing.T) {
	facts := storage.TaskOperationReviewFacts{
		TaskSource: storage.ConversationTaskSourceChat,
		Operations: []storage.TaskOperation{{
			ID: "document", OperationKey: "document-key", ToolName: "document_render",
			Status: storage.TaskOperationUnknown, ReviewRequired: true,
		}},
	}
	decision := DecideTaskOperationReview(facts)
	if !decision.DispatchBlocked || decision.Settled || decision.FailureCode != storage.RunFailureOperationUnknown || decision.RecoveryKind != "review_operations" {
		t.Fatalf("unknown document review = %+v", decision)
	}
}

func TestWriteConflictBlocksCompletionButNotDispatch(t *testing.T) {
	version := strings.Repeat("a", 64)
	facts := reviewFailureFacts("file_write", true, version, 1)
	facts.Operations[0].ConflictVersion = version
	decision := DecideTaskOperationReview(facts)
	if decision.Settled || decision.DispatchBlocked || decision.RecoveryKind != "review_operations" ||
		decision.ReasonCode != string(storage.RunFailureWriteConflict) || decision.FailureCode != storage.RunFailureWriteConflict {
		t.Fatalf("write conflict review = %+v", decision)
	}
}

func TestWriteConflictAndRetryAuthorizedSemanticsPreservedAlongsideCircuit(t *testing.T) {
	// I3：写冲突与当前熔断同时存在于 Facts 时，政策字段保持 I1，UI 由 recovery 测试验证优先显示写冲突。
	version := strings.Repeat("a", 64)
	facts := reviewFailureFacts("shell_exec", false, "", 3)
	facts.Operations = append(facts.Operations, storage.TaskOperation{
		ID: "conflict", OperationKey: "write-conflict-key", ToolName: "file_write",
		Status: storage.TaskOperationFailed, ConflictVersion: version,
	})
	d := DecideTaskOperationReview(facts)
	if d.CircuitBreaker != storage.RunFailureOperationFailedRepeated || d.Settled || !d.DispatchBlocked || d.Blocker == "" || !d.AllowSupplement {
		t.Fatalf("circuit invariants broken: %+v", d)
	}

	// I4：未消费 retry_authorized 不单独触发 DispatchBlocked，无熔断时保留 Blocker。
	retry := storage.TaskOperationReviewFacts{
		TaskSource: storage.ConversationTaskSourceChat, CurrentRunID: "run",
		Operations: []storage.TaskOperation{{ID: "retry", OperationKey: "k", ToolName: "shell_exec", Status: storage.TaskOperationRetryAuthorized}},
	}
	rd := DecideTaskOperationReview(retry)
	if rd.Settled || rd.DispatchBlocked || rd.Blocker == "" || rd.CircuitBreaker != storage.RunFailureNone {
		t.Fatalf("retry_authorized semantics changed: %+v", rd)
	}
}
