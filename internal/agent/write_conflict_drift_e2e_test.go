package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"
	"walle-agent/internal/workitem"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func setupE2EFileTools(t *testing.T, h *autoTaskHarness, workspace string) {
	t.Helper()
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
}

func updateWorkItemStatus(t *testing.T, ctx context.Context, h *autoTaskHarness, index int, status string) string {
	t.Helper()
	rc, _ := tools.RunContextFrom(ctx)
	items, err := h.tasks.List(ctx, rc.RunID)
	if err != nil || len(items) <= index {
		t.Fatalf("work items = %d, err = %v, want index %d", len(items), err, index)
	}
	if status == storage.WorkItemInProgress {
		return `{"taskId":"` + items[index].ID + `","status":"in_progress"}`
	}
	return `{"taskId":"` + items[index].ID + `","status":"completed"}`
}

// TestSpotlessDriftWithCompletedWorkItemsDoesNotBlockDelivery 精确复刻截图事故场景：
// 工作项 2/2 全部 completed（无 in_progress）后，外部格式化器改动已写文件；模型对部分文件做基于当前文本的局部修改、
// 对只被格式化的文件只做 file_read 核验，最终 TaskComplete 一次通过且不产生任何写冲突记录。
func TestSpotlessDriftWithCompletedWorkItemsDoesNotBlockDelivery(t *testing.T) {
	formattedA := "class A {\n\n    int value = 1;\n\n}\n"
	formattedB := "class B {\n    int value = 2;\n}\n"
	var h *autoTaskHarness
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: func(ctx context.Context, turn int) (*schema.Message, error) {
				switch turn {
				case 1:
					return autoTaskToolCall("create-a", "TaskCreate", `{"subject":"修改 A.java"}`), nil
				case 2:
					return autoTaskToolCall("create-b", "TaskCreate", `{"subject":"修改 B.java"}`), nil
				case 3:
					return autoTaskToolCall("start-a", "TaskUpdate", updateWorkItemStatus(t, ctx, h, 0, storage.WorkItemInProgress)), nil
				case 4:
					return autoTaskToolCall("done-a", "TaskUpdate", updateWorkItemStatus(t, ctx, h, 0, storage.WorkItemCompleted)), nil
				case 5:
					return autoTaskToolCall("start-b", "TaskUpdate", updateWorkItemStatus(t, ctx, h, 1, storage.WorkItemInProgress)), nil
				case 6:
					return autoTaskToolCall("done-b", "TaskUpdate", updateWorkItemStatus(t, ctx, h, 1, storage.WorkItemCompleted)), nil
				case 7:
					return autoTaskToolCall("write-a", "file_write", `{"path":"A.java","content":"class A {\n int value = 1;\n}\n"}`), nil
				case 8:
					return autoTaskToolCall("write-b", "file_write", `{"path":"B.java","content":"class B {\n int value = 2;\n}\n"}`), nil
				case 9:
					// 工作项已全部完成、无 in_progress 时发生外部格式化，随后模型基于当前文本局部修改 A.java。
					if err := os.WriteFile(filepath.Join(h.conversation.WorkspacePath, "A.java"), []byte(formattedA), 0o600); err != nil {
						return nil, err
					}
					if err := os.WriteFile(filepath.Join(h.conversation.WorkspacePath, "B.java"), []byte(formattedB), 0o600); err != nil {
						return nil, err
					}
					return autoTaskToolCall("local-a-after-fmt", "file_write", `{"path":"A.java","oldText":"int value = 1;","content":"int value = 100;"}`), nil
				case 10:
					// A.java 应已包含格式化空行与新局部修改，且不产生冲突记录。
					data, err := os.ReadFile(filepath.Join(h.conversation.WorkspacePath, "A.java"))
					if err != nil {
						return nil, err
					}
					if string(data) != "class A {\n\n    int value = 100;\n\n}\n" {
						t.Fatalf("A.java after local replay = %q", string(data))
					}
					var conflicts int
					if err := h.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_operations WHERE conflict_version<>''`).Scan(&conflicts); err != nil || conflicts != 0 {
						t.Fatalf("conflict count after local replay = %d, err = %v, want 0", conflicts, err)
					}
					// 只对 B.java 做 file_read 核验（不再修改）。
					return autoTaskToolCall("read-b-after-fmt", "file_read", `{"path":"B.java"}`), nil
				case 11:
					return autoTaskToolCall("complete", "TaskComplete", `{"summary":"格式化后修改与核验均已完成","evidence":"A 已局部更新，B 已读取核验"}`), nil
				default:
					return schema.AssistantMessage("已完成", nil), nil
				}
			}}, nil
		}
	})
	workspace := t.TempDir()
	setupE2EFileTools(t, h, workspace)

	_, _, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "复刻 Spotless 格式化后交付", "p::m", h.preset, RunOptions{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskCompleted {
		t.Fatalf("task = %+v, want completed", task)
	}
	view, err := h.taskRepo.GetView(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	conflicts := 0
	for _, op := range view.Operations {
		if op.ConflictVersion != "" {
			conflicts++
		}
	}
	if conflicts != 0 {
		t.Fatalf("conflict operations = %d, want 0", conflicts)
	}
	if proj := workitem.ProjectRecovery(view.Task, view.Items, view.Operations, nil); proj.Kind == workitem.RecoveryReviewOperations {
		t.Fatalf("recovery projection still review_operations: %+v", proj)
	}
}

// TestFullOverwriteDriftConflictSettlesByLocalEditWithCompletedWorkItems 验证真全量覆盖冲突的安全兜底与自愈闭环：
// 工作项全部完成后全量覆盖仍落 1 条无工作项冲突行（保护外部改动不被盲覆盖）；模型读取并改用 oldText 局部修改后，
// 原冲突按 same_path_rebase 自动 superseded，TaskComplete 成功完成。
func TestFullOverwriteDriftConflictSettlesByLocalEditWithCompletedWorkItems(t *testing.T) {
	formattedH1 := "class A {\n    int value = 1;\n}\n"
	var conflictOpID string
	var h *autoTaskHarness
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: func(ctx context.Context, turn int) (*schema.Message, error) {
				switch turn {
				case 1:
					return autoTaskToolCall("create-a", "TaskCreate", `{"subject":"修改 A.java"}`), nil
				case 2:
					return autoTaskToolCall("start-a", "TaskUpdate", updateWorkItemStatus(t, ctx, h, 0, storage.WorkItemInProgress)), nil
				case 3:
					return autoTaskToolCall("done-a", "TaskUpdate", updateWorkItemStatus(t, ctx, h, 0, storage.WorkItemCompleted)), nil
				case 4:
					return autoTaskToolCall("write-h0", "file_write", `{"path":"A.java","content":"class A { int value = 1; }\n"}`), nil
				case 5:
					if err := os.WriteFile(filepath.Join(h.conversation.WorkspacePath, "A.java"), []byte(formattedH1), 0o600); err != nil {
						return nil, err
					}
					return autoTaskToolCall("overwrite-h0", "file_write", `{"path":"A.java","content":"class A { int value = 2; }\n"}`), nil
				case 6:
					// 上一步全量覆盖应被写前拒绝并落 1 条无工作项冲突行，外部格式化内容未被覆盖。
					if got, err := os.ReadFile(filepath.Join(h.conversation.WorkspacePath, "A.java")); err != nil || string(got) != formattedH1 {
						t.Fatalf("external content overwritten: %q err=%v", string(got), err)
					}
					rows, err := h.db.SQL.Query(`SELECT id, COALESCE(work_item_id,'') FROM conversation_task_operations WHERE conflict_version<>'' AND superseded=0`)
					if err != nil {
						return nil, err
					}
					defer rows.Close()
					count := 0
					for rows.Next() {
						var id, itemID string
						if err := rows.Scan(&id, &itemID); err != nil {
							return nil, err
						}
						if itemID != "" {
							t.Fatalf("expected work_item_id empty for conflict row, got %q", itemID)
						}
						conflictOpID = id
						count++
					}
					if err := rows.Err(); err != nil || count != 1 {
						t.Fatalf("pending conflict rows = %d, err = %v, want 1", count, err)
					}
					return autoTaskToolCall("read-current", "file_read", `{"path":"A.java"}`), nil
				case 7:
					return autoTaskToolCall("local-replay", "file_write", `{"path":"A.java","oldText":"int value = 1;","content":"int value = 2;"}`), nil
				case 8:
					// 局部修改成功后原冲突应立即按 same_path_rebase 自动结算，且操作复核不再阻塞。
					var superseded bool
					var reason string
					if err := h.db.SQL.QueryRow(`SELECT superseded, COALESCE((SELECT reason_code FROM conversation_task_operation_supersessions s WHERE s.rejected_operation_id=o.id LIMIT 1),'') FROM conversation_task_operations o WHERE id=?`, conflictOpID).Scan(&superseded, &reason); err != nil {
						return nil, err
					}
					if !superseded || reason != "same_path_rebase" {
						t.Fatalf("conflict superseded=%v reason=%q, want superseded=true same_path_rebase", superseded, reason)
					}
					return autoTaskToolCall("complete", "TaskComplete", `{"summary":"局部修改完成并自动结算冲突","evidence":"局部重放回执成功"}`), nil
				default:
					return schema.AssistantMessage("已完成", nil), nil
				}
			}}, nil
		}
	})
	workspace := t.TempDir()
	setupE2EFileTools(t, h, workspace)

	_, _, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "全量覆盖冲突后局部修改自愈", "p::m", h.preset, RunOptions{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskCompleted {
		t.Fatalf("task = %+v, want completed", task)
	}
	view, err := h.taskRepo.GetView(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	pendingConflicts := 0
	settled := false
	for _, op := range view.Operations {
		if op.ConflictVersion != "" {
			if !op.Superseded {
				pendingConflicts++
			} else if op.ID == conflictOpID {
				settled = true
				if op.SupersessionReasonCode != "same_path_rebase" {
					b, _ := json.Marshal(op.SupersessionReasonCode)
					t.Fatalf("unexpected supersession reason: %s", string(b))
				}
			}
		}
	}
	if !settled || pendingConflicts != 0 {
		t.Fatalf("settled=%v pendingConflicts=%d, want true and 0", settled, pendingConflicts)
	}
	if proj := workitem.ProjectRecovery(view.Task, view.Items, view.Operations, nil); proj.Kind == workitem.RecoveryReviewOperations {
		t.Fatalf("recovery projection still review_operations: %+v", proj)
	}
}
