package gateway

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/teamctx"
	"github.com/fastclaw-ai/fastclaw/internal/teamflow"
)

func TestCanonicalFlowIDIsScopedAndDeterministic(t *testing.T) {
	a := canonicalFlowID("project", "user-a", "team", "project-1")
	if a != canonicalFlowID("project", "user-a", "team", "project-1") {
		t.Fatal("same scoped key produced different IDs")
	}
	if a == canonicalFlowID("project", "user-b", "team", "project-1") {
		t.Fatal("different users produced the same project ID")
	}
	if canonicalFlowID("task", a, "task-1") == canonicalFlowID("task", "other-project", "task-1") {
		t.Fatal("different projects produced the same task ID")
	}
}

func TestOutboxAssignmentResumesRunningTaskWithStableSession(t *testing.T) {
	d := &TeamOutboxDispatcher{}
	scope, _ := teamctx.BuildRuntime(teamctx.RuntimeConfig{
		UserID: "u", TeamID: "team", TeamName: "Team", RoomID: "main",
		Manager: teamctx.RuntimeMember{AgentID: "manager"},
		Leader:  teamctx.RuntimeMember{AgentID: "leader"},
		Workers: []teamctx.RuntimeMember{{AgentID: "worker"}},
	})
	task := &store.TeamTaskRecord{ID: "task", ProjectID: "project", Status: teamflow.TaskRunning, AssignedAgentID: "worker", Specification: "work"}
	base := store.TeamOutboxDelivery{UserID: "u", TeamID: "team", ProjectID: "project", TaskID: "task", EventType: "task_delegated", ActorAgentID: "leader"}
	base.EventID = "event-1"
	first, dispatch, err := d.assignmentForEvent(context.Background(), base, scope, task)
	if err != nil || !dispatch {
		t.Fatalf("first assignment dispatch=%v err=%v", dispatch, err)
	}
	base.EventID = "event-2"
	second, dispatch, err := d.assignmentForEvent(context.Background(), base, scope, task)
	if err != nil || !dispatch {
		t.Fatalf("second assignment dispatch=%v err=%v", dispatch, err)
	}
	if first.SessionKey == "" || first.SessionKey != second.SessionKey {
		t.Fatalf("session keys %q and %q are not stable", first.SessionKey, second.SessionKey)
	}
	if first.TargetAgentID != "worker" {
		t.Fatalf("target = %q", first.TargetAgentID)
	}
}

