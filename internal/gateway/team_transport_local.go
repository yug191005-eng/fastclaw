package gateway

import (
	"context"
	"fmt"

	"github.com/fastclaw-ai/fastclaw/internal/agent"
	"github.com/fastclaw-ai/fastclaw/internal/agent/tools"
	"github.com/fastclaw-ai/fastclaw/internal/bus"
	"github.com/fastclaw-ai/fastclaw/internal/teamctx"
	"github.com/fastclaw-ai/fastclaw/internal/teamflow"
)

// LocalTransport preserves the existing synchronous in-process delegation
// path while exposing the transport-neutral interface used by future outbox
// dispatchers. Matrix can be added without replacing this adapter.
type LocalTransport struct{ spawner *teamSubAgentSpawner }

func NewLocalTransport(agents *agent.Manager, userID string) *LocalTransport {
	return &LocalTransport{spawner: &teamSubAgentSpawner{agents: agents, userID: userID}}
}

func (t *LocalTransport) SpawnSubAgent(ctx context.Context, agentID string, msg bus.InboundMessage) (string, error) {
	return t.spawner.SpawnSubAgent(ctx, agentID, msg)
}

func (t *LocalTransport) Dispatch(ctx context.Context, assignment teamflow.Assignment) (string, error) {
	scope, ok := teamctx.FromContext(ctx)
	if !ok {
		return "", fmt.Errorf("local Team transport requires a trusted Team scope")
	}
	if assignment.UserID != "" && assignment.UserID != scope.UserID {
		return "", fmt.Errorf("local Team transport user scope mismatch")
	}
	if assignment.TeamID != "" && assignment.TeamID != scope.TeamID {
		return "", fmt.Errorf("local Team transport team scope mismatch")
	}
	callerRole, callerOK := scope.RoleOf(assignment.CallerAgentID)
	targetRole, targetOK := scope.RoleOf(assignment.TargetAgentID)
	if !callerOK || !targetOK {
		return "", fmt.Errorf("local Team transport route contains a non-member")
	}
	allowed := false
	switch assignment.EventType {
	case "task_ready":
		allowed = assignment.CallerAgentID == scope.ManagerAgentID && assignment.TargetAgentID == scope.LeaderID()
	case "task_delegated", "task_revision":
		_, targetIsWorker := scope.WorkerAgentIDs[assignment.TargetAgentID]
		allowed = assignment.CallerAgentID == scope.LeaderID() && targetIsWorker
	case "task_submitted", "task_blocked", "task_interrupted":
		_, callerIsWorker := scope.WorkerAgentIDs[assignment.CallerAgentID]
		allowed = callerIsWorker && assignment.TargetAgentID == scope.LeaderID()
	case "task_accepted":
		allowed = assignment.CallerAgentID == scope.LeaderID() && assignment.TargetAgentID == scope.ManagerAgentID
	}
	if !allowed {
		return "", fmt.Errorf("local Team transport route %s(%s) → %s(%s) is not allowed for %s", assignment.CallerAgentID, callerRole, assignment.TargetAgentID, targetRole, assignment.EventType)
	}
	return t.spawner.runTeamAgent(ctx, scope, assignment.CallerAgentID,
		assignment.TargetAgentID, string(targetRole), assignment.Prompt, assignment.SessionKey)
}

var _ tools.SubAgentSpawner = (*LocalTransport)(nil)
var _ teamflow.TeamTransport = (*LocalTransport)(nil)
