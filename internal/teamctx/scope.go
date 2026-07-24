// Package teamctx carries trusted AgentTeam execution scope through an agent turn.
// Values are installed only by authenticated server handlers; model tool arguments
// cannot create or widen this scope.
package teamctx

import (
	"context"
	"sync"
)

// Scope describes one Manager-led Team Room turn.
type Scope struct {
	UserID         string
	TeamID         string
	RoomID         string
	ManagerAgentID string
	WorkerAgentIDs map[string]struct{}
	MaxDelegations int

	mu          sync.Mutex
	delegations int
}

// AllowDelegation atomically consumes one delegation slot.
func (s *Scope) AllowDelegation(target string) bool {
	if s == nil || target == "" {
		return false
	}
	if _, ok := s.WorkerAgentIDs[target]; !ok {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	limit := s.MaxDelegations
	if limit <= 0 {
		limit = 8
	}
	if s.delegations >= limit {
		return false
	}
	s.delegations++
	return true
}

type key struct{}

// WithScope attaches a trusted Team scope to ctx.
func WithScope(ctx context.Context, scope *Scope) context.Context {
	return context.WithValue(ctx, key{}, scope)
}

// FromContext returns the trusted Team scope, if this turn is a Team Room turn.
func FromContext(ctx context.Context) (*Scope, bool) {
	s, ok := ctx.Value(key{}).(*Scope)
	return s, ok && s != nil
}
