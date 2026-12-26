package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func deliverySHA256(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func setupDriftCompletionHarness(t *testing.T, script func(h *autoTaskHarness, ctx context.Context, turn int) (*schema.Message, error)) (*autoTaskHarness, string) {
	t.Helper()
	var h *autoTaskHarness
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: func(ctx context.Context, turn int) (*schema.Message, error) {
				return script(h, ctx, turn)
			}}, nil
		}
	})
	workspace := t.TempDir()
	if _, err := h.db.SQL.Exec(`UPDATE conversations SET workspace_mode=?,workspace_path=? WHERE id=?`, storage.WorkspaceBound, workspace, h.conversation.ID); err != nil {
		t.Fatal(err)
	}
	h.conversation.WorkspaceMode, h.conversation.WorkspacePath = storage.WorkspaceBound, workspace
	writer, err := builtin.NewFileWriteWithRecorder(workspace, func(context.Context, *storage.RunFile) error { return nil }, func(string) (string, error) { return "snapshot", nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := h.registry.Register(tools.Entry{Name: "file_write", Identity: "builtin:file_write", Tool: writer, Risk: tools.RiskLow, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	reader, err := builtin.NewFileRead(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.registry.Register(tools.Entry{Name: "file_read", Identity: "builtin:file_read", Tool: reader, Risk: tools.RiskLow, Effect: tools.EffectNone}); err != nil {
		t.Fatal(err)
	}
	h.preset.Tools = append(h.preset.Tools, "file_write", "file_read")
	return h, workspace
}

func TestTaskCompleteAcceptsReadAfterFormatWithoutNewWrite(t *testing.T) {
	formatted := "class A {\n\n    int value;\n\n}\n"
	initial := "class A {\n int value;\n}\n"
	var checkBefore, checkAfterDrift *storage.TaskCompletionCheck
	h, workspace := setupDriftCompletionHarness(t, func(h *autoTaskHarness, ctx context.Context, turn int) (*schema.Message, error) {
		switch turn {
		case 1:
			return autoTaskToolCall("write-1", "file_write", `{"path":"A.java","content":"class A {\n int value;\n}\n"}`), nil
		case 2:
			// 模拟 Spotless 外部格式化：模型尚未针对 H1 做新写入。
			if err := os.WriteFile(filepath.Join(h.conversation.WorkspacePath, "A.java"), []byte(formatted), 0o600); err != nil {
				return nil, err
			}
			return autoTaskToolCall("read-after-format", "file_read", `{"path":"A.java"}`), nil
		case 3:
			return autoTaskToolCall("complete", "TaskComplete", `{"summary":"格式化后内容已读取核验","evidence":"file_read 已确认当前排版"}`), nil
		case 4:
			// 仍在同一 Run 内（run.status 仍为 running，ResumeFacts 可用）：直接验证 pinned 终态复核。
			rc, _ := tools.RunContextFrom(ctx)
			opts := RunOptions{Workspace: h.conversation.WorkspacePath}
			checkBefore = h.engine.finalCompletionCheck(ctx, h.conversation.ID, rc.RunID, opts)
			if err := os.WriteFile(filepath.Join(h.conversation.WorkspacePath, "A.java"), []byte("changed after completion"), 0o600); err != nil {
				return nil, err
			}
			checkAfterDrift = h.engine.finalCompletionCheck(ctx, h.conversation.ID, rc.RunID, opts)
			// 恢复交付指纹后结束 Run，验证终态 finalCompletionCheck 同样放行进入 completed。
			if err := os.WriteFile(filepath.Join(h.conversation.WorkspacePath, "A.java"), []byte(formatted), 0o600); err != nil {
				return nil, err
			}
			return schema.AssistantMessage("已完成", nil), nil
		default:
			return schema.AssistantMessage("已完成", nil), nil
		}
	})

	_, _, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "写后读取交付核验", "p::m", h.preset, RunOptions{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	if checkBefore == nil || checkBefore.Invalid {
		t.Fatalf("finalCompletionCheck before post-declaration drift should be valid: %+v", checkBefore)
	}
	if checkAfterDrift == nil || !checkAfterDrift.Invalid {
		t.Fatalf("finalCompletionCheck must reject post-declaration disk drift (pinned non-stale branch): %+v", checkAfterDrift)
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskCompleted {
		t.Fatalf("task state = %s, want completed: %+v", task.State, task)
	}

	// 原写入回执 SHA256 保留审计不回写，仍为格式化前的哈希；proof 持久化 ReadVerified 与格式化后指纹。
	view, err := h.taskRepo.GetView(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var runID string
	foundReceipt := false
	for _, op := range view.Operations {
		if op.ToolName == "file_write" && op.Status == storage.TaskOperationSucceeded {
			foundReceipt = true
			runID = op.RunID
			if op.ConflictVersion != "" {
				t.Fatalf("unexpected conflict recorded: %+v", op)
			}
			var receipt struct {
				SHA256 string `json:"sha256"`
			}
			if err := json.Unmarshal([]byte(op.Evidence), &receipt); err != nil || receipt.SHA256 != deliverySHA256(initial) {
				t.Fatalf("receipt sha256 changed or invalid: evidence=%s err=%v", op.Evidence, err)
			}
		}
	}
	if !foundReceipt {
		t.Fatal("missing file_write receipt")
	}
	completion, err := h.taskRepo.GetCompletion(t.Context(), h.conversation.ID, task.ID, runID)
	if err != nil || completion == nil {
		t.Fatalf("GetCompletion = %+v, err = %v", completion, err)
	}
	files := completion.Files
	if len(files) != 1 || !files[0].ReadVerified || files[0].SHA256 != deliverySHA256(formatted) || !strings.EqualFold(files[0].Path, "A.java") {
		t.Fatalf("completion files = %+v, want single ReadVerified proof for %s", files, deliverySHA256(formatted))
	}
}

func TestTaskCompleteRejectsFormatDriftWithoutRead(t *testing.T) {
	var verifyErr error
	h, workspace := setupDriftCompletionHarness(t, func(h *autoTaskHarness, ctx context.Context, turn int) (*schema.Message, error) {
		switch turn {
		case 1:
			return autoTaskToolCall("write-1", "file_write", `{"path":"A.java","content":"initial"}`), nil
		case 2:
			if err := os.WriteFile(filepath.Join(h.conversation.WorkspacePath, "A.java"), []byte("spotless formatted"), 0o600); err != nil {
				return nil, err
			}
			rc, _ := tools.RunContextFrom(ctx)
			verifyErr = rc.VerifyTaskCompletion(ctx, h.conversation.ID, rc.RunID, &storage.TaskCompletionInput{RequestID: "verify-no-read", Summary: "未读取直接核验"})
			return schema.AssistantMessage("核验已拒绝", nil), nil
		default:
			return schema.AssistantMessage("结束", nil), nil
		}
	})

	_, _, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "格式化后未读取拒绝完成", "p::m", h.preset, RunOptions{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	waitAutoTaskResult(t, done)
	if !errors.Is(verifyErr, errDeliveryChanged) {
		t.Fatalf("VerifyTaskCompletion without read error = %v, want errDeliveryChanged", verifyErr)
	}
	if task := onlyAutoTask(t, h); task.State == storage.ConversationTaskCompleted {
		t.Fatalf("task completed despite missing post-format read: %+v", task)
	}
}

func TestTaskCompleteRejectsReadBeforeLastWrite(t *testing.T) {
	var verifyErr error
	// 场景：写后外部格式化为 fmtContent -> file_read 读到 fmtContent（序号 1）-> 又做了一次 file_write 真实局部修改（序号 2）
	// -> 外部进程又把磁盘改回 fmtContent。此时 seen.sha256 与磁盘哈希一致，但读取发生在最后一次写入之前，必须被 writeSeq 拒绝。
	formatted := "formatted-by-spotless"
	h, workspace := setupDriftCompletionHarness(t, func(h *autoTaskHarness, ctx context.Context, turn int) (*schema.Message, error) {
		switch turn {
		case 1:
			return autoTaskToolCall("write-1", "file_write", `{"path":"A.java","content":"origin"}`), nil
		case 2:
			if err := os.WriteFile(filepath.Join(h.conversation.WorkspacePath, "A.java"), []byte(formatted), 0o600); err != nil {
				return nil, err
			}
			return autoTaskToolCall("read-fmt", "file_read", `{"path":"A.java"}`), nil
		case 3:
			return autoTaskToolCall("write-2", "file_write", `{"path":"A.java","oldText":"formatted-by-spotless","content":"edited-after-read"}`), nil
		case 4:
			if err := os.WriteFile(filepath.Join(h.conversation.WorkspacePath, "A.java"), []byte(formatted), 0o600); err != nil {
				return nil, err
			}
			rc, _ := tools.RunContextFrom(ctx)
			verifyErr = rc.VerifyTaskCompletion(ctx, h.conversation.ID, rc.RunID, &storage.TaskCompletionInput{RequestID: "verify-stale-read", Summary: "写前旧读取不得冒充写后核验"})
			return schema.AssistantMessage("核验已拒绝", nil), nil
		default:
			return schema.AssistantMessage("结束", nil), nil
		}
	})

	_, _, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "读取后又写入拒绝旧读取", "p::m", h.preset, RunOptions{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	waitAutoTaskResult(t, done)
	if !errors.Is(verifyErr, errDeliveryChanged) {
		t.Fatalf("VerifyTaskCompletion with pre-write read error = %v, want errDeliveryChanged", verifyErr)
	}
	if task := onlyAutoTask(t, h); task.State == storage.ConversationTaskCompleted {
		t.Fatalf("task completed despite stale read: %+v", task)
	}
}

func TestTaskCompleteRejectsDiskChangedAfterRead(t *testing.T) {
	var verifyErr error
	h, workspace := setupDriftCompletionHarness(t, func(h *autoTaskHarness, ctx context.Context, turn int) (*schema.Message, error) {
		switch turn {
		case 1:
			return autoTaskToolCall("write-1", "file_write", `{"path":"A.java","content":"origin"}`), nil
		case 2:
			if err := os.WriteFile(filepath.Join(h.conversation.WorkspacePath, "A.java"), []byte("external-1"), 0o600); err != nil {
				return nil, err
			}
			return autoTaskToolCall("read-external-1", "file_read", `{"path":"A.java"}`), nil
		case 3:
			// 读取之后外部进程再次改写磁盘（不经过 file_write），当前磁盘既不等于回执也不等于读取指纹。
			if err := os.WriteFile(filepath.Join(h.conversation.WorkspacePath, "A.java"), []byte("external-2"), 0o600); err != nil {
				return nil, err
			}
			rc, _ := tools.RunContextFrom(ctx)
			verifyErr = rc.VerifyTaskCompletion(ctx, h.conversation.ID, rc.RunID, &storage.TaskCompletionInput{RequestID: "verify-disk-changed", Summary: "读后磁盘再变"})
			return schema.AssistantMessage("核验已拒绝", nil), nil
		default:
			return schema.AssistantMessage("结束", nil), nil
		}
	})

	_, _, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "读取后磁盘再变拒绝完成", "p::m", h.preset, RunOptions{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	waitAutoTaskResult(t, done)
	if !errors.Is(verifyErr, errDeliveryChanged) {
		t.Fatalf("VerifyTaskCompletion after post-read disk change error = %v, want errDeliveryChanged", verifyErr)
	}
	if task := onlyAutoTask(t, h); task.State == storage.ConversationTaskCompleted {
		t.Fatalf("task completed despite post-read disk change: %+v", task)
	}
}
