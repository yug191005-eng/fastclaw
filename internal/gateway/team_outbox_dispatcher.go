package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/teamctx"
	"github.com/fastclaw-ai/fastclaw/internal/teamflow"
)

const (
	teamOutboxDestination  = "local"
	teamOutboxLease        = 30 * time.Second
	teamOutboxRenewTimeout = 5 * time.Second
	teamOutboxPoll         = 500 * time.Millisecond
	teamOutboxConcurrency  = 4
	teamOutboxMaxRetries   = 8
)

type permanentTeamDeliveryError struct{ error }

type incompleteTeamDeliveryError struct{ error }

// TeamOutboxDispatcher is the process-level durable local event consumer.
// DB leases provide cross-replica ownership; every claim uses a unique fencing
// token so a stale goroutine cannot ack a row reclaimed by a peer.
type TeamOutboxDispatcher struct {
	store      store.Store
	flow       *teamflow.Service
	gateway    *Gateway
	instanceID string
}

func NewTeamOutboxDispatcher(st store.Store, gateway *Gateway, instanceID string) *TeamOutboxDispatcher {
	return &TeamOutboxDispatcher{store: st, flow: teamflow.New(st), gateway: gateway, instanceID: instanceID}
}

func (d *TeamOutboxDispatcher) Start(ctx context.Context) {
	if d == nil || d.store == nil || d.gateway == nil || d.instanceID == "" {
		return
	}
	var wg sync.WaitGroup
	for worker := 0; worker < teamOutboxConcurrency; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.runWorker(ctx)
		}()
	}
	wg.Wait()
}

func (d *TeamOutboxDispatcher) runWorker(ctx context.Context) {
	timer := time.NewTimer(time.Duration(rand.Int64N(int64(teamOutboxPoll) + 1)))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			d.processNext(ctx)
			jitter := time.Duration(rand.Int64N(int64(teamOutboxPoll/2) + 1))
			timer.Reset(teamOutboxPoll + jitter)
		}
	}
}

func (d *TeamOutboxDispatcher) processNext(ctx context.Context) {
	token := d.instanceID + ":" + uuid.NewString()
	deliveries, err := d.store.ClaimTeamOutbox(ctx, teamOutboxDestination, token, time.Now(), teamOutboxLease, 1)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("claim Team outbox failed", "error", err)
		}
		return
	}
	if len(deliveries) == 0 {
		return
	}
	delivery := deliveries[0]
	err, leaseLost := d.deliverWithHeartbeat(ctx, delivery, token)
	if leaseLost || ctx.Err() != nil {
		return
	}
	if err == nil {
		acked, ackErr := d.store.AckTeamOutbox(ctx, delivery.EventID, delivery.Destination, token, time.Now())
		if ackErr != nil || !acked {
			slog.Warn("ack Team outbox failed", "event", delivery.EventID, "acked", acked, "error", ackErr)
		}
		return
	}
	var permanent permanentTeamDeliveryError
	terminal := errors.As(err, &permanent) || delivery.RetryCount+1 >= teamOutboxMaxRetries
	availableAt := time.Now().Add(teamOutboxBackoff(delivery.RetryCount + 1))
	released, retryErr := d.store.RetryTeamOutbox(ctx, delivery.EventID, delivery.Destination, token, availableAt, terminal, err.Error())
	if retryErr != nil || !released {
		slog.Warn("retry Team outbox failed", "event", delivery.EventID, "released", released, "error", retryErr)
		return
	}
	level := slog.LevelWarn
	if terminal {
		level = slog.LevelError
	}
	slog.Log(ctx, level, "Team outbox delivery failed", "event", delivery.EventID, "type", delivery.EventType, "retry", delivery.RetryCount+1, "terminal", terminal, "error", err)
}

func teamOutboxBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 9 {
		attempt = 9
	}
	max := time.Second * time.Duration(1<<uint(attempt-1))
	if max > 5*time.Minute {
		max = 5 * time.Minute
	}
	half := max / 2
	if half <= 0 {
		return max
	}
	return half + time.Duration(rand.Int64N(int64(max-half)+1))
}

