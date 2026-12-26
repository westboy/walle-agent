package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// TestRunPublishesFileChangedAfterCommittedWrite 验证引擎在真实写入后发布安全摘要，并且不进入诊断轨迹。
func TestRunPublishesFileChangedAfterCommittedWrite(t *testing.T) {
	bus, db := newTestEnv(t)
	workspace := t.TempDir()
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "文件变更", WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	results := storage.NewRunResultRepo(db)
	writer, err := builtin.NewFileWriteWithRecorder(workspace, results.AddFile, results.SaveOriginal)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.Register(tools.Entry{Name: "file_write", Tool: writer, Risk: tools.RiskLow, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	preset := DefaultPreset()
	preset.ID = "file-change-test"
	preset.Tools = []string{"file_write"}
	preset.PermissionMode = tools.PermAuto
	script := &documentE2EModel{steps: []*schema.Message{
		autoTaskToolCall("write", "file_write", `{"path":"src/a.go","content":"package a\n"}`),
		schema.AssistantMessage("已写入。", nil),
	}}
	engine := NewEngine(EngineDeps{
		Bus: bus, Workspace: workspace, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db),
		RunRepo: storage.NewRunRepo(db, testTaskPolicy()), ToolReg: registry, EnableConversationProgress: true,
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return script, nil },
	})
	engine.presets[preset.ID] = preset
	eventCh, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	_, assistant, done, err := engine.RunWithPresetAndOptions(context.Background(), conversation.ID, "写入文件", MakeModelRef("p", "m"), preset, RunOptions{maxIterations: 4})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("run result = %+v", result)
	}
	var fileEvents []events.StreamEvent
	var doneEvent events.StreamEvent
	deadline := time.After(3 * time.Second)
	for doneEvent.Type == "" {
		select {
		case value := <-eventCh:
			event := value.(events.StreamEvent)
			if event.Type == events.EventRunFileChanged {
				fileEvents = append(fileEvents, event)
			}
			if event.Type == events.EventDone {
				doneEvent = event
			}
		case <-deadline:
			t.Fatal("missing terminal event")
		}
	}
	if len(fileEvents) != 1 {
		t.Fatalf("file events = %+v", fileEvents)
	}
	event := fileEvents[0]
	payload, ok := event.Payload.(events.RunFileChangedPayload)
	if !ok {
		t.Fatalf("payload type = %T", event.Payload)
	}
	if event.ConversationID != conversation.ID || event.MessageID != assistant.ID || event.RunID != assistant.RunID ||
		payload.Path != "src/a.go" || payload.Source != "file_write" || payload.State != "added" || !payload.Recorded ||
		payload.BatchID == "" || payload.CallID == "" || !event.OmitDiagnostics || event.Seq >= doneEvent.Seq {
		t.Fatalf("unexpected file change event: %+v payload=%+v doneSeq=%d", event, payload, doneEvent.Seq)
	}
	encoded, err := json.Marshal(event.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), workspace) || strings.Contains(string(encoded), "diff --git") || strings.Contains(string(encoded), "package a") {
		t.Fatalf("file event leaked content or host path: %s", encoded)
	}
}
