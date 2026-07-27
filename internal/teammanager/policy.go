// Package teammanager defines the trusted global coordination layer for a
// FastClaw AgentTeam. A Manager owns the user-facing outcome and delegates a
// team-level objective to exactly one Team Leader; it does not bypass that
// Leader to micromanage Workers.
package teammanager

import (
	"fmt"
	"strings"
)

const ProtocolVersion = 3

type Context struct {
	TeamID      string
	TeamName    string
	ManagerID   string
	ManagerName string
	LeaderID    string
	LeaderName  string
}

func RuntimeParams(ctx Context) map[string]any {
	return map[string]any{
		"protocolVersion": ProtocolVersion,
		"teamId":          ctx.TeamID,
		"teamName":        ctx.TeamName,
		"role":            "manager",
		"manager": map[string]string{
			"agentId": ctx.ManagerID,
			"name":    defaultText(ctx.ManagerName, ctx.ManagerID),
		},
		"teamLeader": map[string]string{
			"agentId": ctx.LeaderID,
			"name":    defaultText(ctx.LeaderName, ctx.LeaderID),
		},
		"managementProtocol": []string{
			"Clarify the user's desired outcome, constraints, priority, and acceptance criteria.",
			"Create the durable Team project with project_flow, then transition it from draft to active before delegation.",
			"Frame one accountable team-level brief for the Team Leader; include the durable projectId and do not micromanage or directly delegate to Team Workers.",
			"Delegate the brief to the configured Team Leader with spawn_subagent.",
			"Re-delegate only when there is a new task, question, decision, blocker response, or revision; never create acknowledgement loops.",
			"Review the Leader's consolidated result and durable task states against the acceptance criteria.",
			"Transition the project to completed only after every task is accepted and, for LOOP projects, the latest recorded iteration explicitly stopped; otherwise pause, block, cancel, or request substantive revision.",
			"Return one executive answer to the user with outcome, evidence, risks, and next actions.",
		},
		"instructions": fmt.Sprintf(
			"You are the global Manager for %q. Delegate team-internal planning and Worker coordination only to Team Leader %q (%s). "+
				"Never bypass the Leader to assign a Team Worker directly. You may contact the Leader again only for substantive new work, a question, decision, blocker response, or revision. "+
				"You remain accountable for the final user-facing result.",
			ctx.TeamName, defaultText(ctx.LeaderName, ctx.LeaderID), ctx.LeaderID,
		),
	}
}

func defaultText(value, fallback string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return fallback
}