func (d *TeamOutboxDispatcher) deliverWithHeartbeat(parent context.Context, delivery store.TeamOutboxDelivery, token string) (error, bool) {
	dispatchCtx, cancelDispatch := context.WithCancel(parent)
	defer cancelDispatch()
	heartbeatCtx, cancelHeartbeat := context.WithCancel(parent)
	defer cancelHeartbeat()

	done := make(chan struct{})
	heartbeatDone := make(chan struct{})
	lost := make(chan error, 1)
	go func() {
		defer close(heartbeatDone)
		ticker := time.NewTicker(teamOutboxLease / 3)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-heartbeatCtx.Done():
				return
			case <-ticker.C:
				renewCtx, cancelRenew := context.WithTimeout(heartbeatCtx, teamOutboxRenewTimeout)
				ok, err := d.store.RenewTeamOutbox(renewCtx, delivery.EventID, delivery.Destination, token, time.Now().Add(teamOutboxLease))
				cancelRenew()
				if err != nil {
					select {
					case <-done:
						return
					default:
					}
					if heartbeatCtx.Err() != nil {
						return
					}
					lost <- fmt.Errorf("renew lease: %w", err)
					cancelDispatch()
					return
				}
				if !ok {
					select {
					case <-done:
						return
					default:
					}
					lost <- errors.New("renew lease: fencing token no longer owns delivery")
					cancelDispatch()
					return
				}
			}
		}
	}()

	err := d.dispatch(dispatchCtx, delivery)
	close(done)
	cancelHeartbeat()
	select {
	case <-heartbeatDone:
	case <-time.After(teamOutboxRenewTimeout):
		slog.Warn("Team outbox heartbeat did not stop promptly", "event", delivery.EventID)
	}
	select {
	case leaseErr := <-lost:
		slog.Warn("Team outbox lease lost", "event", delivery.EventID, "error", leaseErr)
		return err, true
	default:
		return err, false
	}
}

func (d *TeamOutboxDispatcher) dispatch(ctx context.Context, delivery store.TeamOutboxDelivery) error {
	switch delivery.EventType {
	case "project_resumed", "task_ready", "task_delegated", "task_revision", "task_submitted", "task_blocked", "task_interrupted", "task_accepted":
	default:
		return nil // durable timeline is sufficient for non-wakeup events
	}

	// Acceptance and resume are durable recovery triggers for DAG promotion.
	// Reconcile before resolving runtime topology: this state-only repair must
	// remain available even when no Agent turn is needed (project_resumed).
	if delivery.EventType == "task_accepted" || delivery.EventType == "project_resumed" {
		project, err := d.store.GetTeamProject(ctx, delivery.UserID, delivery.ProjectID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("load project before reconciliation: %w", err)
		}
		if project.Status != teamflow.ProjectActive {
			return nil
		}
		flow := d.flow
		if flow == nil {
			flow = teamflow.New(d.store)
		}
		if _, err := flow.PromoteReadyTasks(ctx, delivery.UserID, delivery.ProjectID, teamOutboxDestination, "outbox:"+delivery.EventID+":reconcile"); err != nil {
			return fmt.Errorf("reconcile ready tasks: %w", err)
		}
		if delivery.EventType == "project_resumed" {
			return nil
		}
	}

	space, err := d.gateway.UserSpaceForCtx(ctx, delivery.UserID)
	if err != nil {
		return fmt.Errorf("load user space: %w", err)
	}
	if space.Config == nil {
		return fmt.Errorf("user space has no config")
	}
	entry, ok := space.Config.Teams[delivery.TeamID]
	if !ok {
		return permanentTeamDeliveryError{fmt.Errorf("Team %q no longer exists", delivery.TeamID)}
	}
	managerID, leaderID := entry.ManagerID(), entry.LeaderID()
	workerIDs := entry.WorkerIDs()
	if managerID == "" || leaderID == "" || len(workerIDs) == 0 {
		return permanentTeamDeliveryError{fmt.Errorf("Team %q has an invalid topology", delivery.TeamID)}
	}
	member := func(agentID string) teamctx.RuntimeMember {
		name := agentID
		if rec, getErr := d.store.GetAgent(ctx, agentID); getErr == nil && rec.UserID == delivery.UserID && rec.Name != "" {
			name = rec.Name
		}
		return teamctx.RuntimeMember{AgentID: agentID, Name: name}
	}
	runtimeWorkers := make([]teamctx.RuntimeMember, 0, len(workerIDs))
	for _, workerID := range workerIDs {
		if workerID != "" {
			runtimeWorkers = append(runtimeWorkers, member(workerID))
		}
	}
	teamName := entry.Name
	if teamName == "" {
		teamName = delivery.TeamID
	}
	scope, _ := teamctx.BuildRuntime(teamctx.RuntimeConfig{
		UserID: delivery.UserID, TeamID: delivery.TeamID, TeamName: teamName, RoomID: "main",
		Manager: member(managerID), Leader: member(leaderID), Workers: runtimeWorkers,
	})

	task, err := d.store.GetTeamTask(ctx, delivery.UserID, delivery.ProjectID, delivery.TaskID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load task: %w", err)
	}
	assignment, shouldDispatch, err := d.assignmentForEvent(ctx, delivery, scope, task)
	if err != nil {
		return err
	}
	if !shouldDispatch {
		return nil
	}
	transport := NewLocalTransport(space.Agents, delivery.UserID)
	if _, err = transport.Dispatch(teamctx.WithScope(ctx, scope), assignment); err != nil {
		return err
	}
	return d.requireDeliveryPostcondition(ctx, delivery)
}

