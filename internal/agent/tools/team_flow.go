package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// TeamFlowExecutor is implemented by the gateway, where authenticated Team
// scope, role membership, and persistence are available.
type TeamFlowExecutor interface {
	ExecuteProjectFlow(ctx context.Context, callerAgentID string, req ProjectFlowRequest) (string, error)
	ExecuteTaskFlow(ctx context.Context, callerAgentID string, req TaskFlowRequest) (string, error)
}

type ProjectFlowRequest struct {
	Action             string `json:"action"`
	ProjectID          string `json:"projectId,omitempty"`
	Mode               string `json:"mode,omitempty"`
	Goal               string `json:"goal,omitempty"`
	AcceptanceCriteria string `json:"acceptanceCriteria,omitempty"`
	IterationTemplate  string `json:"iterationTemplate,omitempty"`
	TargetStatus       string `json:"targetStatus,omitempty"`
	ExpectedVersion    int64  `json:"expectedVersion,omitempty"`
	Iteration          int    `json:"iteration,omitempty"`
	MaxIterations      int    `json:"maxIterations,omitempty"`
	IterationStatus    string `json:"iterationStatus,omitempty"`
	Decision           string `json:"decision,omitempty"`
	Summary            string `json:"summary,omitempty"`
}

type TaskFlowRequest struct {
	Action           string   `json:"action"`
	ProjectID        string   `json:"projectId"`
	TaskID           string   `json:"taskId,omitempty"`
	Specification    string   `json:"specification,omitempty"`
	DependencyIDs    []string `json:"dependencyIds,omitempty"`
	AssignedAgentID  string   `json:"assignedAgentId,omitempty"`
	TargetStatus     string   `json:"targetStatus,omitempty"`
	Result           string   `json:"result,omitempty"`
	BlockedReason    string   `json:"blockedReason,omitempty"`
	RevisionFeedback string   `json:"revisionFeedback,omitempty"`
	ExpectedVersion  int64    `json:"expectedVersion,omitempty"`
}

func RegisterTeamFlow(r *Registry, executor TeamFlowExecutor, callerAgentID string) {
	if r == nil || executor == nil || callerAgentID == "" {
		return
	}
	registerProjectFlow(r, executor, callerAgentID)
	registerTaskFlow(r, executor, callerAgentID)
}

func registerProjectFlow(r *Registry, executor TeamFlowExecutor, callerAgentID string) {
	r.Register("project_flow", "Create, inspect, or transition the durable project for the current authenticated AgentTeam room.", map[string]any{
		"type": "object", "additionalProperties": false,
		"properties": map[string]any{
			"action":             map[string]any{"type": "string", "enum": []string{"create", "get", "list", "transition", "list_loop", "record_loop"}},
			"projectId":          map[string]any{"type": "string", "description": "For create, provide a stable Team-local client key; use the canonical id returned by create for all later actions."},
			"mode":               map[string]any{"type": "string", "enum": []string{"DAG", "LOOP"}},
			"goal":               map[string]any{"type": "string"},
			"acceptanceCriteria": map[string]any{"type": "string"},
			"iterationTemplate":  map[string]any{"type": "string", "description": "Required for LOOP projects; fixed instructions for each complete iteration."},
			"targetStatus":       map[string]any{"type": "string", "enum": []string{"active", "paused", "blocked", "completed", "cancelled"}},
			"expectedVersion":    map[string]any{"type": "integer", "minimum": 1},
			"iteration":          map[string]any{"type": "integer", "minimum": 1},
			"maxIterations":      map[string]any{"type": "integer", "minimum": 1},
			"iterationStatus":    map[string]any{"type": "string", "enum": []string{"completed"}},
			"decision":           map[string]any{"type": "string", "enum": []string{"continue", "stop"}},
			"summary":            map[string]any{"type": "string"},
		},
		"required": []string{"action"},
	}, func(ctx context.Context, raw json.RawMessage) (string, error) {
		var req ProjectFlowRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return "", fmt.Errorf("parse project_flow args: %w", err)
		}
		req.Action = strings.TrimSpace(req.Action)
		if err := validateProjectFlowRequest(req); err != nil {
			return "", err
		}
		return executor.ExecuteProjectFlow(ctx, callerAgentID, req)
	})
}

