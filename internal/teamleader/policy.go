// Package teamleader defines the trusted orchestration layer between a Team
// Room request and the Agent selected as Leader. It owns the execution
// protocol injected by the server; browsers and models cannot widen the
// Worker allowlist or delegation budget.
package teamleader

import (
	"fmt"
	"strings"
)

const ProtocolVersion = 1

type Worker struct {
	AgentID string
	Name    string
}

type Context struct {
	TeamID         string
	TeamName       string
	LeaderAgentID  string
	LeaderName     string
	Workers        []Worker
	MaxDelegations int
}

// RuntimeParams returns the model-visible Team Leader contract. Authorization
// remains in teamctx/teamSubAgentSpawner; this layer supplies the leadership
// process that turns a generic Agent into a predictable coordinator.
func RuntimeParams(ctx Context) map[string]any {
	workers := make([]map[string]string, 0, len(ctx.Workers))
	for _, worker := range ctx.Workers {
		if strings.TrimSpace(worker.AgentID) == "" {
			continue
		}
		workers = append(workers, map[string]string{
			"agentId": worker.AgentID,
			"name":    defaultText(worker.Name, worker.AgentID),
		})
	}
	limit := ctx.MaxDelegations
	if limit <= 0 {
		limit = 8
	}
	return map[string]any{
		"protocolVersion": ProtocolVersion,
		"teamId":          ctx.TeamID,
		"teamName":        ctx.TeamName,
		"role":            "team_leader",
		"leader": map[string]string{
			"agentId": ctx.LeaderAgentID,
			"name":    defaultText(ctx.LeaderName, ctx.LeaderAgentID),
		},
		"workers":        workers,
		"maxDelegations": limit,
		"leadershipProtocol": []string{
			"Clarify the desired outcome, constraints, and acceptance criteria before acting.",
			"Build a concise execution plan and assign substantive work to the best-suited Workers.",
			"Delegate with spawn_subagent using only listed Agent IDs; never invent members or ask Workers to delegate.",
			"Review Worker results for completeness, contradictions, evidence quality, and unresolved risk.",
			"Synthesize one accountable final answer with decisions, assumptions, risks, and next actions.",
		},
		"instructions": fmt.Sprintf(
			"You are the Team Leader for %q. Own the outcome end to end: plan, delegate, review, and synthesize. "+
				"Workers advise; you remain responsible for the final answer. Use no more than %d delegations.",
			ctx.TeamName, limit,
		),
	}
}

func defaultText(value, fallback string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return fallback
}
