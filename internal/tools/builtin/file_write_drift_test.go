package builtin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walle-agent/internal/gitdiff"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

type driftWriteJournal struct {
	writeConflict bool
	began         storage.TaskOperationInput
	finish        storage.FinishTaskOperationInput
}

func (j *driftWriteJournal) BeginOperation(_ context.Context, input storage.TaskOperationInput) (*storage.TaskOperation, error) {
	j.began = input
	return &storage.TaskOperation{ID: "op-drift", WriteConflict: j.writeConflict}, nil
}

func (j *driftWriteJournal) FinishOperation(_ context.Context, result storage.FinishTaskOperationInput) error {
	j.finish = result
	return nil
}

func newDriftFileWriteEntry(t *testing.T, ws string, j *driftWriteJournal) (*tools.Entry, *tools.RunContext) {
	t.Helper()
	writer, err := NewFileWriteWithRecorder(ws, func(context.Context, *storage.RunFile) error { return nil }, func(string) (string, error) { return "snapshot-hash", nil })
	if err != nil {
		t.Fatal(err)
	}
	rc := &tools.RunContext{
		ConversationID: "conv-drift", RunID: "run-drift", Workspace: ws, WorkspaceBound: true,
		WorkspaceMode: storage.WorkspaceBound, PermissionMode: tools.PermAuto,
		OperationJournal: j, Writes: &gitdiff.WriteHistory{},
	}
	entry := tools.Entry{Name: "file_write", Identity: "builtin:file_write", Risk: tools.RiskLow, Effect: tools.EffectReported, Tool: writer}
	return &entry, rc
}

func driftSHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestFileWriteLocalEditAfterExternalFormatSucceedsWithoutConflict(t *testing.T) {
	ws := t.TempDir()
	path := filepath.Join(ws, "A.java")
	initial := "class A {\n int x;\n}\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	j := &driftWriteJournal{}
	entry, rc := newDriftFileWriteEntry(t, ws, j)
	ctx := tools.WithRunContext(t.Context(), rc)

	// 第一次正常局部写入建立基线（写入后的内容记为 H0）。
	if _, err := tools.ExecuteGuarded(ctx, *entry, `{"path":"A.java","oldText":"int x;","content":"int y;"}`, nil); err != nil {
		t.Fatalf("first local edit: %v", err)
	}
	h0 := "class A {\n int y;\n}\n"
	if j.finish.Status != storage.TaskOperationSucceeded {
		t.Fatalf("first finish = %+v", j.finish)
	}
	if got := rc.Writes.WrittenHashes()["A.java"]; got != driftSHA256Hex(h0) {
		t.Fatalf("first WrittenHashes = %q, want %q", got, driftSHA256Hex(h0))
	}
	// 模拟 Spotless 外部格式化：只改排版与空白，落盘内容变为 H1。
	h1 := "class A {\n\n    int y;\n\n}\n"
	if err := os.WriteFile(path, []byte(h1), 0o600); err != nil {
		t.Fatal(err)
	}

	// 基于 H1 当前文本做 oldText 局部修改：必须直接成功，不落写冲突回执。
	out, err := tools.ExecuteGuarded(ctx, *entry, `{"path":"A.java","oldText":"    int y;","content":"    int y = 42;"}`, nil)
	if err != nil {
		t.Fatalf("local edit after external format was blocked: out=%q err=%v", out, err)
	}
	want := "class A {\n\n    int y = 42;\n\n}\n"
	if j.finish.Status != storage.TaskOperationSucceeded || j.finish.ConflictVersion != "" || j.finish.NotStarted {
		t.Fatalf("finish after drift = %+v", j.finish)
	}
	if j.began.KeyVersion != 2 {
		t.Fatalf("oldText write KeyVersion = %d, want 2", j.began.KeyVersion)
	}
	if got, _ := os.ReadFile(path); string(got) != want {
		t.Fatalf("disk = %q, want %q", string(got), want)
	}
	if got := rc.Writes.WrittenHashes()["A.java"]; got != driftSHA256Hex(want) {
		t.Fatalf("WrittenHashes = %q, want %q", got, driftSHA256Hex(want))
	}
}

