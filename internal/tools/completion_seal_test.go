package tools

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/components/tool/utils"
)

func TestReserveTaskCompletionRejectsInFlightEffectAndRecovers(t *testing.T) {
	rc := &RunContext{}
	WithRunContext(context.Background(), rc)

	releaseEffect, err := rc.admitEffect()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rc.ReserveTaskCompletion(); !errors.Is(err, ErrTaskCompletionInFlight) {
		t.Fatalf("reserve with in-flight effect = %v, want ErrTaskCompletionInFlight", err)
	}
	releaseEffect()

	finish, err := rc.ReserveTaskCompletion()
	if err != nil {
		t.Fatal(err)
	}
	finish(false)
	releaseAfterFailure, err := rc.admitEffect()
	if err != nil {
		t.Fatalf("failed completion sealed the run: %v", err)
	}
	releaseAfterFailure()
}

func TestReserveTaskCompletionSealsEffectsButAllowsReadOnlyTools(t *testing.T) {
	rc := &RunContext{}
	WithRunContext(context.Background(), rc)
	finish, err := rc.ReserveTaskCompletion()
	if err != nil {
		t.Fatal(err)
	}
	finish(true)

	if _, err := rc.admitEffect(); !errors.Is(err, ErrTaskCompletionSealed) {
		t.Fatalf("admit after seal = %v, want ErrTaskCompletionSealed", err)
	}
	for _, entry := range []Entry{
		{Name: "file_read", Effect: EffectNone},
		{Name: "TaskGet", Effect: EffectNone},
		{Name: "TaskComplete", Effect: EffectNone},
		{Name: "run_program", Effect: EffectNone},
	} {
		if !completionReadOnlyTool(entry) {
			t.Fatalf("read-only tool %s was blocked after completion", entry.Name)
		}
	}
	for _, entry := range []Entry{
		{Name: "file_write", Effect: EffectReported},
		{Name: "shell_exec", Effect: EffectReported},
		{Name: "TaskUpdate", Effect: EffectNone},
		{Name: "save_memory", Effect: EffectNone},
		{Name: "unknown_effect_none", Effect: EffectNone},
	} {
		if completionReadOnlyTool(entry) {
			t.Fatalf("mutating tool %s was allowed after completion", entry.Name)
		}
	}
}

func TestEffectAdmissionIsHeldThroughPostHook(t *testing.T) {
	implementation, err := utils.InferTool("sample_effect", "completion seal fixture", func(ctx context.Context, _ struct{}) (string, error) {
		ReportToolEffect(ctx, storage.TaskOperationSucceeded, EffectEvidence{Summary: "已完成"})
		return "ok", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	postHookEntered := make(chan struct{})
	releasePostHook := make(chan struct{})
	guard := &GuardedTool{
		Entry: Entry{Name: "sample_effect", Identity: "builtin:sample_effect", Effect: EffectReported, Tool: implementation},
		postHook: func(context.Context, string, json.RawMessage, string, error) error {
			close(postHookEntered)
			<-releasePostHook
			return nil
		},
	}
	rc := &RunContext{PermissionMode: PermAuto}
	ctx := WithRunContext(context.Background(), rc)
	done := make(chan error, 1)
	go func() {
		_, err := guard.InvokableRun(ctx, `{}`)
		done <- err
	}()
	select {
	case <-postHookEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("post hook did not start")
	}
	if _, err := rc.ReserveTaskCompletion(); !errors.Is(err, ErrTaskCompletionInFlight) {
		t.Fatalf("reserve during post hook = %v, want ErrTaskCompletionInFlight", err)
	}
	close(releasePostHook)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	finish, err := rc.ReserveTaskCompletion()
	if err != nil {
		t.Fatalf("reserve after post hook = %v", err)
	}
	finish(true)
}

func TestRecordedHookCountsAsInFlightEffect(t *testing.T) {
	rc := &RunContext{}
	ctx := WithRunContext(context.Background(), rc)
	hookEntered := make(chan struct{})
	releaseHook := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- ExecuteRecordedHook(ctx, "PreToolUse", "sample_effect", `{}`, "signature", func(context.Context) error {
			close(hookEntered)
			<-releaseHook
			return nil
		})
	}()
	select {
	case <-hookEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("hook did not start")
	}
	if _, err := rc.ReserveTaskCompletion(); !errors.Is(err, ErrTaskCompletionInFlight) {
		t.Fatalf("reserve during hook = %v, want ErrTaskCompletionInFlight", err)
	}
	close(releaseHook)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	finish, err := rc.ReserveTaskCompletion()
	if err != nil {
		t.Fatalf("reserve after hook = %v", err)
	}
	finish(true)
}

func TestSealedRunSkipsHooksForReadOnlyTools(t *testing.T) {
	implementation, err := utils.InferTool("file_read", "sealed read fixture", func(context.Context, struct{}) (string, error) {
		return "read-ok", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	preHooks, postHooks := 0, 0
	guard := &GuardedTool{
		Entry: Entry{Name: "file_read", Identity: "builtin:file_read", Effect: EffectNone, Tool: implementation},
		preHook: func(context.Context, string, json.RawMessage) error {
			preHooks++
			return nil
		},
		postHook: func(context.Context, string, json.RawMessage, string, error) error {
			postHooks++
			return nil
		},
	}
	rc := &RunContext{PermissionMode: PermAuto}
	ctx := WithRunContext(context.Background(), rc)
	finish, err := rc.ReserveTaskCompletion()
	if err != nil {
		t.Fatal(err)
	}
	finish(true)
	out, err := guard.InvokableRun(ctx, `{}`)
	if err != nil || out != "read-ok" {
		t.Fatalf("sealed read = %q, %v", out, err)
	}
	if preHooks != 0 || postHooks != 0 {
		t.Fatalf("hooks ran after completion seal: pre=%d post=%d", preHooks, postHooks)
	}
}