func (d *TeamOutboxDispatcher) assignmentForEvent(ctx context.Context, delivery store.TeamOutboxDelivery, scope *teamctx.Scope, task *store.TeamTaskRecord) (teamflow.Assignment, bool, error) {
	assignment := teamflow.Assignment{EventID: delivery.EventID, EventType: delivery.EventType, UserID: delivery.UserID, TeamID: delivery.TeamID, RoomID: scope.RoomID, ProjectID: delivery.ProjectID, TaskID: delivery.TaskID, SessionKey: "project:" + delivery.ProjectID, CallerAgentID: delivery.ActorAgentID}
	switch delivery.EventType {
	case "task_ready":
		if task.Status != teamflow.TaskReady {
			return assignment, false, nil
		}
		assignment.CallerAgentID = scope.ManagerAgentID
		assignment.TargetAgentID = scope.LeaderID()
		assignment.Prompt = fmt.Sprintf("A dependency-satisfied durable Team task is ready. projectId=%s taskId=%s. Inspect it with task_flow and transition ready→delegated to a listed Worker using the current version, or explicitly block/interrupt it with a reason.", delivery.ProjectID, delivery.TaskID)
	case "task_delegated":
		if task.Status != teamflow.TaskDelegated && task.Status != teamflow.TaskRunning {
			return assignment, false, nil
		}
		if delivery.ActorAgentID != scope.LeaderID() {
			return assignment, false, permanentTeamDeliveryError{fmt.Errorf("task delegation actor is not the Team Leader")}
		}
		if _, ok := scope.WorkerAgentIDs[task.AssignedAgentID]; !ok {
			return assignment, false, permanentTeamDeliveryError{fmt.Errorf("task assignee is not a Team Worker")}
		}
		assignment.TargetAgentID = task.AssignedAgentID
		assignment.SessionKey = "project:" + delivery.ProjectID + ":task:" + delivery.TaskID + ":worker:" + task.AssignedAgentID
		if task.Status == teamflow.TaskRunning {
			assignment.Prompt = fmt.Sprintf("Resume durable Team task after an interrupted delivery. projectId=%s taskId=%s. Inspect current state with task_flow, continue the specification, and finish by transitioning running→submitted with the result, or to blocked/interrupted with a reason. Do not delegate this task. Specification: %s", delivery.ProjectID, delivery.TaskID, task.Specification)
		} else {
			assignment.Prompt = fmt.Sprintf("Durable Team task assigned. projectId=%s taskId=%s. First call task_flow get, then transition delegated→running using its current version before doing work. Specification: %s. Finish by transitioning running→submitted with the result, or to blocked/interrupted with a reason. Do not delegate this task.", delivery.ProjectID, delivery.TaskID, task.Specification)
		}
	case "task_revision":
		if task.Status != teamflow.TaskRevision && task.Status != teamflow.TaskRunning {
			return assignment, false, nil
		}
		if delivery.ActorAgentID != scope.LeaderID() {
			return assignment, false, permanentTeamDeliveryError{fmt.Errorf("task revision actor is not the Team Leader")}
		}
		if _, ok := scope.WorkerAgentIDs[task.AssignedAgentID]; !ok {
			return assignment, false, permanentTeamDeliveryError{fmt.Errorf("revised task assignee is not a Team Worker")}
		}
		assignment.TargetAgentID = task.AssignedAgentID
		assignment.SessionKey = "project:" + delivery.ProjectID + ":task:" + delivery.TaskID + ":worker:" + task.AssignedAgentID
		if task.Status == teamflow.TaskRunning {
			assignment.Prompt = fmt.Sprintf("Resume revised durable Team task after an interrupted delivery. projectId=%s taskId=%s. Continue using the revision feedback and finish by transitioning running→submitted, blocked, or interrupted. Specification: %s. Revision feedback: %s", delivery.ProjectID, delivery.TaskID, task.Specification, task.RevisionFeedback)
		} else {
			assignment.Prompt = fmt.Sprintf("Revision requested for durable Team task. projectId=%s taskId=%s. Inspect current state with task_flow, transition revision→running using its current version, address the feedback, then submit a new result or block/interrupt with a reason. Specification: %s. Revision feedback: %s", delivery.ProjectID, delivery.TaskID, task.Specification, task.RevisionFeedback)
		}
	case "task_submitted", "task_blocked", "task_interrupted":
		expected := map[string]string{"task_submitted": teamflow.TaskSubmitted, "task_blocked": teamflow.TaskBlocked, "task_interrupted": teamflow.TaskInterrupted}[delivery.EventType]
		if task.Status != expected {
			return assignment, false, nil
		}
		if delivery.ActorAgentID == scope.LeaderID() && delivery.EventType != "task_submitted" {
			return assignment, false, nil // the Leader already knows its own management action
		}
		if task.AssignedAgentID != delivery.ActorAgentID {
			return assignment, false, permanentTeamDeliveryError{fmt.Errorf("task event actor is not the assigned Worker")}
		}
		assignment.TargetAgentID = scope.LeaderID()
		assignment.Prompt = fmt.Sprintf("Worker update for durable Team task. projectId=%s taskId=%s status=%s. Inspect it with task_flow. For submitted work, review the result and transition to accepted or revision using the current version. For blocked/interrupted work, resolve, re-plan, or keep the project blocked.", delivery.ProjectID, delivery.TaskID, task.Status)
	case "task_accepted":
		if task.Status != teamflow.TaskAccepted {
			return assignment, false, nil
		}
		if delivery.ActorAgentID != scope.LeaderID() {
			return assignment, false, permanentTeamDeliveryError{fmt.Errorf("task acceptance actor is not the Team Leader")}
		}
		tasks, err := d.store.ListTeamTasks(ctx, delivery.UserID, delivery.ProjectID)
		if err != nil {
			return assignment, false, err
		}
		for _, candidate := range tasks {
			if candidate.Status != teamflow.TaskAccepted {
				return assignment, false, nil
			}
		}
		project, err := d.store.GetTeamProject(ctx, delivery.UserID, delivery.ProjectID)
		if err != nil {
			return assignment, false, err
		}
		if project.Status == teamflow.ProjectCompleted || project.Status == teamflow.ProjectCancelled {
			return assignment, false, nil
		}
		assignment.TargetAgentID = scope.ManagerAgentID
		assignment.Prompt = fmt.Sprintf("All durable tasks for projectId=%s are accepted. Inspect project_flow and task_flow, verify the acceptance criteria, then transition the project to completed using its current version. If acceptance cannot be confirmed, persist that decision by transitioning the project to paused, blocked, or cancelled; do not leave it active without a durable decision.", delivery.ProjectID)
	}
	return assignment, true, nil
}

