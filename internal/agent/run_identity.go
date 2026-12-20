package agent

import (
	"context"
	"sync"

	"github.com/cloudwego/eino/schema"
	"github.com/google/uuid"
)

// runIdentityRegistry 为同一 Run 内的模型输出、工具批次和工具调用分配稳定内部身份。
// 供应商 ID 只用于当前批次配对，不能跨批次或跨段充当业务身份。
type runIdentityRegistry struct {
	mu      sync.Mutex
	outputs map[string]*runOutputIdentity
}

type runOutputIdentity struct {
	ID         string
	BatchID    string
	Calls      map[string]*runCallIdentity
	Ordered    []*runCallIdentity
	Registered bool
}

type runCallIdentity struct {
	ID         string
	UpstreamID string
	Valid      bool
}

type runSegmentContextKey struct{}

func withRunSegment(ctx context.Context, segmentID string) context.Context {
	return context.WithValue(ctx, runSegmentContextKey{}, segmentID)
}

func runSegmentFromContext(ctx context.Context) string {
	segmentID, _ := ctx.Value(runSegmentContextKey{}).(string)
	return segmentID
}

func newRunIdentityRegistry() *runIdentityRegistry {
	return &runIdentityRegistry{outputs: make(map[string]*runOutputIdentity)}
}

func runIdentityKey(segmentID, upstreamID string) string {
	return segmentID + "\x00" + upstreamID
}

func (r *runIdentityRegistry) outputID(segmentID, upstreamID string) string {
	if r == nil {
		return uuid.NewString()
	}
	if upstreamID == "" {
		upstreamID = "output"
	}
	key := runIdentityKey(segmentID, upstreamID)
	r.mu.Lock()
	defer r.mu.Unlock()
	output := r.outputs[key]
	if output == nil {
		output = &runOutputIdentity{ID: uuid.NewString(), Calls: make(map[string]*runCallIdentity)}
		r.outputs[key] = output
	}
	return output.ID
}

// registerCalls 幂等地为一个完整模型输出分配批次和调用身份。缺失或重复的供应商 ID
// 只影响对应调用的合法性，不妨碍其他调用取得独立身份。
func (r *runIdentityRegistry) registerCalls(segmentID, upstreamOutputID string, calls []schema.ToolCall) *runOutputIdentity {
	if r == nil {
		return nil
	}
	if upstreamOutputID == "" {
		upstreamOutputID = "output"
	}
	key := runIdentityKey(segmentID, upstreamOutputID)
	r.mu.Lock()
	defer r.mu.Unlock()
	output := r.outputs[key]
	if output == nil {
		output = &runOutputIdentity{ID: uuid.NewString(), Calls: make(map[string]*runCallIdentity)}
		r.outputs[key] = output
	}
	if output.Registered {
		return output
	}
	output.BatchID = uuid.NewString()
	counts := make(map[string]int, len(calls))
	for _, call := range calls {
		counts[call.ID]++
	}
	for _, call := range calls {
		identity := &runCallIdentity{ID: uuid.NewString(), UpstreamID: call.ID, Valid: call.ID != "" && counts[call.ID] == 1}
		output.Calls[call.ID] = identity
		output.Ordered = append(output.Ordered, identity)
	}
	output.Registered = true
	return output
}

func (r *runIdentityRegistry) call(segmentID, upstreamOutputID, upstreamCallID string) *runCallIdentity {
	if r == nil {
		return nil
	}
	if upstreamOutputID == "" {
		upstreamOutputID = "output"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	output := r.outputs[runIdentityKey(segmentID, upstreamOutputID)]
	if output == nil {
		return nil
	}
	return output.Calls[upstreamCallID]
}
