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
			reg := tools.NewRegistry()
			for _, entry := range []tools.Entry{{Name: "file_write", Tool: writer, Risk: tools.RiskHigh, Effect: tools.EffectReported, PostExecutionReview: tools.PostExecutionReviewRequired}, {Name: "file_read", Tool: reader, Risk: tools.RiskLow, Effect: tools.EffectNone}, {Name: "TaskComplete", Tool: complete, Risk: tools.RiskLow, Effect: tools.EffectNone}} {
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
						if round == 2 && turn == 1 {
							return write("rewrite"), nil
						}
						if round == 2 && turn == 2 {
							return autoTaskToolCall("finish", "TaskComplete", `{"summary":"用户已确认重试","evidence":"required.txt 写入完成"}`), nil
						}
						if round == 1 {
							if turn == 1 {
								return write("required"), nil
							}
							if turn == 2 {
								if strings.HasPrefix(mode, "conflict") {
									if err := os.WriteFile(p, []byte("external"), 0600); err != nil {
										return nil, err
									}
									return write("rewrite"), nil
								}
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
						}
						return schema.AssistantMessage("结束", nil), nil
					}}, nil
				}})
			ch, unsub := bus.Subscribe("chat:event")
			defer unsub()
			preset := &Preset{ID: "audit", Tools: []string{"file_write", "file_read", "TaskComplete"}, PermissionMode: tools.PermAuto}
			run := func(options RunOptions) (*storage.ConversationTask, error) {
				options.maxIterations = 5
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
			if first.StopReason != storage.RunStopWriteConflict || first.State != storage.ConversationTaskNeedsReview {
				t.Fatalf("unexpected stop %+v", first)
			}
			resume := func(rev int64, key string) (*storage.ConversationTask, error) {
				return run(RunOptions{TaskContinuation: &RunTaskContinuation{TaskID: first.ID, ExpectedRevision: rev, RequestID: key}})
			}
			if _, err = resume(first.Revision, "blocked"); !errors.Is(err, storage.ErrTaskNeedsReview) || models != 1 {
				t.Fatalf("ordinary continue: %v models=%d", err, models)
			}
			ops, err := tasks.ListOperations(ctx, c.ID, first.ID)
			if err != nil {
				t.Fatal(err)
			}
			var conflict string
			for _, op := range ops {
				if op.ConflictVersion != "" {
					conflict = op.ID
				}
			}
			if conflict == "" {
				t.Fatal("no conflict receipt")
			}
			authorized, err := tasks.ResolveOperation(ctx, storage.ResolveTaskOperationInput{ConversationID: c.ID, TaskID: first.ID, OperationID: conflict, ExpectedRevision: first.Revision, Decision: "retry_authorized"})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "conflict-restart" {
				if _, err = tasks.RecoverInterrupted(ctx); err != nil {
					t.Fatal(err)
				}
				after, err := tasks.Get(ctx, c.ID, first.ID)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = resume(after.Revision, "expired"); !errors.Is(err, storage.ErrTaskNeedsReview) {
					t.Fatalf("approval survived restart: %v", err)
				}
				return
			}
			if mode == "conflict-changed" {
				if err = os.WriteFile(p, []byte("newer"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			second, err := resume(authorized.Revision, "approved")
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "conflict-changed" {
				if string(b) != "newer" || second.State != storage.ConversationTaskNeedsReview {
					t.Fatalf("overwrote changed version: %s %+v", b, second)
				}
			} else if string(b) != "rewrite" || second.State != storage.ConversationTaskCompleted {
				t.Fatalf("authorized retry failed: %s %+v", b, second)
			}
			ops, err = tasks.ListOperations(ctx, c.ID, first.ID)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, op := range ops {
				if op.RetryOf == conflict {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("expected one retry, got %d", count)
			}
		})
	}
}
