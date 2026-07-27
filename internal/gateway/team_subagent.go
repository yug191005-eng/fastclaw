package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/fastclaw-ai/fastclaw/internal/agent"
	"github.com/fastclaw-ai/fastclaw/internal/agent/tools"
	"github.com/fastclaw-ai/fastclaw/internal/bus"
	"github.com/fastclaw-ai/fastclaw/internal/config"
	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/teamctx"
	"github.com/fastclaw-ai/fastclaw/internal/teamflow"
)

const teamWorkerTimeout = 5 * time.Minute

// teamSubAgentSpawner dispatches only the two allowed organizational edges:
// Manager→Team Leader and Team Leader→Worker. Authorization comes from a
// trusted teamctx.Scope installed by the Team Room handler, never model args.
type teamSubAgentSpawner struct {
	agents    *agent.Manager
	userID    string
	flowStore store.Store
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
		return "", fmt.Errorf("delegation %q → %q is outside this team's Manager→Leader→Worker topology", callerAgentID, agentID)
	}
	if err := s.rejectSynchronousDurableWorker(ctx, scope, callerAgentID, agentID); err != nil {
		return "", err
	}
	return s.runTeamAgent(ctx, scope, callerAgentID, agentID, targetRole, msg.Text, msg.ChatID)
}

func (s *teamSubAgentSpawner) rejectSynchronousDurableWorker(ctx context.Context, scope *teamctx.Scope, callerAgentID, targetAgentID string) error {
	if s.flowStore == nil || callerAgentID != scope.LeaderID() {
		return nil
	}
	if _, isWorker := scope.WorkerAgentIDs[targetAgentID]; !isWorker {
		return nil
	}
	projects, err := s.flowStore.ListTeamProjects(ctx, scope.UserID, scope.TeamID)
	if err != nil {
		return fmt.Errorf("cannot verify durable Team tasks before synchronous delegation: %w", err)
	}
	for _, project := range projects {
		if project.Status == teamflow.ProjectCompleted || project.Status == teamflow.ProjectCancelled {
			continue
		}
		tasks, err := s.flowStore.ListTeamTasks(ctx, scope.UserID, project.ID)
		if err != nil {
			return fmt.Errorf("cannot verify durable Team tasks before synchronous delegation: %w", err)
		}
		for _, task := range tasks {
			if task.AssignedAgentID == targetAgentID && task.Status != teamflow.TaskAccepted {
				return fmt.Errorf("Worker %q has unaccepted durable task %q in project %q; use task_flow and let the Outbox Dispatcher deliver it", targetAgentID, task.ID, project.ID)
			}
		}
	}
	return nil
}

func (s *teamSubAgentSpawner) runTeamAgent(ctx context.Context, scope *teamctx.Scope, callerAgentID, agentID, targetRole, task, dispatchID string) (string, error) {
	target := s.agents.AgentByID(agentID)
	if target == nil {
		return "", fmt.Errorf("team %s %q is not available", targetRole, agentID)
	}
	targetCtx, cancel := context.WithTimeout(ctx, teamWorkerTimeout)
	defer cancel()
	eventPrefix := "team_" + targetRole
	agent.EmitExternalEvent(ctx, agent.ChatEvent{Type: eventPrefix + "_started", Data: map[string]any{
		"teamId": scope.TeamID, "roomId": scope.RoomID, "agentId": agentID, "task": task,
	}})
	targetCtx = agent.ContextWithExternalEvents(targetCtx, ctx)
	targetCtx = agent.ContextWithStream(targetCtx, nil, nil, nil, "", "", "")
	targetCtx = agent.ContextWithChatEvents(targetCtx, nil)
	chatID := "team-" + scope.TeamID + "-room-" + scope.RoomID + "-" + targetRole + "-" + agentID
	if dispatchID != "" {
		sum := sha256.Sum256([]byte(scope.UserID + "\x00" + scope.TeamID + "\x00" + targetRole + "\x00" + agentID + "\x00" + dispatchID))
		chatID += "-workflow-" + hex.EncodeToString(sum[:12])
	}
	targetMsg := bus.InboundMessage{
		Channel: "web-team", AccountID: scope.TeamID, ChatID: chatID,
		UserID: scope.UserID, OwnerUserID: scope.UserID, AgentID: agentID,
		Text: task, PeerKind: "dm", SenderName: callerAgentID, Source: bus.SourceSubAgent,
	}
	targetCtx = agent.ContextWithRuntimeInstructions(targetCtx, scope.Instruction(agentID))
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
func wireTeamSubagents(cfg *config.Config, agents *agent.Manager, userID string, flowStores ...store.Store) {
	if cfg == nil || agents == nil || len(cfg.Teams) == 0 {
		return
	}
	spawner := NewLocalTransport(agents, userID)
	if len(flowStores) > 0 {
		spawner.spawner.flowStore = flowStores[0]
	}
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
