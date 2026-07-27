// Package teamctx carries trusted AgentTeam execution scope through an agent turn.
// Values are installed only by authenticated server handlers; model tool arguments
// cannot create or widen this scope.
package teamctx

import (
	"context"
	"sync"
)

// Scope describes one trusted Manager→Team Leader→Workers Team Room turn.
type Scope struct {
	UserID         string
	TeamID         string
	RoomID         string
	ManagerAgentID string
	LeaderAgentID  string
	WorkerAgentIDs map[string]struct{}
	MaxDelegations int
	// LeaderInstructions is server-generated system context passed only
	// when the Manager delegates to the Team Leader.
	LeaderInstructions string

	mu          sync.Mutex
	delegations int
	leaderUsed  bool
}

// LeaderID falls back to ManagerAgentID only for legacy two-level Teams.
func (s *Scope) LeaderID() string {
	if s == nil {
		return ""
	}
	if s.LeaderAgentID != "" {
		return s.LeaderAgentID
	}
	return s.ManagerAgentID
}

// DelegationRole enforces the organizational boundary. In three-level Teams,
// Managers may delegate only to the Leader and the Leader only to Workers.
// Legacy two-level Teams keep Manager→Workers behavior.
func (s *Scope) DelegationRole(caller, target string) (string, bool) {
	if s == nil || caller == "" || target == "" {
		return "", false
	}
	leader := s.LeaderID()
	if s.LeaderAgentID != "" && s.LeaderAgentID != s.ManagerAgentID {
		if caller == s.ManagerAgentID && target == leader {
			return "leader", true
		}
		if caller != leader {
			return "", false
		}
	} else if caller != s.ManagerAgentID {
		return "", false
	}
	if _, ok := s.WorkerAgentIDs[target]; ok {
		return "worker", true
	}
	return "", false
}

// AllowDelegation atomically consumes one delegation slot after validating
// the caller-to-target organizational edge.
func (s *Scope) AllowDelegation(caller, target string) (string, bool) {
	if s == nil || target == "" {
		return "", false
	}
	role, ok := s.DelegationRole(caller, target)
	if !ok {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if role == "leader" {
		if s.leaderUsed {
			return "", false
		}
		s.leaderUsed = true
		return role, true
	}
	limit := s.MaxDelegations
	if limit <= 0 {
		limit = 8
	}
	if s.delegations >= limit {
		return "", false
	}
	s.delegations++
	return role, true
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
