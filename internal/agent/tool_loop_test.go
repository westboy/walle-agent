package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func TestRepeatedToolBatchPausesTaskBeforeNextModelRequest(t *testing.T) {
	m := &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
		if turn == 1 {
			return autoTaskToolCall("create", "TaskCreate", `{"subject":"核对资料"}`), nil
		}
		return autoTaskToolCall(fmt.Sprint(turn), "TaskList", `{}`), nil
	}}
	h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) { return m, nil }
	})
	_, reply, done, err := h.engine.RunWithOptions(t.Context(), h.conversation.ID, "核对资料", "p::m", "standard", RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.StopReason != storage.RunStopNoProgress || result.FailureCode != storage.RunFailureNoProgress || m.turn != 4 {
		t.Fatalf("turns = %d, result = %+v", m.turn, result)
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskReady || task.LatestRunID != reply.RunID || task.CheckpointID == "" || task.StopReason != storage.RunStopNoProgress {
		t.Fatalf("task = %+v", task)
	}
}

func TestToolLoopGuardResetsOnChangedResult(t *testing.T) {
	guard := &toolLoopGuard{}
	for i, value := range []string{"a", "a", "b", "b"} {
		id := fmt.Sprint(i)
		state := &adk.ChatModelAgentState{Messages: []*schema.Message{
			autoTaskToolCall(id, "file_read", `{"path":"log"}`), schema.ToolMessage(value, id),
		}}
		if _, _, err := guard.BeforeModelRewriteState(t.Context(), state, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStandardRunContinuesPast25DistinctToolBatches(t *testing.T) {
	m := &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
		if turn > 26 {
			return schema.AssistantMessage("核对完成。", nil), nil
		}
		return autoTaskToolCall(fmt.Sprint(turn), "file_read", fmt.Sprintf(`{"path":"%d.txt"}`, turn)), nil
	}}
	f := newProgressTestFixture(t, m)
	for i := 1; i <= 26; i++ {
		if err := os.WriteFile(filepath.Join(f.workspace, fmt.Sprintf("%d.txt", i)), []byte("ok"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, reply, done, err := f.engine.RunWithOptions(t.Context(), f.conversation.ID, "核对文件", "p::m", "standard", RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.Status != storage.StatusDone || m.turn != 27 || f.invocations.Load() != 26 {
		t.Fatalf("turns = %d, calls = %d, result = %+v", m.turn, f.invocations.Load(), result)
	}
	runs, err := f.engine.runRepo.ListByConversation(t.Context(), f.conversation.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != reply.RunID {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
}
