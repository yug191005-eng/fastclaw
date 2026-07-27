// Package teamctx carries trusted AgentTeam execution scope through an agent turn.
// Values are installed only by authenticated server handlers; model tool arguments
// cannot create or widen this scope.
package teamctx

import (
	"context"
)

type Role string

const (
	RoleManager Role = "manager"
	RoleLeader  Role = "leader"
	RoleWorker  Role = "worker"
)

// Scope describes one trusted Manager→Team Leader→Workers Team Room turn.
type Scope struct {
	UserID         string
	TeamID         string
	RoomID         string
	ManagerAgentID string
	LeaderAgentID  string
	WorkerAgentIDs map[string]struct{}
	// ManagerInstructions and LeaderInstructions are server-generated system
	// context. They are selected by target identity, never by model input.
	ManagerInstructions string
	LeaderInstructions  string
}

// Instruction returns the server-generated runtime contract for agentID.
// Workers intentionally receive no coordinator contract.
func (s *Scope) Instruction(agentID string) string {
	if s == nil {
		return ""
	}
	if agentID == s.ManagerAgentID {
		return s.ManagerInstructions
	}
	if agentID == s.LeaderID() {
		return s.LeaderInstructions
	}
	return ""
}

func (s *Scope) LeaderInstruction(agentID string) string {
	if s == nil {
		return ""
	}
	if agentID == s.LeaderID() {
		return s.LeaderInstructions
	}
	return ""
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

// RoleOf resolves an Agent's role from this trusted turn scope. The Manager
// wins when a legacy two-level Team uses the same Agent as Manager and Leader;
// callers that need the legacy coordinator union can additionally compare
// against LeaderID.
func (s *Scope) RoleOf(agentID string) (Role, bool) {
	if s == nil || agentID == "" {
		return "", false
	}
	if agentID == s.ManagerAgentID {
		return RoleManager, true
	}
	if agentID == s.LeaderID() {
		return RoleLeader, true
	}
	if _, ok := s.WorkerAgentIDs[agentID]; ok {
		return RoleWorker, true
	}
	return "", false
}

func (s *Scope) ContainsAgent(agentID string) bool {
	_, ok := s.RoleOf(agentID)
	return ok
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

// AllowDelegation validates the caller-to-target organizational edge. Team
// coordination is state/event driven; invocation counts are not Team policy.
// The Agent runtime's tool-iteration and wall-time limits remain the safety cap.
func (s *Scope) AllowDelegation(caller, target string) (string, bool) {
	if s == nil || target == "" {
		return "", false
	}
	role, ok := s.DelegationRole(caller, target)
	if !ok {
		return "", false
	}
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
