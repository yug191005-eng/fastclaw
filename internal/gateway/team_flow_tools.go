package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/fastclaw-ai/fastclaw/internal/agent/tools"
	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/teamctx"
	"github.com/fastclaw-ai/fastclaw/internal/teamflow"
)

type teamFlowToolExecutor struct {
	userID  string
	service *teamflow.Service
}

func (e *teamFlowToolExecutor) trustedScope(ctx context.Context, callerAgentID string) (*teamctx.Scope, teamctx.Role, bool, error) {
	scope, ok := teamctx.FromContext(ctx)
	if !ok || scope.UserID == "" || scope.TeamID == "" {
		return nil, "", false, fmt.Errorf("team flow tools are only available inside an authenticated AgentTeam room")
	}
	if e == nil || e.service == nil || scope.UserID != e.userID {
		return nil, "", false, fmt.Errorf("AgentTeam user scope mismatch")
	}
	role, ok := scope.RoleOf(callerAgentID)
	if !ok {
		return nil, "", false, fmt.Errorf("agent %q is not a member of this Team scope", callerAgentID)
	}
	return scope, role, callerAgentID == scope.LeaderID(), nil
}

func flowJSON(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode team flow result: %w", err)
	}
	return string(data), nil
}

func flowEvent(scope *teamctx.Scope, actor, eventType, key string, payload any) teamflow.Event {
	return teamflow.Event{ActorAgentID: actor, EventType: eventType, Payload: payload, Destination: "local", IdempotencyKey: scope.TeamID + ":" + key}
}

// canonicalFlowID namespaces model-friendly local keys into deterministic,
// globally unique database identifiers.
func canonicalFlowID(prefix string, parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte{0})
	}
	return prefix + "_" + hex.EncodeToString(h.Sum(nil)[:16])
}

func (e *teamFlowToolExecutor) projectInScope(ctx context.Context, scope *teamctx.Scope, projectID string) (*store.TeamProjectRecord, error) {
	project, err := e.service.GetProject(ctx, scope.UserID, projectID)
	if err != nil {
		return nil, err
	}
	if project.TeamID != scope.TeamID {
		return nil, fmt.Errorf("project %q is outside this Team scope", projectID)
	}
	return project, nil
}

