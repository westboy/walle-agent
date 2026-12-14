package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
)

type fakeCollector struct{ snapshot EvidenceSnapshot }

func (f fakeCollector) Collect(context.Context, string, int64, string) (EvidenceSnapshot, error) {
	return f.snapshot, nil
}

type fakeJudgeModel struct{ result JudgeResult }

func (f fakeJudgeModel) Judge(context.Context, JudgeInput) (JudgeResult, error) {
	return f.result, nil
}

func TestStorageEvidenceCollectorCollectsRunEvidence(t *testing.T) {
	ctx := context.Background()
	_, db := newTestEnv(t)
	conversation := &storage.Conversation{
		Title: "evidence", ModelID: MakeModelRef("p", "m"), PresetID: "standard",
		WorkspaceMode: storage.WorkspaceBound, WorkspacePath: t.TempDir(),
	}
	if err := storage.NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	goalRepo := storage.NewGoalRepo(db)
	goal := &storage.Goal{ConversationID: conversation.ID, Objective: "收集证据", Status: storage.GoalActive, RequestID: "request-evidence"}
	if err := goalRepo.CreateV2WithCriteria(ctx, goal, storage.GoalCriterionSet{
		Revision: 1, Source: "agent", Items: []storage.GoalCriterionItem{{ID: "criterion-1", Text: "测试通过", Required: true, Status: "pending"}},
	}); err != nil {
		t.Fatal(err)
	}
	runs := storage.NewRunRepo(db, testTaskPolicy())
	prepared, err := runs.Prepare(ctx, storage.PrepareRunInput{
		RunID: "run-evidence", ConversationID: conversation.ID, Source: storage.RunSourceGoal, GoalID: goal.ID,
		Content: "执行目标", ModelRef: MakeModelRef("p", "m"), PresetID: "standard",
		WorkspaceMode: storage.WorkspaceBound, WorkspacePath: conversation.WorkspacePath,
	})
	if err != nil {
		t.Fatal(err)
	}
	results := storage.NewRunResultRepo(db)
	validation := &storage.RunValidation{RunID: prepared.Run.ID, ItemID: "criterion-1", Action: "go test ./..."}
	if err := results.StartValidation(ctx, validation); err != nil {
		t.Fatal(err)
	}
	if err := results.FinishValidation(ctx, validation.ID, storage.ValidationPassed, nil, "tests passed"); err != nil {
		t.Fatal(err)
	}
	if err := results.AddFile(ctx, &storage.RunFile{RunID: prepared.Run.ID, WorkspacePath: conversation.WorkspacePath, RelativePath: "main.go", Source: "goal"}); err != nil {
		t.Fatal(err)
	}
	artifact := &storage.Artifact{ID: "artifact-1", ConversationID: conversation.ID, Title: "证据产物", Type: "markdown"}
	if err := storage.NewArtifactRepo(db).Create(ctx, artifact, "artifact content"); err != nil {
		t.Fatal(err)
	}
	if err := results.AddArtifact(ctx, &storage.RunArtifact{RunID: prepared.Run.ID, ArtifactID: artifact.ID, Version: 1}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := NewStorageEvidenceCollector(db).Collect(ctx, goal.ID, goal.CriterionRevision, prepared.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	kinds := make(map[string]int)
	for _, evidence := range snapshot.Evidence {
		kinds[evidence.Kind]++
	}
	if kinds["run_verification"] != 1 || kinds["file"] != 1 || kinds["artifact"] != 1 || snapshot.Revision == 0 {
		t.Fatalf("collected evidence = %+v, revision = %d", snapshot.Evidence, snapshot.Revision)
	}
}

func TestJudgeRejectsSelfReportedCompletion(t *testing.T) {
	judge := &EvidenceJudge{collector: fakeCollector{snapshot: EvidenceSnapshot{}}, model: fakeJudgeModel{
		result: JudgeResult{Decision: "awaiting_review", Items: []JudgedCriterion{{ID: "criterion-1", Status: "satisfied", EvidenceRefs: []string{"missing"}}}},
	}}
	result, err := judge.Judge(context.Background(), JudgeInput{
		Objective: "修复测试",
		Criteria:  []storage.GoalCriterionItem{{ID: "criterion-1", Text: "测试通过", Required: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Items[0].Status != "unknown" || result.Decision != "continue" {
		t.Fatalf("unverified self report accepted: %+v", result)
	}
}

func TestJudgeAcceptsOnlyReferencesFromCurrentSnapshot(t *testing.T) {
	judge := &EvidenceJudge{collector: fakeCollector{snapshot: EvidenceSnapshot{Revision: 3, Evidence: []storage.GoalEvidence{
		{ID: "evidence-1", GoalID: "goal-1", CriterionID: "criterion-1", CriterionRevision: 1, Kind: "run_verification", RefID: "validation-1", RunID: "run-1"},
		{ID: "evidence-2", GoalID: "goal-1", CriterionID: "criterion-2", CriterionRevision: 1, Kind: "file", RefID: "file-1", RunID: "run-1"},
	}}}, model: fakeJudgeModel{result: JudgeResult{Decision: "awaiting_review", Items: []JudgedCriterion{
		{ID: "criterion-1", Status: "satisfied", EvidenceRefs: []string{"evidence-1"}},
		{ID: "criterion-2", Status: "satisfied", EvidenceRefs: []string{"evidence-1"}},
	}}}}
	result, err := judge.Judge(context.Background(), JudgeInput{
		Objective: "修复测试",
		Criteria: []storage.GoalCriterionItem{
			{ID: "criterion-1", Text: "测试通过", Required: true},
			{ID: "criterion-2", Text: "文件更新", Required: true},
		},
		Evidence: EvidenceSnapshot{Revision: 3, Evidence: []storage.GoalEvidence{
			{ID: "evidence-1", GoalID: "goal-1", CriterionID: "criterion-1", CriterionRevision: 1, Kind: "run_verification", RefID: "validation-1", RunID: "run-1"},
			{ID: "evidence-2", GoalID: "goal-1", CriterionID: "criterion-2", CriterionRevision: 1, Kind: "file", RefID: "file-1", RunID: "run-1"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Items[0].Status != "satisfied" || result.Items[1].Status != "unknown" || result.Decision != "continue" {
		t.Fatalf("cross-criterion evidence accepted: %+v", result)
	}
}

func TestJudgeContextKeepsCriteriaAndLatestEvidence(t *testing.T) {
	input := JudgeInput{Objective: "保留目标", Criteria: []storage.GoalCriterionItem{{ID: "a", Text: "保留验收标准", Required: true}}, LastOutput: strings.Repeat("大", 6000)}
	for i := range 50 {
		input.Evidence.Evidence = append(input.Evidence.Evidence, storage.GoalEvidence{ID: fmt.Sprintf("proof-%d", i), Kind: "file", Summary: strings.Repeat("文档", 80), CreatedAt: time.Unix(int64(i), 0)})
	}
	prompt, err := judgePrompt(input, 2048)
	if err != nil {
		t.Fatal(err)
	}
	_, raw, ok := strings.Cut(prompt, "输入：\n")
	if !ok || !json.Valid([]byte(raw)) || !strings.Contains(raw, "保留验收标准") || !strings.Contains(raw, "保留目标") || !strings.Contains(raw, "proof-49") || provider.EstimateTextTokens(prompt) > 2048 {
		t.Fatalf("不完整的验收请求，长度 %d", len(prompt))
	}
	if len(input.Evidence.Evidence) != 50 || input.Evidence.Evidence[0].ID != "proof-0" {
		t.Fatal("原始快照被修改")
	}
}
