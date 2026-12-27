package agent

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func TestShellTimeoutFlowsThroughADKAsToolResult(t *testing.T) {
	for _, progressEnabled := range []bool{false, true} {
		name := "legacy_stream"
		if progressEnabled {
			name = "ordered_progress"
		}
		t.Run(name, func(t *testing.T) {
			bus, db := newTestEnv(t)
			workspace := t.TempDir()
			shell, err := builtin.NewShellExec(workspace)
			if err != nil {
				t.Fatal(err)
			}
			registry := tools.NewRegistry()
			if err := registry.Register(tools.Entry{Name: "shell_exec", Identity: "builtin:shell_exec", Risk: tools.RiskLow, Effect: tools.EffectReported, Tool: shell}); err != nil {
				t.Fatal(err)
			}

			var sawModelTimeout atomic.Bool
			command := "sleep 2"
			if runtime.GOOS == "windows" {
				command = "ping -n 3 127.0.0.1"
			}
			arguments := `{"command":` + quoteJSONString(command) + `,"timeout":1}`
			script := &inputAwareScriptModel{script: func(_ context.Context, turn int, input []*schema.Message) (*schema.Message, error) {
				if turn == 1 {
					return schema.AssistantMessage("运行会超时的命令。", []schema.ToolCall{{
						ID: "shell-timeout", Type: "function", Function: schema.FunctionCall{Name: "shell_exec", Arguments: arguments},
					}}), nil
				}
				for _, message := range input {
					if message.Role == schema.Tool && message.ToolCallID == "shell-timeout" && strings.Contains(message.Content, "命令执行超时") {
						sawModelTimeout.Store(true)
					}
				}
				return schema.AssistantMessage("已收到命令超时结果。", nil), nil
			}}

			conversations := storage.NewConversationRepo(db)
			conversation := &storage.Conversation{Title: "Shell 超时", ModelID: MakeModelRef("p", "m")}
			if err := conversations.Create(context.Background(), conversation); err != nil {
				t.Fatal(err)
			}
			engine := NewEngine(EngineDeps{
				Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: storage.NewRunRepo(db, testTaskPolicy()),
				ToolReg: registry, Approval: tools.NewApprovalManager(bus), EnableConversationProgress: progressEnabled,
				ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return script, nil },
			})
			preset := &Preset{ID: "shell-timeout", Tools: []string{"shell_exec"}, PermissionMode: tools.PermAuto}
			engine.presets[preset.ID] = preset

			eventCh, unsubscribe := bus.Subscribe("chat:event")
			defer unsubscribe()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, assistant, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "执行超时命令", MakeModelRef("p", "m"), preset, RunOptions{
				Workspace: workspace, WorkspaceOverride: true, WorkspaceBound: true, WorkspaceMode: storage.WorkspaceBound,
			})
			if err != nil {
				t.Fatal(err)
			}
			var toolResults []map[string]any
			for {
				select {
				case value := <-eventCh:
					event := value.(events.StreamEvent)
					if event.MessageID != assistant.ID {
						continue
					}
					switch event.Type {
					case events.EventToolResult:
						toolResults = append(toolResults, event.Payload.(map[string]any))
					case events.EventError:
						t.Fatalf("unexpected run error: %+v", event.Payload)
					case events.EventDone:
						result := <-done
						if result.Status != storage.StatusDone || result.Err != nil {
							t.Fatalf("run result = %+v", result)
						}
						if !sawModelTimeout.Load() {
							t.Fatal("model did not receive the Shell timeout tool result")
						}
						if len(toolResults) != 1 {
							t.Fatalf("tool results = %+v", toolResults)
						}
						output, _ := toolResults[0]["output"].(string)
						if !strings.Contains(output, "命令执行超时") || strings.Contains(output, "工具未返回结果") {
							t.Fatalf("frontend tool result = %q", output)
						}
						return
					}
				case <-ctx.Done():
					t.Fatalf("run timed out: %v", ctx.Err())
				}
			}
		})
	}
}

func quoteJSONString(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}
