package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"walle-agent/internal/storage"
)

const maxMeteredJSON = 4 * 1024 * 1024

var errRequestShapeUnknown = errors.New("无法核对实际模型请求，已停止发送")
var errOutputReservation = errors.New("预留输出超过当前模型上下文窗口，请调整模型或输出限制")

type usagePreparation struct {
	model   string
	stream  bool
	context storage.UsageContextSnapshot
}

func allowedUsageRoute(req *http.Request, base string) bool {
	configured, err := url.Parse(base)
	if err != nil || req.URL == nil || req.Method != http.MethodPost || req.URL.User != nil {
		return false
	}
	return (configured.Scheme == "http" || configured.Scheme == "https") &&
		configured.Scheme == req.URL.Scheme && strings.EqualFold(configured.Host, req.URL.Host)
}

// EstimateTextTokens 在缺少供应商用量时给预算和上下文快照提供相同的保守估算。
// ASCII 按两个字符约一个 token，其他字符按一个估算，不把估算当成计费回执。
func EstimateTextTokens(text string) int {
	units := 0
	for _, r := range text {
		units++
		if r >= utf8.RuneSelf {
			units++
		}
	}
	return (units + 1) / 2
}

func inspectModelRequest(req *http.Request, meta ModelMeta) (usagePreparation, error) {
	return inspectModelRequestProtocol(req, meta, ProtocolOpenAICompatible)
}

func inspectModelRequestProtocol(req *http.Request, meta ModelMeta, protocol string) (usagePreparation, error) {
	if protocol == ProtocolOpenAICodex {
		return inspectCodexModelRequest(req, meta)
	}
	result := usagePreparation{}
	if meta.ContextWindow > 0 {
		value := int64(meta.ContextWindow)
		result.context.Window = &value
		result.context.WindowSource = "configured"
	}
	if meta.InputTokenLimit > 0 {
		value := int64(meta.InputTokenLimit)
		result.context.InputLimit = &value
	}
	if req.GetBody == nil {
		return result, errRequestShapeUnknown
	}
	body, err := req.GetBody()
	if err != nil {
		return result, errRequestShapeUnknown
	}
	defer body.Close()
	var wire struct {
		Model               string          `json:"model"`
		Stream              bool            `json:"stream"`
		Messages            json.RawMessage `json:"messages"`
		Tools               json.RawMessage `json:"tools"`
		Functions           json.RawMessage `json:"functions"`
		ResponseFormat      json.RawMessage `json:"response_format"`
		MaxTokens           *int64          `json:"max_tokens"`
		MaxCompletionTokens *int64          `json:"max_completion_tokens"`
	}
	// The SDK's completed request is the authority. Count the received input shape, including roles and
	// schemas, without retaining or publishing any of it. This estimate is not a provider tokenization.
	if err := json.NewDecoder(body).Decode(&wire); err != nil || wire.Model == "" || len(wire.Messages) == 0 {
		return result, errRequestShapeUnknown
	}
	result.model, result.stream = wire.Model, wire.Stream
	input, source := estimateWireMessages(wire.Messages)
	estimate := int64(input + EstimateTextTokens(string(wire.Tools)) + EstimateTextTokens(string(wire.Functions)) + EstimateTextTokens(string(wire.ResponseFormat)))
	result.context.EstimatedInput = &estimate
	result.context.EstimateSource = source
	result.context.ReservedOutput = nonnegative(wire.MaxCompletionTokens)
	if result.context.ReservedOutput == nil {
		result.context.ReservedOutput = nonnegative(wire.MaxTokens)
	}
	if result.context.Window != nil && result.context.ReservedOutput != nil && *result.context.ReservedOutput >= *result.context.Window {
		return result, errOutputReservation
	}
	return result, nil
}

