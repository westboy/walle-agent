package agent

import (
	"context"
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
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestRunSnapshotFinalCheck(t *testing.T) {
	for i, tc := range []struct{ name, command, state string }{
		{"shell changed same file", "echo later>README.v2.md", "conflict"},
		{"shell verification only", "echo ok", "available"},
	} {
		println(i)
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			bus, db := newTestEnv(t)
			root := t.TempDir()
			convs := storage.NewConversationRepo(db)
			c := &storage.Conversation{Title: "混合写入", WorkspacePath: root, WorkspaceMode: storage.WorkspaceBound}
			if err := convs.Create(ctx, c); err != nil {
				t.Fatal(err)
			}
			repo := storage.NewRunResultRepo(db)
			reg := tools.NewRegistry()
			write, err := builtin.NewFileWriteWithRecorder(root, repo.AddFile, repo.SaveOriginal)
			if err != nil {
				t.Fatal(err)
			}
			shell, err := builtin.NewShellExec(root)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range []tools.Entry{
				{Name: "file_write", Tool: write, Risk: tools.RiskLow, Effect: tools.EffectReported},
				{Name: "shell_exec", Tool: shell, Risk: tools.RiskLow, Effect: tools.EffectReported},
			} {
				if err := reg.Register(entry); err != nil {
					t.Fatal(err)
				}
			}
			cm := &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				switch turn {
				case 1:
					return autoTaskToolCall("write", "file_write", `{"path":"README.v2.md","content":"managed"}`), nil
				case 2:
					return autoTaskToolCall("command", "shell_exec", `{"command":"`+tc.command+`"}`), nil
				default:
					return schema.AssistantMessage("完成", nil), nil
				}
			}}
			logCore, logs := observer.New(zap.DebugLevel)
			engine := NewEngine(EngineDeps{Bus: bus, Workspace: root, Logger: zap.New(logCore), ConvRepo: convs, MsgRepo: storage.NewMessageRepo(db),
				RunRepo: storage.NewRunRepo(db, testTaskPolicy()), ToolReg: reg, Approval: tools.NewApprovalManager(bus),
				ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return cm, nil }})
			_, reply, done, err := engine.Run(ctx, c.ID, "生成并检查", "p::m", "standard")
			if err != nil {
				t.Fatal(err)
			}
			if result := waitAutoTaskResult(t, done); result.Status != storage.StatusDone {
				t.Fatal(result.Err)
			}
			data, err := os.ReadFile(filepath.Join(root, "README.v2.md"))
			if err != nil || (tc.state == "conflict" && !strings.Contains(string(data), "later")) {
				t.Fatalf("fixture: %q %v", data, err)
			}
			files, err := repo.ListFiles(ctx, reply.RunID)
			if err != nil || len(files) != 1 || files[0].UndoState != tc.state {
				t.Fatalf("wanted %s, files=%+v err=%v", tc.state, files, err)
			}
			diff, err := repo.FileDiff(ctx, reply.RunID, root, "README.v2.md")
			if err != nil || !strings.Contains(diff, "+managed") || strings.Contains(diff, "later") {
				t.Fatalf("snapshot replaced: %q %v", diff, err)
			}
			diagnostics := logs.FilterMessage("snapshot.conflict")
			if tc.state == "available" {
				if diagnostics.Len() != 0 {
					t.Fatal("read-only command reported a conflict")
				}
				return
			}
			if diagnostics.Len() != 1 {
				t.Fatal("missing conflict diagnostic")
			}
			// 文件后来恢复为相同字节也不能让过期的撤销请求绕过已记录的冲突。
			if err := os.WriteFile(filepath.Join(root, "README.v2.md"), []byte("managed"), 0600); err != nil {
				t.Fatal(err)
			}
			run := &storage.Run{ID: reply.RunID, ConversationID: c.ID, WorkspacePath: root}
			err = repo.UndoFiles(ctx, run, []string{"README.v2.md"}, func([]storage.FileUndo, func() error) error {
				t.Fatal("blocked file reached undo")
				return nil
			})
			if !errors.Is(err, storage.ErrUndoUnavailable) {
				t.Fatalf("expected persistent undo blocker, got %v", err)
			}
		})
	}
}
