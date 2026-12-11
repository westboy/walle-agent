# Goal Evidence-Based Refactor Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 将 Goal 从“必填完成标准表单 + 文本指纹 + 绝对截止时间”重构为“自然语言创建 + 版本化完成标准 + 证据化验收 + 可恢复状态机”。

**Architecture:** 通过追加迁移建立 Goal v2 记录，旧 Goal v1 保留原绝对截止时间语义。`GoalService` 负责归属、幂等和恢复准入编排，`GoalEngine` 负责标准修订、证据验收、状态转换、活动时间与进展判定；前端以 Composer 标签直接创建，通过只读 Goal 摘要展示进度，并在对话决策卡片中核对逐项标准、证据和预算。

**Tech Stack:** Go 1.26、SQLite、Wails v3.1.0、Vue 3.5、TypeScript、Pinia、Naive UI、Vitest。

## Global Constraints

- 以 `docs/m3-autonomy.md` v1.1 为目标态，以 `.rule/engineering-contract.md` 为强制约束。
- 只新增迁移，不修改已应用迁移；不修改旧 Goal 的预算和验收语义。
- `StreamEvent` 字段只增不改不删；Wails 绑定只用 `wails3 generate bindings -ts -d frontend/bindings ./...` 生成，禁止手改。
- 不新增第三方依赖，不在 Service 中实现领域状态机，不让组件直接访问生成的绑定目录。
- Goal 不取得或继承单轮完全访问；旧审批、旧授权和结果未知的副作用不得自动续作。
- 每个任务先写失败测试并确认失败原因，再写最小实现；每个任务独立提交。
- 默认预算保持 10 轮、200000 token、30 分钟；v2 的时长仅计算实际执行与验收的活动时间。
- 每个任务至少运行相关测试；最终必须通过 `go build ./...`、`go vet ./...`、`go test ./internal/...`、`npm run build`、`npm test` 和 Windows 原生验收。

## Current State and File Map

- `internal/agent/goal.go`：当前循环、文本 Judge、文本指纹、绝对截止时间和状态转换。
- `internal/agent/goal_budget.go`：当前 token 预算包装器。
- `internal/storage/goal_repo.go`：当前 Goal CRUD、状态转换和中断恢复。
- `internal/services/goal_service.go`：当前必填完成标准、仅 goalID 的操作 API 和 DTO。
- `internal/events/stream_event.go`：当前 `goal_progress` 只有进度文本，没有修订和机器可读停因。
- `internal/app/app.go`：GoalEngine、GoalService 和启动恢复装配。
- `frontend/src/components/Composer.vue`：当前已有计划/目标内联标签，目标仍经弹窗创建。
- `frontend/src/components/GoalPanel.vue`：当前只有目标、完成标准文本、预算和基本操作。
- `frontend/src/stores/goal.ts`：当前操作只传 goalID，事件直接修改本地状态。
- `frontend/src/views/ChatView.vue`：计划与普通发送编排入口，可复用到 Goal 创建。
- `internal/storage/run_result_repo.go`：可复用的 Run 验证、文件和产物证据。

## Dependency Order

```text
Task 1 存储 v2
  → Task 2 服务归属与幂等
    → Task 3 创建与标准推导
      → Task 4 证据化验收
        → Task 5 状态、修订与事件
          → Task 6 活动时间、token 与真实进展
            → Task 7 恢复准入与装配
              → Task 8 前端直接创建
                → Task 9 前端验收决策卡片
                  → Task 10 兼容回归与真机验收
```

---

### Task 1: Goal v2 追加迁移与仓储基础

**Files:**
- Create: `internal/storage/migrations/0025_goal_evidence.sql`
- Modify: `internal/storage/goal_repo.go`
- Create: `internal/storage/goal_evidence_repo.go`
- Test: `internal/storage/goal_repo_test.go`
- Test: `internal/storage/goal_evidence_repo_test.go`

**Interfaces:**
- Produces: `Goal.SchemaVersion`、`CriterionRevision`、`ExecutionRevision`、`StopReason`、`Revision`、`RequestID`、`ActiveDurationMs`、`ActiveStartedAt`、`ActiveHeartbeatAt`。
- Produces: `GoalCriterionSet`、`GoalCriterionItem`、`GoalEvidence`、`GoalJudgment`。
- Produces: `GetOwned(ctx, conversationID, goalID)`、`CreateV2(ctx, goal)`、`SaveCriterionSet(ctx, set)`、`ListCriteria(ctx, goalID, revision)`、`AppendEvidence(ctx, evidence)`、`ListEvidence(ctx, goalID, criterionRevision)`、`SaveJudgment(ctx, judgment)`。

- [ ] **Step 1: 写 v2 迁移与旧记录兼容失败测试**

在 `internal/storage/goal_repo_test.go` 添加：

```go
func TestGoalV2SchemaPreservesLegacyGoals(t *testing.T) {
	db := newTestDB(t)
	conversation := &Conversation{Title: "legacy-conversation"}
	if err := NewConversationRepo(db).Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	legacy := &Goal{ConversationID: conversation.ID, Objective: "旧目标", Criterion: "旧标准", Status: GoalPaused, SchemaVersion: 1}
	if err := NewGoalRepo(db).Create(context.Background(), legacy); err != nil {
		t.Fatal(err)
	}
	got, err := NewGoalRepo(db).Get(context.Background(), legacy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SchemaVersion != 1 || got.CriterionRevision != 1 || got.Criterion != "旧标准" {
		t.Fatalf("legacy goal changed semantics: %+v", got)
	}
}
```

另写 `TestGoalV2RejectsSecondUnfinishedGoal`，连续创建两个 `SchemaVersion=2` 且状态分别为 `active`、`paused` 的目标，第二次必须返回唯一约束错误；再插入一个 v1 未结束目标，确认不会被误判为 v2 冲突。

- [ ] **Step 2: 运行测试并确认因 v2 结构不存在而失败**

Run: `go test ./internal/storage -run 'TestGoalV2' -count=1`

Expected: FAIL，首轮提示 `unknown field SchemaVersion`；仅补齐 Go 字段但未应用迁移时提示 `no such table: goal_criterion_sets`。

- [ ] **Step 3: 添加追加迁移**

创建 `internal/storage/migrations/0025_goal_evidence.sql`：

```sql
ALTER TABLE goals ADD COLUMN schema_version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE goals ADD COLUMN criterion_revision INTEGER NOT NULL DEFAULT 1;
ALTER TABLE goals ADD COLUMN execution_revision INTEGER NOT NULL DEFAULT 1;
ALTER TABLE goals ADD COLUMN stop_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE goals ADD COLUMN revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE goals ADD COLUMN request_id TEXT NOT NULL DEFAULT '';
ALTER TABLE goals ADD COLUMN active_duration_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE goals ADD COLUMN active_started_at DATETIME;
ALTER TABLE goals ADD COLUMN active_heartbeat_at DATETIME;

CREATE UNIQUE INDEX idx_goals_v2_one_unfinished
  ON goals(conversation_id) WHERE schema_version = 2 AND status IN ('active','paused','blocked','awaiting_review');
CREATE UNIQUE INDEX idx_goals_v2_request
  ON goals(conversation_id, request_id) WHERE schema_version = 2 AND request_id <> '';

CREATE TABLE goal_criterion_sets (
  goal_id TEXT NOT NULL REFERENCES goals(id) ON DELETE CASCADE,
  revision INTEGER NOT NULL,
  source TEXT NOT NULL CHECK (source IN ('user','agent','mixed')),
  confirmed_by_user INTEGER NOT NULL DEFAULT 0 CHECK (confirmed_by_user IN (0,1)),
  created_at DATETIME NOT NULL,
  PRIMARY KEY (goal_id, revision)
);

CREATE TABLE goal_criterion_items (
  goal_id TEXT NOT NULL REFERENCES goals(id) ON DELETE CASCADE,
  criterion_revision INTEGER NOT NULL,
  item_id TEXT NOT NULL,
  text TEXT NOT NULL,
  required INTEGER NOT NULL DEFAULT 1 CHECK (required IN (0,1)),
  status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','satisfied','unknown')),
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (goal_id, criterion_revision, item_id)
);

CREATE TABLE goal_evidence (
  id TEXT PRIMARY KEY,
  goal_id TEXT NOT NULL REFERENCES goals(id) ON DELETE CASCADE,
  criterion_id TEXT NOT NULL,
  criterion_revision INTEGER NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('run_verification','file','artifact','work_item','user_confirmation')),
  ref_id TEXT NOT NULL,
  run_id TEXT NOT NULL DEFAULT '',
  revision INTEGER NOT NULL DEFAULT 0,
  summary TEXT NOT NULL DEFAULT '',
  created_at DATETIME NOT NULL,
  UNIQUE (goal_id, criterion_id, criterion_revision, kind, ref_id, run_id)
);
CREATE INDEX idx_goal_evidence_goal ON goal_evidence(goal_id, criterion_revision, criterion_id);

CREATE TABLE goal_judgments (
  goal_id TEXT NOT NULL REFERENCES goals(id) ON DELETE CASCADE,
  criterion_revision INTEGER NOT NULL,
  run_id TEXT NOT NULL,
  decision TEXT NOT NULL CHECK (decision IN ('continue','awaiting_review')),
  reason TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (goal_id, criterion_revision, run_id)
);

INSERT INTO goal_criterion_sets (goal_id, revision, source, confirmed_by_user, created_at)
SELECT id, 1, CASE WHEN trim(criterion) = '' THEN 'agent' ELSE 'user' END,
       CASE WHEN trim(criterion) = '' THEN 0 ELSE 1 END, created_at FROM goals;
INSERT INTO goal_criterion_items (goal_id, criterion_revision, item_id, text, required, status, created_at, updated_at)
SELECT id, 1, 'legacy-criterion', criterion, 1, 'pending', created_at, updated_at FROM goals;
```

