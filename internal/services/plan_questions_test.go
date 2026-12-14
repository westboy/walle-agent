package services

import (
	"strings"
	"testing"

	"walle-agent/internal/storage"
)

func TestPlanQuestionsRequireNewVersionBeforeConfirmation(t *testing.T) {
	m := &planServiceModel{planText: strings.Replace(validPlanJSON, `"questions":[]`, `"questions":["保留旧格式吗？"]`, 1)}
	f := newPlanServiceFixture(t, m)
	p, err := f.service.GeneratePlan(f.conversation.ID, "更新导出", f.conversation.ModelID, "standard")
	if err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, f.service, p.ID, storage.PlanAwaiting)
	if _, err = f.service.ConfirmPlan(p.ID, 1); err == nil {
		waitForPlanStatus(t, f.service, p.ID, storage.PlanDone)
		t.Fatal("未回答的问题不应产生实施 Run")
	}
	got := waitForPlanStatus(t, f.service, p.ID, storage.PlanAwaiting)
	if m.callCount() != 1 || len(got.Runs) != 1 {
		t.Fatalf("拒绝后产生额外调用或 Run: %+v", got.Runs)
	}
	m.planText = strings.Replace(validPlanJSON, `"questions":[]`, `"questions":[" "],"suggestions":["可选用 CSV，默认 JSON"]`, 1)
	if _, err = f.service.RefinePlan(p.ID, 1, "保留", f.conversation.ModelID, "standard"); err != nil {
		t.Fatal(err)
	}
	v2 := waitForPlanStatus(t, f.service, p.ID, storage.PlanAwaiting)
	if v2.CurrentVersion != 2 {
		t.Fatal(v2.CurrentVersion)
	}
	if _, err = f.service.ConfirmPlan(p.ID, 1); err == nil {
		t.Fatal("接受了旧版本")
	}
	if _, err = f.service.ConfirmPlan(p.ID, 2); err != nil {
		t.Fatal(err)
	}
	waitForPlanStatus(t, f.service, p.ID, storage.PlanDone)
	run := onlyImplementationRun(t, f.service, p.ID)
	if run.PlanVersion != 2 {
		t.Fatal(run)
	}
}
