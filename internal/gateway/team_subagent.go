package gateway

import (
	"context"
	"fmt"
	"time"

	"github.com/fastclaw-ai/fastclaw/internal/agent"
	"github.com/fastclaw-ai/fastclaw/internal/agent/tools"
	"github.com/fastclaw-ai/fastclaw/internal/bus"
	"github.com/fastclaw-ai/fastclaw/internal/config"
	"github.com/fastclaw-ai/fastclaw/internal/teamctx"
)

const teamWorkerTimeout = 5 * time.Minute

// teamSubAgentSpawner dispatches a Manager's spawn_subagent call to another
// fully configured FastClaw Agent. Authorization comes from a trusted
// teamctx.Scope installed by the Team Room handler, never from model args.
type teamSubAgentSpawner struct {
	agents *agent.Manager
	userID string
}

func (s *teamSubAgentSpawner) SpawnSubAgent(ctx context.Context, agentID string, msg bus.InboundMessage) (string, error) {
	scope, ok := teamctx.FromContext(ctx)
	if !ok || scope.UserID == "" || scope.TeamID == "" {
		return "", fmt.Errorf("spawn_subagent is only available inside an authenticated AgentTeam room")
	}
	callerAgentID := msg.UserID
	if callerAgentID == "" || callerAgentID != scope.ManagerAgentID {
		return "", fmt.Errorf("only this team's Manager can delegate work")
	}
	if scope.UserID != s.userID {
		return "", fmt.Errorf("AgentTeam user scope mismatch")
	}
	if _, allowed := scope.WorkerAgentIDs[agentID]; !allowed {
		return "", fmt.Errorf("agent %q is not a Worker in this team", agentID)
	}
	if !scope.AllowDelegation(agentID) {
		return "", fmt.Errorf("team delegation limit reached")
	}
	worker := s.agents.AgentByID(agentID)
	if worker == nil {
		return "", fmt.Errorf("team Worker %q is not available", agentID)
	}

	// The deadline starts before HandleMessage enters the Agent-wide gate,
	// so queueing behind another Web/IM/Team turn counts toward the same
	// five-minute budget and cancellation is honored while waiting.
	workerCtx, cancel := context.WithTimeout(ctx, teamWorkerTimeout)
	defer cancel()
	agent.EmitExternalEvent(ctx, agent.ChatEvent{Type: "team_worker_started", Data: map[string]any{
		"teamId": scope.TeamID, "roomId": scope.RoomID, "agentId": agentID, "task": msg.Text,
	}})

	// Hide the parent's stream from the Worker. The Team Room receives only
	// explicit lifecycle/final events below, so Worker token deltas and tool
	// internals cannot interleave with the Manager's output.
	workerCtx = agent.ContextWithStream(workerCtx, nil, nil, nil, "", "", "")
	workerCtx = agent.ContextWithChatEvents(workerCtx, nil)
	workerMsg := bus.InboundMessage{
		Channel:     "web-team",
		AccountID:   scope.TeamID,
		ChatID:      "team-" + scope.TeamID + "-room-" + scope.RoomID + "-worker-" + agentID,
		UserID:      scope.UserID,
		OwnerUserID: scope.UserID,
		AgentID:     agentID,
		Text:        msg.Text,
		PeerKind:    "dm",
		SenderName:  scope.ManagerAgentID,
		Source:      bus.SourceSubAgent,
	}
	result := worker.HandleMessage(workerCtx, workerMsg)
	if err := workerCtx.Err(); err != nil {
		agent.EmitExternalEvent(ctx, agent.ChatEvent{Type: "team_worker_failed", Data: map[string]any{
			"teamId": scope.TeamID, "roomId": scope.RoomID, "agentId": agentID, "message": err.Error(),
		}})
		return "", fmt.Errorf("team Worker timed out or was cancelled: %w", err)
	}
	agent.EmitExternalEvent(ctx, agent.ChatEvent{Type: "team_worker_completed", Data: map[string]any{
		"teamId": scope.TeamID, "roomId": scope.RoomID, "agentId": agentID, "content": result,
	}})
	return result, nil
}

var _ tools.SubAgentSpawner = (*teamSubAgentSpawner)(nil)

// wireTeamSubagents exposes spawn_subagent only on Agents configured as a
// Team Manager. Per-call teamctx checks still enforce the exact Worker list.
func wireTeamSubagents(cfg *config.Config, agents *agent.Manager, userID string) {
	if cfg == nil || agents == nil || len(cfg.Teams) == 0 {
		return
	}
	spawner := &teamSubAgentSpawner{agents: agents, userID: userID}
	wired := map[string]bool{}
	for _, team := range cfg.Teams {
		managerID := team.ManagerID()
		if managerID == "" || len(team.WorkerIDs()) == 0 || wired[managerID] {
			continue
		}
		if manager := agents.AgentByID(managerID); manager != nil {
			manager.SetSubAgentSpawner(spawner)
			wired[managerID] = true
		}
	}
}
