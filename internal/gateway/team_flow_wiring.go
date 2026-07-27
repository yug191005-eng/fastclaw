package gateway

import (
	"github.com/fastclaw-ai/fastclaw/internal/agent"
	"github.com/fastclaw-ai/fastclaw/internal/config"
	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/teamflow"
)

// wireTeamFlowTools registers the tools on every configured Team member. The
// executor still resolves the role dynamically from the trusted per-turn scope,
// because the global Manager can participate in multiple Teams.
func wireTeamFlowTools(cfg *config.Config, agents *agent.Manager, st store.Store, userID string) {
	if cfg == nil || agents == nil || st == nil || userID == "" || len(cfg.Teams) == 0 {
		return
	}
	executor := &teamFlowToolExecutor{userID: userID, service: teamflow.New(st)}
	wired := map[string]bool{}
	for _, team := range cfg.Teams {
		for _, memberID := range team.MemberIDs() {
			if memberID == "" || wired[memberID] {
				continue
			}
			if member := agents.AgentByID(memberID); member != nil {
				member.SetTeamFlowExecutor(executor)
				wired[memberID] = true
			}
		}
	}
}
