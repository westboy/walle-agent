package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/components/tool/utils"
)

func TestValidateInputRejectionHasNoExecutionSideEffects(t *testing.T) {
	for _, tc := range []struct {
		name   string
		invoke func(context.Context, *Registry, Entry, PreToolHook, PostToolHook) (string, bool, error)
	}{
		{
			name: "ADK与PTC共用GuardedTool",
			invoke: func(ctx context.Context, registry *Registry, entry Entry, preHook PreToolHook, postHook PostToolHook) (string, bool, error) {
				wrapped, err := registry.WrapWhitelist([]string{entry.Name}, preHook, postHook)
				if err != nil {
					return "", false, err
				}
				out, err := wrapped[0].(*GuardedTool).InvokableRun(ctx, `{}`)
				return out, false, err
			},
		},
		{
			name: "公开ExecuteGuarded",
			invoke: func(ctx context.Context, _ *Registry, entry Entry, preHook PreToolHook, _ PostToolHook) (string, bool, error) {
				out, err := ExecuteGuarded(ctx, entry, `{}`, preHook)
				return out, false, err
			},
		},
		{
			name: "包内executeGuarded",
			invoke: func(ctx context.Context, registry *Registry, entry Entry, preHook PreToolHook, _ PostToolHook) (string, bool, error) {
				out, executed, err, progressErr := executeGuarded(ctx, entry, `{}`, preHook, nil, registry)
				return out, executed, mergeToolProgressError(err, progressErr)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const args = `{}`
			const rejection = "参数格式无效"
			validationCalls, toolCalls, preHookCalls, postHookCalls, approvalCallbacks := 0, 0, 0, 0, 0
			implementation, err := utils.InferTool("validate_input_fixture", "validate input fixture", func(ctx context.Context, _ struct{}) (string, error) {
				toolCalls++
				ReportToolEffect(ctx, storage.TaskOperationSucceeded, EffectEvidence{Summary: "已执行"})
				return "executed", nil
			})
			if err != nil {
				t.Fatal(err)
			}
			registry := NewRegistry()
			if err := registry.Register(Entry{
				Name: "validate_input_fixture", Identity: "builtin:validate_input_fixture", Tool: implementation,
				Risk: RiskHigh, Effect: EffectReported,
				ValidateInput: func(_ context.Context, got string) error {
					validationCalls++
					if got != args {
						t.Fatalf("ValidateInput args = %q, want %q", got, args)
					}
					return errors.New(rejection)
				},
			}); err != nil {
				t.Fatal(err)
			}
			entry, _ := registry.Get("validate_input_fixture")
			journal := &effectTestJournal{}
			progress := &recordingProgressObserver{}
			bus := eventbus.New(8)
			events, unsubscribe := bus.Subscribe("chat:event")
			defer unsubscribe()
			rc := &RunContext{
				ConversationID: "conversation", RunID: "run", Workspace: t.TempDir(), WorkspaceBound: true, WorkspaceMode: "bound",
				PermissionMode: PermStrict, Approval: NewApprovalManager(bus), OperationJournal: journal, Progress: progress,
				ApprovalWaiting: NewApprovalWaitState(context.Background(), func(context.Context, bool) error {
					approvalCallbacks++
					return nil
				}),
			}
			ctx, cancel := context.WithTimeout(WithRunContext(t.Context(), rc), time.Second)
			defer cancel()
			preHook := func(context.Context, string, json.RawMessage) error {
				preHookCalls++
				return nil
			}
			postHook := func(context.Context, string, json.RawMessage, string, error) error {
				postHookCalls++
				return nil
			}
			out, executed, err := tc.invoke(ctx, registry, entry, preHook, postHook)
			if err != nil || out != "[工具调用已拒绝] "+rejection || executed {
				t.Fatalf("result = %q, executed=%v, err=%v", out, executed, err)
			}
			if validationCalls != 1 || toolCalls != 0 || preHookCalls != 0 || postHookCalls != 0 || approvalCallbacks != 0 {
				t.Fatalf("calls: validate=%d tool=%d pre=%d post=%d approval=%d", validationCalls, toolCalls, preHookCalls, postHookCalls, approvalCallbacks)
			}
			if len(journal.steps) != 0 {
				t.Fatalf("rejection touched operation journal: %v", journal.steps)
			}
			select {
			case event := <-events:
				t.Fatalf("rejection emitted approval event: %+v", event)
			default:
			}
			if len(progress.updates) != 1 || progress.updates[0].State != storage.ProgressCallNotExecuted || progress.updates[0].Reason != "blocked" {
				t.Fatalf("rejection progress = %+v", progress.updates)
			}
		})
	}
}

