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

// teamSubAgentSpawner dispatches only the two allowed organizational edges:
// Manager→Team Leader and Team Leader→Worker. Authorization comes from a
// trusted teamctx.Scope installed by the Team Room handler, never model args.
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
	if scope.UserID != s.userID {
		return "", fmt.Errorf("AgentTeam user scope mismatch")
	}
	targetRole, allowed := scope.AllowDelegation(callerAgentID, agentID)
	if !allowed {
		return "", fmt.Errorf("delegation %q → %q is outside this team's Manager→Leader→Worker topology or budget", callerAgentID, agentID)
	}
	target := s.agents.AgentByID(agentID)
	if target == nil {
		return "", fmt.Errorf("team %s %q is not available", targetRole, agentID)
	}

	// The deadline starts before HandleMessage enters the Agent-wide gate,
	// so queueing behind another Web/IM/Team turn counts toward the same
	// five-minute budget and cancellation is honored while waiting.
	targetCtx, cancel := context.WithTimeout(ctx, teamWorkerTimeout)
	defer cancel()
	eventPrefix := "team_" + targetRole
	agent.EmitExternalEvent(ctx, agent.ChatEvent{Type: eventPrefix + "_started", Data: map[string]any{
		"teamId": scope.TeamID, "roomId": scope.RoomID, "agentId": agentID, "task": msg.Text,
	}})

	// Hide the parent's stream from the delegated Agent while preserving a
	// sealed route for explicit Leader/Worker lifecycle events. This lets a
	// delegated Leader report nested Worker progress without interleaving
	// either delegated Agent's raw token/tool stream with the Manager.
	targetCtx = agent.ContextWithExternalEvents(targetCtx, ctx)
	targetCtx = agent.ContextWithStream(targetCtx, nil, nil, nil, "", "", "")
	targetCtx = agent.ContextWithChatEvents(targetCtx, nil)
	targetMsg := bus.InboundMessage{
		Channel:     "web-team",
		AccountID:   scope.TeamID,
		ChatID:      "team-" + scope.TeamID + "-room-" + scope.RoomID + "-" + targetRole + "-" + agentID,
		UserID:      scope.UserID,
		OwnerUserID: scope.UserID,
		AgentID:     agentID,
		Text:        msg.Text,
		PeerKind:    "dm",
		SenderName:  callerAgentID,
		Source:      bus.SourceSubAgent,
	}
	if targetRole == "leader" && scope.LeaderInstructions != "" {
		targetCtx = agent.ContextWithRuntimeInstructions(targetCtx, scope.LeaderInstructions)
	} else {
		// A Worker inherits the Leader's cancellation and Team scope, but
		// never the Leader's management instructions.
		targetCtx = agent.ContextWithRuntimeInstructions(targetCtx, "")
	}
	result := target.HandleMessage(targetCtx, targetMsg)
	if err := targetCtx.Err(); err != nil {
		agent.EmitExternalEvent(ctx, agent.ChatEvent{Type: eventPrefix + "_failed", Data: map[string]any{
			"teamId": scope.TeamID, "roomId": scope.RoomID, "agentId": agentID, "message": err.Error(),
		}})
		return "", fmt.Errorf("team %s timed out or was cancelled: %w", targetRole, err)
	}
	agent.EmitExternalEvent(ctx, agent.ChatEvent{Type: eventPrefix + "_completed", Data: map[string]any{
		"teamId": scope.TeamID, "roomId": scope.RoomID, "agentId": agentID, "content": result,
	}})
	return result, nil
}

var _ tools.SubAgentSpawner = (*teamSubAgentSpawner)(nil)

// wireTeamSubagents exposes spawn_subagent to configured Managers and Team
// Leaders. Per-call teamctx checks enforce the exact edge and allowlist.
func wireTeamSubagents(cfg *config.Config, agents *agent.Manager, userID string) {
	if cfg == nil || agents == nil || len(cfg.Teams) == 0 {
		return
	}
	spawner := &teamSubAgentSpawner{agents: agents, userID: userID}
	wired := map[string]bool{}
	for _, team := range cfg.Teams {
		managerID := team.ManagerID()
		leaderID := team.LeaderID()
		if managerID == "" || leaderID == "" || len(team.WorkerIDs()) == 0 {
			continue
		}
		for _, coordinatorID := range []string{managerID, leaderID} {
			if wired[coordinatorID] {
				continue
			}
			if coordinator := agents.AgentByID(coordinatorID); coordinator != nil {
				coordinator.SetSubAgentSpawner(spawner)
				wired[coordinatorID] = true
			}
		}
	}
}