- [ ] **Step 4: 实现 v2 仓储和归属查询**

在 `Goal` 中增加 v2 字段，并定义冲突错误与证据记录：

```go
var ErrGoalConflict = errors.New("goal revision conflict")

type GoalCriterionSet struct {
	GoalID          string
	Revision        int64
	Source          string
	ConfirmedByUser bool
	Items           []GoalCriterionItem
	CreatedAt       time.Time
}

type GoalCriterionItem struct {
	GoalID            string
	CriterionRevision int64
	ID                string
	Text              string
	Required          bool
	Status            string
}

type GoalEvidence struct {
	ID                string
	GoalID            string
	CriterionID       string
	CriterionRevision int64
	Kind              string
	RefID             string
	RunID             string
	Revision          int64
	Summary           string
	CreatedAt         time.Time
}

type GoalJudgment struct {
	GoalID            string
	CriterionRevision int64
	RunID             string
	Decision          string
	Reason            string
	CreatedAt         time.Time
}
```

确保 `Create` 始终写 `schema_version=1`，`CreateV2` 强制写 `schema_version=2`。`goalColumns` 包含全部新旧字段。归属查询统一为：

```go
func (r *GoalRepo) GetOwned(ctx context.Context, conversationID, goalID string) (*Goal, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+goalColumns+` FROM goals WHERE id = ? AND conversation_id = ?`, goalID, conversationID)
	goal, err := scanGoal(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return goal, err
}
```

`goal_evidence_repo.go` 只负责标准、证据和 Judge 记录，不写 Goal 状态。所有证据插入使用 `INSERT ... ON CONFLICT DO NOTHING`，查询按 `criterion_id, created_at, id` 排序，确保 UI 顺序稳定。

- [ ] **Step 5: 验证并提交**

Run: `go test ./internal/storage -run 'TestGoalV2|TestGoalEvidence' -count=1 && go test ./internal/storage -count=1`

Expected: 全部 PASS，v1 旧记录字段和行为不变。

```bash
git add internal/storage/migrations/0025_goal_evidence.sql internal/storage/goal_repo.go internal/storage/goal_evidence_repo.go internal/storage/goal_repo_test.go internal/storage/goal_evidence_repo_test.go
git commit -m "feat(storage): 新增目标标准与证据存储"
```

---

### Task 2: 服务归属校验、幂等创建与 DTO 扩展

**Files:**
- Modify: `internal/services/goal_service.go`
- Create: `internal/services/goal_contract_test.go`
- Create: `internal/services/goal_test_helpers_test.go`
- Modify: `frontend/src/api/index.ts`

**Interfaces:**
- Consumes: `GoalRepo.GetOwned`、`GoalRepo.CreateV2`。
- Produces: `StartGoalInput.RequestID`、`MaxActiveDurationMin`、`GoalDTO.Criteria`、`CriterionRevision`、`CriterionSource`、`CriterionConfirmedByUser`、`ExecutionRevision`、`SchemaVersion`、`StopReason`、`Revision`、`ActiveDurationMs`。
- Produces: `Pause(conversationID, goalID)`、`Resume(conversationID, goalID)`、`Cancel(conversationID, goalID)`、`Confirm(conversationID, goalID, expectedRevision)`。

- [ ] **Step 1: 写跨会话拒绝与重复创建失败测试**

在 `goal_contract_test.go` 添加：

```go
func TestGoalOperationsRejectCrossConversationIDs(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal("conversation-a", "request-a")
	if err := fixture.service.Pause("conversation-b", goal.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("cross conversation pause error = %v", err)
	}
	got := fixture.loadGoal(goal.ID)
	if got.Status != storage.GoalActive {
		t.Fatalf("cross conversation pause mutated goal: %s", got.Status)
	}
}

func TestGoalStartReturnsSameGoalForSameRequest(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	input := fixture.startInput(fixture.conversation.ID, "request-a")
	first := fixture.start(input)
	second := fixture.start(input)
	if first.ID != second.ID || fixture.goalCount(fixture.conversation.ID) != 1 {
		t.Fatalf("duplicate start created another goal: %s != %s", first.ID, second.ID)
	}
}
```

- [ ] **Step 2: 运行测试并确认失败**

Run: `go test ./internal/services -run 'TestGoalOperationsReject|TestGoalStartReturns' -count=1`

Expected: FAIL，当前 `Pause` 只接收一个参数，且重复创建没有 request 幂等结果。

- [ ] **Step 3: 扩展输入输出契约**

保留现有字段供旧调用方读取，新增字段而不重命名旧字段：

```go
type StartGoalInput struct {
	ConversationID       string `json:"conversationId"`
	RequestID            string `json:"requestId"`
	Objective            string `json:"objective"`
	Criterion            string `json:"criterion"`
	PresetID             string `json:"presetId"`
	ModelRef             string `json:"modelRef"`
	ApprovalMode         string `json:"approvalMode,omitempty"`
	MaxTurns             int    `json:"maxTurns"`
	MaxTokens            int    `json:"maxTokens"`
	MaxDurationMin       int    `json:"maxDurationMin"`
	MaxActiveDurationMin int    `json:"maxActiveDurationMin,omitempty"`
}

type GoalDTO struct {
	ID                 string             `json:"id"`
	ConversationID     string             `json:"conversationId"`
	Objective          string             `json:"objective"`
	Criterion          string             `json:"criterion"`
	Criteria           []GoalCriterionDTO `json:"criteria"`
	CriterionRevision  int64              `json:"criterionRevision"`
	CriterionSource    string             `json:"criterionSource"`
	CriterionConfirmedByUser bool         `json:"criterionConfirmedByUser"`
	ExecutionRevision  int64              `json:"executionRevision"`
	SchemaVersion      int                `json:"schemaVersion"`
	StopReason         string             `json:"stopReason"`
	Revision           int64              `json:"revision"`
	ActiveDurationMs   int64              `json:"activeDurationMs"`
	MaxActiveDurationMin int              `json:"maxActiveDurationMin,omitempty"`
	PresetID           string             `json:"presetId"`
	ModelRef           string             `json:"modelRef"`
	MaxTurns           int                `json:"maxTurns"`
	MaxTokens          int                `json:"maxTokens"`
	MaxDurationMin     int                `json:"maxDurationMin"`
	Status             string             `json:"status"`
	Turn               int                `json:"turn"`
	InputTokens        int                `json:"inputTokens"`
	OutputTokens       int                `json:"outputTokens"`
	Detail             string             `json:"detail"`
	CreatedAt          time.Time          `json:"createdAt"`
	UpdatedAt          time.Time          `json:"updatedAt"`
}
```

