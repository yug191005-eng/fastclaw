package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func teamTestEvent(key, eventType string) TeamTransitionEvent {
	return TeamTransitionEvent{
		ActorAgentID: "leader", EventType: eventType,
		Payload: []byte(`{}`), Destination: "local", IdempotencyKey: key,
	}
}

func seedTeamFlowProject(t *testing.T, db *DBStore, id, mode, status string) {
	t.Helper()
	ctx := context.Background()
	if _, err := db.GetUser(ctx, "u_team_flow"); errors.Is(err, ErrNotFound) {
		seedAgentCreationUser(t, db, "u_team_flow", -1)
	}
	p := &TeamProjectRecord{
		ID: id, UserID: "u_team_flow", TeamID: "team", RequesterID: "manager",
		Mode: mode, Goal: "goal", AcceptanceCriteria: "done", IterationTemplate: "run, review, and decide",
	}
	if err := db.CreateTeamProject(ctx, p, teamTestEvent(id+":create", "project_created")); err != nil {
		t.Fatalf("create project: %v", err)
	}
	if status == "active" {
		if _, err := db.TransitionTeamProject(ctx, TeamProjectTransition{
			UserID: "u_team_flow", ProjectID: id, ExpectedStatus: "draft", ExpectedVersion: 1,
			NewStatus: "active", Event: teamTestEvent(id+":active", "project_active"),
		}); err != nil {
			t.Fatalf("activate project: %v", err)
		}
	}
}

func seedAcceptedTeamTask(t *testing.T, db *DBStore, projectID, taskID string) {
	t.Helper()
	ctx := context.Background()
	task := &TeamTaskRecord{ID: taskID, UserID: "u_team_flow", ProjectID: projectID, Specification: "work"}
	if err := db.CreateTeamTask(ctx, task, teamTestEvent(taskID+":create", "task_created")); err != nil {
		t.Fatal(err)
	}
	worker, result := "worker", "done"
	transitions := []TeamTaskTransition{
		{UserID: task.UserID, ProjectID: projectID, TaskID: taskID, ExpectedStatus: "pending", ExpectedVersion: 1, NewStatus: "ready", Event: teamTestEvent(taskID+":ready", "task_ready")},
		{UserID: task.UserID, ProjectID: projectID, TaskID: taskID, ExpectedStatus: "ready", ExpectedVersion: 2, NewStatus: "delegated", AssignedAgentID: &worker, Event: teamTestEvent(taskID+":delegated", "task_delegated")},
		{UserID: task.UserID, ProjectID: projectID, TaskID: taskID, ExpectedStatus: "delegated", ExpectedVersion: 3, NewStatus: "running", Event: teamTestEvent(taskID+":running", "task_running")},
		{UserID: task.UserID, ProjectID: projectID, TaskID: taskID, ExpectedStatus: "running", ExpectedVersion: 4, NewStatus: "submitted", Result: &result, Event: teamTestEvent(taskID+":submitted", "task_submitted")},
		{UserID: task.UserID, ProjectID: projectID, TaskID: taskID, ExpectedStatus: "submitted", ExpectedVersion: 5, NewStatus: "accepted", Event: teamTestEvent(taskID+":accepted", "task_accepted")},
	}
	for _, transition := range transitions {
		if _, err := db.TransitionTeamTask(ctx, transition); err != nil {
			t.Fatalf("transition %s -> %s: %v", transition.ExpectedStatus, transition.NewStatus, err)
		}
	}
}

