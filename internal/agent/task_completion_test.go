// Package agent 验证会话任务的真实文件回执和冲突授权。
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"
	"walle-agent/internal/workitem"
	"walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func TestWriteConflictAlreadyAppliedSettlesWithoutUserDecision(t *testing.T) {
	var h *autoTaskHarness
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: func(ctx context.Context, turn int) (*schema.Message, error) {
				switch turn {
				case 1:
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"验证内容已一致的写冲突"}`), nil
				case 2:
					rc, _ := tools.RunContextFrom(ctx)
					items, err := h.tasks.List(ctx, rc.RunID)
					if err != nil || len(items) != 1 {
						return nil, fmt.Errorf("missing work item: %v", err)
					}
					return autoTaskToolCall("start", "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":"in_progress"}`, items[0].ID)), nil
				case 3:
					return autoTaskToolCall("first-write", "file_write", `{"path":"item.bat","content":"desired"}`), nil
				case 4:
					if err := os.WriteFile(filepath.Join(h.conversation.WorkspacePath, "item.bat"), []byte("external"), 0o600); err != nil {
						return nil, err
					}
					return autoTaskToolCall("conflict-write", "file_write", `{"path":"item.bat","content":"desired"}`), nil
				case 5:
					if err := os.WriteFile(filepath.Join(h.conversation.WorkspacePath, "item.bat"), []byte("desired"), 0o600); err != nil {
						return nil, err
					}
					return autoTaskToolCall("noop-write", "file_write", `{"path":"item.bat","content":"desired"}`), nil
				case 6:
					rc, _ := tools.RunContextFrom(ctx)
					items, err := h.tasks.List(ctx, rc.RunID)
					if err != nil || len(items) != 1 {
						return nil, fmt.Errorf("missing work item: %v", err)
					}
					return autoTaskToolCall("finish-item", "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":"completed"}`, items[0].ID)), nil
				case 7:
					return autoTaskToolCall("complete", "TaskComplete", `{"summary":"内容已一致","evidence":"目标文件已包含预期内容"}`), nil
				default:
					return schema.AssistantMessage("已完成", nil), nil
				}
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
	h.preset.Tools = append(h.preset.Tools, "file_write")
	_, _, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "验证写冲突自动结算", "p::m", h.preset, RunOptions{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskCompleted {
		t.Fatalf("task = %+v", task)
	}
	view, err := h.taskRepo.GetView(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var conflicts, noOps int
	for _, operation := range view.Operations {
		if operation.ToolName != "file_write" {
			continue
		}
		if operation.ConflictVersion != "" {
			conflicts++
			if !operation.Superseded || operation.SupersessionReasonCode != "content_already_present" {
				t.Fatalf("conflict was not settled by no-op: %+v", operation)
			}
		}
		if strings.Contains(operation.Evidence, `"noOp":true`) {
			noOps++
		}
	}
	if conflicts != 1 || noOps != 1 {
		t.Fatalf("conflict/no-op receipts = %d/%d", conflicts, noOps)
	}
}

func TestWriteConflictAlreadyAppliedWithoutWorkItemSettles(t *testing.T) {
	var h *autoTaskHarness
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				switch turn {
				case 1:
					return autoTaskToolCall("first-write", "file_write", `{"path":"item.bat","content":"desired"}`), nil
				case 2:
					if err := os.WriteFile(filepath.Join(h.conversation.WorkspacePath, "item.bat"), []byte("external"), 0o600); err != nil {
						return nil, err
					}
					return autoTaskToolCall("conflict-write", "file_write", `{"path":"item.bat","content":"desired"}`), nil
				case 3:
					if err := os.WriteFile(filepath.Join(h.conversation.WorkspacePath, "item.bat"), []byte("desired"), 0o600); err != nil {
						return nil, err
					}
					return autoTaskToolCall("noop-write", "file_write", `{"path":"item.bat","content":"desired"}`), nil
				case 4:
					return autoTaskToolCall("complete", "TaskComplete", `{"summary":"内容已一致","evidence":"目标文件已包含预期内容"}`), nil
				default:
					return schema.AssistantMessage("已完成", nil), nil
				}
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
	h.preset.Tools = append(h.preset.Tools, "file_write")
	_, _, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "验证无工作项写冲突自动结算", "p::m", h.preset, RunOptions{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	task := onlyAutoTask(t, h)
	view, err := h.taskRepo.GetView(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.State != storage.ConversationTaskCompleted {
		t.Fatalf("task = %+v view = %+v", task, view)
	}
	var conflicts int
	for _, operation := range view.Operations {
		if operation.ConflictVersion != "" {
			conflicts++
			if operation.WorkItemID != "" || !operation.Superseded || operation.SupersessionReasonCode != "content_already_present" {
				t.Fatalf("no-work-item conflict was not settled by no-op: %+v", operation)
			}
		}
	}
	if conflicts != 1 {
		t.Fatalf("conflict receipts = %d", conflicts)
	}
}

func TestTaskWriteConflictAndCompletionEvidence(t *testing.T) {
	for _, mode := range []string{"conflict", "conflict-changed", "conflict-restart", "delete-before", "delete-after", "outside"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			bus, db := newTestEnv(t)
			root := t.TempDir()
			out := filepath.Join(t.TempDir(), "outside.txt")
			p := filepath.Join(root, "required.txt")
			convs := storage.NewConversationRepo(db)
			c := &storage.Conversation{Title: "复验", ModelID: MakeModelRef("p", "m"), WorkspacePath: root, WorkspaceMode: storage.WorkspaceBound}
			if err := convs.Create(ctx, c); err != nil {
				t.Fatal(err)
			}
			work := workitem.NewManager(storage.NewWorkItemRepo(db, testTaskPolicy()), bus)
			runs := storage.NewRunRepo(db, testTaskPolicy())
			tasks := storage.NewConversationTaskRepo(db, testTaskPolicy())
			writer, err := builtin.NewFileWriteWithRecorder(root, func(context.Context, *storage.RunFile) error { return nil }, func(string) (string, error) { return "snap", nil })
			if err != nil {
				t.Fatal(err)
			}
			reader, err := builtin.NewFileRead(root)
			if err != nil {
				t.Fatal(err)
			}
			complete, err := builtin.NewTaskComplete(work)
			if err != nil {
				t.Fatal(err)
			}
			create, err := builtin.NewTaskCreate(work)
			if err != nil {
				t.Fatal(err)
			}
			update, err := builtin.NewTaskUpdate(work)
			if err != nil {
				t.Fatal(err)
			}
			reg := tools.NewRegistry()
			for _, entry := range []tools.Entry{
				{Name: "file_write", Tool: writer, Risk: tools.RiskHigh, Effect: tools.EffectReported, PostExecutionReview: tools.PostExecutionReviewRequired},
				{Name: "file_read", Tool: reader, Risk: tools.RiskLow, Effect: tools.EffectNone},
				{Name: "TaskCreate", Tool: create, Risk: tools.RiskLow, Effect: tools.EffectNone},
				{Name: "TaskUpdate", Tool: update, Risk: tools.RiskLow, Effect: tools.EffectNone},
				{Name: "TaskComplete", Tool: complete, Risk: tools.RiskLow, Effect: tools.EffectNone},
			} {
				if err = reg.Register(entry); err != nil {
					t.Fatal(err)
				}
			}
			models := 0
			engine := NewEngine(EngineDeps{Bus: bus, ConvRepo: convs, MsgRepo: storage.NewMessageRepo(db), RunRepo: runs, WorkTasks: work, TaskRepo: tasks, ToolReg: reg, Approval: tools.NewApprovalManager(bus), Workspace: root, Resolver: workspace.NewResolver(convs, root, storage.NewWorkspaceRootRepo(db)),
				ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
					models++
					round := models
					return &autoTaskModel{script: func(ctx context.Context, turn int) (*schema.Message, error) {
						if mode == "outside" {
							if turn == 1 {
								raw, _ := json.Marshal(map[string]string{"path": out})
								return autoTaskToolCall("read", "file_read", string(raw)), nil
							}
							return schema.AssistantMessage("done", nil), nil
						}
						write := func(s string) *schema.Message {
							return autoTaskToolCall(fmt.Sprintf("write-%d-%d", round, turn), "file_write", fmt.Sprintf(`{"path":"required.txt","content":%q}`, s))
						}
						managedWrite := func(oldText, content string) *schema.Message {
							return autoTaskToolCall(fmt.Sprintf("rebase-%d-%d", round, turn), "file_write", fmt.Sprintf(`{"path":"required.txt","oldText":%q,"content":%q}`, oldText, content))
						}
						read := func() *schema.Message {
							return autoTaskToolCall(fmt.Sprintf("read-%d-%d", round, turn), "file_read", `{"path":"required.txt"}`)
						}
						complete := func() *schema.Message {
							return autoTaskToolCall(fmt.Sprintf("finish-%d-%d", round, turn), "TaskComplete", `{"summary":"required.txt 已交付","evidence":"已读取当前版本并完成局部重放"}`)
						}
						updateItem := func(status string) *schema.Message {
							rc, ok := tools.RunContextFrom(ctx)
							if !ok {
								return nil
							}
							items, err := work.List(ctx, rc.RunID)
							if err != nil || len(items) != 1 {
								return nil
							}
							return autoTaskToolCall(fmt.Sprintf("item-%d-%d", round, turn), "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":%q}`, items[0].ID, status))
						}
						if strings.HasPrefix(mode, "conflict") && round == 1 {
							if turn == 1 {
								return autoTaskToolCall("create", "TaskCreate", `{"subject":"交付 required.txt"}`), nil
							}
							if turn == 2 {
								return updateItem("in_progress"), nil
							}
							turn -= 2
						}
						if round == 2 {
							switch turn {
							case 1:
								return read(), nil
							case 2:
								return managedWrite("external", "rewrite"), nil
							case 3:
								return updateItem("completed"), nil
							case 4:
								return complete(), nil
							default:
								return schema.AssistantMessage("已完成", nil), nil
							}
						}
						if turn == 1 {
							return write("required"), nil
						}
						if strings.HasPrefix(mode, "conflict") {
							switch turn {
							case 2:
								if err := os.WriteFile(p, []byte("external"), 0600); err != nil {
									return nil, err
								}
								return write("rewrite"), nil
							case 3:
								if mode == "conflict-restart" {
									return schema.AssistantMessage("文件存在冲突，保留当前版本并结束本轮。", nil), nil
								}
								return write("rewrite"), nil
							case 4:
								return read(), nil
							case 5:
								if mode == "conflict-changed" {
									if err := os.WriteFile(p, []byte("newer"), 0600); err != nil {
										return nil, err
									}
								}
								return managedWrite("external", "rewrite"), nil
							case 6:
								if mode == "conflict-changed" {
									return read(), nil
								}
								return updateItem("completed"), nil
							case 7:
								if mode == "conflict-changed" {
									return managedWrite("newer", "rewrite"), nil
								}
								return complete(), nil
							case 8:
								if mode == "conflict-changed" {
									return updateItem("completed"), nil
								}
							case 9:
								if mode == "conflict-changed" {
									return complete(), nil
								}
							default:
								return schema.AssistantMessage("已完成", nil), nil
							}
						}
						if turn == 2 {
							if mode == "delete-before" {
								if err := os.Remove(p); err != nil {
									return nil, err
								}
							}
							return autoTaskToolCall("declared", "TaskComplete", `{"summary":"required.txt 已创建","evidence":"required.txt 存在且内容符合要求"}`), nil
						}
						if turn == 3 && mode == "delete-after" {
							if err := os.Remove(p); err != nil {
								return nil, err
							}
						}
						return schema.AssistantMessage("结束", nil), nil
					}}, nil
				}})
			ch, unsub := bus.Subscribe("chat:event")
			defer unsub()
			preset := &Preset{ID: "audit", Tools: []string{"file_write", "file_read", "TaskCreate", "TaskUpdate", "TaskComplete"}, PermissionMode: tools.PermAuto}
			run := func(options RunOptions) (*storage.ConversationTask, error) {
				options.maxIterations = 16
				_, msg, done, err := engine.RunWithPresetAndOptions(ctx, c.ID, "交付 required.txt", c.ModelID, preset, options)
				if err != nil {
					return nil, err
				}
				timeout := time.After(15 * time.Second)
				approvals := 0
				for {
					select {
					case <-done:
						r, err := runs.Get(ctx, msg.RunID)
						if err != nil {
							return nil, err
						}
						task, err := tasks.GetByRun(ctx, c.ID, r.ID)
						if mode == "outside" {
							if r.Status != storage.RunDone || r.StopReason != "" || approvals != 0 {
								t.Fatalf("outside rejection: %+v", r)
							}
							return nil, nil
						}
						if err != nil {
							return nil, err
						}
						if options.TaskContinuation != nil && approvals != 1 {
							t.Fatalf("retry approvals=%d run=%+v", approvals, r)
						}
						return task, nil
					case raw := <-ch:
						ev := raw.(events.StreamEvent)
						if ev.Type == events.EventInterrupt {
							a := ev.Payload.(tools.ApprovalRequest)
							if a.ToolName != "file_write" {
								t.Fatal(a.ToolName)
							}
							approvals++
							if err := engine.Approval().Resolve(a.ToolCallID, tools.ApprovalDecision{Allow: true}); err != nil {
								t.Fatal(err)
							}
						}
					case <-timeout:
						t.Fatal("timeout")
					}
				}
			}
			first, err := run(RunOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "outside" {
				return
			}
			if mode == "delete-before" || mode == "delete-after" {
				if first.State != storage.ConversationTaskReady {
					t.Fatalf("missing file completed: %+v", first)
				}
				_, err := tasks.GetCompletion(ctx, c.ID, first.ID, first.LatestRunID)
				if mode == "delete-before" && !errors.Is(err, storage.ErrNotFound) || mode == "delete-after" && err != nil {
					t.Fatalf("unexpected candidate: %v", err)
				}
				return
			}
			latest, err := runs.Get(ctx, first.LatestRunID)
			if err != nil || latest.Status != storage.RunDone || latest.StopReason != "" {
				t.Fatalf("write conflict interrupted the Run: %+v, %v", latest, err)
			}
			if mode == "conflict-restart" {
				if first.State != storage.ConversationTaskReady {
					t.Fatalf("unresolved conflict task = %+v", first)
				}
				second, err := run(RunOptions{TaskContinuation: &RunTaskContinuation{TaskID: first.ID, ExpectedRevision: first.Revision, RequestID: "rebase-after-restart"}})
				if err != nil {
					t.Fatal(err)
				}
				if second.State != storage.ConversationTaskCompleted {
					t.Fatalf("safe rebase after restart did not complete: %+v", second)
				}
			} else if first.State != storage.ConversationTaskCompleted {
				view, viewErr := tasks.GetView(ctx, c.ID, first.ID)
				t.Fatalf("safe rebase did not complete: %+v view=%+v err=%v", first, view, viewErr)
			}
			b, err := os.ReadFile(p)
			if err != nil || string(b) != "rewrite" {
				t.Fatalf("rebased content = %q, %v", b, err)
			}
			ops, err := tasks.ListOperations(ctx, c.ID, first.ID)
			if err != nil {
				t.Fatal(err)
			}
			var conflicts, rebases int
			for _, op := range ops {
				if op.ConflictVersion != "" && op.Status == storage.TaskOperationFailed {
					conflicts++
					if !op.Superseded || op.SupersessionReasonCode != "same_path_rebase" {
						t.Fatalf("conflict was not settled by safe rebase: %+v", op)
					}
				}
				if op.ToolName == "file_write" && op.Status == storage.TaskOperationSucceeded && op.KeyVersion == 2 {
					rebases++
				}
			}
			if conflicts < 1 || rebases == 0 {
				t.Fatalf("conflict/rebase receipts = %d/%d", conflicts, rebases)
			}
		})
	}
}