func inspectCodexModelRequest(req *http.Request, meta ModelMeta) (usagePreparation, error) {
	result := usagePreparation{}
	if meta.ContextWindow > 0 {
		value := int64(meta.ContextWindow)
		result.context.Window = &value
		result.context.WindowSource = "configured"
	}
	if meta.InputTokenLimit > 0 {
		value := int64(meta.InputTokenLimit)
		result.context.InputLimit = &value
	}
	if req.GetBody == nil {
		return result, errRequestShapeUnknown
	}
	body, err := req.GetBody()
	if err != nil {
		return result, errRequestShapeUnknown
	}
	defer body.Close()
	var wire struct {
		Model           string          `json:"model"`
		Stream          bool            `json:"stream"`
		Input           json.RawMessage `json:"input"`
		Tools           json.RawMessage `json:"tools"`
		Reasoning       json.RawMessage `json:"reasoning"`
		MaxOutputTokens *int64          `json:"max_output_tokens"`
	}
	if err := json.NewDecoder(body).Decode(&wire); err != nil || wire.Model == "" || len(wire.Input) == 0 {
		return result, errRequestShapeUnknown
	}
	result.model, result.stream = wire.Model, wire.Stream
	estimate := int64(EstimateTextTokens(string(wire.Input)) + EstimateTextTokens(string(wire.Tools)) + EstimateTextTokens(string(wire.Reasoning)))
	result.context.EstimatedInput = &estimate
	result.context.EstimateSource = "codex-responses-estimate"
	result.context.ReservedOutput = nonnegative(wire.MaxOutputTokens)
	if result.context.Window != nil && result.context.ReservedOutput != nil && *result.context.ReservedOutput >= *result.context.Window {
		return result, errOutputReservation
	}
	return result, nil
}

type wireMessage struct {
	Content   json.RawMessage `json:"content"`
	Reasoning json.RawMessage `json:"reasoning_content"`
	Tools     json.RawMessage `json:"tool_calls"`
	Function  json.RawMessage `json:"function_call"`
	Audio     json.RawMessage `json:"audio"`
	Refusal   json.RawMessage `json:"refusal"`
}

func (message wireMessage) output() (text, other bool) {
	var content string
	text = json.Unmarshal(message.Content, &content) == nil && strings.TrimSpace(content) != ""
	other = rawPopulated(message.Reasoning) || rawPopulated(message.Tools) || rawPopulated(message.Function) ||
		rawPopulated(message.Audio) || rawPopulated(message.Refusal) || (!text && rawPopulated(message.Content) && json.Unmarshal(message.Content, &content) != nil)
	return text, other
}

func rawPopulated(raw json.RawMessage) bool {
	switch string(raw) {
	case "", "null", `""`, "[]", "{}":
		return false
	default:
		return true
	}
}