```go
type GoalCriterionDTO struct {
	ID       string            `json:"id"`
	Text     string            `json:"text"`
	Required bool              `json:"required"`
	Status   string            `json:"status"`
	Evidence []GoalEvidenceDTO `json:"evidence"`
}

type GoalEvidenceDTO struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	RefID    string `json:"refId"`
	RunID    string `json:"runId"`
	Revision int64  `json:"revision"`
	Summary  string `json:"summary"`
}
```

在服务中声明 `var ErrGoalConflict = storage.ErrGoalConflict`，供 API 调用方用 `errors.Is` 判断修订冲突。

- [ ] **Step 4: 在服务入口执行归属和幂等**

所有操作先调用 `authorizeGoal`：

```go
func (s *GoalService) authorizeGoal(ctx context.Context, conversationID, goalID string) (*storage.Goal, error) {
	if conversationID == "" || goalID == "" {
		return nil, storage.ErrNotFound
	}
	return s.goalRepo.GetOwned(ctx, conversationID, goalID)
}
```

`Start` 要求非空 `RequestID`，先按 `(conversationID, requestID)` 查询并返回已有 Goal；未命中才调用 `CreateV2`。空完成标准不再直接报错，交给 Task 3 的标准推导流程。Service 只编排，不判断状态能否转换。

在 `goal_test_helpers_test.go` 复用同包的 `newPlanServiceFixture` 装配，定义后续任务共用的测试夹具：

```go
type goalServiceFixture struct {
	*planServiceFixture
	t        *testing.T
	service  *GoalService
	goalRepo *storage.GoalRepo
}

func newGoalServiceFixture(t *testing.T, judges ...agent.JudgeFunc) *goalServiceFixture {
	t.Helper()
	base := newPlanServiceFixture(t, &planServiceModel{planText: validPlanJSON})
	repo := storage.NewGoalRepo(base.db)
	judge := agent.JudgeFunc(func(context.Context, string, string, string) (bool, string, error) {
		return false, "continue", nil
	})
	if len(judges) == 1 {
		judge = judges[0]
	}
	engine := agent.NewGoalEngine(base.engine, repo, judge)
	return &goalServiceFixture{planServiceFixture: base, t: t, service: NewGoalService(engine, repo), goalRepo: repo}
}

func (f *goalServiceFixture) startInput(conversationID, requestID string) StartGoalInput {
	return StartGoalInput{
		ConversationID: conversationID, RequestID: requestID, Objective: "修复测试并验证",
		PresetID: "standard", ModelRef: agent.MakeModelRef("p", "m"),
		MaxTurns: 10, MaxTokens: 200_000, MaxActiveDurationMin: 30,
	}
}

func (f *goalServiceFixture) start(input StartGoalInput) *GoalDTO {
	f.t.Helper()
	goal, err := f.service.Start(input)
	if err != nil {
		f.t.Fatal(err)
	}
	return goal
}

func (f *goalServiceFixture) createGoal(conversationID, requestID string) *GoalDTO {
	f.t.Helper()
	if conversationID != f.conversation.ID {
		conversation := &storage.Conversation{Title: conversationID, ModelID: agent.MakeModelRef("p", "m"), PresetID: "standard"}
		if err := storage.NewConversationRepo(f.db).Create(context.Background(), conversation); err != nil {
			f.t.Fatal(err)
		}
		conversationID = conversation.ID
	}
	return f.start(f.startInput(conversationID, requestID))
}

func (f *goalServiceFixture) goalCount(conversationID string) int {
	f.t.Helper()
	goals, err := f.goalRepo.ListByConversation(context.Background(), conversationID)
	if err != nil {
		f.t.Fatal(err)
	}
	return len(goals)
}

func (f *goalServiceFixture) loadGoal(goalID string) *storage.Goal {
	f.t.Helper()
	goal, err := f.goalRepo.Get(context.Background(), goalID)
	if err != nil {
		f.t.Fatal(err)
	}
	return goal
}
```

- [ ] **Step 5: 生成绑定并验证提交**

Run: `wails3 generate bindings -ts -d frontend/bindings ./... && go test ./internal/services -run 'TestGoal' -count=1 && npm --prefix frontend run build`

Expected: 绑定生成成功，Go 测试与前端类型检查通过。

```bash
git add internal/services/goal_service.go internal/services/goal_contract_test.go internal/services/goal_test_helpers_test.go frontend/bindings frontend/src/api/index.ts
git commit -m "feat(services): 增加目标归属与创建幂等契约"
```

---

### Task 3: 自然语言创建与完成标准推导

**Files:**
- Create: `internal/agent/goal_criteria.go`
- Create: `internal/agent/goal_criteria_test.go`
- Modify: `internal/agent/goal.go`
- Modify: `internal/services/goal_service.go`

**Interfaces:**
- Produces: `CriterionPlanner.Plan(ctx, objective string) (CriterionPlan, error)`。
- Produces: `CriterionDecisionStart`、`CriterionDecisionConfirm`、`CriterionDecisionClarify`。
- Produces: `CriterionPlan{Items, Source, Decision, Reason}`。

- [ ] **Step 1: 写创建决策失败测试**

```go
func TestCriterionPlannerDecisions(t *testing.T) {
	tests := []struct {
		name      string
		plan      CriterionPlan
		want      CriterionDecision
		wantStart bool
	}{
		{name: "explicit finish line", plan: CriterionPlan{Decision: CriterionDecisionStart, Source: "user"}, want: CriterionDecisionStart, wantStart: true},
		{name: "safe inference", plan: CriterionPlan{Decision: CriterionDecisionStart, Source: "agent"}, want: CriterionDecisionStart, wantStart: true},
		{name: "high risk confirmation", plan: CriterionPlan{Decision: CriterionDecisionConfirm, Source: "agent"}, want: CriterionDecisionConfirm, wantStart: false},
		{name: "ambiguous objective", plan: CriterionPlan{Decision: CriterionDecisionClarify, Source: "agent"}, want: CriterionDecisionClarify, wantStart: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := canStartGoal(tt.plan); got != tt.wantStart {
				t.Fatalf("canStartGoal() = %v, want %v", got, tt.wantStart)
			}
		})
	}
}
```

- [ ] **Step 2: 运行测试并确认失败**

Run: `go test ./internal/agent -run 'TestCriterionPlannerDecisions' -count=1`

Expected: FAIL，提示 `undefined: CriterionPlan`、`undefined: canStartGoal`。

- [ ] **Step 3: 定义标准推导接口和只读规划约束**

```go
type CriterionDecision string

const (
	CriterionDecisionStart   CriterionDecision = "start"
	CriterionDecisionConfirm CriterionDecision = "confirm"
	CriterionDecisionClarify CriterionDecision = "clarify"
)

type CriterionPlan struct {
	Items    []storage.GoalCriterionItem
	Source   string
	Decision CriterionDecision
	Reason   string
}

type CriterionPlanner interface {
	Plan(ctx context.Context, objective string) (CriterionPlan, error)
}

func canStartGoal(plan CriterionPlan) bool {
	return plan.Decision == CriterionDecisionStart && len(plan.Items) > 0
}
```

规划 Run 只能使用 `file_read`、`dir_list`、`grep` 等只读能力，禁止写文件、Shell、后台任务、MCP、网络抓取和执行型 Hook。规划输出必须带标准项、来源、决策和理由，后端验证 JSON 结构，模型提供的风险结论不能覆盖后端工具准入。

- [ ] **Step 4: 接入创建流程**

`StartWithOptions` 按以下顺序执行：

```go
plan, err := g.criteria.Plan(ctx, strings.TrimSpace(goal.Objective))
if err != nil {
	return nil, err
}
goal.CriterionRevision = 1
goal.StopReason = ""
switch plan.Decision {
case CriterionDecisionStart:
	goal.Status = storage.GoalActive
case CriterionDecisionConfirm:
	goal.Status = storage.GoalBlocked
	goal.StopReason = "confirmation_required"
case CriterionDecisionClarify:
	goal.Status = storage.GoalBlocked
	goal.StopReason = "objective_required"
default:
	return nil, fmt.Errorf("unknown criterion decision %q", plan.Decision)
}
```

