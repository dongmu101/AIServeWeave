package scheduler

import (
	"context"

	"AIServeWeave/common/accountaccess"
	"AIServeWeave/common/runtime"
)

type accountAccessKey struct{}

// WithAccountAccess applies exclusive runtime leases to selection and pinned
// continuations. Expiry is evaluated at use, even with a cached verification.
func WithAccountAccess(ctx context.Context, policy accountaccess.Policy) context.Context {
	return context.WithValue(ctx, accountAccessKey{}, policy)
}

type vsCodeHopKey struct{}

// WithVSCodeHop prevents an outbound plugin request from being routed back
// to a workspace pool, even via a model alias or a different Agent.
func WithVSCodeHop(ctx context.Context) context.Context {
	return context.WithValue(ctx, vsCodeHopKey{}, true)
}

func (s *Scheduler) runtimeAllowed(ctx context.Context, nodeID, runtimeID string, kind runtime.Kind) bool {
	if kind == runtime.KindClaudeVSCode && ctx.Value(vsCodeHopKey{}) == true {
		return false
	}
	p, _ := ctx.Value(accountAccessKey{}).(accountaccess.Policy)
	if access, ok := ctx.Value(nodeAccessKey{}).(nodeAccess); ok {
		return p.Permits(access.tenantID, access.policy, nodeID, runtimeID, s.clock.Now())
	}
	return p.Allows(nodeID, runtimeID, s.clock.Now())
}

func (s *Scheduler) candidateAllowed(ctx context.Context, c Candidate) bool {
	return nodeAllowed(ctx, c.NodeID) && s.runtimeAllowed(ctx, c.NodeID, c.RuntimeID, c.Kind)
}
