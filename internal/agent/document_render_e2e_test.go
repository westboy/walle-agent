package agent

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/docgen"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/ptc"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"
	"walle-agent/internal/workitem"
	workspacepkg "walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
)

type documentE2EModel struct {
	steps      []*schema.Message
	turn       int
	toolNames  []string
	onGenerate func(int, []*schema.Message)
}

func (m *documentE2EModel) WithTools(infos []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	for _, info := range infos {
		m.toolNames = append(m.toolNames, info.Name)
	}
	return m, nil
}

func (m *documentE2EModel) Generate(_ context.Context, input []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.turn++
	if m.onGenerate != nil {
		m.onGenerate(m.turn, input)
	}
	if m.turn <= len(m.steps) {
		return m.steps[m.turn-1], nil
	}
	return schema.AssistantMessage("文档交付流程结束。", nil), nil
}

func (m *documentE2EModel) Stream(ctx context.Context, input []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	message, err := m.Generate(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{message}), nil
}

type documentE2EFixture struct {
	bus          *eventbus.Bus
	db           *storage.DB
	engine       *Engine
	conversation *storage.Conversation
	workspace    string
	workItems    *storage.WorkItemRepo
	tasks        *storage.ConversationTaskRepo
	results      *storage.RunResultRepo
	messages     *storage.MessageRepo
	trajectory   *storage.TrajectoryRepo
	registry     *tools.Registry
	manager      *workitem.Manager
	docEngine    *docgen.Engine
}

func newDocumentE2EFixture(t *testing.T, script model.ToolCallingChatModel, progress bool) *documentE2EFixture {
	t.Helper()
	bus, db := newTestEnv(t)
	workspace := t.TempDir()
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{
		Title: "文档交付", ModelID: MakeModelRef("p", "m"), PresetID: "standard",
		WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound,
	}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	workItems := storage.NewWorkItemRepo(db, testTaskPolicy())
	manager := workitem.NewManager(workItems, bus)
	results := storage.NewRunResultRepo(db)
	docEngine := docgen.NewEngine(docgen.Config{})
	render, err := builtin.NewDocumentRender(workspace, docEngine, results.AddFile, nil)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	entries := []tools.Entry{
		{Name: "document_render", Tool: render, Risk: tools.RiskMedium, Effect: tools.EffectReported, ValidateInput: builtin.NewDocumentRenderValidator(workspace, docEngine).ValidateInput},
	}
	for _, entry := range []struct {
		name string
		new  func() (tool.InvokableTool, error)
	}{
		{name: "TaskCreate", new: func() (tool.InvokableTool, error) { return builtin.NewTaskCreate(manager) }},
		{name: "TaskUpdate", new: func() (tool.InvokableTool, error) { return builtin.NewTaskUpdate(manager) }},
		{name: "TaskComplete", new: func() (tool.InvokableTool, error) { return builtin.NewTaskComplete(manager) }},
	} {
		implementation, err := entry.new()
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, tools.Entry{Name: entry.name, Tool: implementation, Risk: tools.RiskLow, Effect: tools.EffectNone})
	}
	writer, err := builtin.NewFileWriteWithRecorder(workspace, results.AddFile, results.SaveOriginal)
	if err != nil {
		t.Fatal(err)
	}
	entries = append(entries, tools.Entry{Name: "file_write", Tool: writer, Risk: tools.RiskHigh, Effect: tools.EffectReported})
	reader, err := builtin.NewFileRead(workspace)
	if err != nil {
		t.Fatal(err)
	}
	entries = append(entries, tools.Entry{Name: "file_read", Tool: reader, Risk: tools.RiskLow, Effect: tools.EffectNone})
	for _, entry := range entries {
		if err := registry.Register(entry); err != nil {
			t.Fatal(err)
		}
	}
	messages := storage.NewMessageRepo(db)
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages, RunRepo: storage.NewRunRepo(db, testTaskPolicy()),
		WorkTasks: manager, TaskRepo: storage.NewConversationTaskRepo(db, testTaskPolicy()), Workspace: workspace,
		ToolReg: registry, Approval: tools.NewApprovalManager(bus), Resolver: workspacepkg.NewResolver(conversations, workspace),
		EnableConversationProgress: progress,
		ModelFactory:               func(string, string) (model.ToolCallingChatModel, error) { return script, nil },
	})
	return &documentE2EFixture{
		bus: bus, db: db, engine: engine, conversation: conversation, workspace: workspace,
		workItems: workItems, tasks: storage.NewConversationTaskRepo(db, testTaskPolicy()), results: results,
		messages: messages, trajectory: storage.NewTrajectoryRepo(db), registry: registry, manager: manager, docEngine: docEngine,
	}
}

