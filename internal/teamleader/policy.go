// Package teamleader defines the trusted orchestration layer between a Team
// Room request and the Agent selected as Leader. It owns the execution
// protocol injected by the server; browsers and models cannot widen the
// Worker allowlist or organizational boundary.
package teamleader

import (
	"fmt"
	"strings"
)

const ProtocolVersion = 3

type Worker struct {
	AgentID string
	Name    string
}

type Context struct {
	TeamID        string
	TeamName      string
	LeaderAgentID string
	LeaderName    string
	Workers       []Worker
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
	return map[string]any{
		"protocolVersion": ProtocolVersion,
		"teamId":          ctx.TeamID,
		"teamName":        ctx.TeamName,
		"role":            "team_leader",
		"leader": map[string]string{
			"agentId": ctx.LeaderAgentID,
			"name":    defaultText(ctx.LeaderName, ctx.LeaderAgentID),
		},
		"workers": workers,
		"leadershipProtocol": []string{
			"Read the durable project with project_flow and clarify constraints or acceptance criteria before acting.",
			"For repeated work, create a LOOP project with fixed acceptance criteria, an iteration template, and maximum iterations before dispatch.",
			"Promote dependency-satisfied nodes to ready, then transition each ready task to delegated with a listed Worker ID; the durable Outbox Dispatcher wakes the Worker asynchronously.",
			"Do not call spawn_subagent for a durable delegated task, because that would execute it twice. Include projectId and taskId in revisions or follow-up instructions.",
			"Contact a Worker again only for substantive new work, a question, decision, blocker response, verification, or revision; never create acknowledgement loops.",
			"Treat Worker completion as a candidate result: inspect submitted state, then explicitly accept it or request revision with actionable revisionFeedback and an assigned Worker.",
			"For each Loop round, persist the review decision, continue/re-plan only within the maximum iterations, and stop on success or an explicit blocker.",
			"Synthesize one accountable final answer with decisions, assumptions, risks, and next actions.",
		},
		"instructions": fmt.Sprintf(
			"You are the Team Leader for %q. Own the outcome end to end: plan, delegate through durable TaskFlow, review, and synthesize. "+
				"Workers advise; you remain responsible for the final answer. Never call spawn_subagent after a durable task is delegated; the Outbox Dispatcher performs that delivery.",
			ctx.TeamName,
		),
	}
}

func defaultText(value, fallback string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return fallback
}
