// Package teamflow implements the authoritative Team ProjectFlow and
// TaskFlow state machines. Transports consume outbox events; they never mutate
// workflow rows directly.
package teamflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/fastclaw-ai/fastclaw/internal/store"
)

const (
	ModeDAG  = "DAG"
	ModeLoop = "LOOP"

	ProjectDraft     = "draft"
	ProjectActive    = "active"
	ProjectPaused    = "paused"
	ProjectBlocked   = "blocked"
	ProjectCompleted = "completed"
	ProjectCancelled = "cancelled"

	TaskPending     = "pending"
	TaskReady       = "ready"
	TaskDelegated   = "delegated"
	TaskRunning     = "running"
	TaskSubmitted   = "submitted"
	TaskAccepted    = "accepted"
	TaskRevision    = "revision"
	TaskBlocked     = "blocked"
	TaskInterrupted = "interrupted"

	LoopIterationCompleted = "completed"
	LoopDecisionContinue   = "continue"
	LoopDecisionStop       = "stop"
)

// Store is the narrow persistence contract needed by the state machines.
type Store interface {
	CreateTeamProject(context.Context, *store.TeamProjectRecord, store.TeamTransitionEvent) error
	GetTeamProject(context.Context, string, string) (*store.TeamProjectRecord, error)
	ListTeamProjects(context.Context, string, string) ([]store.TeamProjectRecord, error)
	TransitionTeamProject(context.Context, store.TeamProjectTransition) (*store.TeamProjectRecord, error)
	CreateTeamTask(context.Context, *store.TeamTaskRecord, store.TeamTransitionEvent) error
	GetTeamTask(context.Context, string, string, string) (*store.TeamTaskRecord, error)
	ListTeamTasks(context.Context, string, string) ([]store.TeamTaskRecord, error)
	ReplaceTeamTaskDependencies(context.Context, string, string, string, []string, store.TeamTransitionEvent) error
	ListTeamTaskDependencies(context.Context, string, string) ([]store.TeamTaskDependencyRecord, error)
	TransitionTeamTask(context.Context, store.TeamTaskTransition) (*store.TeamTaskRecord, error)
	SaveTeamLoopIteration(context.Context, *store.TeamLoopIterationRecord, store.TeamTransitionEvent) error
	ListTeamLoopIterations(context.Context, string, string) ([]store.TeamLoopIterationRecord, error)
}

// Service validates legal transitions before invoking the atomic Store CAS.
type Service struct{ store Store }

func New(st Store) *Service { return &Service{store: st} }

func (s *Service) GetProject(ctx context.Context, userID, projectID string) (*store.TeamProjectRecord, error) {
	return s.store.GetTeamProject(ctx, userID, projectID)
}

func (s *Service) ListProjects(ctx context.Context, userID, teamID string) ([]store.TeamProjectRecord, error) {
	return s.store.ListTeamProjects(ctx, userID, teamID)
}

func (s *Service) GetTask(ctx context.Context, userID, projectID, taskID string) (*store.TeamTaskRecord, error) {
	return s.store.GetTeamTask(ctx, userID, projectID, taskID)
}

func (s *Service) ListTasks(ctx context.Context, userID, projectID string) ([]store.TeamTaskRecord, error) {
	return s.store.ListTeamTasks(ctx, userID, projectID)
}

func (s *Service) ListLoopIterations(ctx context.Context, userID, projectID string) ([]store.TeamLoopIterationRecord, error) {
	return s.store.ListTeamLoopIterations(ctx, userID, projectID)
}

