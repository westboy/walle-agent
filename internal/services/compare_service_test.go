package services

import (
	"context"
	"errors"
	"strings"
	"testing"

	"walle-agent/internal/agent"
	"walle-agent/internal/storage"

	"github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/components/model"
)

func TestCompareStartErrorMessageNeverLeaksRawError(t *testing.T) {
	for _, err := range []error{
		errors.New(`open C:\Users\admin\.secrets\token.txt: permission denied`),
		errors.New(`无效的模型引用 "prov::sec-model-xyz"`),
	} {
		msg := compareStartErrorMessage(err)
		if msg != "模型调用未能启动，请检查模型配置或稍后重试。" || strings.Contains(msg, "secrets") || strings.Contains(msg, "::") {
			t.Fatalf("compareStartErrorMessage(%v) = %q", err, msg)
		}
	}
	if msg := compareStartErrorMessage(&openai.APIError{HTTPStatusCode: 401, Message: "invalid sk-live-secret"}); msg != "无法验证 API 密钥，请检查模型配置。" {
		t.Fatalf("classified 401 message = %q", msg)
	}
}

func TestCompareRunSlotErrorsAreSanitizedChineseWithoutModelRef(t *testing.T) {
	t.Run("startup_error", func(t *testing.T) {
		svc, _, _ := setupCompare(t, nil)
		rawSecret := `C:\Users\alice\keys\sk-private`
		slot := svc.runSlot(context.Background(), CompareSlot{
			ModelRef: "not-a-valid-ref-" + rawSecret, ModelName: "m", ConversationID: "missing-conv",
		}, "hi", nil)
		if slot.Status != storage.StatusError || slot.Error == "" {
			t.Fatalf("startup error slot = %+v", slot)
		}
		if strings.Contains(slot.Error, "keys") || strings.Contains(slot.Error, rawSecret) || strings.Contains(slot.Error, "::") {
			t.Fatalf("startup slot.Error leaked raw error: %q", slot.Error)
		}
	})

	for _, tc := range []struct {
		name      string
		factory   func(string, string) (model.ToolCallingChatModel, error)
		wantExact string
		forbid    string
	}{
		{
			name: "provider_401",
			factory: func(string, string) (model.ToolCallingChatModel, error) {
				return nil, &openai.APIError{HTTPStatusCode: 401, Message: "invalid sk-secret-key"}
			},
			wantExact: "无法验证 API 密钥，请检查模型配置。", forbid: "sk-secret-key",
		},
		{
			name: "raw_internal_with_host_path",
			factory: func(string, string) (model.ToolCallingChatModel, error) {
				return nil, errors.New(`compose failure reading C:\Users\admin\private.txt`)
			},
			forbid: `C:\Users\admin\private.txt`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, convRepo, _ := setupCompare(t, tc.factory)
			conv := &storage.Conversation{Title: "shadow", ModelID: agent.MakeModelRef("p", "m"), PresetID: "minimal"}
			if err := convRepo.Create(context.Background(), conv); err != nil {
				t.Fatal(err)
			}
			preset, err := svc.engine.ResolvePreset(context.Background(), "minimal", "")
			if err != nil {
				t.Fatal(err)
			}
			slot := svc.runSlot(context.Background(), CompareSlot{
				ModelRef: agent.MakeModelRef("p", "m"), ModelName: "m", ConversationID: conv.ID,
			}, "hi", preset)
			if slot.Status != storage.StatusError || slot.Error == "" {
				t.Fatalf("run failure slot = %+v", slot)
			}
			if strings.Contains(slot.Error, "::") || strings.Contains(slot.Error, "sk-secret") || (tc.forbid != "" && strings.Contains(slot.Error, tc.forbid)) {
				t.Fatalf("slot.Error leaked internal ref or raw text: %q", slot.Error)
			}
			if tc.wantExact != "" && slot.Error != tc.wantExact {
				t.Fatalf("slot.Error = %q, want %q", slot.Error, tc.wantExact)
			}
		})
	}
}