func (d *TeamOutboxDispatcher) requireDeliveryPostcondition(ctx context.Context, delivery store.TeamOutboxDelivery) error {
	switch delivery.EventType {
	case "task_ready", "task_delegated", "task_revision", "task_submitted":
		task, err := d.store.GetTeamTask(ctx, delivery.UserID, delivery.ProjectID, delivery.TaskID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("verify task delivery: %w", err)
		}
		incomplete := false
		switch delivery.EventType {
		case "task_ready":
			incomplete = task.Status == teamflow.TaskReady
		case "task_delegated":
			incomplete = task.Status == teamflow.TaskDelegated || task.Status == teamflow.TaskRunning
		case "task_revision":
			incomplete = task.Status == teamflow.TaskRevision || task.Status == teamflow.TaskRunning
		case "task_submitted":
			incomplete = task.Status == teamflow.TaskSubmitted
		}
		if incomplete {
			return incompleteTeamDeliveryError{fmt.Errorf("Agent turn returned without handling %s; task remains %s", delivery.EventType, task.Status)}
		}
	case "task_accepted":
		project, err := d.store.GetTeamProject(ctx, delivery.UserID, delivery.ProjectID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("verify project delivery: %w", err)
		}
		if project.Status == teamflow.ProjectActive {
			return incompleteTeamDeliveryError{fmt.Errorf("Manager turn returned without a durable project decision; project remains active")}
		}
	}
	return nil
}
