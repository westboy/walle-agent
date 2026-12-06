package builtin

import (
	"context"
	"strings"
	"testing"

	"walle-agent/internal/artifact"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

// setupArtifactEnv 搭建临时 DB + 产物管理器 + 测试会话。
func setupArtifactEnv(t *testing.T) (*artifact.Manager, *storage.ConversationRepo, string) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	convRepo := storage.NewConversationRepo(db)
	conv := &storage.Conversation{Title: "工具测试"}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatalf("create conv: %v", err)
	}
	if _, err := storage.NewRunRepo(db).Prepare(context.Background(), storage.PrepareRunInput{
		RunID: "run-1", ConversationID: conv.ID, Content: "产物工具测试",
	}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	mgr := artifact.NewManager(storage.NewArtifactRepo(db), eventbus.New(64))
	return mgr, convRepo, conv.ID
}

// TestSaveArtifactTool 覆盖工具保存链路：
// 新建返回 artifactId+version=1，带 artifactId 更新产生 version=2，
// 缺 RunContext / 非法类型 / 跨会话误改均以可读文本回落（不中断 Run）。
func TestSaveArtifactTool(t *testing.T) {
	mgr, convRepo, convID := setupArtifactEnv(t)
	tl, err := NewSaveArtifact(mgr)
	if err != nil {
		t.Fatal(err)
	}

	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		ConversationID: convID, RunID: "run-1", MessageID: "msg-1",
	})

	// 新建
	out, err := tl.InvokableRun(ctx, `{"type":"markdown","title":"旅行计划","content":"# 第一天"}`)
	if err != nil {
		t.Fatalf("invoke create: %v", err)
	}
	if !strings.Contains(out, "version=1") || !strings.Contains(out, "artifactId=") {
		t.Fatalf("create output missing artifactId/version: %s", out)
	}
	artifactID := extractField(t, out, "artifactId=")

	// 更新（同一 artifactId）→ version=2
	out, err = tl.InvokableRun(ctx, `{"type":"markdown","title":"旅行计划","content":"# 第二天","artifactId":"`+artifactID+`"}`)
	if err != nil {
		t.Fatalf("invoke update: %v", err)
	}
	if !strings.Contains(out, "version=2") {
		t.Fatalf("update output missing version=2: %s", out)
	}

	// 落库验证：两个版本，当前版本 2
	a, versions, err := mgr.Detail(context.Background(), artifactID)
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if a.CurrentVersion != 2 || len(versions) != 2 || a.RunID != "run-1" {
		t.Fatalf("unexpected persisted artifact: %+v versions=%d", a, len(versions))
	}

	// 非法类型：可读文本回落，非 error（不中断 Run）
	out, err = tl.InvokableRun(ctx, `{"type":"text","title":"x","content":"y"}`)
	if err != nil {
		t.Fatalf("invalid type should not error: %v", err)
	}
	if !strings.Contains(out, "保存失败") {
		t.Fatalf("invalid type output = %q", out)
	}

	// 缺少 RunContext
	out, err = tl.InvokableRun(context.Background(), `{"type":"markdown","content":"x"}`)
	if err != nil {
		t.Fatalf("missing rc should not error: %v", err)
	}
	if !strings.Contains(out, "会话上下文") {
		t.Fatalf("missing rc output = %q", out)
	}

	// 跨会话误改被拒
	other := &storage.Conversation{Title: "别的会话"}
	if err := convRepo.Create(context.Background(), other); err != nil {
		t.Fatalf("create other conv: %v", err)
	}
	otherCtx := tools.WithRunContext(context.Background(), &tools.RunContext{ConversationID: other.ID, RunID: "run-2"})
	out, err = tl.InvokableRun(otherCtx, `{"type":"markdown","content":"x","artifactId":"`+artifactID+`"}`)
	if err != nil {
		t.Fatalf("cross-conversation should not error: %v", err)
	}
	if !strings.Contains(out, "不属于当前会话") {
		t.Fatalf("cross-conversation output = %q", out)
	}
}

// extractField 从工具输出提取 "key=value," 形式的字段值。
func extractField(t *testing.T, out, key string) string {
	t.Helper()
	idx := strings.Index(out, key)
	if idx < 0 {
		t.Fatalf("field %s not found in %q", key, out)
	}
	rest := out[idx+len(key):]
	end := strings.IndexAny(rest, "，。)")
	if end < 0 {
		t.Fatalf("field %s not terminated in %q", key, out)
	}
	return rest[:end]
}