func (f *documentE2EFixture) run(t *testing.T, preset *Preset, options RunOptions, onApproval func(tools.ApprovalRequest)) (*storage.Message, RunResult) {
	t.Helper()
	changes, unsubscribe := f.bus.Subscribe("chat:event")
	defer unsubscribe()
	_, assistant, done, err := f.engine.RunWithPresetAndOptions(context.Background(), f.conversation.ID, "生成并交付文档", MakeModelRef("p", "m"), preset, options)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.After(20 * time.Second)
	for {
		select {
		case result := <-done:
			return assistant, result
		case value := <-changes:
			event := value.(events.StreamEvent)
			if event.Type != events.EventInterrupt {
				continue
			}
			request := event.Payload.(tools.ApprovalRequest)
			if onApproval == nil {
				t.Fatalf("unexpected approval request for %s", request.ToolName)
			}
			onApproval(request)
		case <-deadline:
			t.Fatal("document run did not finish")
			return nil, RunResult{}
		}
	}
}

func (f *documentE2EFixture) taskView(t *testing.T) *storage.ConversationTaskView {
	t.Helper()
	tasks, err := f.tasks.List(context.Background(), f.conversation.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %+v, %v", tasks, err)
	}
	view, err := f.tasks.GetView(context.Background(), f.conversation.ID, tasks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func documentRenderArguments(t *testing.T, path string, overwrite bool) string {
	t.Helper()
	args, err := json.Marshal(map[string]any{
		"path": path, "format": "docx", "overwrite": overwrite,
		"document": map[string]any{
			"schemaVersion": 1,
			"meta":          map[string]any{"title": "季度报告"},
			"blocks": []any{
				map[string]any{"type": "heading", "level": 1, "text": "季度进展"},
				map[string]any{"type": "paragraph", "text": "本季度交付按计划推进。"},
				map[string]any{"type": "table", "header": []string{"事项", "状态", "负责人"}, "rows": []any{
					[]string{"需求", "完成", "产品组"}, []string{"交付", "完成", "研发组"},
				}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(args)
}

func documentTaskComplete() *schema.Message {
	return autoTaskToolCall("complete", "TaskComplete", `{"summary":"季度报告已生成并核验","evidence":"已核对工作区文档与交付指纹"}`)
}

func assertDocumentOOXML(t *testing.T, path []byte) {
	t.Helper()
	reader, err := zip.NewReader(strings.NewReader(string(path)), int64(len(path)))
	if err != nil {
		t.Fatalf("document is not a valid OOXML zip: %v", err)
	}
	found := false
	for _, file := range reader.File {
		if file.Name == "word/document.xml" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("OOXML zip missing word/document.xml")
	}
}

func assertCompletedDocument(t *testing.T, fixture *documentE2EFixture, assistant *storage.Message, result RunResult, path string) {
	t.Helper()
	if result.Err != nil || result.Status != storage.StatusDone {
		t.Fatalf("run result = %+v", result)
	}
	content, err := os.ReadFile(filepath.Join(fixture.workspace, path))
	if err != nil {
		t.Fatal(err)
	}
	assertDocumentOOXML(t, content)
	digest := sha256.Sum256(content)
	hash := hex.EncodeToString(digest[:])
	files, err := storage.NewRunResultRepo(fixture.db).ListFiles(context.Background(), assistant.RunID)
	if err != nil || len(files) != 1 {
		t.Fatalf("run files = %+v, %v", files, err)
	}
	if file := files[0]; file.Source != "document_render" || file.UndoState != "" || file.AfterHash != hash || file.DiffState != "excluded" {
		t.Fatalf("document run file = %+v, want hash %s", file, hash)
	}
	view := fixture.taskView(t)
	if view.Task.State != storage.ConversationTaskCompleted {
		t.Fatalf("task state = %s", view.Task.State)
	}
	var operation *storage.TaskOperation
	for i := range view.Operations {
		if view.Operations[i].ToolName == "document_render" && view.Operations[i].Status == storage.TaskOperationSucceeded {
			operation = &view.Operations[i]
		}
	}
	if operation == nil || operation.TargetPath != path {
		t.Fatalf("successful document operation = %+v", operation)
	}
	var receipt struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal([]byte(operation.Evidence), &receipt); err != nil || receipt.Path != path || receipt.SHA256 != hash {
		t.Fatalf("operation receipt = %+v, %v", receipt, err)
	}
	completion, err := fixture.tasks.GetCompletion(context.Background(), fixture.conversation.ID, view.Task.ID, assistant.RunID)
	if err != nil || len(completion.Files) != 1 || completion.Files[0].Path != path || completion.Files[0].SHA256 != hash {
		t.Fatalf("completion evidence = %+v, %v", completion, err)
	}
}

func documentAutoPreset() *Preset {
	preset := DefaultPreset()
	preset.PermissionMode = tools.PermAuto
	return preset
}

func exerciseDocumentCompletion(t *testing.T, progress bool) {
	t.Helper()
	path := "out/季度报告.docx"
	script := &documentE2EModel{steps: []*schema.Message{
		autoTaskToolCall("render", "document_render", documentRenderArguments(t, path, false)),
		documentTaskComplete(),
	}}
	fixture := newDocumentE2EFixture(t, script, progress)
	preset := documentAutoPreset()
	assistant, result := fixture.run(t, preset, RunOptions{maxIterations: 6}, nil)
	assertCompletedDocument(t, fixture, assistant, result, path)
}

func TestDocumentRenderDeliveryAndCompletionFlow(t *testing.T) {
	exerciseDocumentCompletion(t, true)
}

func TestDocumentRenderDiagnosticsDisabled(t *testing.T) {
	exerciseDocumentCompletion(t, false)
	fixture := newDocumentE2EFixture(t, &documentE2EModel{steps: []*schema.Message{
		autoTaskToolCall("render", "document_render", documentRenderArguments(t, "out/no-diagnostics.docx", false)),
		documentTaskComplete(),
	}}, false)
	assistant, result := fixture.run(t, documentAutoPreset(), RunOptions{maxIterations: 6}, nil)
	assertCompletedDocument(t, fixture, assistant, result, "out/no-diagnostics.docx")
	records, err := fixture.trajectory.ListByRun(context.Background(), assistant.RunID)
	if err != nil || len(records) != 0 {
		t.Fatalf("diagnostics-disabled run recorded trajectory data: %+v, %v", records, err)
	}
}

func TestDocumentRenderDeliveryInvalidatedAndRegenerated(t *testing.T) {
	path := "out/季度报告.docx"
	arguments := documentRenderArguments(t, path, true)
	firstScript := &documentE2EModel{steps: []*schema.Message{
		autoTaskToolCall("first-render", "document_render", arguments),
	}}
	fixture := newDocumentE2EFixture(t, firstScript, true)
	preset := documentAutoPreset()
	_, first := fixture.run(t, preset, RunOptions{maxIterations: 1}, nil)
	if first.StopReason != storage.RunStopIterationLimit {
		t.Fatalf("initial result = %+v", first)
	}
	before := fixture.taskView(t)
	if err := os.WriteFile(filepath.Join(fixture.workspace, path), []byte("external tamper"), 0o644); err != nil {
		t.Fatal(err)
	}
	secondScript := &documentE2EModel{steps: []*schema.Message{
		documentTaskComplete(),
		autoTaskToolCall("regenerate", "document_render", arguments),
		documentTaskComplete(),
	}}
	fixture.engine.modelFactory = func(string, string) (model.ToolCallingChatModel, error) { return secondScript, nil }
	assistant, result := fixture.run(t, preset, RunOptions{
		TaskContinuation: &RunTaskContinuation{TaskID: before.Task.ID, RequestID: "regenerate-stale-document", ExpectedRevision: before.Task.Revision},
		maxIterations:    6,
	}, nil)
	assertCompletedDocument(t, fixture, assistant, result, path)
	after := fixture.taskView(t)
	var succeeded []storage.TaskOperation
	for _, operation := range after.Operations {
		if operation.ToolName == "document_render" && operation.Status == storage.TaskOperationSucceeded {
			succeeded = append(succeeded, operation)
		}
	}
	if len(succeeded) != 2 || succeeded[0].OperationKey != succeeded[1].OperationKey || succeeded[1].ResultRevision <= succeeded[0].ResultRevision {
		t.Fatalf("same-key regeneration operations = %+v", succeeded)
	}
	if !succeeded[0].EvidenceStale {
		t.Fatalf("external tamper did not stale original evidence: %+v", succeeded[0])
	}
}

func TestDocumentRenderFailureDoesNotBlockCompletion(t *testing.T) {
	fixture := newDocumentE2EFixture(t, nil, true)
	if err := os.MkdirAll(filepath.Join(fixture.workspace, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixture.workspace, "out", "exists.docx"), []byte("user original"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := &documentE2EModel{steps: []*schema.Message{
		autoTaskToolCall("existing", "document_render", documentRenderArguments(t, "out/exists.docx", false)),
		autoTaskToolCall("replacement", "document_render", documentRenderArguments(t, "out/exists-v2.docx", false)),
		documentTaskComplete(),
	}}
	fixture.engine.modelFactory = func(string, string) (model.ToolCallingChatModel, error) { return script, nil }
	assistant, result := fixture.run(t, documentAutoPreset(), RunOptions{maxIterations: 6}, nil)
	assertCompletedDocument(t, fixture, assistant, result, "out/exists-v2.docx")
	original, err := os.ReadFile(filepath.Join(fixture.workspace, "out", "exists.docx"))
	if err != nil || string(original) != "user original" {
		t.Fatalf("original file changed: %q, %v", original, err)
	}
	view := fixture.taskView(t)
	if len(view.Operations) != 2 || view.Operations[0].Status != storage.TaskOperationFailed || !view.Operations[0].NotStarted || view.Operations[1].Status != storage.TaskOperationSucceeded {
		t.Fatalf("failure/success operations = %+v", view.Operations)
	}
}

func TestDocumentRenderValidateInputPreJournal(t *testing.T) {
	t.Run("recovers after rejection", func(t *testing.T) {
		script := &documentE2EModel{steps: []*schema.Message{
			autoTaskToolCall("invalid", "document_render", documentRenderArguments(t, "../evil.docx", false)),
			autoTaskToolCall("valid", "document_render", documentRenderArguments(t, "out/valid.docx", false)),
			documentTaskComplete(),
		}}
		fixture := newDocumentE2EFixture(t, script, true)
		assistant, result := fixture.run(t, documentAutoPreset(), RunOptions{maxIterations: 6}, nil)
		assertCompletedDocument(t, fixture, assistant, result, "out/valid.docx")
		view := fixture.taskView(t)
		if len(view.Operations) != 1 || view.Operations[0].TargetPath != "out/valid.docx" {
			t.Fatalf("pre-journal rejection created an operation: %+v", view.Operations)
		}
		if _, err := os.Stat(filepath.Join(fixture.workspace, "..", "evil.docx")); !os.IsNotExist(err) {
			t.Fatalf("invalid path escaped workspace: %v", err)
		}
	})
	t.Run("repeated rejection stops without journal", func(t *testing.T) {
		invalid := documentRenderArguments(t, "../evil.docx", false)
		script := &documentE2EModel{steps: []*schema.Message{
			autoTaskToolCall("invalid-1", "document_render", invalid),
			autoTaskToolCall("invalid-2", "document_render", invalid),
			autoTaskToolCall("invalid-3", "document_render", invalid),
			autoTaskToolCall("invalid-4", "document_render", invalid),
		}}
		fixture := newDocumentE2EFixture(t, script, true)
		_, result := fixture.run(t, documentAutoPreset(), RunOptions{maxIterations: 10}, nil)
		if result.StopReason != storage.RunStopNoProgress || result.FailureCode != storage.RunFailureNoProgress {
			t.Fatalf("repeated rejection result = %+v", result)
		}
		view := fixture.taskView(t)
		if len(view.Operations) != 0 {
			t.Fatalf("pre-journal rejections created operations: %+v", view.Operations)
		}
	})
}

func TestDocumentRenderPTCBridgeValidation(t *testing.T) {
	script := &documentE2EModel{}
	fixture := newDocumentE2EFixture(t, script, true)
	runProgram, err := ptc.NewRunProgramTool(ptc.NewRuntime())
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.registry.Register(tools.Entry{Name: "run_program", Tool: runProgram, Risk: tools.RiskMedium, Effect: tools.EffectNone}); err != nil {
		t.Fatal(err)
	}
	program := `result = callTool("document_render", {path:"out/mismatch.xlsx",format:"docx",document:{schemaVersion:1,blocks:[]}});`
	script.steps = []*schema.Message{autoTaskToolCall("ptc", "run_program", mustJSON(t, map[string]any{"program": program}))}
	var rejection string
	script.onGenerate = func(turn int, input []*schema.Message) {
		if turn == 2 && len(input) > 0 {
			rejection = input[len(input)-1].Content
		}
	}
	preset, _ := FindBuiltinPreset("ptc")
	preset.PermissionMode = tools.PermAuto
	_, result := fixture.run(t, preset, RunOptions{maxIterations: 4}, nil)
	if result.Err != nil || result.Status != storage.StatusDone {
		t.Fatalf("PTC result = %+v", result)
	}
	if !strings.Contains(rejection, "工具调用已拒绝") {
		t.Fatalf("PTC bridge did not return pre-validation rejection: %q", rejection)
	}
	tasks, err := fixture.tasks.List(context.Background(), fixture.conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		view, err := fixture.tasks.GetView(context.Background(), fixture.conversation.ID, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(view.Operations) != 0 {
			t.Fatalf("PTC validation rejection created operations: %+v", view.Operations)
		}
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestDocumentRenderProgressBatchStates(t *testing.T) {
	path := "out/progress.docx"
	fixture := newDocumentE2EFixture(t, nil, true)
	if err := os.MkdirAll(filepath.Join(fixture.workspace, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixture.workspace, "out", "exists.docx"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := &documentE2EModel{steps: []*schema.Message{
		autoTaskToolCall("invalid", "document_render", documentRenderArguments(t, "../evil.docx", false)),
		autoTaskToolCall("failed", "document_render", documentRenderArguments(t, "out/exists.docx", false)),
		autoTaskToolCall("success", "document_render", documentRenderArguments(t, path, false)),
		documentTaskComplete(),
	}}
	fixture.engine.modelFactory = func(string, string) (model.ToolCallingChatModel, error) { return script, nil }
	assistant, result := fixture.run(t, documentAutoPreset(), RunOptions{maxIterations: 7}, nil)
	assertCompletedDocument(t, fixture, assistant, result, path)
	snapshot, err := fixture.messages.GetMessageProgress(context.Background(), fixture.conversation.ID, assistant.RunID, assistant.ID)
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, part := range snapshot.Parts {
		if part.Kind != storage.ProgressPartToolBatch {
			continue
		}
		for _, call := range part.Calls {
			if call.UpstreamID != "" {
				states[call.UpstreamID] = call.State
			}
		}
	}
	want := map[string]string{"invalid": storage.ProgressCallNotExecuted, "failed": storage.ProgressCallNotExecuted, "success": storage.ProgressCallSucceeded}
	for id, state := range want {
		if states[id] != state {
			t.Fatalf("progress call %s = %s, want %s; all=%v", id, states[id], state, states)
		}
	}
	view := fixture.taskView(t)
	for _, operation := range view.Operations {
		if operation.ReviewRequired {
			t.Fatalf("document operation requested post-execution review: %+v", operation)
		}
	}
}

func TestDocumentRenderFullAccessRejectedGrantPreserved(t *testing.T) {
	ctx := context.Background()
	bus, db := newTestEnv(t)
	workspace := t.TempDir()
	registry := tools.NewRegistry()
	writer, err := builtin.NewFileWriteWithRecorder(workspace, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterFullAccessBuiltin(tools.Entry{Name: "file_write", Tool: writer, Risk: tools.RiskHigh, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	render, err := builtin.NewDocumentRender(workspace, docgen.NewEngine(docgen.Config{}), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "document_render", Tool: render, Risk: tools.RiskMedium, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{Bus: bus, ConvRepo: storage.NewConversationRepo(db), ToolReg: registry, Approval: tools.NewApprovalManager(bus)})
	preset := &Preset{ID: "standard", Tools: []string{"*"}, PermissionMode: tools.PermAuto}
	names, ceilings, err := engine.fullAccessTools(preset)
	if err != nil {
		t.Fatal(err)
	}
	if documentToolSnapshot(names)[documentRenderToolName] {
		t.Fatalf("document_render entered full-access scope: %v", names)
	}
	preset.Tools = names
	expires := time.Now().Add(time.Minute)
	grant, err := tools.NewFullAccessGrant(tools.FullAccessGrantSpec{
		ID: "grant", RunID: "run", ConversationID: "conversation", Workspace: workspace,
		Tools: ceilings, ExpiresAt: &expires,
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := &FullAccessScope{ToolNames: names, toolCeilings: ceilings}
	options := RunOptions{
		Source: storage.RunSourceChat, Workspace: workspace, WorkspaceBound: true, WorkspaceMode: storage.WorkspaceBound,
		ValidateWorkspace: func(context.Context) error { return nil }, fullAccess: &fullAccessExecution{scope: scope, grant: grant},
	}
	run, err := engine.buildRunTools("conversation", "message", "run", preset, options)
	if err != nil {
		t.Fatal(err)
	}
	if documentToolSnapshot(names)[documentRenderToolName] || run.allowedTools[documentRenderToolName] != nil {
		t.Fatalf("full-access run assembled document_render: %v", names)
	}
	for _, selected := range run.selectedTools {
		if selected.(*tools.GuardedTool).Name == documentRenderToolName {
			t.Fatal("document_render entered the model tool list")
		}
	}
	log := engine.newRunLog("run", "conversation", "message", storage.RunSourceChat, options, time.Now())
	notice, err := log.unknownToolHandler(nil)(ctx, documentRenderToolName, `{}`)
	if err != nil || !strings.Contains(notice, "未启用") {
		t.Fatalf("filtered tool receipt = %q, %v", notice, err)
	}
	engine.configureRunContext(ctx, run, "conversation", "run", options, nil, nil)
	callCtx := tools.WithRunContext(ctx, run.context)
	for _, content := range []string{"first", "second"} {
		if _, err := run.allowedTools["file_write"].InvokableRun(callCtx, mustJSON(t, map[string]any{"path": "allowed.txt", "content": content})); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.ReadFile(filepath.Join(workspace, "allowed.txt")); err != nil || string(got) != "second" {
		t.Fatalf("full-access file_write lost its grant: %q, %v", got, err)
	}
}

type blockingDocumentTool struct {
	tool.InvokableTool
	started chan struct{}
	release chan struct{}
}

func (t blockingDocumentTool) InvokableRun(ctx context.Context, args string, opts ...tool.Option) (string, error) {
	close(t.started)
	select {
	case <-t.release:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	return t.InvokableTool.InvokableRun(ctx, args, opts...)
}

func TestDocumentRenderProgressRunningState(t *testing.T) {
	script := &documentE2EModel{steps: []*schema.Message{
		autoTaskToolCall("render", "document_render", documentRenderArguments(t, "out/running.docx", false)),
	}}
	fixture := newDocumentE2EFixture(t, script, true)
	entry, ok := fixture.registry.Get("document_render")
	if !ok {
		t.Fatal("document_render not registered")
	}
	fixture.registry.Remove("document_render")
	blocking := blockingDocumentTool{InvokableTool: entry.Tool, started: make(chan struct{}), release: make(chan struct{})}
	if err := fixture.registry.Register(tools.Entry{Name: "document_render", Tool: blocking, Risk: tools.RiskMedium, Effect: tools.EffectReported, ValidateInput: entry.ValidateInput}); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		assistant *storage.Message
		result    RunResult
	}
	done := make(chan outcome, 1)
	go func() {
		assistant, result := fixture.run(t, documentAutoPreset(), RunOptions{maxIterations: 4}, nil)
		done <- outcome{assistant: assistant, result: result}
	}()
	select {
	case <-blocking.started:
	case <-time.After(5 * time.Second):
		t.Fatal("document tool did not start")
	}
	runs, err := storage.NewRunRepo(fixture.db, testTaskPolicy()).ListByConversation(context.Background(), fixture.conversation.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("running document run = %+v, %v", runs, err)
	}
	snapshot, err := fixture.messages.GetMessageProgress(context.Background(), fixture.conversation.ID, runs[0].ID, runs[0].AssistantMessageID)
	if err != nil {
		t.Fatal(err)
	}
	running := false
	for _, part := range snapshot.Parts {
		if part.Kind != storage.ProgressPartToolBatch {
			continue
		}
		for _, call := range part.Calls {
			if call.UpstreamID == "render" && call.State == storage.ProgressCallRunning {
				running = true
			}
		}
	}
	if !running {
		t.Fatalf("blocked document call did not persist running state: %+v", snapshot.Parts)
	}
	close(blocking.release)
	finished := <-done
	if finished.result.Err != nil || finished.result.Status != storage.StatusDone {
		t.Fatalf("running document result = %+v", finished.result)
	}
	content, err := os.ReadFile(filepath.Join(fixture.workspace, "out/running.docx"))
	if err != nil {
		t.Fatal(err)
	}
	assertDocumentOOXML(t, content)
}

func TestDocumentRenderProgressWaitsForApprovalAndDenial(t *testing.T) {
	for _, allow := range []bool{true, false} {
		t.Run(fmt.Sprintf("allow=%v", allow), func(t *testing.T) {
			script := &documentE2EModel{steps: []*schema.Message{
				autoTaskToolCall("render", "document_render", documentRenderArguments(t, "out/approval.docx", false)),
			}}
			fixture := newDocumentE2EFixture(t, script, true)
			preset := documentAutoPreset()
			preset.PermissionMode = tools.PermStrict
			var waitingChecked bool
			var approvalSnapshot *storage.MessageProgress
			assistant, result := fixture.run(t, preset, RunOptions{maxIterations: 4}, func(request tools.ApprovalRequest) {
				snapshot, err := fixture.messages.GetMessageProgress(context.Background(), fixture.conversation.ID, request.RunID, request.MessageID)
				if err != nil {
					t.Fatal(err)
				}
				approvalSnapshot = snapshot
				for _, part := range snapshot.Parts {
					if part.Kind != storage.ProgressPartToolBatch {
						continue
					}
					for _, call := range part.Calls {
						if call.UpstreamID == "render" && call.State == storage.ProgressCallWaitingApproval {
							waitingChecked = true
						}
					}
				}
				if err := fixture.engine.Approval().Resolve(request.ToolCallID, tools.ApprovalDecision{Allow: allow}); err != nil {
					t.Fatal(err)
				}
			})
			if !waitingChecked {
				t.Fatalf("document call was not durably waiting for approval: %+v", approvalSnapshot.Parts)
			}
			if result.Err != nil || result.Status != storage.StatusDone {
				t.Fatalf("approval run result = %+v", result)
			}
			snapshot, err := fixture.messages.GetMessageProgress(context.Background(), fixture.conversation.ID, assistant.RunID, assistant.ID)
			if err != nil {
				t.Fatal(err)
			}
			want := storage.ProgressCallNotExecuted
			if allow {
				want = storage.ProgressCallSucceeded
			}
			found := false
			for _, part := range snapshot.Parts {
				if part.Kind != storage.ProgressPartToolBatch {
					continue
				}
				for _, call := range part.Calls {
					if call.UpstreamID == "render" && call.State == want {
						found = true
					}
				}
			}
			if !found {
				t.Fatalf("approved/denied call missing final state %s: %+v", want, snapshot.Parts)
			}
		})
	}
}