只有 `GoalActive` 调用 `startLoop`。`confirm` 和 `clarify` 仅保存只读规划结果，不启动执行循环；后续 `ConfirmCriteria` 或 `UpdateCriteria` 产生新标准修订后再进入 `active`。

- [ ] **Step 5: 验证并提交**

Run: `go test ./internal/agent -run 'TestCriterion|TestGoalStart' -count=1 && go test ./internal/services -run 'TestGoal' -count=1`

Expected: 明确目标直接启动，安全推导可启动，高风险和模糊目标没有执行型模型或工具调用。

```bash
git add internal/agent/goal_criteria.go internal/agent/goal_criteria_test.go internal/agent/goal.go internal/services/goal_service.go
git commit -m "feat(agent): 支持自然语言目标标准推导"
```

---

### Task 4: 证据采集、逐项 Judge 与人工确认

**Files:**
- Create: `internal/agent/goal_evidence.go`
- Create: `internal/agent/goal_evidence_test.go`
- Modify: `internal/agent/goal.go`
- Modify: `internal/services/goal_service.go`
- Modify: `internal/app/app.go`

**Interfaces:**
- Produces: `EvidenceCollector.Collect(ctx, goalID string, criterionRevision int64, runID string) (EvidenceSnapshot, error)`。
- Produces: `GoalJudge.Judge(ctx, input JudgeInput) (JudgeResult, error)`。
- Produces: `EvidenceSnapshot{Evidence, Revision}`、`JudgeInput`、`JudgeResult`、`JudgedCriterion`、`EvidenceJudge`、`criterionJudgeModel`。
- Produces: `GoalService.ConfirmCriterion(conversationID, goalID, itemID string, expectedRevision int64)`。

- [ ] **Step 1: 写“模型自述不能代替证据”失败测试**

```go
func TestJudgeRejectsSelfReportedCompletion(t *testing.T) {
	judge := &EvidenceJudge{collector: fakeCollector{snapshot: EvidenceSnapshot{}}, model: fakeJudgeModel{
		result: JudgeResult{Decision: "awaiting_review", Items: []JudgedCriterion{{ID: "criterion-1", Status: "satisfied", EvidenceRefs: []string{"missing"}}}},
	}}
	result, err := judge.Judge(context.Background(), JudgeInput{Objective: "修复测试", Criteria: []storage.GoalCriterionItem{{ID: "criterion-1", Text: "测试通过", Required: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Items[0].Status != "unknown" || result.Decision != "continue" {
		t.Fatalf("unverified self report accepted: %+v", result)
	}
}

type fakeCollector struct{ snapshot EvidenceSnapshot }

func (f fakeCollector) Collect(context.Context, string, int64, string) (EvidenceSnapshot, error) {
	return f.snapshot, nil
}

type fakeJudgeModel struct{ result JudgeResult }

func (f fakeJudgeModel) Judge(context.Context, JudgeInput) (JudgeResult, error) {
	return f.result, nil
}
```

另写 `TestConfirmCriterionPersistsUserEvidence`，确认人工确认写入 `kind=user_confirmation`，并校验 `expectedRevision`；旧修订返回 `ErrGoalConflict`，不得覆盖新标准。

- [ ] **Step 2: 运行测试并确认失败**

Run: `go test ./internal/agent -run 'TestJudgeRejects|TestConfirmCriterion' -count=1`

Expected: FAIL，当前 Judge 仅接收最后输出，且没有逐项人工确认入口。

- [ ] **Step 3: 实现证据快照与引用校验**

先固定证据与 Judge 类型：

```go
type EvidenceSnapshot struct {
	Evidence []storage.GoalEvidence
	Revision int64
}

type JudgeInput struct {
	Objective string
	Criteria  []storage.GoalCriterionItem
	Evidence  EvidenceSnapshot
	LastOutput string
}

type JudgedCriterion struct {
	ID           string
	Status       string
	EvidenceRefs []string
	Reason       string
}

type JudgeResult struct {
	Decision string
	Items    []JudgedCriterion
	Reason   string
}

type criterionJudgeModel interface {
	Judge(ctx context.Context, input JudgeInput) (JudgeResult, error)
}

type EvidenceCollector interface {
	Collect(ctx context.Context, goalID string, criterionRevision int64, runID string) (EvidenceSnapshot, error)
}

type EvidenceJudge struct {
	collector EvidenceCollector
	model     criterionJudgeModel
}
```

`EvidenceCollector` 从 `RunResultRepo`、`RunRepo` 和会话任务记录读取实际验证、文件、产物和工作项，不读取诊断轨迹充当业务证据。Judge 返回的每个引用必须通过以下校验：

```go
func evidenceRefsExist(refs []string, snapshot EvidenceSnapshot) bool {
	known := make(map[string]struct{}, len(snapshot.Evidence))
	for _, evidence := range snapshot.Evidence {
		known[evidence.ID] = struct{}{}
	}
	for _, ref := range refs {
		if _, ok := known[ref]; !ok {
			return false
		}
	}
	return true
}
```

不存在或属于其他 Run、其他标准修订的引用一律删除，对应项目降为 `unknown`。模型正文只能作为 `summary`，不能建立证据记录。

- [ ] **Step 4: 保存 Judge 理由并实现人工确认**

`JudgeResult` 保存逐项状态、引用、决策和理由到 `goal_judgments`。人工确认使用原子更新：

```go
func (s *GoalService) ConfirmCriterion(conversationID, goalID, itemID string, expectedRevision int64) error {
	goal, err := s.authorizeGoal(context.Background(), conversationID, goalID)
	if err != nil {
		return err
	}
	if goal.Revision != expectedRevision {
		return ErrGoalConflict
	}
	return s.goalEngine.ConfirmCriterion(context.Background(), goal, itemID)
}
```

只有 `awaiting_review` 且项目为 `unknown` 时允许人工确认；确认记录关联当前标准修订和用户选择的 Goal，不自动确认其他项目。

- [ ] **Step 5: 验证并提交**

Run: `go test ./internal/agent -run 'TestJudge|TestGoalEvidence|TestConfirmCriterion' -count=1 && go test ./internal/services -run 'TestGoal' -count=1`

Expected: 自述完成被拒绝，真实 Run 证据可引用，人工确认可追溯且旧修订被拒绝。

```bash
git add internal/agent/goal_evidence.go internal/agent/goal_evidence_test.go internal/agent/goal.go internal/services/goal_service.go internal/app/app.go
git commit -m "feat(agent): 改为证据驱动的目标验收"
```

---

### Task 5: 完整状态机、标准/预算修订与事件回查

**Files:**
- Create: `internal/agent/goal_state.go`
- Create: `internal/agent/goal_state_test.go`
- Modify: `internal/agent/goal.go`
- Modify: `internal/events/stream_event.go`
- Modify: `internal/services/goal_service.go`
- Modify: `frontend/src/api/index.ts`

**Interfaces:**
- Produces: `GoalTransitionAllowed(from, to string) bool`。
- Produces: `ConfirmCriteria(conversationID, goalID, expectedRevision)`、`UpdateObjective(conversationID, goalID, expectedRevision, objective)`、`UpdateCriteria(conversationID, goalID, expectedRevision, items)`、`UpdateBudget(conversationID, goalID, expectedRevision, budget)`。
- Produces: `GoalProgress.Revision`、`StopReason`、`ActiveDurationMs`。

- [ ] **Step 1: 写状态转换与修订失败测试**