func TestTeamProjectStateGuardsAndCompletionInvariant(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()
	ctx := context.Background()
	seedTeamFlowProject(t, db, "project-guard", "DAG", "draft")

	task := &TeamTaskRecord{ID: "task-guard", UserID: "u_team_flow", ProjectID: "project-guard", Specification: "work"}
	if err := db.CreateTeamTask(ctx, task, teamTestEvent("task-guard:create-draft", "task_created")); !errors.Is(err, ErrTeamFlowInvariant) {
		t.Fatalf("create task in draft error = %v", err)
	}
	p, err := db.TransitionTeamProject(ctx, TeamProjectTransition{
		UserID: "u_team_flow", ProjectID: "project-guard", ExpectedStatus: "draft", ExpectedVersion: 1,
		NewStatus: "active", Event: teamTestEvent("project-guard:active", "project_active"),
	})
	if err != nil {
		t.Fatalf("activate project: %v", err)
	}
	if err := db.CreateTeamTask(ctx, task, teamTestEvent("task-guard:create", "task_created")); err != nil {
		t.Fatalf("create active task: %v", err)
	}
	if _, err := db.TransitionTeamProject(ctx, TeamProjectTransition{
		UserID: "u_team_flow", ProjectID: p.ID, ExpectedStatus: "active", ExpectedVersion: p.Version,
		NewStatus: "completed", Event: teamTestEvent("project-guard:complete", "project_completed"),
	}); !errors.Is(err, ErrTeamFlowInvariant) {
		t.Fatalf("complete with pending task error = %v", err)
	}

	paused, err := db.TransitionTeamProject(ctx, TeamProjectTransition{
		UserID: "u_team_flow", ProjectID: p.ID, ExpectedStatus: "active", ExpectedVersion: p.Version,
		NewStatus: "paused", Event: teamTestEvent("project-guard:pause", "project_paused"),
	})
	if err != nil {
		t.Fatalf("pause project: %v", err)
	}
	if _, err := db.TransitionTeamTask(ctx, TeamTaskTransition{
		UserID: "u_team_flow", ProjectID: p.ID, TaskID: task.ID,
		ExpectedStatus: "pending", ExpectedVersion: 1, NewStatus: "ready",
		Event: teamTestEvent("task-guard:ready", "task_ready"),
	}); !errors.Is(err, ErrTeamFlowInvariant) {
		t.Fatalf("transition task in paused project error = %v", err)
	}
	if paused.Status != "paused" {
		t.Fatalf("project status = %q", paused.Status)
	}
}