type openAIWireUsage struct {
	Prompt        *int64 `json:"prompt_tokens"`
	Completion    *int64 `json:"completion_tokens"`
	Total         *int64 `json:"total_tokens"`
	CacheHit      *int64 `json:"prompt_cache_hit_tokens"`
	CacheMiss     *int64 `json:"prompt_cache_miss_tokens"`
	PromptDetails *struct {
		Cached  *int64 `json:"cached_tokens"`
		Written *int64 `json:"cache_write_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionDetails *struct {
		Reasoning *int64 `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

type codexWireUsage struct {
	InputTokens  *int64 `json:"input_tokens"`
	OutputTokens *int64 `json:"output_tokens"`
	TotalTokens  *int64 `json:"total_tokens"`
	InputDetails *struct {
		Cached     *int64 `json:"cached_tokens"`
		CacheWrite *int64 `json:"cache_write_tokens"`
	} `json:"input_tokens_details"`
	OutputDetails *struct {
		Reasoning *int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

func (w *codexWireUsage) merge(counts *storage.UsageTokenCounts) {
	counts.Input = retainUsage(counts.Input, w.InputTokens)
	counts.Output = retainUsage(counts.Output, w.OutputTokens)
	counts.Total = retainUsage(counts.Total, w.TotalTokens)
	if w.InputDetails != nil {
		counts.CacheRead = retainUsage(counts.CacheRead, w.InputDetails.Cached)
		counts.CacheWrite = retainUsage(counts.CacheWrite, w.InputDetails.CacheWrite)
	}
	if w.OutputDetails != nil {
		counts.Reasoning = retainUsage(counts.Reasoning, w.OutputDetails.Reasoning)
	}
}

func nonnegative(value *int64) *int64 {
	if value != nil && *value < 0 {
		return nil
	}
	return value
}

func retainUsage(current *int64, next *int64) *int64 {
	if next := nonnegative(next); next != nil {
		return next
	}
	return current
}

func (w *openAIWireUsage) merge(counts *storage.UsageTokenCounts) {
	input := nonnegative(w.Prompt)
	// DeepSeek-compatible fields report a documented split of prompt cache hits and misses.
	if input == nil && nonnegative(w.CacheHit) != nil && nonnegative(w.CacheMiss) != nil && *w.CacheHit <= math.MaxInt64-*w.CacheMiss {
		sum := *w.CacheHit + *w.CacheMiss
		input = &sum
	}
	counts.Input = retainUsage(counts.Input, input)
	counts.Output = retainUsage(counts.Output, w.Completion)
	counts.Total = retainUsage(counts.Total, w.Total)
	counts.CacheRead = retainUsage(counts.CacheRead, w.CacheHit)
	if w.PromptDetails != nil {
		counts.CacheRead = retainUsage(counts.CacheRead, w.PromptDetails.Cached)
		counts.CacheWrite = retainUsage(counts.CacheWrite, w.PromptDetails.Written)
	}
	if w.CompletionDetails != nil {
		counts.Reasoning = retainUsage(counts.Reasoning, w.CompletionDetails.Reasoning)
	}
}

type usageReceipt struct {
	config                *UsageObservation
	id                    string
	stream                bool
	protocol              string
	reasoningModel        bool
	httpStatus            int
	respondedAt           *time.Time
	first, last           *time.Time
	firstText, lastText   time.Time
	textChunks            int
	nonText, valid, ended bool
	providerError, done   bool
	tokens                storage.UsageTokenCounts
	decodeTokens          *int64
	decodeMS              *float64
}

func (r *usageReceipt) observe(data []byte, at time.Time) {
	if r.protocol == ProtocolOpenAICodex {
		r.observeCodex(data, at)
		return
	}
	var value struct {
		Usage   *openAIWireUsage `json:"usage"`
		Choices []struct {
			Delta        wireMessage `json:"delta"`
			Message      wireMessage `json:"message"`
			FinishReason string      `json:"finish_reason"`
		} `json:"choices"`
		Error   json.RawMessage `json:"error"`
		Timings *struct {
			Tokens *int64   `json:"predicted_n"`
			MS     *float64 `json:"predicted_ms"`
		} `json:"timings"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return
	}
	if rawPopulated(value.Error) {
		r.providerError = true
	}
	if value.Usage != nil {
		value.Usage.merge(&r.tokens)
		r.valid = true
	}
	if value.Timings != nil {
		r.decodeTokens, r.decodeMS = value.Timings.Tokens, value.Timings.MS
	}
	for _, choice := range value.Choices {
		r.valid = true
		r.ended = r.ended || choice.FinishReason != ""
		text, other := choice.Delta.output()
		if !r.stream {
			text, other = choice.Message.output()
		}
		if text || other {
			if r.first == nil {
				first := at
				r.first = &first
			}
			last := at
			r.last = &last
		}
		if text {
			if r.textChunks == 0 {
				r.firstText = at
			}
			r.lastText = at
			r.textChunks++
		}
		r.nonText = r.nonText || other || len(value.Choices) > 1
	}
}

func (r *usageReceipt) observeCodex(data []byte, at time.Time) {
	var value struct {
		Type     string          `json:"type"`
		Delta    string          `json:"delta"`
		Item     json.RawMessage `json:"item"`
		Response struct {
			Usage *codexWireUsage `json:"usage"`
		} `json:"response"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return
	}
	if rawPopulated(value.Error) {
		r.providerError = true
	}
	switch value.Type {
	case "response.completed":
		if value.Response.Usage != nil {
			value.Response.Usage.merge(&r.tokens)
		}
		r.valid, r.ended, r.done = true, true, true
	case "response.incomplete":
		if value.Response.Usage != nil {
			value.Response.Usage.merge(&r.tokens)
		}
		r.valid, r.ended, r.providerError = true, true, true
	case "response.failed":
		r.providerError = true
	case "response.output_text.delta":
		if value.Delta != "" {
			if r.first == nil {
				first := at
				r.first = &first
			}
			last := at
			r.last = &last
			if r.textChunks == 0 {
				r.firstText = at
			}
			r.lastText = at
			r.textChunks++
			r.valid = true
		}
	case "response.output_item.added", "response.output_item.done", "response.function_call_arguments.delta":
		r.nonText = true
		r.valid = true
		if r.first == nil {
			first := at
			r.first = &first
		}
		last := at
		r.last = &last
	}
}

func (r *usageReceipt) speed() *storage.UsageSpeedSample {
	// A provider-supplied model decode sample must use the same output range as its measured tokens.
	if r.decodeTokens != nil && r.decodeMS != nil && r.tokens.Output != nil && *r.decodeTokens > 0 &&
		*r.decodeTokens == *r.tokens.Output && *r.decodeMS >= 1 && *r.decodeMS < float64(math.MaxInt64) {
		return &storage.UsageSpeedSample{OutputTokens: *r.decodeTokens, DurationMS: int64(math.Round(*r.decodeMS)), Source: "provider", Scope: "output"}
	}
	interval := r.lastText.Sub(r.firstText)
	if !r.stream || r.nonText || r.reasoningModel && r.tokens.Reasoning == nil || r.textChunks < 2 || interval < 100*time.Millisecond || r.tokens.Output == nil || *r.tokens.Output <= 0 ||
		(r.tokens.Reasoning != nil && *r.tokens.Reasoning > 0) {
		return nil
	}
	return &storage.UsageSpeedSample{OutputTokens: *r.tokens.Output, DurationMS: interval.Milliseconds(), Source: "stream", Scope: "text"}
}

func (r *usageReceipt) finish(state string, speed *storage.UsageSpeedSample) error {
	tokens := r.tokens
	// An inconsistent provider subset cannot be assigned to a billing category. Keep the verified
	// total and leave that individual field unknown instead of treating it as zero.
	if tokens.Input != nil {
		if tokens.CacheRead != nil && *tokens.CacheRead > *tokens.Input {
			tokens.CacheRead = nil
		}
		if tokens.CacheWrite != nil && *tokens.CacheWrite > *tokens.Input {
			tokens.CacheWrite = nil
		}
	}
	if tokens.Reasoning != nil && tokens.Output != nil && *tokens.Reasoning > *tokens.Output {
		tokens.Reasoning = nil
	}
	input := storage.FinishUsageAttemptInput{
		ID: r.id, State: state, FinishedAt: time.Now(), RespondedAt: r.respondedAt,
		FirstOutputAt: r.first, LastOutputAt: r.last, Tokens: tokens, Speed: speed,
	}
	ctx := r.config.FinishContext
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	row, err := r.config.Store.FinishAttempt(ctx, input)
	if err != nil {
		return r.config.persistenceFailure(err)
	}
	r.config.announce(row)
	return nil
}

type observedUsageBody struct {
	io.ReadCloser
	receipt             *usageReceipt
	ctx                 context.Context
	mu                  sync.Mutex
	pending             []byte
	dropping, finalized bool
	err                 error
}

func (b *observedUsageBody) Read(data []byte) (int, error) {
	n, err := b.ReadCloser.Read(data)
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.finalized {
		b.consume(data[:n], time.Now())
		if b.receipt.done || err != nil {
			b.finalize(errors.Is(err, io.EOF))
		}
	}
	if b.err != nil {
		return n, b.err
	}
	return n, err
}

func (b *observedUsageBody) Close() error {
	underlyingErr := b.ReadCloser.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.finalized {
		b.finalize(false)
	}
	return errors.Join(underlyingErr, b.err)
}

func (b *observedUsageBody) consume(data []byte, at time.Time) {
	if !b.receipt.stream || b.receipt.httpStatus >= 400 {
		b.appendBounded(data)
		return
	}
	for len(data) > 0 {
		line, rest, found := bytes.Cut(data, []byte("\n"))
		b.appendBounded(line)
		if !found {
			return
		}
		b.consumeLine(at)
		b.pending = b.pending[:0]
		b.dropping = false
		data = rest
	}
}

func (b *observedUsageBody) appendBounded(chunk []byte) {
	if b.dropping {
		return
	}
	if len(b.pending)+len(chunk) > maxMeteredJSON {
		b.pending = nil
		b.dropping = true
		return
	}
	b.pending = append(b.pending, chunk...)
}

func (b *observedUsageBody) consumeLine(at time.Time) {
	if b.dropping {
		return
	}
	value, ok := bytes.CutPrefix(bytes.TrimSpace(b.pending), []byte("data:"))
	if !ok {
		return
	}
	value = bytes.TrimSpace(value)
	if bytes.Equal(value, []byte("[DONE]")) {
		b.receipt.done = true
		return
	}
	b.receipt.observe(value, at)
}

func (b *observedUsageBody) finalize(eof bool) {
	b.finalized = true
	r := b.receipt
	if len(b.pending) > 0 && !b.dropping {
		if r.stream && r.httpStatus < 400 {
			b.consumeLine(time.Now())
		} else {
			r.observe(b.pending, time.Now())
		}
	}
	b.pending = nil
	state := storage.UsageAttemptUnknown
	var speed *storage.UsageSpeedSample
	switch {
	case r.httpStatus >= 300 || r.providerError:
		state = storage.UsageAttemptFailed
	case (r.done || eof && r.ended || !r.stream && r.valid) && r.valid:
		state, speed = storage.UsageAttemptCompleted, r.speed()
	case b.ctx.Err() != nil:
		state = storage.UsageAttemptCancelled
	}
	b.err = r.finish(state, speed)
}
