package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walle-agent/internal/hostprobe"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool/utils"
)

func TestBuildWorkspaceInstructionMarksUnavailableProjectTool(t *testing.T) {
	workspaceDir := t.TempDir()
	writeAgentFixture(t, workspaceDir, "package.json", `{"name":"web","packageManager":"pnpm@12.11.2"}`)
	engine := NewEngine(EngineDeps{
		Workspace: workspaceDir,
		HostCapabilities: func() hostprobe.Snapshot {
			return hostprobe.Snapshot{Entries: []hostprobe.Entry{
				{Name: "node", Status: hostprobe.StatusAvailable},
				{Name: "pnpm", Status: hostprobe.StatusUnavailable},
			}}
		},
	})
	instruction := engine.buildWorkspaceInstructionForTools(t.Context(), &Preset{ID: "standard", SystemPrompt: "base"}, workspaceDir, nil)
	if !strings.Contains(instruction, "未找到 pnpm 可执行文件") {
		t.Fatalf("missing host capability warning:\n%s", instruction)
	}
	if strings.Contains(instruction, workspaceDir) {
		t.Fatalf("host capability warning leaked workspace path:\n%s", instruction)
	}
}

func TestBuildWorkspaceInstructionIncludesDetectedProjectToolchain(t *testing.T) {
	workspace := t.TempDir()
	frontend := filepath.Join(workspace, "frontend")
	if err := os.MkdirAll(frontend, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"package.json":   `{"name":"web","packageManager":"pnpm@12.11.2","scripts":{"build":"vite build","test":"vitest"}}`,
		"pnpm-lock.yaml": "lockfileVersion: '9.0'\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(frontend, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	engine := &Engine{workspace: workspace}
	instruction := engine.buildInstruction(&Preset{SystemPrompt: "base"})
	for _, want := range []string{"项目执行上下文", "frontend", "pnpm", "package.json.packageManager", "build", "test", "cwd"} {
		if !strings.Contains(instruction, want) {
			t.Fatalf("instruction missing %q:\n%s", want, instruction)
		}
	}
}

func TestBuildWorkspaceInstructionIncludesBudgetedRuntimeAndProjectBrief(t *testing.T) {
	workspaceDir := t.TempDir()
	writeAgentFixture(t, workspaceDir, "AGENTS.md", "project rules\n")
	writeAgentFixture(t, workspaceDir, "go.mod", "module demo\n\ngo 1.26\n")
	writeAgentFixture(t, workspaceDir, "docs/design.md", "design\n")
	writeAgentFixture(t, workspaceDir, "internal/app/app.go", "package app\n")
	engine := NewEngine(EngineDeps{
		Workspace: workspaceDir,
		RuntimeInfo: RuntimeInfo{
			AppName: "walle", Version: "1.2.3", Commit: "1234567890ab",
			GOOS: "linux", GOARCH: "amd64", GoVersion: "go1.26", CurrentDate: "2026-12-26",
		},
		HostCapabilities: func() hostprobe.Snapshot {
			return hostprobe.Snapshot{Entries: []hostprobe.Entry{
				{Name: "git", Status: hostprobe.StatusAvailable},
				{Name: "go", Status: hostprobe.StatusDegraded},
				{Name: "pnpm", Status: hostprobe.StatusUnavailable},
			}}
		},
	})
	preset := &Preset{ID: "standard", SystemPrompt: "base", PermissionMode: tools.PermBalanced}
	instruction := engine.buildWorkspaceInstructionForTools(context.Background(), preset, workspaceDir, nil)

	agentsIndex := strings.Index(instruction, "## 项目记忆（AGENTS.md）")
	runtimeIndex := strings.Index(instruction, "## 运行环境")
	projectIndex := strings.Index(instruction, "## 项目执行上下文")
	if agentsIndex < 0 || runtimeIndex <= agentsIndex || projectIndex <= runtimeIndex {
		t.Fatalf("unexpected instruction order:\n%s", instruction)
	}
	runtimeBrief := instruction[runtimeIndex:projectIndex]
	projectBrief := instruction[projectIndex:]
	if got := provider.EstimateTextTokens(runtimeBrief); got > runtimeContextBudget {
		t.Fatalf("runtime brief tokens = %d:\n%s", got, runtimeBrief)
	}
	if got := provider.EstimateTextTokens(projectBrief); got > projectContextBudget {
		t.Fatalf("project brief tokens = %d:\n%s", got, projectBrief)
	}
	for _, want := range []string{"walle 1.2.3", "commit 1234567890ab", "当前日期：", "host:", "git✓", "go!", "key paths:", "internal/"} {
		if !strings.Contains(instruction, want) {
			t.Fatalf("instruction missing %q:\n%s", want, instruction)
		}
	}
	if strings.Contains(instruction, workspaceDir) {
		t.Fatalf("instruction leaked workspace path:\n%s", instruction)
	}
}

func TestRuntimeContextBudgetTruncatesLongValues(t *testing.T) {
	info := RuntimeInfo{
		AppName: strings.Repeat("应", 80), Version: strings.Repeat("v", 100), Commit: strings.Repeat("c", 80),
		GOOS: strings.Repeat("g", 80), GOARCH: strings.Repeat("a", 80), GoVersion: strings.Repeat("o", 80),
		CurrentDate: strings.Repeat("d", 80), ProgressSchema: strings.Repeat("p", 80),
	}
	brief := runtimeContextInstruction(info, true, tools.PermBalanced, strings.Repeat("模", 80), "host: "+strings.Repeat("x", 160))
	if got := provider.EstimateTextTokens(brief); got > runtimeContextBudget {
		t.Fatalf("runtime brief tokens = %d:\n%s", got, brief)
	}
	if strings.ContainsAny(info.AppName, "\r\n") || strings.ContainsAny(brief, "\r") {
		t.Fatalf("runtime brief contains unsafe line breaks: %q", brief)
	}
}

func TestProjectContextBudgetTruncatesLargeMonorepo(t *testing.T) {
	workspaceDir := t.TempDir()
	for i := 0; i < 30; i++ {
		writeAgentFixture(t, workspaceDir, fmt.Sprintf("project-%02d/package.json", i), `{"name":"demo","scripts":{"build":"build","test":"test","lint":"lint","typecheck":"typecheck","check":"check","dev":"dev"}}`)
	}
	engine := NewEngine(EngineDeps{Workspace: workspaceDir})
	preset := &Preset{ID: "standard", SystemPrompt: "base"}
	instruction := engine.buildWorkspaceInstructionForTools(context.Background(), preset, workspaceDir, nil)
	projectBrief := promptSection(instruction, "## 项目执行上下文", "")
	if got := provider.EstimateTextTokens(projectBrief); got > projectContextBudget {
		t.Fatalf("project brief tokens = %d:\n%s", got, projectBrief)
	}
	if !strings.Contains(projectBrief, "已按预算裁剪") {
		t.Fatalf("project brief truncation marker missing:\n%s", projectBrief)
	}
}

func TestProjectContextEnhancementsCanBeDisabled(t *testing.T) {
	_, db := newTestEnv(t)
	settings := storage.NewSettingsRepo(db)
	if err := settings.Set(context.Background(), settingProjectContextEnhancements, "0"); err != nil {
		t.Fatal(err)
	}
	workspaceDir := t.TempDir()
	writeAgentFixture(t, workspaceDir, "go.mod", "module demo\n\ngo 1.26\n")
	engine := NewEngine(EngineDeps{
		Workspace: workspaceDir,
		Settings:  settings,
		RuntimeInfo: RuntimeInfo{
			AppName: "walle", Version: "1.2.3", GOOS: "linux", GOARCH: "amd64", CurrentDate: "2026-12-26",
		},
	})
	preset := &Preset{ID: "standard", SystemPrompt: "base"}
	instruction := engine.buildWorkspaceInstructionForTools(context.Background(), preset, workspaceDir, nil)
	if strings.Contains(instruction, "## 运行环境") || strings.Contains(instruction, "## 项目执行上下文") {
		t.Fatalf("disabled project context was injected:\n%s", instruction)
	}
}

func TestOmitLocalContextSkipsRuntimeAndProjectBrief(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	workspaceDir := t.TempDir()
	writeAgentFixture(t, workspaceDir, "go.mod", "module demo\n\ngo 1.26\n")
	conversation := &storage.Conversation{
		Title: "compare", ModelID: MakeModelRef("p", "m"), PresetID: "custom",
		WorkspaceMode: storage.WorkspaceBound, WorkspacePath: workspaceDir,
	}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	capture := &planCaptureModel{}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages, RunRepo: runs,
		ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(bus),
		Resolver: workspace.NewResolver(conversations, t.TempDir()),
		RuntimeInfo: RuntimeInfo{
			AppName: "walle", Version: "1.2.3", GOOS: "linux", GOARCH: "amd64", CurrentDate: "2026-12-26",
		},
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return capture, nil },
	})
	preset := &Preset{ID: "custom", SystemPrompt: "base", PermissionMode: tools.PermAuto}
	_, assistant, done, err := engine.RunWithPresetAndOptions(context.Background(), conversation.ID, "compare", MakeModelRef("p", "m"), preset, RunOptions{OmitLocalContext: true, maxIterations: 1})
	if err != nil {
		t.Fatal(err)
	}
	if result := <-done; result.Err != nil {
		t.Fatal(result.Err)
	}
	if strings.Contains(capture.system, "## 运行环境") || strings.Contains(capture.system, "## 项目执行上下文") {
		t.Fatalf("omit-local-context run injected local context:\n%s", capture.system)
	}
	var count int
	if err := db.SQL.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM project_context_runs WHERE run_id=?`, assistant.RunID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("omit-local-context run wrote experiment metrics: %d", count)
	}
}

func TestProjectMapExperimentScopeAndMetricsIdentity(t *testing.T) {
	ctx := context.Background()
	_, db := newTestEnv(t)
	settings := storage.NewSettingsRepo(db)
	workspaceDir := t.TempDir()
	identity, err := workspace.DirectoryIdentity(workspaceDir)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	for _, name := range []string{"file_read", "project_map"} {
		invokable, err := utils.InferTool(name, "test tool", func(context.Context, struct{}) (string, error) { return "", nil })
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.Register(tools.Entry{Name: name, Tool: invokable, Risk: tools.RiskLow}); err != nil {
			t.Fatal(err)
		}
	}
	engine := NewEngine(EngineDeps{Settings: settings, ToolReg: registry, Workspace: workspaceDir})
	preset := &Preset{ID: "standard", Tools: []string{"*"}}
	options := RunOptions{Source: storage.RunSourceChat, WorkspaceBound: true, Workspace: workspaceDir, workspaceIdentity: identity}

	if err := settings.Set(ctx, workspace.ProjectMapExperimentSetting, "control"); err != nil {
		t.Fatal(err)
	}
	scoped := engine.presetWithProjectContextScope(ctx, preset, options)
	if strings.Contains(strings.Join(scoped.Tools, ","), "project_map") || !strings.Contains(strings.Join(scoped.Tools, ","), "file_read") {
		t.Fatalf("control tools = %v", scoped.Tools)
	}
	if len(preset.Tools) != 1 || preset.Tools[0] != "*" {
		t.Fatalf("source preset mutated: %v", preset.Tools)
	}
	variant, key := engine.projectContextMetricsIdentity(ctx, options)
	if variant != workspace.ProjectMapVariantControl || key == "" {
		t.Fatalf("control identity = %q, %q", variant, key)
	}

	if err := settings.Set(ctx, workspace.ProjectMapExperimentSetting, "treatment"); err != nil {
		t.Fatal(err)
	}
	scoped = engine.presetWithProjectContextScope(ctx, preset, options)
	entries, err := registry.SnapshotWhitelist(scoped.Tools)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(func() []string {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name)
		}
		return names
	}(), ","), "project_map") {
		t.Fatalf("treatment tools = %v", scoped.Tools)
	}
	compareOptions := options
	compareOptions.Source = storage.RunSourceCompare
	if variant, key := engine.projectContextMetricsIdentity(ctx, compareOptions); variant != "" || key != "" {
		t.Fatalf("compare entered experiment: %q, %q", variant, key)
	}
	omittedOptions := options
	omittedOptions.OmitLocalContext = true
	if variant, key := engine.projectContextMetricsIdentity(ctx, omittedOptions); variant != "" || key != "" {
		t.Fatalf("omit-local run entered experiment: %q, %q", variant, key)
	}
	if scoped := engine.presetWithProjectContextScope(ctx, preset, omittedOptions); strings.Contains(strings.Join(scoped.Tools, ","), "project_map") {
		t.Fatalf("omit-local tools expose project_map: %v", scoped.Tools)
	}
}

func TestProjectMapControlRunDoesNotExposeToolAndPersistsVariant(t *testing.T) {
	ctx := context.Background()
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	workspaceDir := t.TempDir()
	conversation := &storage.Conversation{
		Title: "control", ModelID: MakeModelRef("p", "m"), PresetID: "custom",
		WorkspaceMode: storage.WorkspaceBound, WorkspacePath: workspaceDir,
	}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	for _, name := range []string{"file_read", "project_map"} {
		invokable, err := utils.InferTool(name, "test tool", func(context.Context, struct{}) (string, error) { return "", nil })
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.Register(tools.Entry{Name: name, Tool: invokable, Risk: tools.RiskLow, Effect: tools.EffectNone}); err != nil {
			t.Fatal(err)
		}
	}
	settings := storage.NewSettingsRepo(db)
	if err := settings.Set(ctx, workspace.ProjectMapExperimentSetting, "control"); err != nil {
		t.Fatal(err)
	}
	capture := &planCaptureModel{}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: storage.NewRunRepo(db, testTaskPolicy()),
		ToolReg: registry, Approval: tools.NewApprovalManager(bus), Settings: settings,
		Resolver:     workspace.NewResolver(conversations, t.TempDir()),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return capture, nil },
	})
	preset := &Preset{ID: "custom", SystemPrompt: "base", PermissionMode: tools.PermAuto, Tools: []string{"*"}}
	_, assistant, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "test", MakeModelRef("p", "m"), preset, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result := <-done; result.Err != nil {
		t.Fatal(result.Err)
	}
	for _, name := range capture.toolNames {
		if name == "project_map" {
			t.Fatalf("control run exposed project_map: %v", capture.toolNames)
		}
	}
	var variant string
	var mapCalls int
	if err := db.SQL.QueryRowContext(ctx, `SELECT variant,map_calls FROM project_context_runs WHERE run_id=?`, assistant.RunID).Scan(&variant, &mapCalls); err != nil {
		t.Fatal(err)
	}
	if variant != workspace.ProjectMapVariantControl || mapCalls != 0 {
		t.Fatalf("control metrics = %q, %d", variant, mapCalls)
	}
}

func TestProjectContextMetricsIdentityDefaultsAndStableAuto(t *testing.T) {
	ctx := context.Background()
	_, db := newTestEnv(t)
	settings := storage.NewSettingsRepo(db)
	workspaceDir := t.TempDir()
	identity, err := workspace.DirectoryIdentity(workspaceDir)
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{Settings: settings, Workspace: workspaceDir})
	options := RunOptions{Source: storage.RunSourceChat, WorkspaceBound: true, Workspace: workspaceDir, workspaceIdentity: identity}
	if variant, key := engine.projectContextMetricsIdentity(ctx, options); variant != workspace.ProjectMapVariantDefault || key == "" {
		t.Fatalf("default identity = %q, %q", variant, key)
	}
	if err := settings.Set(ctx, workspace.ProjectMapExperimentSetting, "auto"); err != nil {
		t.Fatal(err)
	}
	first, _ := engine.projectContextMetricsIdentity(ctx, options)
	second, _ := engine.projectContextMetricsIdentity(ctx, options)
	if first != second || (first != workspace.ProjectMapVariantTreatment && first != workspace.ProjectMapVariantControl) {
		t.Fatalf("auto identity unstable: %q, %q", first, second)
	}
	if err := settings.Set(ctx, ProjectContextEnhancementsSetting, "0"); err != nil {
		t.Fatal(err)
	}
	if variant, key := engine.projectContextMetricsIdentity(ctx, options); variant != "off" || key == "" {
		t.Fatalf("disabled identity = %q, %q", variant, key)
	}
}

func writeAgentFixture(t *testing.T, root, relative, content string) {
	t.Helper()
	target := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func promptSection(text, start, end string) string {
	index := strings.Index(text, start)
	if index < 0 {
		return ""
	}
	section := text[index:]
	if end == "" {
		return section
	}
	if next := strings.Index(section, end); next >= 0 {
		return section[:next]
	}
	return section
}

func TestProjectMapRemainsAvailableInFullAccess(t *testing.T) {
	engine := NewEngine(EngineDeps{})
	options := RunOptions{
		Source: storage.RunSourceChat, Workspace: t.TempDir(), WorkspaceBound: true, WorkspaceMode: storage.WorkspaceBound,
		fullAccess: &fullAccessExecution{},
	}
	if !engine.projectMapToolAllowed(context.Background(), options) {
		t.Fatal("full access hid project_map from an otherwise eligible preset")
	}
	options.OmitLocalContext = true
	if engine.projectMapToolAllowed(context.Background(), options) {
		t.Fatal("OmitLocalContext must still hide project_map")
	}
}