func (e *teamFlowToolExecutor) ExecuteProjectFlow(ctx context.Context, caller string, req tools.ProjectFlowRequest) (string, error) {
	scope, role, isLeader, err := e.trustedScope(ctx, caller)
	if err != nil {
		return "", err
	}
	switch req.Action {
	case "create":
		if role != teamctx.RoleManager {
			return "", fmt.Errorf("only the Team Manager can create projects")
		}
		clientKey := req.ProjectID
		projectID := canonicalFlowID("project", scope.UserID, scope.TeamID, clientKey)
		project := &store.TeamProjectRecord{ID: projectID, UserID: scope.UserID, TeamID: scope.TeamID, RequesterID: caller, Mode: req.Mode, Goal: req.Goal, AcceptanceCriteria: req.AcceptanceCriteria, IterationTemplate: req.IterationTemplate}
		if existing, getErr := e.service.GetProject(ctx, scope.UserID, projectID); getErr == nil {
			if existing.TeamID != scope.TeamID || existing.Mode != project.Mode || existing.Goal != project.Goal || existing.AcceptanceCriteria != project.AcceptanceCriteria || existing.IterationTemplate != project.IterationTemplate {
				return "", fmt.Errorf("project create key %q already identifies a different project", clientKey)
			}
			return flowJSON(existing)
		} else if !errors.Is(getErr, store.ErrNotFound) {
			return "", getErr
		}
		err := e.service.CreateProject(ctx, project, flowEvent(scope, caller, "project_created", "project:"+projectID+":create", map[string]any{"projectId": projectID, "clientKey": clientKey, "mode": req.Mode}))
		if err != nil {
			if existing, getErr := e.service.GetProject(ctx, scope.UserID, projectID); getErr == nil && existing.TeamID == scope.TeamID && existing.Mode == project.Mode && existing.Goal == project.Goal && existing.AcceptanceCriteria == project.AcceptanceCriteria && existing.IterationTemplate == project.IterationTemplate {
				return flowJSON(existing)
			}
			return "", err
		}
		return flowJSON(project)
	case "get":
		project, err := e.projectInScope(ctx, scope, req.ProjectID)
		if err != nil {
			return "", err
		}
		return flowJSON(project)
	case "list":
		if role == teamctx.RoleWorker {
			return "", fmt.Errorf("Workers cannot list Team projects")
		}
		projects, err := e.service.ListProjects(ctx, scope.UserID, scope.TeamID)
		if err != nil {
			return "", err
		}
		return flowJSON(projects)
	case "list_loop":
		if role == teamctx.RoleWorker {
			return "", fmt.Errorf("Workers cannot list Team loop history")
		}
		if _, err := e.projectInScope(ctx, scope, req.ProjectID); err != nil {
			return "", err
		}
		iterations, err := e.service.ListLoopIterations(ctx, scope.UserID, req.ProjectID)
		if err != nil {
			return "", err
		}
		return flowJSON(iterations)
	case "record_loop":
		if !isLeader {
			return "", fmt.Errorf("only the Team Leader can record loop iterations")
		}
		project, err := e.projectInScope(ctx, scope, req.ProjectID)
		if err != nil {
			return "", err
		}
		if project.Mode != teamflow.ModeLoop {
			return "", fmt.Errorf("project %q is not a LOOP project", req.ProjectID)
		}
		iteration := &store.TeamLoopIterationRecord{UserID: scope.UserID, ProjectID: req.ProjectID, Iteration: req.Iteration, MaxIterations: req.MaxIterations, Status: req.IterationStatus, Decision: req.Decision, Summary: req.Summary}
		sum := sha256.Sum256([]byte(req.IterationStatus + "\x00" + req.Decision + "\x00" + req.Summary))
		err = e.service.RecordLoopIteration(ctx, iteration, flowEvent(scope, caller, "loop_iteration_recorded", fmt.Sprintf("project:%s:loop:%d:%s", req.ProjectID, req.Iteration, hex.EncodeToString(sum[:8])), map[string]any{"projectId": req.ProjectID, "iteration": req.Iteration, "status": req.IterationStatus, "decision": req.Decision}))
		if err != nil {
			return "", err
		}
		return flowJSON(iteration)
	case "transition":
		if role != teamctx.RoleManager {
			return "", fmt.Errorf("only the Team Manager can transition projects")
		}
		if _, err := e.projectInScope(ctx, scope, req.ProjectID); err != nil {
			return "", err
		}
		project, err := e.service.TransitionProject(ctx, scope.UserID, req.ProjectID, req.TargetStatus, req.ExpectedVersion, flowEvent(scope, caller, "project_"+req.TargetStatus, fmt.Sprintf("project:%s:%s:v%d", req.ProjectID, req.TargetStatus, req.ExpectedVersion), map[string]any{"projectId": req.ProjectID, "status": req.TargetStatus}))
		if err != nil {
			return "", err
		}
		return flowJSON(project)
	default:
		return "", fmt.Errorf("unsupported project_flow action %q", req.Action)
	}
}