func TestOutboxPostconditionRequiresDurableStateProgress(t *testing.T) {
	db, err := store.NewDBStore("sqlite", "file::memory:?cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateUser(ctx, &store.UserRecord{
		ID: "u_post", Username: "u_post", Email: "u_post@example.test", PasswordHash: "x",
		Role: "user", Status: "active", AgentQuota: -1,
	}); err != nil {
		t.Fatal(err)
	}
	event := func(key, eventType string) store.TeamTransitionEvent {
		return store.TeamTransitionEvent{ActorAgentID: "leader", EventType: eventType, Payload: []byte(`{}`), Destination: "local", IdempotencyKey: key}
	}
	project := &store.TeamProjectRecord{ID: "project-post", UserID: "u_post", TeamID: "team", Mode: "DAG", Goal: "goal"}
	if err := db.CreateTeamProject(ctx, project, event("post:project", "project_created")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.TransitionTeamProject(ctx, store.TeamProjectTransition{
		UserID: "u_post", ProjectID: project.ID, ExpectedStatus: "draft", ExpectedVersion: 1,
		NewStatus: "active", Event: event("post:active", "project_active"),
	}); err != nil {
		t.Fatal(err)
	}
	task := &store.TeamTaskRecord{ID: "task-post", UserID: "u_post", ProjectID: project.ID, AssignedAgentID: "worker", Specification: "work"}
	if err := db.CreateTeamTask(ctx, task, event("post:task", "task_created")); err != nil {
		t.Fatal(err)
	}
	worker := "worker"
	for _, transition := range []store.TeamTaskTransition{
		{UserID: "u_post", ProjectID: project.ID, TaskID: task.ID, ExpectedStatus: "pending", ExpectedVersion: 1, NewStatus: "ready", Event: event("post:ready", "task_ready")},
		{UserID: "u_post", ProjectID: project.ID, TaskID: task.ID, ExpectedStatus: "ready", ExpectedVersion: 2, NewStatus: "delegated", AssignedAgentID: &worker, Event: event("post:delegated", "task_delegated")},
		{UserID: "u_post", ProjectID: project.ID, TaskID: task.ID, ExpectedStatus: "delegated", ExpectedVersion: 3, NewStatus: "running", Event: event("post:running", "task_running")},
	} {
		if _, err := db.TransitionTeamTask(ctx, transition); err != nil {
			t.Fatal(err)
		}
	}
	d := &TeamOutboxDispatcher{store: db}
	delivery := store.TeamOutboxDelivery{UserID: "u_post", ProjectID: project.ID, TaskID: task.ID, EventType: "task_delegated"}
	var incomplete incompleteTeamDeliveryError
	if err := d.requireDeliveryPostcondition(ctx, delivery); !errors.As(err, &incomplete) {
		t.Fatalf("running task postcondition error = %v", err)
	}
	result := "done"
	updated, err := db.TransitionTeamTask(ctx, store.TeamTaskTransition{
		UserID: "u_post", ProjectID: project.ID, TaskID: task.ID,
		ExpectedStatus: "running", ExpectedVersion: 4, NewStatus: "submitted", Result: &result,
		Event: event("post:submitted", "task_submitted"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != teamflow.TaskSubmitted {
		t.Fatalf("task status = %q", updated.Status)
	}
	if err := d.requireDeliveryPostcondition(ctx, delivery); err != nil {
		t.Fatalf("submitted task postcondition: %v", err)
	}
	feedback := "add evidence"
	if _, err := db.TransitionTeamTask(ctx, store.TeamTaskTransition{
		UserID: "u_post", ProjectID: project.ID, TaskID: task.ID,
		ExpectedStatus: "submitted", ExpectedVersion: 5, NewStatus: "revision",
		AssignedAgentID: &worker, RevisionFeedback: &feedback, IncrementAttempt: true,
		Event: event("post:revision", "task_revision"),
	}); err != nil {
		t.Fatal(err)
	}
	revisionDelivery := store.TeamOutboxDelivery{UserID: "u_post", ProjectID: project.ID, TaskID: task.ID, EventType: "task_revision"}
	if err := d.requireDeliveryPostcondition(ctx, revisionDelivery); !errors.As(err, &incomplete) {
		t.Fatalf("revision postcondition error = %v", err)
	}
	if _, err := db.TransitionTeamTask(ctx, store.TeamTaskTransition{
		UserID: "u_post", ProjectID: project.ID, TaskID: task.ID,
		ExpectedStatus: "revision", ExpectedVersion: 6, NewStatus: "running",
		Event: event("post:revision-running", "task_running"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.requireDeliveryPostcondition(ctx, revisionDelivery); !errors.As(err, &incomplete) {
		t.Fatalf("running revision postcondition error = %v", err)
	}
	secondResult := "revised result"
	if _, err := db.TransitionTeamTask(ctx, store.TeamTaskTransition{
		UserID: "u_post", ProjectID: project.ID, TaskID: task.ID,
		ExpectedStatus: "running", ExpectedVersion: 7, NewStatus: "submitted", Result: &secondResult,
		Event: event("post:revision-submitted", "task_submitted"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.requireDeliveryPostcondition(ctx, revisionDelivery); err != nil {
		t.Fatalf("completed revision postcondition: %v", err)
	}
}

func TestRuntimeBuilderProvidesCoordinatorContractsOnly(t *testing.T) {
	scope, managerInstructions := teamctx.BuildRuntime(teamctx.RuntimeConfig{
		UserID: "u", TeamID: "team", TeamName: "Team", RoomID: "main",
		Manager: teamctx.RuntimeMember{AgentID: "manager", Name: "Manager"},
		Leader:  teamctx.RuntimeMember{AgentID: "leader", Name: "Leader"},
		Workers: []teamctx.RuntimeMember{{AgentID: "worker", Name: "Worker"}},
	})
	if managerInstructions == "" || scope.Instruction("manager") != managerInstructions {
		t.Fatal("manager runtime contract missing")
	}
	if scope.Instruction("leader") == "" {
		t.Fatal("leader runtime contract missing")
	}
	if scope.Instruction("worker") != "" {
		t.Fatal("worker received a coordinator runtime contract")
	}
}

func TestOutboxRevisionAssignmentIncludesFeedback(t *testing.T) {
	d := &TeamOutboxDispatcher{}
	scope, _ := teamctx.BuildRuntime(teamctx.RuntimeConfig{
		UserID: "u", TeamID: "team", TeamName: "Team", RoomID: "main",
		Manager: teamctx.RuntimeMember{AgentID: "manager"},
		Leader:  teamctx.RuntimeMember{AgentID: "leader"},
		Workers: []teamctx.RuntimeMember{{AgentID: "worker"}},
	})
	task := &store.TeamTaskRecord{
		ID: "task", ProjectID: "project", Status: teamflow.TaskRevision,
		AssignedAgentID: "worker", Specification: "write report", RevisionFeedback: "add evidence",
	}
	delivery := store.TeamOutboxDelivery{
		UserID: "u", TeamID: "team", ProjectID: "project", TaskID: "task",
		EventType: "task_revision", ActorAgentID: "leader",
	}
	assignment, dispatch, err := d.assignmentForEvent(context.Background(), delivery, scope, task)
	if err != nil || !dispatch {
		t.Fatalf("revision assignment dispatch=%v err=%v", dispatch, err)
	}
	if assignment.TargetAgentID != "worker" || !strings.Contains(assignment.Prompt, "add evidence") {
		t.Fatalf("revision assignment = %#v", assignment)
	}
	if !strings.Contains(assignment.SessionKey, "task:task:worker:worker") {
		t.Fatalf("revision session key = %q", assignment.SessionKey)
	}
}

func TestProjectResumedOutboxReconcilesPendingTasksWithoutAgentRuntime(t *testing.T) {
	db, err := store.NewDBStore("sqlite", "file::memory:?cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateUser(ctx, &store.UserRecord{
		ID: "u_resume", Username: "u_resume", Email: "u_resume@example.test", PasswordHash: "x",
		Role: "user", Status: "active", AgentQuota: -1,
	}); err != nil {
		t.Fatal(err)
	}
	event := func(key, eventType string) store.TeamTransitionEvent {
		return store.TeamTransitionEvent{ActorAgentID: "human:u_resume", EventType: eventType, Payload: []byte(`{}`), IdempotencyKey: key}
	}
	project := &store.TeamProjectRecord{ID: "project-resume", UserID: "u_resume", TeamID: "team", Mode: "DAG", Goal: "goal"}
	if err := db.CreateTeamProject(ctx, project, event("resume:create", "project_created")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.TransitionTeamProject(ctx, store.TeamProjectTransition{
		UserID: "u_resume", ProjectID: project.ID, ExpectedStatus: "draft", ExpectedVersion: 1,
		NewStatus: "active", Event: event("resume:active", "project_resumed"),
	}); err != nil {
		t.Fatal(err)
	}
	task := &store.TeamTaskRecord{ID: "task-resume", UserID: "u_resume", ProjectID: project.ID, Specification: "work"}
	if err := db.CreateTeamTask(ctx, task, event("resume:task", "task_created")); err != nil {
		t.Fatal(err)
	}

	d := &TeamOutboxDispatcher{store: db, flow: teamflow.New(db)}
	if err := d.dispatch(ctx, store.TeamOutboxDelivery{
		TeamOutboxRecord: store.TeamOutboxRecord{EventID: "resume-event"},
		UserID:           "u_resume", TeamID: "team", ProjectID: project.ID, EventType: "project_resumed",
	}); err != nil {
		t.Fatal(err)
	}
	updated, err := db.GetTeamTask(ctx, "u_resume", project.ID, task.ID)
	if err != nil || updated.Status != teamflow.TaskReady {
		t.Fatalf("task after resume reconciliation = %#v, err=%v", updated, err)
	}
}