```go
func TestGoalTransitionMatrix(t *testing.T) {
	allowed := [][2]string{{storage.GoalActive, storage.GoalPaused}, {storage.GoalPaused, storage.GoalActive}, {storage.GoalAwaitingReview, storage.GoalCompleted}, {storage.GoalBlocked, storage.GoalActive}}
	for _, pair := range allowed {
		if !GoalTransitionAllowed(pair[0], pair[1]) {
			t.Fatalf("transition %s -> %s should be allowed", pair[0], pair[1])
		}
	}
	for _, pair := range [][2]string{{storage.GoalFailed, storage.GoalActive}, {storage.GoalCompleted, storage.GoalActive}, {storage.GoalCancelled, storage.GoalActive}} {
		if GoalTransitionAllowed(pair[0], pair[1]) {
			t.Fatalf("terminal transition %s -> %s must be rejected", pair[0], pair[1])
		}
	}
}
```

另写 `TestUpdateCriteriaCreatesRevisionAndPauses`，保存后标准修订加一、Goal 为 `paused`，旧证据仍指向旧修订；`TestGoalEventRevision` 验证事件包含 `revision/stopReason/activeDurationMs`。

- [ ] **Step 2: 运行测试并确认失败**

Run: `go test ./internal/agent -run 'TestGoalTransitionMatrix|TestUpdateCriteria|TestGoalEventRevision' -count=1`

Expected: FAIL，当前没有统一转换矩阵和标准修订更新入口。

- [ ] **Step 3: 实现原子状态转换**

状态判断只放在 `goal_state.go`，`GoalEngine` 调用统一函数：

```go
func GoalTransitionAllowed(from, to string) bool {
	switch from {
	case storage.GoalActive:
		return to == storage.GoalPaused || to == storage.GoalBlocked || to == storage.GoalAwaitingReview || to == storage.GoalFailed || to == storage.GoalCancelled
	case storage.GoalPaused, storage.GoalBlocked:
		return to == storage.GoalActive || to == storage.GoalCancelled
	case storage.GoalAwaitingReview:
		return to == storage.GoalCompleted || to == storage.GoalActive || to == storage.GoalCancelled
	default:
		return false
	}
}
```

仓储更新必须同时包含 `id, from, expectedRevision`，并在同一事务写状态、停因、进度、活动计时字段和 `revision=revision+1`。零行更新映射为 `ErrGoalConflict`，不覆盖用户刚执行的暂停、终止或确认。

- [ ] **Step 4: 扩展标准、预算更新和事件**

`ConfirmCriteria` 将当前候选标准标记为用户已确认并保持 `paused`，用户显式继续后才进入 `active`。`UpdateObjective` 用于补充模糊目标，保存新目标文本并增加 `CriterionRevision`。`UpdateCriteria` 先暂停，插入新 `CriterionRevision`，旧证据保持不变；`UpdateBudget` 先暂停并增加 `ExecutionRevision`，新预算必须为正数且不能通过修改预算清除已消耗量。以上操作都校验 `expectedRevision`，并使用 `ErrGoalConflict` 拒绝迟到写入。

事件结构只新增字段：

```go
type GoalProgress struct {
	GoalID           string `json:"goalId"`
	Turn             int    `json:"turn"`
	Status           string `json:"status"`
	Detail           string `json:"detail"`
	InputTokens      int    `json:"inputTokens"`
	OutputTokens     int    `json:"outputTokens"`
	Revision         int64  `json:"revision"`
	StopReason       string `json:"stopReason"`
	ActiveDurationMs int64  `json:"activeDurationMs"`
}
```

事件仅在持久事务提交后发布，事件用于回查，不作为状态事实来源。

- [ ] **Step 5: 生成绑定、验证并提交**

Run: `wails3 generate bindings -ts -d frontend/bindings ./... && go test ./internal/agent -run 'TestGoalTransition|TestUpdateCriteria|TestGoalEventRevision' -count=1 && go test ./internal/services -run 'TestGoal' -count=1 && npm --prefix frontend run build`

Expected: 全部 PASS。

```bash
git add internal/agent/goal_state.go internal/agent/goal_state_test.go internal/agent/goal.go internal/events/stream_event.go internal/services/goal_service.go frontend/bindings frontend/src/api/index.ts
git commit -m "feat(agent): 完善目标状态机与修订事件"
```

---

### Task 6: 活动时间、token 计量与真实进展判定

**Files:**
- Create: `internal/agent/goal_clock.go`
- Create: `internal/agent/goal_clock_test.go`
- Modify: `internal/agent/goal_budget.go`
- Modify: `internal/agent/goal.go`
- Modify: `internal/storage/goal_repo.go`

**Interfaces:**
- Produces: `GoalClock.Now() time.Time`、`GoalEngine.elapsedActive(goal, now)`、`GoalEngine.noteEvidenceProgress(progress, snapshot)`。
- Produces: `goalTokenBudget.record(attemptID string, usage *schema.TokenUsage, estimatedInput, estimatedOutput int)`。

- [ ] **Step 1: 写活动时间与真实进展失败测试**

```go
func TestActiveDurationExcludesPausedTime(t *testing.T) {
	clock := &fakeGoalClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	goal := &storage.Goal{SchemaVersion: 2, ActiveStartedAt: timePtr(clock.now), ActiveHeartbeatAt: timePtr(clock.now)}
	clock.Advance(5 * time.Minute)
	got := elapsedActive(goal, clock.now)
	if got != 5*time.Minute {
		t.Fatalf("active elapsed = %v", got)
	}
	paused := *goal
	paused.ActiveStartedAt = nil
	paused.ActiveHeartbeatAt = nil
	clock.Advance(2 * time.Hour)
	if got := elapsedActive(&paused, clock.now); got != 0 {
		t.Fatalf("paused time counted: %v", got)
	}
}

func TestRepeatedTextWithNewEvidenceCountsAsProgress(t *testing.T) {
	progress := map[string]any{"noProgress": 2}
	noteEvidenceProgress(progress, EvidenceSnapshot{Revision: 4})
	if got := progress["noProgress"]; got != 0 {
		t.Fatalf("new evidence did not reset progress: %v", got)
	}
}

type fakeGoalClock struct{ now time.Time }

func (f *fakeGoalClock) Now() time.Time { return f.now }
func (f *fakeGoalClock) Advance(duration time.Duration) { f.now = f.now.Add(duration) }

func timePtr(value time.Time) *time.Time { return &value }
```

另写 `TestGoalBudgetReplacesEstimateWithActual`，同一 attempt 先记估算 100/20，再记实际 80/30，总量必须为 80/30，不能叠加或继续使用较高估算。

- [ ] **Step 2: 运行测试并确认失败**

Run: `go test ./internal/agent -run 'TestActiveDuration|TestRepeatedText|TestGoalBudgetReplaces' -count=1`

Expected: FAIL，当前使用绝对截止时间、文本指纹和累加式 token 记录。

- [ ] **Step 3: 实现活动时间和崩溃边界**

```go
type GoalClock interface {
	Now() time.Time
}

func elapsedActive(goal *storage.Goal, now time.Time) time.Duration {
	elapsed := time.Duration(goal.ActiveDurationMs) * time.Millisecond
	if goal.SchemaVersion == 2 && goal.ActiveStartedAt != nil {
		elapsed += now.Sub(*goal.ActiveStartedAt)
	}
	return elapsed
}
```

运行期间每 5 秒及每次状态转换写 `active_heartbeat_at`。崩溃恢复只累计到 heartbeat，不能把应用关闭后的时间计入预算。v1 继续使用 `CreatedAt + maxDurationMs`；v2 使用 `elapsedActive` 和 `maxActiveDurationMs`，禁止混用。

- [ ] **Step 4: 实现按 attempt 替换的 token 计量与证据进展**

`goalTokenBudget` 以 `map[attemptID]goalAttemptUsage` 保存每次请求。实际用量到来时替换该 attempt 的估算，未上报才保留估算；不同 attempt 才累计。

`noteEvidenceProgress` 比较已提交的证据修订、验证结果、文件/产物版本和工作项状态，只有没有任何进展时才递增 `noProgress`。正文指纹只写入诊断，不参与状态转换；连续 3 轮无证据进展才进入 `blocked/no_progress`。

- [ ] **Step 5: 验证并提交**

Run: `go test ./internal/agent -run 'TestActiveDuration|TestRepeatedText|TestGoalBudget|TestGoalDeadline' -count=1 && go test ./internal/storage -run 'TestGoal' -count=1`