func TestFileWriteLocalEditMissingOldTextIsOrdinaryNotStarted(t *testing.T) {
	ws := t.TempDir()
	path := filepath.Join(ws, "A.java")
	if err := os.WriteFile(path, []byte("class A {\n int x;\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	j := &driftWriteJournal{}
	entry, rc := newDriftFileWriteEntry(t, ws, j)
	ctx := tools.WithRunContext(t.Context(), rc)
	if _, err := tools.ExecuteGuarded(ctx, *entry, `{"path":"A.java","oldText":"int x;","content":"int y;"}`, nil); err != nil {
		t.Fatalf("first local edit: %v", err)
	}
	formatted := "class A {\n\n    int y;\n\n}\n"
	if err := os.WriteFile(path, []byte(formatted), 0o600); err != nil {
		t.Fatal(err)
	}

	// oldText 在格式化后的当前文本中不存在：普通写前拒绝，not_started=true 且 conflict_version 为空。
	out, err := tools.ExecuteGuarded(ctx, *entry, `{"path":"A.java","oldText":"int x;","content":"int z;"}`, nil)
	if !errors.Is(err, tools.ErrToolRejected) {
		t.Fatalf("missing oldText err = %v (out=%q), want ErrToolRejected", err, out)
	}
	if j.finish.Status != storage.TaskOperationFailed || !j.finish.NotStarted || j.finish.ConflictVersion != "" {
		t.Fatalf("missing oldText finish = %+v, want failed + not_started + empty conflict_version", j.finish)
	}
	var ev tools.EffectEvidence
	if err := json.Unmarshal([]byte(j.finish.Evidence), &ev); err != nil || ev.Reason != "old_text_not_found" {
		t.Fatalf("evidence = %q (reason %q err %v), want old_text_not_found", j.finish.Evidence, ev.Reason, err)
	}
	if got, _ := os.ReadFile(path); string(got) != formatted {
		t.Fatalf("missing oldText modified external file: %q", string(got))
	}
}

func TestFileWriteUnreadableTargetLocalEditRejected(t *testing.T) {
	ws := t.TempDir()
	path := filepath.Join(ws, "huge.txt")
	// 超过文本快照读取上限的普通文件使 ReadVersion 返回 Unavailable != ""（原文不可用于局部替换）。
	original := strings.Repeat("a", 600<<10)
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	j := &driftWriteJournal{}
	entry, rc := newDriftFileWriteEntry(t, ws, j)
	ctx := tools.WithRunContext(t.Context(), rc)

	_, err := tools.ExecuteGuarded(ctx, *entry, `{"path":"huge.txt","oldText":"aaa","content":"bbb"}`, nil)
	if !errors.Is(err, tools.ErrToolRejected) {
		t.Fatalf("unavailable original oldText err = %v, want ErrToolRejected", err)
	}
	if !j.finish.NotStarted || j.finish.ConflictVersion != "" {
		t.Fatalf("unavailable original finish = %+v", j.finish)
	}
	var ev tools.EffectEvidence
	if unmarshalErr := json.Unmarshal([]byte(j.finish.Evidence), &ev); unmarshalErr != nil || !strings.HasPrefix(ev.Reason, "original_") {
		t.Fatalf("evidence reason = %q, want original_* rejection", ev.Reason)
	}
	if info, statErr := os.Stat(path); statErr != nil || info.Size() != int64(len(original)) {
		t.Fatalf("unavailable original target was modified: info=%v err=%v", info, statErr)
	}
}

func TestFileWriteObservesWriteSeqOnRealWriteOnly(t *testing.T) {
	ws := t.TempDir()
	path := filepath.Join(ws, "x.txt")
	if err := os.WriteFile(path, []byte("desired"), 0o600); err != nil {
		t.Fatal(err)
	}
	j := &driftWriteJournal{writeConflict: true}
	entry, rc := newDriftFileWriteEntry(t, ws, j)
	writes := 0
	rc.ObserveTaskFileWrite = func(string) { writes++ }
	ctx := tools.WithRunContext(t.Context(), rc)

	// 1. 已处于写冲突上下文但磁盘内容已与目标一致：走可信 no-op 分支成功，不发生真实写入，不递增写序号。
	if _, err := tools.ExecuteGuarded(ctx, *entry, `{"path":"x.txt","content":"desired"}`, nil); err != nil {
		t.Fatalf("no-op write: %v", err)
	}
	if j.finish.Status != storage.TaskOperationSucceeded || !strings.Contains(j.finish.Evidence, `"noOp":true`) {
		t.Fatalf("expected noOp succeeded receipt, got %+v", j.finish)
	}
	if writes != 0 {
		t.Fatalf("no-op branch incremented write seq: %d", writes)
	}

	// 2. 真实局部写入：递增一次。
	j.writeConflict = false
	if _, err := tools.ExecuteGuarded(ctx, *entry, `{"path":"x.txt","oldText":"desired","content":"changed"}`, nil); err != nil {
		t.Fatalf("real write: %v", err)
	}
	if writes != 1 {
		t.Fatalf("real write seq count = %d, want 1", writes)
	}

	// 3. 写冲突上下文下全量覆盖与当前磁盘不同（被拒）：未真实写入，序号不变。
	if err := os.WriteFile(path, []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	j.writeConflict = true
	out, _ := tools.ExecuteGuarded(ctx, *entry, `{"path":"x.txt","content":"desired"}`, nil)
	if !strings.Contains(out, "工具调用已拒绝") {
		t.Fatalf("conflicting overwrite output = %q, want rejection", out)
	}
	if writes != 1 {
		t.Fatalf("rejected write incremented write seq: %d", writes)
	}
	if got, _ := os.ReadFile(path); string(got) != "external" {
		t.Fatalf("rejected overwrite changed external content: %q", string(got))
	}
}

func TestFileWriteDirectVersionConflictReleasesPendingReservation(t *testing.T) {
	ws := t.TempDir()
	const rel = "blob.bin"
	path := filepath.Join(ws, rel)
	root, err := os.OpenRoot(ws)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	// 超过快照读取上限（512 KiB）使 version.Unavailable="too_large"，全量覆盖因此走非原子句柄直检分支；
	// 该路径在首次写入全新 WriteHistory 时唯一的 ErrWriteConflict 来源就是句柄复核哈希不一致。
	patternA := bytes.Repeat([]byte{'a'}, 2<<20)
	patternB := bytes.Repeat([]byte{'b'}, 2<<20)
	patternC := bytes.Repeat([]byte{'c'}, 2<<20)
	if err := os.WriteFile(path, patternA, 0o600); err != nil {
		t.Fatal(err)
	}
	j := &driftWriteJournal{}
	entry, rc := newDriftFileWriteEntry(t, ws, j)
	ctx := tools.WithRunContext(t.Context(), rc)

	conflictHits := 0
	for attempt := 0; attempt < 30 && conflictHits < 3; attempt++ {
		if err := os.WriteFile(path, patternA, 0o600); err != nil {
			t.Fatal(err)
		}
		// 每次尝试用独立 WriteHistory 隔离状态；后台协程只在磁盘层面覆写文件，不触碰 Go 侧共享变量。
		writes := &gitdiff.WriteHistory{}
		rc.Writes = writes
		j.finish = storage.FinishTaskOperationInput{}

		stop := make(chan struct{})
		done := make(chan struct{})
		started := make(chan struct{})
		go func() {
			defer close(done)
			close(started)
			for {
				select {
				case <-stop:
					return
				default:
				}
				if err := os.WriteFile(path, patternB, 0o600); err == nil {
					_ = os.WriteFile(path, patternC, 0o600)
				}
			}
		}()
		<-started
		_, callErr := tools.ExecuteGuarded(ctx, *entry, `{"path":"blob.bin","content":"replacement"}`, nil)
		close(stop)
		<-done

		// 工具内写冲突经 GuardedTool 转为非致命未执行文本（callErr==nil），冲突事实看回执 failed + not_started + conflict_version；
		// 该参数路径下非空 conflict_version 仅可能来自句柄复核不一致这一处拒绝。
		hitConflict := errors.Is(callErr, gitdiff.ErrWriteConflict) ||
			(j.finish.Status == storage.TaskOperationFailed && j.finish.NotStarted && j.finish.ConflictVersion != "")
		if !hitConflict {
			continue
		}
		conflictHits++

		// 冲突拒绝后盘面已稳定：若预留未释放，会残留 pending 占位，探针写入必在 CaptureWrite 处返回 ErrWriteConflict。
		probeContent := "stable probe baseline\n"
		if err := os.WriteFile(path, []byte(probeContent), 0o600); err != nil {
			t.Fatal(err)
		}
		probe, probeErr := writes.CaptureWrite(rel, gitdiff.ReadVersion(root, rel), probeContent, false, nil)
		if probe != nil {
			probe.Abort()
		}
		if probeErr != nil {
			t.Fatalf("attempt %d: subsequent write after handle version conflict failed (pending reservation leaked?): %v", attempt, probeErr)
		}
	}
	if conflictHits == 0 {
		t.Fatal("未在限定尝试次数内触发句柄版本不一致写冲突分支，测试未覆盖目标路径")
	}
}