func (s *Service) activeProject(ctx context.Context, userID, projectID string) (*store.TeamProjectRecord, error) {
	project, err := s.store.GetTeamProject(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	if project.Status != ProjectActive {
		return nil, fmt.Errorf("teamflow: project %q must be active, currently %s", projectID, project.Status)
	}
	return project, nil
}

type Event struct {
	ActorAgentID   string
	EventType      string
	Payload        any
	Destination    string
	IdempotencyKey string
}

func (e Event) record() (store.TeamTransitionEvent, error) {
	if strings.TrimSpace(e.EventType) == "" || strings.TrimSpace(e.IdempotencyKey) == "" {
		return store.TeamTransitionEvent{}, errors.New("teamflow: event type and idempotency key are required")
	}
	payload := []byte("{}")
	if e.Payload != nil {
		var err error
		payload, err = json.Marshal(e.Payload)
		if err != nil {
			return store.TeamTransitionEvent{}, fmt.Errorf("teamflow: encode event payload: %w", err)
		}
	}
	return store.TeamTransitionEvent{
		ActorAgentID: e.ActorAgentID, EventType: e.EventType, Payload: payload,
		Destination: e.Destination, IdempotencyKey: e.IdempotencyKey,
	}, nil
}

func (s *Service) CreateProject(ctx context.Context, p *store.TeamProjectRecord, event Event) error {
	if s == nil || s.store == nil {
		return errors.New("teamflow: store is required")
	}
	if p == nil || strings.TrimSpace(p.ID) == "" || strings.TrimSpace(p.UserID) == "" || strings.TrimSpace(p.TeamID) == "" {
		return errors.New("teamflow: project id, user id, and team id are required")
	}
	if p.Mode != ModeDAG && p.Mode != ModeLoop {
		return fmt.Errorf("teamflow: unsupported project mode %q", p.Mode)
	}
	if p.Mode == ModeLoop && strings.TrimSpace(p.AcceptanceCriteria) == "" {
		return errors.New("teamflow: LOOP projects require a fixed acceptance criterion as their stop condition")
	}
	if p.Mode == ModeLoop && strings.TrimSpace(p.IterationTemplate) == "" {
		return errors.New("teamflow: LOOP projects require a fixed iteration template")
	}
	if p.Status == "" {
		p.Status = ProjectDraft
	}
	if p.Status != ProjectDraft {
		return errors.New("teamflow: new projects must start in draft")
	}
	ev, err := event.record()
	if err != nil {
		return err
	}
	return s.store.CreateTeamProject(ctx, p, ev)
}

func (s *Service) TransitionProject(ctx context.Context, userID, projectID, to string, expectedVersion int64, event Event) (*store.TeamProjectRecord, error) {
	project, err := s.store.GetTeamProject(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	if project.Version != expectedVersion {
		return nil, store.ErrTeamFlowConflict
	}
	if !validProjectTransition(project.Status, to) {
		return nil, fmt.Errorf("teamflow: invalid project transition %s -> %s", project.Status, to)
	}
	if to == ProjectCompleted {
		tasks, err := s.store.ListTeamTasks(ctx, userID, projectID)
		if err != nil {
			return nil, err
		}
		if len(tasks) == 0 {
			return nil, errors.New("teamflow: cannot complete a project without tasks")
		}
		for _, task := range tasks {
			if task.Status != TaskAccepted {
				return nil, fmt.Errorf("teamflow: cannot complete project while task %q is %s", task.ID, task.Status)
			}
		}
		if project.Mode == ModeLoop {
			iterations, err := s.store.ListTeamLoopIterations(ctx, userID, projectID)
			if err != nil {
				return nil, err
			}
			if len(iterations) == 0 || iterations[len(iterations)-1].Decision != LoopDecisionStop {
				return nil, errors.New("teamflow: LOOP projects require a final stop decision before completion")
			}
		}
	}
	ev, err := event.record()
	if err != nil {
		return nil, err
	}
	return s.store.TransitionTeamProject(ctx, store.TeamProjectTransition{
		UserID: userID, ProjectID: projectID, ExpectedStatus: project.Status,
		ExpectedVersion: expectedVersion, NewStatus: to, Event: ev,
	})
}

func validProjectTransition(from, to string) bool {
	switch from {
	case ProjectDraft:
		return to == ProjectActive || to == ProjectCancelled
	case ProjectActive:
		return to == ProjectPaused || to == ProjectBlocked || to == ProjectCompleted || to == ProjectCancelled
	case ProjectPaused, ProjectBlocked:
		return to == ProjectActive || to == ProjectCancelled
	default:
		return false
	}
}

func (s *Service) CreateTask(ctx context.Context, task *store.TeamTaskRecord, event Event) error {
	if s == nil || s.store == nil {
		return errors.New("teamflow: store is required")
	}
	if task == nil || task.ID == "" || task.UserID == "" || task.ProjectID == "" || strings.TrimSpace(task.Specification) == "" {
		return errors.New("teamflow: task id, user id, project id, and specification are required")
	}
	if task.Status == "" {
		task.Status = TaskPending
	}
	if task.Status != TaskPending {
		return errors.New("teamflow: new tasks must start pending")
	}
	if _, err := s.activeProject(ctx, task.UserID, task.ProjectID); err != nil {
		return err
	}
	ev, err := event.record()
	if err != nil {
		return err
	}
	return s.store.CreateTeamTask(ctx, task, ev)
}

func (s *Service) SetDependencies(ctx context.Context, userID, projectID, taskID string, dependencyIDs []string, event Event) error {
	if _, err := s.activeProject(ctx, userID, projectID); err != nil {
		return err
	}
	task, err := s.store.GetTeamTask(ctx, userID, projectID, taskID)
	if err != nil {
		return err
	}
	if task.Status != TaskPending {
		return errors.New("teamflow: dependencies can only be changed while a task is pending")
	}
	for _, dependencyID := range dependencyIDs {
		if dependencyID == taskID {
			return errors.New("teamflow: task cannot depend on itself")
		}
	}
	ev, err := event.record()
	if err != nil {
		return err
	}
	return s.store.ReplaceTeamTaskDependencies(ctx, userID, projectID, taskID, dependencyIDs, ev)
}

// RecordLoopIteration appends one complete loop review decision. Decisions are
// immutable, consecutive, bounded, and tied to the project's fixed acceptance
// criteria; the Store repeats these checks while holding the project lock.
func (s *Service) RecordLoopIteration(ctx context.Context, iteration *store.TeamLoopIterationRecord, event Event) error {
	if iteration == nil || iteration.UserID == "" || iteration.ProjectID == "" || iteration.Iteration <= 0 || iteration.MaxIterations <= 0 {
		return errors.New("teamflow: invalid loop iteration")
	}
	project, err := s.activeProject(ctx, iteration.UserID, iteration.ProjectID)
	if err != nil {
		return err
	}
	if project.Mode != ModeLoop {
		return fmt.Errorf("teamflow: project %q is not a LOOP project", iteration.ProjectID)
	}
	if iteration.Status != LoopIterationCompleted {
		return fmt.Errorf("teamflow: loop iteration status must be %q", LoopIterationCompleted)
	}
	if iteration.Decision != LoopDecisionContinue && iteration.Decision != LoopDecisionStop {
		return errors.New("teamflow: loop decision must be continue or stop")
	}
	if iteration.Iteration > iteration.MaxIterations {
		return errors.New("teamflow: loop iteration exceeds max iterations")
	}
	if iteration.Decision == LoopDecisionContinue && iteration.Iteration >= iteration.MaxIterations {
		return errors.New("teamflow: the final loop iteration must stop")
	}
	tasks, err := s.store.ListTeamTasks(ctx, iteration.UserID, iteration.ProjectID)
	if err != nil {
		return err
	}
	if len(tasks) == 0 {
		return errors.New("teamflow: loop decisions require at least one task")
	}
	for _, task := range tasks {
		if task.Status != TaskAccepted {
			return fmt.Errorf("teamflow: loop decision requires task %q to be accepted, currently %s", task.ID, task.Status)
		}
	}
	ev, err := event.record()
	if err != nil {
		return err
	}
	return s.store.SaveTeamLoopIteration(ctx, iteration, ev)
}

type TaskUpdate struct {
	AssignedAgentID  *string
	Result           *string
	BlockedReason    *string
	RevisionFeedback *string
	IncrementAttempt bool
}

func (s *Service) TransitionTask(ctx context.Context, userID, projectID, taskID, to string, expectedVersion int64, update TaskUpdate, event Event) (*store.TeamTaskRecord, error) {
	if _, err := s.activeProject(ctx, userID, projectID); err != nil {
		return nil, err
	}
	task, err := s.store.GetTeamTask(ctx, userID, projectID, taskID)
	if err != nil {
		return nil, err
	}
	if task.Version != expectedVersion {
		return nil, store.ErrTeamFlowConflict
	}
	if !validTaskTransition(task.Status, to) {
		return nil, fmt.Errorf("teamflow: invalid task transition %s -> %s", task.Status, to)
	}
	if to == TaskReady {
		if err := s.requireDependenciesAccepted(ctx, userID, projectID, taskID); err != nil {
			return nil, err
		}
	}
	if to == TaskAccepted && strings.TrimSpace(task.Result) == "" && (update.Result == nil || strings.TrimSpace(*update.Result) == "") {
		return nil, errors.New("teamflow: accepted tasks require a submitted result")
	}
	if to == TaskRevision {
		if update.AssignedAgentID == nil || strings.TrimSpace(*update.AssignedAgentID) == "" || update.RevisionFeedback == nil || strings.TrimSpace(*update.RevisionFeedback) == "" || !update.IncrementAttempt {
			return nil, errors.New("teamflow: revision requires feedback, an assignee, and a new attempt")
		}
	}
	ev, err := event.record()
	if err != nil {
		return nil, err
	}
	return s.store.TransitionTeamTask(ctx, store.TeamTaskTransition{
		UserID: userID, ProjectID: projectID, TaskID: taskID,
		ExpectedStatus: task.Status, ExpectedVersion: expectedVersion, NewStatus: to,
		AssignedAgentID: update.AssignedAgentID, Result: update.Result,
		BlockedReason: update.BlockedReason, RevisionFeedback: update.RevisionFeedback,
		IncrementAttempt: update.IncrementAttempt, Event: ev,
	})
}

func validTaskTransition(from, to string) bool {
	switch from {
	case TaskPending:
		return to == TaskReady || to == TaskBlocked || to == TaskInterrupted
	case TaskReady:
		return to == TaskDelegated || to == TaskBlocked || to == TaskInterrupted
	case TaskDelegated:
		return to == TaskRunning || to == TaskReady || to == TaskBlocked || to == TaskInterrupted
	case TaskRunning:
		return to == TaskSubmitted || to == TaskBlocked || to == TaskInterrupted
	case TaskSubmitted:
		return to == TaskAccepted || to == TaskRevision || to == TaskBlocked
	case TaskRevision:
		return to == TaskRunning || to == TaskBlocked || to == TaskInterrupted
	case TaskBlocked, TaskInterrupted:
		return to == TaskReady
	default:
		return false
	}
}

func (s *Service) requireDependenciesAccepted(ctx context.Context, userID, projectID, taskID string) error {
	tasks, err := s.store.ListTeamTasks(ctx, userID, projectID)
	if err != nil {
		return err
	}
	status := make(map[string]string, len(tasks))
	for _, task := range tasks {
		status[task.ID] = task.Status
	}
	deps, err := s.store.ListTeamTaskDependencies(ctx, userID, projectID)
	if err != nil {
		return err
	}
	for _, dep := range deps {
		if dep.TaskID == taskID && status[dep.DependsOnTaskID] != TaskAccepted {
			return fmt.Errorf("teamflow: task %q is waiting for dependency %q to be accepted", taskID, dep.DependsOnTaskID)
		}
	}
	return nil
}

// PromoteReadyTasks moves pending nodes whose dependencies are all accepted to
// ready. CAS makes concurrent reconcilers harmless; conflicts are skipped and
// observed on the next pass.
func (s *Service) PromoteReadyTasks(ctx context.Context, userID, projectID, destination, keyPrefix string) ([]store.TeamTaskRecord, error) {
	if _, err := s.activeProject(ctx, userID, projectID); err != nil {
		return nil, err
	}
	tasks, err := s.store.ListTeamTasks(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	deps, err := s.store.ListTeamTaskDependencies(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	status := make(map[string]string, len(tasks))
	for _, task := range tasks {
		status[task.ID] = task.Status
	}
	blockedBy := make(map[string][]string)
	for _, dep := range deps {
		blockedBy[dep.TaskID] = append(blockedBy[dep.TaskID], dep.DependsOnTaskID)
	}
	var promoted []store.TeamTaskRecord
	for _, task := range tasks {
		if task.Status != TaskPending {
			continue
		}
		ready := true
		for _, upstream := range blockedBy[task.ID] {
			if status[upstream] != TaskAccepted {
				ready = false
				break
			}
		}
		if !ready {
			continue
		}
		ev := Event{EventType: "task_ready", Destination: destination, IdempotencyKey: keyPrefix + ":" + task.ID + ":ready:v" + fmt.Sprint(task.Version), Payload: map[string]any{"projectId": projectID, "taskId": task.ID}}
		updated, transitionErr := s.TransitionTask(ctx, userID, projectID, task.ID, TaskReady, task.Version, TaskUpdate{}, ev)
		if errors.Is(transitionErr, store.ErrTeamFlowConflict) {
			continue
		}
		if transitionErr != nil {
			return promoted, transitionErr
		}
		promoted = append(promoted, *updated)
	}
	return promoted, nil
}