Expected: 全部 PASS，暂停和关闭不计时，实际用量不重复累计，新证据会重置无进展计数。

```bash
git add internal/agent/goal_clock.go internal/agent/goal_clock_test.go internal/agent/goal_budget.go internal/agent/goal.go internal/storage/goal_repo.go
git commit -m "feat(agent): 改用活动时间与真实目标进展"
```

---

### Task 7: 恢复准入、工作区/模型/权限复核与应用装配

**Files:**
- Create: `internal/services/goal_admission.go`
- Create: `internal/services/goal_admission_test.go`
- Modify: `internal/services/goal_service.go`
- Modify: `internal/storage/goal_repo.go`
- Modify: `internal/app/app.go`

**Interfaces:**
- Produces: `GoalService.resumeAdmission(ctx, goal) (agent.GoalExecutionSnapshot, error)`。
- Consumes: `workspace.Resolver.Resolve`、`ProviderRepo.Get`、`tools.Registry.SnapshotWhitelist`。
- Produces: `GoalAdmissionError{Reason, Detail}`，可映射为 `workspace_changed`、`permission_changed`、`model_unavailable`。

- [ ] **Step 1: 写恢复准入失败测试**

```go
func TestGoalResumeRejectsChangedWorkspaceBeforeModelCall(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-workspace")
	if err := fixture.service.Pause(goal.ConversationID, goal.ID); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(fixture.workspace, "missing")
	if _, err := fixture.db.SQL.ExecContext(context.Background(), `UPDATE conversations SET workspace_path = ? WHERE id = ?`, missing, fixture.conversation.ID); err != nil {
		t.Fatal(err)
	}
	callsBefore := fixture.model.callCount()
	err := fixture.service.Resume(goal.ConversationID, goal.ID)
	if err == nil {
		t.Fatal("resume with invalid workspace should fail")
	}
	if got := fixture.model.callCount(); got != callsBefore {
		t.Fatalf("invalid workspace allowed %d model calls", got-callsBefore)
	}
	got := fixture.loadGoal(goal.ID)
	if got.Status != storage.GoalBlocked || got.StopReason != "workspace_changed" {
		t.Fatalf("goal admission state = %s / %s", got.Status, got.StopReason)
	}
}
```

同类测试覆盖项目关闭、模型端点变化、预设缺失、工具身份变化和未知副作用；每种情况都必须证明模型调用数为 0。

- [ ] **Step 2: 运行测试并确认失败**

Run: `go test ./internal/services -run 'TestGoalResumeRejects' -count=1`

Expected: FAIL，当前恢复只反序列化旧配置，没有准入复核。

- [ ] **Step 3: 实现恢复准入编排**

在 `internal/agent/goal.go` 定义可比较的快照，在 `goal_admission.go` 定义准入错误：

```go
type GoalExecutionSnapshot struct {
	ModelRef       string            `json:"modelRef"`
	EndpointID     string            `json:"endpointId"`
	PresetID       string            `json:"presetId"`
	PermissionMode string            `json:"permissionMode"`
	WorkspacePath  string            `json:"workspacePath"`
	WorkspaceMode  string            `json:"workspaceMode"`
	ToolsJSON      json.RawMessage   `json:"toolsJson"`
}

func (s GoalExecutionSnapshot) ValidateResume(executionJSON string) error {
	var previous GoalExecutionSnapshot
	if err := json.Unmarshal([]byte(executionJSON), &previous); err != nil {
		return err
	}
	if previous.ModelRef != s.ModelRef || previous.EndpointID != s.EndpointID || previous.PresetID != s.PresetID {
		return errors.New("model or preset changed")
	}
	if previous.PermissionMode != s.PermissionMode || previous.WorkspacePath != s.WorkspacePath || previous.WorkspaceMode != s.WorkspaceMode {
		return errors.New("workspace or permission changed")
	}
	if !bytes.Equal(previous.ToolsJSON, s.ToolsJSON) {
		return errors.New("tool snapshot changed")
	}
	return nil
}

type GoalAdmissionError struct {
	Reason string
	Detail string
}

func (e *GoalAdmissionError) Error() string { return e.Detail }
```

`ToolsJSON` 由 Service 将工具快照按名称排序后序列化。v1 使用原有 `goalExecution` 恢复路径，不要求补齐 v2 字段；v2 才执行上述完整快照比较。`GoalService` 需要新增 `engine`、`convRepo`、`resolver`、`toolReg`、`providerRepo` 字段，并在 `app.go` 按既有 PlanService 的同一组依赖注入。

```go
func (s *GoalService) currentExecutionSnapshot(ctx context.Context, conversationID string, effective workspace.EffectiveWorkspace) (agent.GoalExecutionSnapshot, error) {
	conversation, err := s.convRepo.Get(ctx, conversationID)
	if err != nil {
		return agent.GoalExecutionSnapshot{}, err
	}
	preset, err := s.engine.ResolvePreset(ctx, conversation.PresetID, conversation.PresetID)
	if err != nil {
		return agent.GoalExecutionSnapshot{}, err
	}
	providerID, _, err := agent.ParseModelRef(conversation.ModelID)
	if err != nil {
		return agent.GoalExecutionSnapshot{}, err
	}
	provider, err := s.providerRepo.Get(ctx, providerID)
	if err != nil {
		return agent.GoalExecutionSnapshot{}, err
	}
	entries, err := s.toolReg.SnapshotWhitelist(preset.Tools)
	if err != nil {
		return agent.GoalExecutionSnapshot{}, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	toolsJSON, err := json.Marshal(entries)
	if err != nil {
		return agent.GoalExecutionSnapshot{}, err
	}
	return agent.GoalExecutionSnapshot{
		ModelRef: conversation.ModelID, EndpointID: provider.ID + "|" + provider.BaseURL,
		PresetID: preset.ID, PermissionMode: string(preset.PermissionMode),
		WorkspacePath: effective.Path, WorkspaceMode: string(effective.Mode), ToolsJSON: toolsJSON,
	}, nil
}

func (s *GoalService) resumeAdmission(ctx context.Context, goal *storage.Goal) (agent.GoalExecutionSnapshot, error) {
	workspace, err := s.resolver.Resolve(ctx, goal.ConversationID)
	if err != nil {
		return agent.GoalExecutionSnapshot{}, &GoalAdmissionError{Reason: "workspace_changed", Detail: err.Error()}
	}
	snapshot, err := s.currentExecutionSnapshot(ctx, goal.ConversationID, workspace)
	if err != nil {
		return agent.GoalExecutionSnapshot{}, &GoalAdmissionError{Reason: "model_unavailable", Detail: err.Error()}
	}
	if err := snapshot.ValidateResume(goal.ExecutionJSON); err != nil {
		return agent.GoalExecutionSnapshot{}, &GoalAdmissionError{Reason: "permission_changed", Detail: err.Error()}
	}
	return snapshot, nil
}
```

Service 只做解析与比较，是否进入 `blocked` 由 `GoalEngine` 状态机决定。未绑定目录允许不依赖目录的步骤；需要目录的标准或工具没有有效根时不得执行，不能回退到应用默认根。

- [ ] **Step 4: 完善启动恢复和装配**

`RecoverInterrupted` 对 v1 保留原绝对截止时间；v2 将遗留 `active` 转为 `paused/process_interrupted`，活动时间只累计到 heartbeat。恢复阶段不调用模型或工具。

`app.go` 向 `NewGoalService` 注入 `workspace.Resolver`、`tools.Registry`、`ProviderRepo` 和证据仓储；`NewGoalEngine` 注入标准规划器、证据采集器、Judge 和时钟。保持 `internal/app` 集中注册，不在 `main.go` 新建平行装配。

- [ ] **Step 5: 验证并提交**

Run: `go test ./internal/services -run 'TestGoalResume|TestGoalAdmission' -count=1 && go test ./internal/app -run 'TestRecover|TestGoal' -count=1 && go test ./internal/agent -run 'TestGoal' -count=1`

Expected: 所有准入失败都发生在模型调用前，状态与停因持久化正确。