func TestTeamLoopIterationsAreSequentialImmutableAndBounded(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()
	ctx := context.Background()
	seedTeamFlowProject(t, db, "project-loop", "LOOP", "active")
	seedAcceptedTeamTask(t, db, "project-loop", "loop-task")

	first := &TeamLoopIterationRecord{UserID: "u_team_flow", ProjectID: "project-loop", Iteration: 1, MaxIterations: 2, Status: "completed", Decision: "continue", Summary: "retry"}
	if err := db.SaveTeamLoopIteration(ctx, first, teamTestEvent("loop:1", "loop_iteration_recorded")); err != nil {
		t.Fatalf("save first iteration: %v", err)
	}
	replay := *first
	if err := db.SaveTeamLoopIteration(ctx, &replay, teamTestEvent("loop:1:replay", "loop_iteration_recorded")); err != nil {
		t.Fatalf("idempotent replay: %v", err)
	}
	changed := *first
	changed.Summary = "overwrite"
	if err := db.SaveTeamLoopIteration(ctx, &changed, teamTestEvent("loop:1:changed", "loop_iteration_recorded")); !errors.Is(err, ErrTeamFlowConflict) {
		t.Fatalf("changed replay error = %v", err)
	}
	final := &TeamLoopIterationRecord{UserID: "u_team_flow", ProjectID: "project-loop", Iteration: 2, MaxIterations: 2, Status: "completed", Decision: "stop", Summary: "done"}
	if err := db.SaveTeamLoopIteration(ctx, final, teamTestEvent("loop:2", "loop_iteration_recorded")); err != nil {
		t.Fatalf("save final iteration: %v", err)
	}
	afterStop := &TeamLoopIterationRecord{UserID: "u_team_flow", ProjectID: "project-loop", Iteration: 3, MaxIterations: 3, Status: "completed", Decision: "stop"}
	if err := db.SaveTeamLoopIteration(ctx, afterStop, teamTestEvent("loop:3", "loop_iteration_recorded")); !errors.Is(err, ErrTeamFlowInvariant) {
		t.Fatalf("iteration after stop error = %v", err)
	}
	iterations, err := db.ListTeamLoopIterations(ctx, "u_team_flow", "project-loop")
	if err != nil || len(iterations) != 2 {
		t.Fatalf("iterations = %v, err=%v", iterations, err)
	}
	events, err := db.ListTeamEvents(ctx, "u_team_flow", "project-loop", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 10 { // project setup + accepted task lifecycle + two loop decisions
		t.Fatalf("event count = %d, want 10", len(events))
	}
}

func TestTeamOutboxLeaseFencingAndReclaim(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()
	ctx := context.Background()
	seedTeamFlowProject(t, db, "project-outbox", "DAG", "active")
	now := time.Now().UTC()
	claimed, err := db.ClaimTeamOutbox(ctx, "local", "claim-1", now, time.Second, 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("first claim = %v, err=%v", claimed, err)
	}
	eventID := claimed[0].EventID
	if ok, err := db.AckTeamOutbox(ctx, eventID, "local", "stale", now); err != nil || ok {
		t.Fatalf("stale ack = %v, err=%v", ok, err)
	}
	reclaimed, err := db.ClaimTeamOutbox(ctx, "local", "claim-2", now.Add(2*time.Second), time.Second, 1)
	if err != nil || len(reclaimed) != 1 || reclaimed[0].EventID != eventID {
		t.Fatalf("reclaim = %v, err=%v", reclaimed, err)
	}
	if ok, err := db.AckTeamOutbox(ctx, eventID, "local", "claim-1", now); err != nil || ok {
		t.Fatalf("old owner ack = %v, err=%v", ok, err)
	}
	if ok, err := db.AckTeamOutbox(ctx, eventID, "local", "claim-2", now.Add(2*time.Second)); err != nil || !ok {
		t.Fatalf("new owner ack = %v, err=%v", ok, err)
	}
}

func TestTeamLoopCompletionRequiresFinalStopDecision(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()
	ctx := context.Background()
	seedTeamFlowProject(t, db, "project-loop-complete", "LOOP", "active")
	seedAcceptedTeamTask(t, db, "project-loop-complete", "loop-complete-task")

	complete := func(key string) error {
		_, err := db.TransitionTeamProject(ctx, TeamProjectTransition{
			UserID: "u_team_flow", ProjectID: "project-loop-complete",
			ExpectedStatus: "active", ExpectedVersion: 2, NewStatus: "completed",
			Event: teamTestEvent(key, "project_completed"),
		})
		return err
	}
	if err := complete("loop-complete:none"); !errors.Is(err, ErrTeamFlowInvariant) {
		t.Fatalf("complete without iteration error = %v", err)
	}
	first := &TeamLoopIterationRecord{UserID: "u_team_flow", ProjectID: "project-loop-complete", Iteration: 1, MaxIterations: 2, Status: "completed", Decision: "continue"}
	if err := db.SaveTeamLoopIteration(ctx, first, teamTestEvent("loop-complete:1", "loop_iteration_recorded")); err != nil {
		t.Fatal(err)
	}
	if err := complete("loop-complete:continue"); !errors.Is(err, ErrTeamFlowInvariant) {
		t.Fatalf("complete after continue error = %v", err)
	}
	final := &TeamLoopIterationRecord{UserID: "u_team_flow", ProjectID: "project-loop-complete", Iteration: 2, MaxIterations: 2, Status: "completed", Decision: "stop"}
	if err := db.SaveTeamLoopIteration(ctx, final, teamTestEvent("loop-complete:2", "loop_iteration_recorded")); err != nil {
		t.Fatal(err)
	}
	if err := complete("loop-complete:stop"); err != nil {
		t.Fatalf("complete after stop: %v", err)
	}
}

func TestTeamTaskRevisionPersistsFeedbackAndAssignee(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()
	ctx := context.Background()
	seedTeamFlowProject(t, db, "project-revision", "DAG", "active")
	task := &TeamTaskRecord{ID: "task-revision", UserID: "u_team_flow", ProjectID: "project-revision", Specification: "draft report"}
	if err := db.CreateTeamTask(ctx, task, teamTestEvent("revision:create", "task_created")); err != nil {
		t.Fatal(err)
	}
	worker, result := "worker-a", "first result"
	transitions := []TeamTaskTransition{
		{UserID: task.UserID, ProjectID: task.ProjectID, TaskID: task.ID, ExpectedStatus: "pending", ExpectedVersion: 1, NewStatus: "ready", Event: teamTestEvent("revision:ready", "task_ready")},
		{UserID: task.UserID, ProjectID: task.ProjectID, TaskID: task.ID, ExpectedStatus: "ready", ExpectedVersion: 2, NewStatus: "delegated", AssignedAgentID: &worker, IncrementAttempt: true, Event: teamTestEvent("revision:delegated", "task_delegated")},
		{UserID: task.UserID, ProjectID: task.ProjectID, TaskID: task.ID, ExpectedStatus: "delegated", ExpectedVersion: 3, NewStatus: "running", Event: teamTestEvent("revision:running", "task_running")},
		{UserID: task.UserID, ProjectID: task.ProjectID, TaskID: task.ID, ExpectedStatus: "running", ExpectedVersion: 4, NewStatus: "submitted", Result: &result, Event: teamTestEvent("revision:submitted", "task_submitted")},
	}
	for _, transition := range transitions {
		if _, err := db.TransitionTeamTask(ctx, transition); err != nil {
			t.Fatal(err)
		}
	}
	feedback, reassigned := "Add evidence and correct section 2", "worker-b"
	if _, err := db.TransitionTeamTask(ctx, TeamTaskTransition{
		UserID: task.UserID, ProjectID: task.ProjectID, TaskID: task.ID,
		ExpectedStatus: "submitted", ExpectedVersion: 5, NewStatus: "revision",
		AssignedAgentID: &reassigned, IncrementAttempt: true,
		Event: teamTestEvent("revision:missing-feedback", "task_revision"),
	}); !errors.Is(err, ErrTeamFlowInvariant) {
		t.Fatalf("revision without feedback error = %v", err)
	}
	revised, err := db.TransitionTeamTask(ctx, TeamTaskTransition{
		UserID: task.UserID, ProjectID: task.ProjectID, TaskID: task.ID,
		ExpectedStatus: "submitted", ExpectedVersion: 5, NewStatus: "revision",
		AssignedAgentID: &reassigned, RevisionFeedback: &feedback, IncrementAttempt: true,
		Event: teamTestEvent("revision:requested", "task_revision"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if revised.RevisionFeedback != feedback || revised.AssignedAgentID != reassigned || revised.Attempt != 2 {
		t.Fatalf("revised task = %#v", revised)
	}
	if _, err := db.TransitionTeamTask(ctx, TeamTaskTransition{
		UserID: task.UserID, ProjectID: task.ProjectID, TaskID: task.ID,
		ExpectedStatus: "revision", ExpectedVersion: revised.Version, NewStatus: "running",
		Event: teamTestEvent("revision:rerun", "task_running"),
	}); err != nil {
		t.Fatalf("revision -> running: %v", err)
	}
}

func TestTeamOutboxFailureListingAndOwnerScopedRequeue(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()
	ctx := context.Background()
	seedTeamFlowProject(t, db, "project-outbox-control", "DAG", "active")

	now := time.Now().UTC()
	claimed, err := db.ClaimTeamOutbox(ctx, "local", "control-claim", now, time.Minute, 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim = %v, err=%v", claimed, err)
	}
	eventID := claimed[0].EventID
	if ok, err := db.RetryTeamOutbox(ctx, eventID, "local", "control-claim", now.Add(time.Minute), true, "worker unavailable"); err != nil || !ok {
		t.Fatalf("terminal retry = %v, err=%v", ok, err)
	}

	failed, err := db.ListTeamOutboxByTeam(ctx, "u_team_flow", "team", "failed", 100)
	if err != nil || len(failed) != 1 {
		t.Fatalf("failed deliveries = %v, err=%v", failed, err)
	}
	if failed[0].EventID != eventID || failed[0].LastError != "worker unavailable" || failed[0].RetryCount != 1 {
		t.Fatalf("failed delivery = %#v", failed[0])
	}
	legacy, err := db.ListTeamOutbox(ctx, "u_team_flow", "failed", 100)
	if err != nil || len(legacy) != 1 || legacy[0].LastError != "worker unavailable" {
		t.Fatalf("owner failed deliveries = %v, err=%v", legacy, err)
	}

	for _, scope := range []struct{ userID, teamID string }{
		{"other-user", "team"},
		{"u_team_flow", "other-team"},
	} {
		if ok, err := db.RequeueTeamOutbox(ctx, scope.userID, scope.teamID, eventID, "local", now); err != nil || ok {
			t.Fatalf("cross-scope requeue(%q,%q) = %v, err=%v", scope.userID, scope.teamID, ok, err)
		}
	}
	if ok, err := db.RequeueTeamOutbox(ctx, "u_team_flow", "team", eventID, "local", now); err != nil || !ok {
		t.Fatalf("owner requeue = %v, err=%v", ok, err)
	}
	pending, err := db.ListTeamOutboxByTeam(ctx, "u_team_flow", "team", "pending", 100)
	if err != nil {
		t.Fatal(err)
	}
	var requeued *TeamOutboxDelivery
	for i := range pending {
		if pending[i].EventID == eventID {
			requeued = &pending[i]
			break
		}
	}
	if requeued == nil || requeued.RetryCount != 0 || requeued.LastError != "" || requeued.LockedBy != "" || requeued.DeliveredAt != nil {
		t.Fatalf("requeued delivery = %#v", requeued)
	}
	if ok, err := db.RequeueTeamOutbox(ctx, "u_team_flow", "team", eventID, "local", now); err != nil || ok {
		t.Fatalf("non-failed requeue = %v, err=%v", ok, err)
	}
}
