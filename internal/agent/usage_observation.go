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
	"go.uber.org/zap"
)

type runUsageObservation struct {
	compression     atomic.Value
	nextCompression atomic.Pointer[string]
	failure         atomic.Pointer[usagePersistenceFailure]
}

type usagePersistenceFailure struct{ err error }

func (o *runUsageObservation) recordPersistenceError(err error) {
	if err == nil {
		err = provider.ErrUsagePersistence
	}
	o.failure.CompareAndSwap(nil, &usagePersistenceFailure{err: err})
}

func (o *runUsageObservation) failed() bool {
	return o != nil && o.failure.Load() != nil
}

func (o *runUsageObservation) persistenceError() error {
	if o != nil {
		if failure := o.failure.Load(); failure != nil {
			return failure.err
		}
	}
	return provider.ErrUsagePersistence
}

type usageLogicalMiddleware struct {
	adk.BaseChatModelAgentMiddleware
}

func (usageLogicalMiddleware) BeforeModelRewriteState(ctx context.Context, state *adk.ChatModelAgentState, _ *adk.ModelContext) (context.Context, *adk.ChatModelAgentState, error) {
	return provider.WithLogicalModelRequest(ctx), state, nil
}

func (e *Engine) beginUsageObservation(ctx, finish context.Context, runID, modelRef, endpoint string, logger *zap.Logger) (context.Context, *runUsageObservation) {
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
		Committed: func(attempt *storage.UsageAttempt) {
			if e.onUsageCommitted != nil {
				e.onUsageCommitted(attempt)
			}
			if attempt != nil && logger != nil && logger.Core().Enabled(zap.DebugLevel) {
				logger.Debug("model.attempt", zap.String("logical_request_id", attempt.LogicalRequestID), zap.String("request_id", attempt.ID), zap.String("purpose", attempt.Purpose), zap.String("state", attempt.State), zap.String("model", logModel(attempt.Model)))
			}
		},
		PersistenceError: observed.recordPersistenceError,
		CanDispatch: func() error {
			if observed.failed() {
				return observed.persistenceError()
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
	limits := e.modelLimits(providerID, modelID)
	cfg := e.loadCompressSettings(ctx)
	threshold := limits.threshold(cfg.MaxTokens)
	if !cfg.Enabled || (limits.window <= 0 && limits.input <= 0) || estimateTokens(messages) <= threshold {
		return nil
	}
	if cfg.SummarizeModel == "" {
		cfg.SummarizeModel = MakeModelRef(providerID, modelID)
	}
	p := historyPolicy{engine: e, cfg: cfg, threshold: threshold, limits: limits}
	var outcome string
	prepared, err := p.compact(context.WithValue(ctx, compressionObserverKey{}, func(value string) { outcome = value }), messages, 0)
	if outcome != "" {
		observed.nextCompression.Store(&outcome)
	}
	if err != nil || outcome != "applied" {
		return nil
	}
	return prepared
}

func (e *Engine) observeRunUsage(ctx, finish context.Context, runID string, options RunOptions, providerID, modelID string, logger *zap.Logger) (context.Context, *runUsageObservation) {
	var route, ref string
	if options.PinModel {
		ref = MakeModelRef(providerID, modelID)
		if options.fullAccess == nil && strings.Contains(options.EndpointID, "|") {
			route = options.EndpointID
		}
		if options.attachment != nil {
			route = options.attachment.endpoint
		}
	}
	return e.beginUsageObservation(ctx, finish, runID, ref, route, logger)
}

func runUsageMetrics(start time.Time, firstReply *int64) *storage.RunUsageMetricsInput {
	elapsed := time.Since(start).Milliseconds()
	return &storage.RunUsageMetricsInput{StartedAt: start, TTFTMS: firstReply, ElapsedMS: &elapsed}
}

func (e *Engine) modelLimits(providerID, modelID string) modelLimits {
	if e.registry != nil {
		if models, err := e.registry.Models(providerID); err == nil {
			for _, model := range models {
				if model.ID == modelID {
					return modelLimits{window: model.ContextWindow, input: model.InputTokenLimit, output: model.OutputTokenLimit}
				}
			}
		}
	}
	return modelLimits{}
}