```bash
git add internal/services/goal_admission.go internal/services/goal_admission_test.go internal/services/goal_service.go internal/storage/goal_repo.go internal/app/app.go
git commit -m "feat(services): 增加目标恢复准入复核"
```

---

### Task 8: Composer 直接创建目标并删除启动弹窗

**Files:**
- Modify: `frontend/src/components/Composer.vue`
- Modify: `frontend/src/views/ChatView.vue`
- Modify: `frontend/src/stores/goal.ts`
- Modify: `frontend/src/composables/useComposerActionMode.ts`
- Modify: `frontend/src/composables/useComposerActionMode.test.ts`
- Modify: `frontend/src/components/GoalPanel.vue`
- Delete: `frontend/src/composables/useGoalCreate.ts`

**Interfaces:**
- Consumes: `StartGoalInput{conversationId,requestId,objective,presetId,modelRef,approvalMode}`。
- Produces: Composer `goal(content, modelRef, presetId, approvalMode, requestId)` 事件和 ChatView `onGoal`。
- Produces: `useComposerActionMode().requestId`。

- [ ] **Step 1: 写目标 requestId 生命周期失败测试**

在 `useComposerActionMode.test.ts` 添加：

```ts
it('keeps one request id for the selected goal and clears it on exit', () => {
  const mode = createMode()
  mode?.select('goal')
  const first = mode?.requestId.value
  expect(first).toMatch(/^[0-9a-f-]{36}$/)
  mode?.select('goal')
  expect(mode?.requestId.value).toBe(first)
  mode?.clear()
  expect(mode?.requestId.value).toBeNull()
})
```

- [ ] **Step 2: 运行测试并确认失败**

Run: `npm --prefix frontend exec -- vitest run src/composables/useComposerActionMode.test.ts`

Expected: FAIL，`requestId` 为 `undefined`。

- [ ] **Step 3: 实现 requestId 与 Composer goal 事件**

在 `useComposerActionMode` 中：

```ts
const requestId = ref<string | null>(null)
function select(mode: ComposerActionMode) {
  selected.value = mode
  requestId.value = mode === 'goal' ? requestId.value ?? globalThis.crypto.randomUUID() : null
}
function clear() {
  selected.value = null
  requestId.value = null
}
```

Composer 新增 `goal` emit，目标分支直接发送 `content/modelRef/presetId/approvalMode/requestId`，删除 `requestGoalCreate` 调用。发送成功后清空标签、草稿和 requestId；发送前校验与现有计划分支一致。

- [ ] **Step 4: 在 ChatView 编排创建并删除弹窗**

```ts
const goalActing = ref(false)
async function onGoal(content: string, modelRef: string, presetId: string, approvalMode: string, requestId: string) {
  const conversationId = activeId.value
  if (!conversationId || goalActing.value) return
  goalActing.value = true
  try {
    await goalStore.start({ conversationId, requestId, objective: content, modelRef, presetId, approvalMode, criterion: '', maxTurns: 10, maxTokens: 200_000, maxDurationMin: 0, maxActiveDurationMin: 30 })
    await convStore.reloadMessages(conversationId)
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : '创建目标失败')
  } finally {
    goalActing.value = false
  }
}
```

两个 Composer 实例都注册 `@goal="onGoal"`。删除 `useGoalCreate.ts`、GoalPanel 中的创建 modal 和相关表单状态，避免保留两套创建流程。

- [ ] **Step 5: 验证并提交**

Run: `npm --prefix frontend exec -- vitest run src/composables/useComposerActionMode.test.ts && npm --prefix frontend run build && npm --prefix frontend test`

Expected: 全部 PASS，目标可直接发送，无启动表单，重复点击使用同一 requestId。

```bash
git add frontend/src/components/Composer.vue frontend/src/views/ChatView.vue frontend/src/stores/goal.ts frontend/src/composables/useComposerActionMode.ts frontend/src/composables/useComposerActionMode.test.ts frontend/src/components/GoalPanel.vue frontend/src/composables/useGoalCreate.ts
git commit -m "feat(frontend): 直接通过输入区创建目标"
```

---

### Task 9: Goal 摘要、验收决策卡片、预算设置与事件回查

**Files:**
- Create: `frontend/src/composables/goalPresentation.ts`
- Create: `frontend/src/composables/goalPresentation.test.ts`
- Create: `frontend/src/components/GoalStatusChip.vue`
- Create: `frontend/src/components/GoalDecisionCard.vue`
- Delete: `frontend/src/components/GoalPanel.vue`
- Modify: `frontend/src/stores/goal.ts`
- Modify: `frontend/src/views/ChatView.vue`

**Interfaces:**
- Consumes: `GoalDTO.criteria/criterionRevision/stopReason/revision/activeDurationMs`。
- Consumes: `ConfirmCriterion`、`UpdateCriteria`、`UpdateBudget` 和带 conversationID 的 Goal 操作。
- Produces: `goalPrimaryAction(goal)`、`goalStatusLabel(goal)`、`formatActiveDuration(ms)`。

- [x] **Step 1: 写面板动作与活动时间展示失败测试**

```ts
describe('goal presentation', () => {
  it('offers confirmation only for unknown items awaiting review', () => {
    expect(goalPrimaryAction({ status: 'awaiting_review', criteria: [{ status: 'unknown' }] })).toBe('confirm')
    expect(goalPrimaryAction({ status: 'active', criteria: [{ status: 'unknown' }] })).toBe('pause')
    expect(goalPrimaryAction({ status: 'failed', criteria: [] })).toBe('replace')
  })

  it('formats active duration without adding wall clock time', () => {
    expect(formatActiveDuration(3_600_000 + 65_000)).toBe('1小时1分5秒')
  })
})
```

- [x] **Step 2: 运行测试并确认失败**

Run: `npm --prefix frontend exec -- vitest run src/composables/goalPresentation.test.ts`

Expected: FAIL，模块不存在。

- [x] **Step 3: 实现面板展示辅助函数**

```ts
export function goalPrimaryAction(goal: Pick<GoalDTO, 'status'> & Partial<Pick<GoalDTO, 'criteria'>>): 'pause' | 'resume' | 'confirm' | 'replace' | 'none' {
  if (goal.status === 'active') return 'pause'
  if (goal.status === 'awaiting_review') return 'confirm'
  if (goal.status === 'failed') return 'replace'
  if (goal.status === 'completed' || goal.status === 'cancelled') return 'none'
  return 'resume'
}

export function formatActiveDuration(ms: number): string {
  const seconds = Math.max(0, Math.floor(ms / 1000))
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor((seconds % 3600) / 60)
  const rest = seconds % 60
  return `${hours ? `${hours}小时` : ''}${minutes ? `${minutes}分` : ''}${rest}秒`
}
```

实际 `goalPrimaryAction` 还需接收当前操作状态，执行中禁用按钮，不能只靠状态文字推导正在提交的请求。

- [x] **Step 4: 重构 Goal 摘要、GoalDecisionCard 和 store**

删除顶部 `GoalPanel.vue`，在两个 Composer 实例正上方接入 `GoalStatusChip.vue`，只读显示当前状态和轮次；详细预算与结果留在任务概览。`GoalDecisionCard.vue` 在对话中展示逐项标准与验收操作：

```vue
<section v-for="criterion in goal.criteria" :key="criterion.id" class="goal-criterion">
  <strong>{{ criterion.text }}</strong>
  <span>{{ criterion.status }}</span>
  <button v-for="evidence in criterion.evidence" :key="evidence.id" type="button" @click="emit('open-evidence', evidence)">
    {{ evidence.summary }}
  </button>
  <n-button v-if="goal.status === 'awaiting_review' && criterion.status === 'unknown'" size="tiny" @click="confirmCriterion(criterion.id)">
    人工确认此项
  </n-button>
</section>
```

`open-evidence` 根据 `kind/refId` 直接打开验证、文件或产物，不显示 Run 技术详情。Chip 不提供暂停、终止或 Run 详情；停止当前执行直接复用输入区现有发送/停止按钮并使 Goal 进入 `paused / user_stop`，终止整个 Goal、继续执行、人工确认和高级设置只出现在当前 Goal 决策卡片中。[执行概览统一设计](../../execution-overview-design.md)

