package agent

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"walle-agent/internal/provider"
	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"
)

type runUsageObservation struct {
	compression     atomic.Value
	failed          atomic.Bool
	nextCompression atomic.Pointer[string]
}

type usageLogicalMiddleware struct {
	adk.BaseChatModelAgentMiddleware
}

func (usageLogicalMiddleware) BeforeModelRewriteState(ctx context.Context, state *adk.ChatModelAgentState, _ *adk.ModelContext) (context.Context, *adk.ChatModelAgentState, error) {
	return provider.WithLogicalModelRequest(ctx), state, nil
}

func (e *Engine) beginUsageObservation(ctx, finish context.Context, runID, modelRef, endpoint string) (context.Context, *runUsageObservation) {
	if e.usageRepo == nil || e.runRepo == nil || e.registry == nil || e.modelFactory != nil {
		return ctx, nil
	}
	observed := &runUsageObservation{}
	observed.compression.Store("")
	config := &provider.UsageObservation{
		Store: e.usageRepo, RunID: runID, FinishContext: finish, Purpose: "work",
		ExpectedModelRef: modelRef, ExpectedEndpoint: endpoint,
		Compression: func() string {
			if outcome := observed.nextCompression.Swap(nil); outcome != nil {
				return *outcome
			}
			return observed.compression.Load().(string)
		},
		Committed:        e.onUsageCommitted,
		PersistenceError: func(error) { observed.failed.Store(true) },
		CanDispatch: func() error {
			if observed.failed.Load() {
				return provider.ErrUsagePersistence
			}
			return nil
		},
	}
	return provider.WithUsageObservation(context.WithValue(ctx, usageObservationKey{}, observed), config), observed
}

type usageObservationKey struct{}
type compressionObserverKey struct{}

func usageObservationFrom(ctx context.Context) *runUsageObservation {
	value, _ := ctx.Value(usageObservationKey{}).(*runUsageObservation)
	return value
}

func setUsageCompression(ctx context.Context, outcome string) {
	if override, ok := ctx.Value(compressionObserverKey{}).(func(string)); ok {
		override(outcome)
		return
	}
	if observed := usageObservationFrom(ctx); observed != nil {
		observed.compression.Store(outcome)
	}
}

// prepareFailoverHistory reapplies the enabled history policy for the actual backup model. Only the
// text-only history is eligible for reduction, leaving tool requests, results and later input paired.
func (e *Engine) prepareFailoverHistory(ctx context.Context, providerID, modelID string, messages []*schema.Message) []*schema.Message {
	observed := usageObservationFrom(ctx)
	if observed == nil {
		return nil
	}
	window := e.modelContextWindow(providerID, modelID)
	if window <= 0 {
		return nil
	}
	cfg := e.loadCompressSettings(ctx)
	threshold := min(window*8/10, e.resolveMaxTokens(ctx, cfg, providerID, modelID))
	if !cfg.Enabled || estimateTokens(messages) <= threshold {
		return nil
	}
	end := len(messages)
	for i, message := range messages {
		if message == nil || message.Role == schema.Tool || len(message.ToolCalls) > 0 || len(message.MultiContent) > 0 {
			end = i
			break
		}
	}
	budget := threshold - estimateTokens(messages[end:])
	if budget <= 0 || end == 0 {
		outcome := "unavailable"
		observed.nextCompression.Store(&outcome)
		return nil
	}
	if cfg.SummarizeModel == "" {
		cfg.SummarizeModel = MakeModelRef(providerID, modelID)
	}
	var outcome string
	prepared := e.compressHistory(context.WithValue(ctx, compressionObserverKey{}, func(value string) { outcome = value }), messages[:end], cfg, budget)
	if outcome != "" && outcome != "not_needed" {
		observed.nextCompression.Store(&outcome)
	}
	if outcome != "applied" {
		return nil
	}
	return append(prepared, messages[end:]...)
}

func (e *Engine) observeRunUsage(ctx, finish context.Context, runID string, options RunOptions, providerID, modelID string) (context.Context, *runUsageObservation) {
	var route, ref string
	if options.PinModel {
		ref = MakeModelRef(providerID, modelID)
		if options.fullAccess == nil && strings.Contains(options.EndpointID, "|") {
			route = options.EndpointID
		}
	}
	return e.beginUsageObservation(ctx, finish, runID, ref, route)
}

func runUsageMetrics(start time.Time, firstReply *int64) *storage.RunUsageMetricsInput {
	elapsed := time.Since(start).Milliseconds()
	return &storage.RunUsageMetricsInput{StartedAt: start, TTFTMS: firstReply, ElapsedMS: &elapsed}
}

func (e *Engine) modelContextWindow(providerID, modelID string) int {
	if e.registry != nil {
		if models, err := e.registry.Models(providerID); err == nil {
			for _, model := range models {
				if model.ID == modelID {
					return model.ContextWindow
				}
			}
		}
	}
	return 0
}