func validateProjectFlowRequest(req ProjectFlowRequest) error {
	switch req.Action {
	case "create":
		if req.ProjectID == "" || req.Mode == "" || strings.TrimSpace(req.Goal) == "" {
			return fmt.Errorf("projectId, mode, and goal are required for create")
		}
		if req.Mode == "LOOP" && (strings.TrimSpace(req.AcceptanceCriteria) == "" || strings.TrimSpace(req.IterationTemplate) == "") {
			return fmt.Errorf("LOOP create requires acceptanceCriteria and iterationTemplate")
		}
	case "get", "list_loop":
		if req.ProjectID == "" {
			return fmt.Errorf("projectId is required for %s", req.Action)
		}
	case "list":
	case "transition":
		if req.ProjectID == "" || req.TargetStatus == "" || req.ExpectedVersion <= 0 {
			return fmt.Errorf("projectId, targetStatus, and expectedVersion are required for transition")
		}
	case "record_loop":
		if req.ProjectID == "" || req.Iteration <= 0 || req.MaxIterations <= 0 || req.IterationStatus != "completed" || (req.Decision != "continue" && req.Decision != "stop") {
			return fmt.Errorf("projectId, iteration, maxIterations, iterationStatus=completed, and decision=continue|stop are required for record_loop")
		}
	default:
		return fmt.Errorf("unsupported project_flow action %q", req.Action)
	}
	return nil
}

func registerTaskFlow(r *Registry, executor TeamFlowExecutor, callerAgentID string) {
	r.Register("task_flow", "Plan, inspect, delegate, execute, submit, and review durable tasks in the current authenticated AgentTeam project.", map[string]any{
		"type": "object", "additionalProperties": false,
		"properties": map[string]any{
			"action":           map[string]any{"type": "string", "enum": []string{"create", "get", "list", "set_dependencies", "transition", "promote_ready"}},
			"projectId":        map[string]any{"type": "string"},
			"taskId":           map[string]any{"type": "string", "description": "For create, provide a stable project-local client key; use the canonical id returned by create for all later actions."},
			"specification":    map[string]any{"type": "string"},
			"dependencyIds":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"assignedAgentId":  map[string]any{"type": "string"},
			"targetStatus":     map[string]any{"type": "string", "enum": []string{"ready", "delegated", "running", "submitted", "accepted", "revision", "blocked", "interrupted"}},
			"result":           map[string]any{"type": "string"},
			"blockedReason":    map[string]any{"type": "string"},
			"revisionFeedback": map[string]any{"type": "string", "description": "Required when a Leader requests revision; sent to the selected Worker."},
			"expectedVersion":  map[string]any{"type": "integer", "minimum": 1},
		},
		"required": []string{"action", "projectId"},
	}, func(ctx context.Context, raw json.RawMessage) (string, error) {
		var req TaskFlowRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return "", fmt.Errorf("parse task_flow args: %w", err)
		}
		req.Action = strings.TrimSpace(req.Action)
		if err := validateTaskFlowRequest(req); err != nil {
			return "", err
		}
		return executor.ExecuteTaskFlow(ctx, callerAgentID, req)
	})
}

func validateTaskFlowRequest(req TaskFlowRequest) error {
	if req.ProjectID == "" {
		return fmt.Errorf("projectId is required")
	}
	switch req.Action {
	case "create":
		if req.TaskID == "" || strings.TrimSpace(req.Specification) == "" {
			return fmt.Errorf("taskId and specification are required for create")
		}
	case "get":
		if req.TaskID == "" {
			return fmt.Errorf("taskId is required for get")
		}
	case "list", "promote_ready":
	case "set_dependencies":
		if req.TaskID == "" {
			return fmt.Errorf("taskId is required for set_dependencies")
		}
	case "transition":
		if req.TaskID == "" || req.TargetStatus == "" || req.ExpectedVersion <= 0 {
			return fmt.Errorf("taskId, targetStatus, and expectedVersion are required for transition")
		}
		if req.TargetStatus == "revision" && (strings.TrimSpace(req.RevisionFeedback) == "" || strings.TrimSpace(req.AssignedAgentID) == "") {
			return fmt.Errorf("revisionFeedback and assignedAgentId are required when requesting revision")
		}
	default:
		return fmt.Errorf("unsupported task_flow action %q", req.Action)
	}
	return nil
}
