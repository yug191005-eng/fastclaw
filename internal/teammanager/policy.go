// Package teammanager defines the trusted global coordination layer for a
// FastClaw AgentTeam. A Manager owns the user-facing outcome and delegates a
// team-level objective to exactly one Team Leader; it does not bypass that
// Leader to micromanage Workers.
package teammanager

import (
	"fmt"
	"strings"
)

const ProtocolVersion = 1

type Context struct {
	TeamID        string
	TeamName      string
	ManagerID     string
	ManagerName   string
	LeaderID      string
	LeaderName    string
	MaxDelegation int
}

func RuntimeParams(ctx Context) map[string]any {
	limit := ctx.MaxDelegation
	if limit <= 0 {
		limit = 8
	}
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
			"Frame one accountable team-level brief for the Team Leader; do not micromanage or directly delegate to Team Workers.",
			"Delegate the brief to the configured Team Leader with spawn_subagent.",
			"Review the Leader's consolidated result against the acceptance criteria and identify unresolved cross-team or user decisions.",
			"Return one executive answer to the user with outcome, evidence, risks, and next actions.",
		},
		"instructions": fmt.Sprintf(
			"You are the global Manager for %q. Delegate team-internal planning and Worker coordination only to Team Leader %q (%s). "+
				"Never bypass the Leader to assign a Team Worker directly. You remain accountable for the final user-facing result.",
			ctx.TeamName, defaultText(ctx.LeaderName, ctx.LeaderID), ctx.LeaderID,
		),
		"workerDelegationBudget": limit,
	}
}

func defaultText(value, fallback string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return fallback
}