func (e *teamFlowToolExecutor) ExecuteTaskFlow(ctx context.Context, caller string, req tools.TaskFlowRequest) (string, error) {
	scope, role, isLeader, err := e.trustedScope(ctx, caller)
	if err != nil {
		return "", err
	}
	if _, err := e.projectInScope(ctx, scope, req.ProjectID); err != nil {
		return "", err
	}
	switch req.Action {
	case "create":
		if !isLeader {
			return "", fmt.Errorf("only the Team Leader can create tasks")
		}
		if req.AssignedAgentID != "" {
			return "", fmt.Errorf("assign a task through ready -> delegated, not during creation")
		}
		clientKey := req.TaskID
		taskID := canonicalFlowID("task", req.ProjectID, clientKey)
		task := &store.TeamTaskRecord{ID: taskID, UserID: scope.UserID, ProjectID: req.ProjectID, Specification: req.Specification}
		if existing, getErr := e.service.GetTask(ctx, scope.UserID, req.ProjectID, taskID); getErr == nil {
			if existing.Specification != task.Specification {
				return "", fmt.Errorf("task create key %q already identifies a different task", clientKey)
			}
			return flowJSON(existing)
		} else if !errors.Is(getErr, store.ErrNotFound) {
			return "", getErr
		}
		err := e.service.CreateTask(ctx, task, flowEvent(scope, caller, "task_created", "project:"+req.ProjectID+":task:"+taskID+":create", map[string]any{"projectId": req.ProjectID, "taskId": taskID, "clientKey": clientKey}))
		if err != nil {
			if existing, getErr := e.service.GetTask(ctx, scope.UserID, req.ProjectID, taskID); getErr == nil && existing.Specification == task.Specification {
				return flowJSON(existing)
			}
			return "", err
		}
		return flowJSON(task)
	case "get":
		task, err := e.service.GetTask(ctx, scope.UserID, req.ProjectID, req.TaskID)
		if err != nil {
			return "", err
		}
		if role == teamctx.RoleWorker && task.AssignedAgentID != caller {
			return "", fmt.Errorf("Workers can only read tasks assigned to themselves")
		}
		return flowJSON(task)
	case "list":
		tasks, err := e.service.ListTasks(ctx, scope.UserID, req.ProjectID)
		if err != nil {
			return "", err
		}
		if role == teamctx.RoleWorker {
			filtered := tasks[:0]
			for _, task := range tasks {
				if task.AssignedAgentID == caller {
					filtered = append(filtered, task)
				}
			}
			tasks = filtered
		}
		return flowJSON(tasks)
	case "set_dependencies":
		if !isLeader {
			return "", fmt.Errorf("only the Team Leader can change task dependencies")
		}
		ids := append([]string(nil), req.DependencyIDs...)
		sort.Strings(ids)
		sum := sha256.Sum256([]byte(strings.Join(ids, "\x00")))
		err := e.service.SetDependencies(ctx, scope.UserID, req.ProjectID, req.TaskID, req.DependencyIDs, flowEvent(scope, caller, "task_dependencies_replaced", "project:"+req.ProjectID+":task:"+req.TaskID+":deps:"+hex.EncodeToString(sum[:8]), map[string]any{"projectId": req.ProjectID, "taskId": req.TaskID, "dependencyIds": req.DependencyIDs}))
		if err != nil {
			return "", err
		}
		task, err := e.service.GetTask(ctx, scope.UserID, req.ProjectID, req.TaskID)
		if err != nil {
			return "", err
		}
		return flowJSON(task)
	case "promote_ready":
		if !isLeader {
			return "", fmt.Errorf("only the Team Leader can promote ready tasks")
		}
		tasks, err := e.service.PromoteReadyTasks(ctx, scope.UserID, req.ProjectID, "local", scope.TeamID+":project:"+req.ProjectID+":promote")
		if err != nil {
			return "", err
		}
		return flowJSON(tasks)
	case "transition":
		return e.transitionTask(ctx, scope, role, isLeader, caller, req)
	default:
		return "", fmt.Errorf("unsupported task_flow action %q", req.Action)
	}
}

