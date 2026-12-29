package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"walle-agent/internal/storage"

	"github.com/google/uuid"
)

// ErrUsagePersistence stops dispatch when the durable ledger cannot record the attempt.
var ErrUsagePersistence = errors.New("无法保存模型请求计量，已停止执行")

// ErrUsageRoute identifies a rejected route before network dispatch.
var ErrUsageRoute = errors.New("模型或端点授权已变化，请重新确认后继续")

// UsageAttemptStore is the durable request receipt boundary.
type UsageAttemptStore interface {
	BeginAttempt(context.Context, storage.BeginUsageAttemptInput) (*storage.UsageAttempt, error)
	MarkAttemptDispatched(context.Context, string, time.Time) (*storage.UsageAttempt, error)
	FinishAttempt(context.Context, storage.FinishUsageAttemptInput) (*storage.UsageAttempt, error)
}

// UsageObservation identifies an admitted Run. The transport supplies the physical request identity.
type UsageObservation struct {
	Store            UsageAttemptStore
	RunID            string
	Purpose          string
	FinishContext    context.Context
	ExpectedModelRef string
	ExpectedEndpoint string // Authorized provider route identity, held only in memory.
	Compression      func() string
	Committed        func(*storage.UsageAttempt)
	PersistenceError func(error)
	CanDispatch      func() error
}

type modelUsageContext struct {
	config                       *UsageObservation
	logicalID, purpose, modelRef string
}

type modelUsageContextKey struct{}

// WithUsageObservation attaches the ledger only to real Run-scoped model paths.
func WithUsageObservation(ctx context.Context, config *UsageObservation) context.Context {
	return context.WithValue(ctx, modelUsageContextKey{}, modelUsageContext{config: config})
}

// WithUsagePurpose isolates auxiliary calls from work metrics and pins their intended model.
func WithUsagePurpose(ctx context.Context, purpose, modelRef string) context.Context {
	value, _ := ctx.Value(modelUsageContextKey{}).(modelUsageContext)
	if value.config == nil {
		return ctx
	}
	value.logicalID, value.purpose, value.modelRef = uuid.NewString(), purpose, modelRef
	return context.WithValue(ctx, modelUsageContextKey{}, value)
}

// WithLogicalModelRequest assigns the same logical ID to one ADK turn and its physical retries.
func WithLogicalModelRequest(ctx context.Context) context.Context {
	value, _ := ctx.Value(modelUsageContextKey{}).(modelUsageContext)
	if value.config == nil {
		return ctx
	}
	value.logicalID = uuid.NewString()
	return context.WithValue(ctx, modelUsageContextKey{}, value)
}

type usageTransport struct {
	next                         http.RoundTripper
	providerID, modelID, baseURL string
	routeIdentity                string
	protocol, billingKind        string
	meta                         ModelMeta
	validate                     func(context.Context, *http.Request) error
}

func (t usageTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	retryMetadata := RetryMetadataFromContext(req.Context())
	roundTrip := func() (*http.Response, error) {
		response, err := t.next.RoundTrip(req)
		retryMetadata.ObserveResponse(response)
		return response, err
	}
	usage, _ := req.Context().Value(modelUsageContextKey{}).(modelUsageContext)
	if usage.config == nil {
		return roundTrip()
	}
	config := usage.config
	if config.Store == nil || config.RunID == "" {
		return nil, config.persistenceFailure(nil)
	}
	if config.CanDispatch != nil {
		if err := config.CanDispatch(); err != nil {
			return nil, err
		}
	}
	start := time.Now()
	purpose := usage.purpose
	if purpose == "" {
		purpose = config.Purpose
	}
	if purpose == "" {
		purpose = "work"
	}
	logicalID := usage.logicalID
	if logicalID == "" {
		logicalID = uuid.NewString()
	}
	preparation, preflightErr := inspectModelRequestProtocol(req, t.meta, t.protocol)
	if config.Compression != nil && purpose == "work" {
		preparation.context.Compression = config.Compression()
	}
	requestID := uuid.NewString()
	row, err := config.Store.BeginAttempt(req.Context(), storage.BeginUsageAttemptInput{
		ID: requestID, LogicalRequestID: logicalID, RunID: config.RunID, ProviderID: t.providerID,
		Model: t.modelID, EndpointID: requestEndpointID(req), Purpose: purpose, StartedAt: start, Context: preparation.context,
		BillingKind: t.billingKind,
	})
	if err != nil {
		return nil, config.persistenceFailure(err)
	}
	config.announce(row)
	receipt := &usageReceipt{config: config, id: requestID, stream: preparation.stream, protocol: t.protocol,
		reasoningModel: containsString(t.meta.Capabilities, "reasoning") || len(t.meta.ReasoningEfforts) > 0}
	check := func() error {
		if err := req.Context().Err(); err != nil {
			return err
		}
		if preflightErr != nil {
			return preflightErr
		}
		expectedRoute := t.routeIdentity
		if expectedRoute == "" {
			expectedRoute = t.providerID + "|" + t.baseURL
		}
		if preparation.model != t.modelID || !allowedUsageRoute(req, t.baseURL) ||
			(usage.modelRef != "" && usage.modelRef != t.providerID+"::"+t.modelID) {
			return ErrUsageRoute
		}
		// 固定模型的摘要和验收沿用原授权，不因辅助调用的 purpose 而放宽。
		if (config.ExpectedModelRef != "" && config.ExpectedModelRef != t.providerID+"::"+t.modelID) ||
			(config.ExpectedEndpoint != "" && config.ExpectedEndpoint != expectedRoute) {
			return ErrUsageRoute
		}
		if t.validate != nil {
			return t.validate(req.Context(), req)
		}
		return nil
	}
	if err := check(); err != nil {
		return nil, errors.Join(err, receipt.finish(storage.UsageAttemptNotSent, nil))
	}
	row, err = config.Store.MarkAttemptDispatched(req.Context(), requestID, time.Now())
	if err != nil {
		failure := config.persistenceFailure(err)
		return nil, errors.Join(failure, receipt.finish(storage.UsageAttemptNotSent, nil))
	}
	config.announce(row)
	// A durable notification may race with configuration edits or cancellation. Recheck before handing bytes off.
	if err := check(); err != nil {
		return nil, errors.Join(err, receipt.finish(storage.UsageAttemptNotSent, nil))
	}
	response, dispatchErr := roundTrip()
	if dispatchErr != nil {
		state := storage.UsageAttemptUnknown
		if req.Context().Err() != nil {
			state = storage.UsageAttemptCancelled
		}
		return response, errors.Join(dispatchErr, receipt.finish(state, nil))
	}
	when := time.Now()
	receipt.respondedAt = &when
	receipt.httpStatus = response.StatusCode
	if response.Body == nil {
		return response, receipt.finish(storage.UsageAttemptFailed, nil)
	}
	response.Body = &observedUsageBody{ReadCloser: response.Body, receipt: receipt, ctx: req.Context()}
	return response, nil
}

func requestEndpointID(req *http.Request) string {
	// In particular, do not preserve the endpoint's raw path, query, header or credentials.
	value := strings.ToLower(req.URL.Scheme+"://"+req.URL.Host) + req.URL.EscapedPath()
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func (o *UsageObservation) announce(row *storage.UsageAttempt) {
	if row != nil && o.Committed != nil {
		o.Committed(row)
	}
}

func (o *UsageObservation) persistenceFailure(cause error) error {
	failure := ErrUsagePersistence
	if cause != nil {
		failure = errors.Join(ErrUsagePersistence, cause)
	}
	if o.PersistenceError != nil {
		o.PersistenceError(failure)
	}
	return failure
}
