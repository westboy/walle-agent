package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/compose"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

const (
	modelMaxRetries     = 9
	modelRetryBaseDelay = 250 * time.Millisecond
	maxModelRetryDelay  = 30 * time.Second
)

func (e *Engine) modelRetryConfig(finish context.Context, messageID string, publish func(events.EventType, any), logger *zap.Logger) *adk.ModelRetryConfig {
	return &adk.ModelRetryConfig{
		MaxRetries: modelMaxRetries,
		ShouldRetry: func(ctx context.Context, retryCtx *adk.RetryContext) *adk.RetryDecision {
			retryAfter := provider.RetryMetadataFromContext(ctx).TakeRetryAfter()
			if !shouldRetryModelCall(ctx, retryCtx) || retryCtx.RetryAttempt > modelMaxRetries {
				return nil
			}
			classified := provider.ClassifyError(retryCtx.Err)
			var typed *provider.ClassifiedError
			if !errors.As(classified, &typed) {
				return nil
			}
			delay, ok := e.modelRetryDelay(retryCtx.RetryAttempt, retryAfter)
			if !ok {
				return nil
			}
			payload := events.ModelRetryPayload{
				ID:      uuid.NewString(),
				Attempt: retryCtx.RetryAttempt,
				Error:   typed.Message,
				Code:    string(typed.Code),
			}
			encoded, err := json.Marshal(payload)
			if err != nil {
				return &adk.RetryDecision{RewriteError: fmt.Errorf("编码模型重试信息失败: %w", err)}
			}
			if err := e.msgRepo.AppendPart(finish, &storage.MessagePart{MessageID: messageID, Type: storage.PartRetry, Content: string(encoded)}); err != nil {
				// 重试提示仅用于展示：写失败不得改变模型重试资格或中止原定重试（§5.8）。
				logger.Warn("model.retry_part_degraded", zap.Int("attempt", payload.Attempt), zap.String("failure_code", payload.Code), zap.String("error", storage.DiagnosticErrorText(err)))
			}
			logger.Warn("model.retry", zap.Int("attempt", payload.Attempt), zap.String("failure_code", payload.Code))
			publish(events.EventModelRetry, payload)
			return &adk.RetryDecision{Retry: true, Backoff: delay}
		},
		BackoffFunc: func(_ context.Context, attempt int) time.Duration {
			return addRetryJitter(modelRetryBackoff(attempt))
		},
	}
}

func shouldRetryModelCall(ctx context.Context, retryCtx *adk.RetryContext) bool {
	if ctx.Err() != nil || retryCtx.Err == nil {
		return false
	}
	if _, ok := compose.ExtractInterruptInfo(retryCtx.Err); ok {
		return false
	}
	if errors.Is(retryCtx.Err, adk.ErrStreamCanceled) {
		return false
	}
	if hasPartialOutput(retryCtx.OutputMessage) {
		return false
	}
	classified := provider.ClassifyError(retryCtx.Err)
	var typed *provider.ClassifiedError
	return errors.As(classified, &typed) && typed.Retryable
}

func modelRetryBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 3 {
		attempt = 3
	}
	return time.Duration(1<<(attempt-1)) * modelRetryBaseDelay
}

func modelRetryDelay(attempt int, retryAfter time.Duration) (time.Duration, bool) {
	delay := modelRetryBackoff(attempt)
	if retryAfter > delay {
		delay = retryAfter
	}
	if delay > maxModelRetryDelay {
		return 0, false
	}
	return addRetryJitter(delay), true
}

func addRetryJitter(delay time.Duration) time.Duration {
	if delay <= 0 {
		return 0
	}
	return delay + time.Duration(rand.Int64N(int64(delay/2)+1))
}