func (e *teamFlowToolExecutor) transitionTask(ctx context.Context, scope *teamctx.Scope, role teamctx.Role, isLeader bool, caller string, req tools.TaskFlowRequest) (string, error) {
	task, err := e.service.GetTask(ctx, scope.UserID, req.ProjectID, req.TaskID)
	if err != nil {
		return "", err
	}
	update := teamflow.TaskUpdate{}
	if role == teamctx.RoleWorker {
		if task.AssignedAgentID != caller {
			return "", fmt.Errorf("Workers can only transition tasks assigned to themselves")
		}
		switch {
		case task.Status == teamflow.TaskDelegated && req.TargetStatus == teamflow.TaskRunning:
		case task.Status == teamflow.TaskRevision && req.TargetStatus == teamflow.TaskRunning:
		case task.Status == teamflow.TaskRunning && req.TargetStatus == teamflow.TaskSubmitted:
			if strings.TrimSpace(req.Result) == "" {
				return "", fmt.Errorf("result is required when submitting a task")
			}
			update.Result = &req.Result
		case task.Status == teamflow.TaskRunning && (req.TargetStatus == teamflow.TaskBlocked || req.TargetStatus == teamflow.TaskInterrupted):
			if req.TargetStatus == teamflow.TaskBlocked && strings.TrimSpace(req.BlockedReason) == "" {
				return "", fmt.Errorf("blockedReason is required when blocking a task")
			}
			update.BlockedReason = &req.BlockedReason
		default:
			return "", fmt.Errorf("Worker transition %s -> %s is not allowed", task.Status, req.TargetStatus)
		}
	} else if isLeader {
		switch req.TargetStatus {
		case teamflow.TaskDelegated:
			if task.Status != teamflow.TaskReady {
				return "", fmt.Errorf("only ready tasks can be delegated")
			}
			if _, ok := scope.WorkerAgentIDs[req.AssignedAgentID]; !ok {
				return "", fmt.Errorf("assignedAgentId must be a Worker in this Team")
			}
			update.AssignedAgentID = &req.AssignedAgentID
			update.IncrementAttempt = true
		case teamflow.TaskAccepted:
			if task.Status != teamflow.TaskSubmitted {
				return "", fmt.Errorf("only submitted tasks can be reviewed")
			}
		case teamflow.TaskRevision:
			if task.Status != teamflow.TaskSubmitted {
				return "", fmt.Errorf("only submitted tasks can be reviewed")
			}
			if strings.TrimSpace(req.RevisionFeedback) == "" {
				return "", fmt.Errorf("revisionFeedback is required when requesting revision")
			}
			if _, ok := scope.WorkerAgentIDs[req.AssignedAgentID]; !ok {
				return "", fmt.Errorf("assignedAgentId must be a Worker in this Team")
			}
			update.AssignedAgentID = &req.AssignedAgentID
			update.RevisionFeedback = &req.RevisionFeedback
			update.IncrementAttempt = true
		case teamflow.TaskReady:
			if task.Status == teamflow.TaskDelegated {
				empty := ""
				update.AssignedAgentID = &empty
			}
		case teamflow.TaskBlocked, teamflow.TaskInterrupted:
			if task.Status == teamflow.TaskAccepted {
				return "", fmt.Errorf("accepted tasks are terminal")
			}
			if req.TargetStatus == teamflow.TaskBlocked && strings.TrimSpace(req.BlockedReason) == "" {
				return "", fmt.Errorf("blockedReason is required when blocking a task")
			}
			update.BlockedReason = &req.BlockedReason
		default:
			return "", fmt.Errorf("Leader cannot transition a task to %s", req.TargetStatus)
		}
	} else {
		return "", fmt.Errorf("the Team Manager has read-only TaskFlow access")
	}
	payload := map[string]any{"projectId": req.ProjectID, "taskId": req.TaskID, "status": req.TargetStatus, "assignedAgentId": req.AssignedAgentID, "revisionFeedback": req.RevisionFeedback}
	updated, err := e.service.TransitionTask(ctx, scope.UserID, req.ProjectID, req.TaskID, req.TargetStatus, req.ExpectedVersion, update, flowEvent(scope, caller, "task_"+req.TargetStatus, fmt.Sprintf("project:%s:task:%s:%s:v%d", req.ProjectID, req.TaskID, req.TargetStatus, req.ExpectedVersion), payload))
	if err != nil {
		return "", err
	}
	if req.TargetStatus != teamflow.TaskAccepted {
		return flowJSON(updated)
	}
	promoted, promoteErr := e.service.PromoteReadyTasks(ctx, scope.UserID, req.ProjectID, "local", scope.TeamID+":project:"+req.ProjectID+":accept:"+req.TaskID)
	response := map[string]any{"task": updated, "promoted": promoted, "reconciliationPending": promoteErr != nil}
	if promoteErr != nil {
		response["reconciliationWarning"] = promoteErr.Error()
	}
	return flowJSON(response)
}

var _ tools.TeamFlowExecutor = (*teamFlowToolExecutor)(nil)