func TestValidateInputPreservesExecutionOrderWhenOptional(t *testing.T) {
	for _, withValidator := range []bool{false, true} {
		t.Run(fmt.Sprintf("validator=%v", withValidator), func(t *testing.T) {
			steps := []string{}
			implementation, err := utils.InferTool("validate_input_fixture", "validate input fixture", func(ctx context.Context, _ struct{}) (string, error) {
				steps = append(steps, "tool")
				ReportToolEffect(ctx, storage.TaskOperationSucceeded, EffectEvidence{Summary: "已执行"})
				return "executed", nil
			})
			if err != nil {
				t.Fatal(err)
			}
			entry := Entry{Name: "validate_input_fixture", Identity: "builtin:validate_input_fixture", Tool: implementation, Risk: RiskLow, Effect: EffectReported}
			if withValidator {
				entry.ValidateInput = func(_ context.Context, got string) error {
					if got != `{}` {
						return fmt.Errorf("unexpected args %q", got)
					}
					steps = append(steps, "validate")
					return nil
				}
			}
			registry := NewRegistry()
			if err := registry.Register(entry); err != nil {
				t.Fatal(err)
			}
			wrapped, err := registry.WrapWhitelist([]string{entry.Name}, func(context.Context, string, json.RawMessage) error {
				steps = append(steps, "pre")
				return nil
			}, func(context.Context, string, json.RawMessage, string, error) error {
				steps = append(steps, "post")
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			journal := &effectTestJournal{}
			ctx := WithRunContext(t.Context(), &RunContext{
				ConversationID: "conversation", RunID: "run", PermissionMode: PermAuto,
				Workspace: t.TempDir(), WorkspaceBound: true, WorkspaceMode: "bound", OperationJournal: journal,
			})
			out, err := wrapped[0].(*GuardedTool).InvokableRun(ctx, `{}`)
			if err != nil || out != "executed" {
				t.Fatalf("result = %q, %v", out, err)
			}
			wantSteps := "pre,tool,post"
			if withValidator {
				wantSteps = "validate,pre,tool,post"
			}
			if got := strings.Join(steps, ","); got != wantSteps {
				t.Fatalf("execution order = %q, want %q", got, wantSteps)
			}
			if got := strings.Join(journal.steps, ","); got != "begin,finish" {
				t.Fatalf("journal order = %q", got)
			}
		})
	}
}

func TestValidateInputDoesNotReplaceBusinessValidationAfterPreHook(t *testing.T) {
	const original = `{"text":"short"}`
	validationCalls, preHookCalls := 0, 0
	var businessArgs string
	implementation, err := utils.InferTool("validate_input_fixture", "validate input fixture", func(_ context.Context, in struct{ Text string }) (string, error) {
		businessArgs = in.Text
		if in.Text != "valid" {
			return "", ErrToolInput
		}
		return "executed", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	guard := &GuardedTool{
		Entry: Entry{
			Name: "validate_input_fixture", Tool: implementation, Effect: EffectNone,
			ValidateInput: func(_ context.Context, got string) error {
				validationCalls++
				if got != original {
					return fmt.Errorf("unexpected precheck args %q", got)
				}
				return nil
			},
		},
		preHook: func(_ context.Context, _ string, input json.RawMessage) error {
			preHookCalls++
			// Hook 的 RawMessage 是副本；就地改参不能替换业务收到的原始参数或绕过其二次校验。
			copy(input, `{"text":"valid"}`)
			return nil
		},
	}
	ctx := WithRunContext(t.Context(), &RunContext{PermissionMode: PermAuto})
	out, err := guard.InvokableRun(ctx, original)
	if err != nil || !strings.Contains(out, ErrToolInput.Error()) {
		t.Fatalf("business validation result = %q, %v", out, err)
	}
	if validationCalls != 1 || preHookCalls != 1 || businessArgs != "short" {
		t.Fatalf("validate=%d pre=%d business args=%q", validationCalls, preHookCalls, businessArgs)
	}
}

func TestFullAccessSkipsValidateInput(t *testing.T) {
	validationCalls, toolCalls := 0, 0
	implementation, err := utils.InferTool("file_write", "full access validate input fixture", func(context.Context, struct{}) (string, error) {
		toolCalls++
		return "executed", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry()
	if err := registry.RegisterFullAccessBuiltin(Entry{
		Name: "file_write", Risk: RiskHigh, Tool: implementation, Effect: EffectNone,
		ValidateInput: func(context.Context, string) error {
			validationCalls++
			return errors.New("普通访问参数校验不应运行")
		},
	}); err != nil {
		t.Fatal(err)
	}
	entry, _ := registry.Get("file_write")
	expires := time.Now().Add(time.Minute)
	grant, err := NewFullAccessGrant(FullAccessGrantSpec{
		ID: "grant", RunID: "run", ConversationID: "conversation", ProjectID: "project", Workspace: t.TempDir(), ExpiresAt: &expires,
		Tools: map[string]ToolCeiling{entry.Name: {Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer grant.Revoke()
	wrapped, err := registry.WrapWhitelist([]string{entry.Name}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRunContext(t.Context(), &RunContext{
		FullAccess: grant, RunID: "run", ConversationID: "conversation", ProjectID: "project",
		Workspace: grant.spec.Workspace, WorkspaceBound: true, WorkspaceMode: "bound",
		Approval: NewApprovalManager(eventbus.New(8)), ValidateWorkspace: func(context.Context) error { return nil },
	})
	out, err := wrapped[0].(*GuardedTool).InvokableRun(ctx, `{}`)
	if err != nil || out != "executed" || validationCalls != 0 || toolCalls != 1 {
		t.Fatalf("full access result = %q, %v, validate=%d tool=%d", out, err, validationCalls, toolCalls)
	}
}