同时显示 Judge 理由、标准来源/修订、轮次、token、剩余活动时间和高级设置。编辑目标、标准或预算使用 `expectedRevision=goal.revision`，整体确认和逐项人工确认也携带该修订，冲突后重新加载而不是覆盖。

store 的所有操作带当前 `activeConversationId`；`applyProgress` 只在会话匹配且事件修订不低于当前修订时触发 `load`，旧修订直接忽略。面板事实来自 `GoalService.List`，不再由事件直接改写状态。

- [x] **Step 5: 验证并提交**

Run: `npm --prefix frontend exec -- vitest run src/composables/goalPresentation.test.ts && npm --prefix frontend run build && npm --prefix frontend test`

Expected: 全部 PASS，验证、文件和产物可直接打开，人工确认和修订冲突可见，旧事件不会覆盖新状态。

```bash
git add frontend/src/composables/goalPresentation.ts frontend/src/composables/goalPresentation.test.ts frontend/src/components/GoalStatusChip.vue frontend/src/components/GoalDecisionCard.vue frontend/src/components/GoalPanel.vue frontend/src/stores/goal.ts frontend/src/views/ChatView.vue
git commit -m "feat(frontend): 展示目标逐项证据与预算"
```

---

### Task 10: 旧版兼容、端到端回归、原生验收与文档闭环

**Files:**
- Create: `internal/services/goal_e2e_test.go`
- Modify: `internal/agent/goal_test.go`
- Modify: `docs/m3-autonomy.md`
- Modify: `docs/architecture-design.md`

**Interfaces:**
- Consumes: Tasks 1–9 的全部接口。
- Produces: 可重复执行的 Goal v1/v2 兼容证据和 Windows 原生验收记录。

- [x] **Step 1: 写端到端兼容与故障场景测试**

在 `goal_e2e_test.go` 使用临时 `WALLE_DATA_DIR`、mock OpenAI 服务、fake 模型和真实 SQLite，至少覆盖：

```go
func TestGoalV2EndToEndEvidenceReview(t *testing.T) {
	fixture := newGoalServiceFixture(t, func(context.Context, string, string, string) (bool, string, error) {
		return true, "证据齐全", nil
	})
	goal := fixture.startObjective("修复 checkout 测试，并证明 checkout 测试套件通过", "request-e2e")
	fixture.completeRunWithValidation(goal.ID, "criterion-1", "passed")
	goal = fixture.waitStatus(goal.ID, storage.GoalAwaitingReview)
	if goal.Criteria[0].Evidence[0].Kind != "run_verification" {
		t.Fatalf("missing persisted validation evidence: %+v", goal.Criteria)
	}
	if err := fixture.service.Confirm(goal.ConversationID, goal.ID, goal.Revision); err != nil {
		t.Fatal(err)
	}
	if got := fixture.waitStatus(goal.ID, storage.GoalCompleted); got.StopReason != "" {
		t.Fatalf("completed goal has stop reason: %s", got.StopReason)
	}
}

func (f *goalServiceFixture) startObjective(objective, requestID string) *GoalDTO {
	f.t.Helper()
	input := f.startInput(f.conversation.ID, requestID)
	input.Objective = objective
	return f.start(input)
}

func (f *goalServiceFixture) completeRunWithValidation(goalID, itemID, status string) {
	f.t.Helper()
	var runID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		err := f.db.SQL.QueryRowContext(context.Background(), `SELECT id FROM runs WHERE goal_id = ? ORDER BY created_at DESC LIMIT 1`, goalID).Scan(&runID)
		if err == nil {
			break
		}
		if !errors.Is(err, sql.ErrNoRows) {
			f.t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if runID == "" {
		f.t.Fatalf("goal %s did not create a run", goalID)
	}
	repo := storage.NewRunResultRepo(f.db)
	validation := &storage.RunValidation{RunID: runID, ItemID: itemID, Action: "goal_evidence"}
	if err := repo.StartValidation(context.Background(), validation); err != nil {
		f.t.Fatal(err)
	}
	if err := repo.FinishValidation(context.Background(), validation.ID, status, nil, "checkout suite passed"); err != nil {
		f.t.Fatal(err)
	}
}

func (f *goalServiceFixture) waitStatus(goalID, status string) *GoalDTO {
	f.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		goals, err := f.service.List(f.conversation.ID)
		if err != nil {
			f.t.Fatal(err)
		}
		for _, goal := range goals {
			if goal.ID == goalID && goal.Status == status {
				return &goal
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.t.Fatalf("goal %s did not reach %s", goalID, status)
	return nil
}
```

再分别添加：v1 旧库升级、跨会话操作、重复 requestId、临时故障、预算耗尽、未知副作用、旧修订事件、重复文本但有新证据、模型端点变化和工作区失效。每个场景断言模型调用次数、工具副作用次数、Goal 状态、停因和持久证据，而不只检查返回值。

- [x] **Step 2: 运行端到端测试并修复实现缺口**

Run: `go test ./internal/services -run 'TestGoalV2|TestGoalV1' -count=1`

Expected: 全部 PASS。若失败，先补最小失败用例再修实现，不修改断言迁就旧行为。

- [x] **Step 3: 运行全量检查与跨平台构建**

Run:

```bash
go build ./...
go vet ./...
go test ./internal/...
npm --prefix frontend run build
npm --prefix frontend test
bash scripts/build.sh
```

Expected: 所有命令退出码 0；Windows、Linux、Darwin 目标均成功生成。`gofmt -l` 对本次修改的 Go 文件无输出，不处理无关历史格式债。

- [ ] **Step 4: 执行 Windows 原生验收**

> 2026-12-11 已完成隔离数据目录下的 EXE 启动、0025 迁移、WebView2 加载与 1440×900 主窗口冒烟；完整 Goal 创建、逐项验收、恢复与窄窗交互未自动化验证，保持未勾选。详见 `docs/m3-autonomy.md` §4.1。

使用独立 `WALLE_DATA_DIR` 和本地 mock Provider，在真实 EXE 中逐项验证：

1. 选择「目标」标签并输入明确目标，直接启动，无完成标准或预算弹窗。
2. 安全推导标准可直接启动；模糊或高风险目标先只读澄清，没有执行副作用。
3. Goal 验收决策卡片展示逐项标准、证据链接和 Judge 理由；只有自述没有证据的项目保持 `unknown`。
4. 人工确认只影响当前项目，确认达成后状态为 `completed`。
5. 暂停、受阻、待验收和关闭应用不增加活动时间；恢复后剩余预算正确。
6. 工作区失效、端点变化、工具权限变化和未知副作用均阻止恢复，模型与工具调用数为 0。
7. 连续相同正文但有新证据不会误判；连续 3 轮无真实进展进入阻断。
8. 旧 Goal 仍按原截止时间和原验收条件展示，旧事件不会覆盖新修订。
9. 在 1280×800 与窄窗分栏下，Composer 标签、证据、预算和操作按钮均可见且发送按钮不溢出。

在 `docs/m3-autonomy.md` 只勾选实际完成的项目，并记录构建提交、数据目录隔离方式、测试时间和结果；未执行项目保持未勾选。

- [x] **Step 5: 提交最终闭环**

```bash
git add internal/services/goal_e2e_test.go internal/agent/goal_test.go docs/m3-autonomy.md docs/architecture-design.md
git commit -m "test(services): 完成目标重构兼容与验收"
```

## Final Review Checklist

- [x] v1 旧记录、旧预算和旧证据可读，未被 v2 唯一约束或活动时间语义破坏。
- [x] 创建不再需要启动表单，完成标准来源、修订和用户确认状态可追踪。
- [x] Judge 不再只依赖最后输出，所有证据有真实 Run 和修订来源。
- [x] 所有操作校验 `conversationID + goalID`，创建具备 requestId 幂等。
- [x] 状态机、停因、恢复准入、活动时间和真实进展均有自动化覆盖。
- [x] 事件只用于回查，前端忽略旧修订，诊断轨迹不充当业务证据。
- [ ] 原生窗口验证直接创建、逐项验收、恢复和窄窗布局。
- [x] 文档只声明已实际完成并通过验收的行为。
