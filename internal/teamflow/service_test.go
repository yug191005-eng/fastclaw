package teamflow

import (
	"context"
	"testing"

	"github.com/fastclaw-ai/fastclaw/internal/store"
)

func flowTestEvent(key, eventType string) Event {
	return Event{ActorAgentID: "leader", EventType: eventType, Destination: "local", IdempotencyKey: key}
}

func openFlowTestService(t *testing.T) (*Service, *store.DBStore) {
	t.Helper()
	db, err := store.NewDBStore("sqlite", "file::memory:?cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(context.Background()); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.CreateUser(context.Background(), &store.UserRecord{
		ID: "u_flow", Username: "u_flow", Email: "u_flow@example.test", PasswordHash: "x",
		Role: "user", Status: "active", AgentQuota: -1,
	}); err != nil {
		db.Close()
		t.Fatal(err)
	}
	return New(db), db
}

func TestAcceptedTaskCanReconcileReadyDependentsAfterRestart(t *testing.T) {
	svc, db := openFlowTestService(t)
	defer db.Close()
	ctx := context.Background()
	project := &store.TeamProjectRecord{ID: "project-recovery", UserID: "u_flow", TeamID: "team", RequesterID: "manager", Mode: ModeDAG, Goal: "goal"}
	if err := svc.CreateProject(ctx, project, flowTestEvent("project:create", "project_created")); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.TransitionProject(ctx, "u_flow", project.ID, ProjectActive, 1, flowTestEvent("project:active", "project_active")); err != nil {
		t.Fatal(err)
	}
	root := &store.TeamTaskRecord{ID: "task-root", UserID: "u_flow", ProjectID: project.ID, Specification: "root"}
	downstream := &store.TeamTaskRecord{ID: "task-downstream", UserID: "u_flow", ProjectID: project.ID, Specification: "downstream"}
	if err := svc.CreateTask(ctx, root, flowTestEvent("root:create", "task_created")); err != nil {
		t.Fatal(err)
	}
	if err := svc.CreateTask(ctx, downstream, flowTestEvent("downstream:create", "task_created")); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetDependencies(ctx, "u_flow", project.ID, downstream.ID, []string{root.ID}, flowTestEvent("downstream:deps", "task_dependencies_replaced")); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.TransitionTask(ctx, "u_flow", project.ID, downstream.ID, TaskReady, 1, TaskUpdate{}, flowTestEvent("downstream:premature", "task_ready")); err == nil {
		t.Fatal("promoted downstream task before its dependency was accepted")
	}
	promoted, err := svc.PromoteReadyTasks(ctx, "u_flow", project.ID, "local", "initial")
	if err != nil || len(promoted) != 1 || promoted[0].ID != root.ID {
		t.Fatalf("initial promotion = %v, err=%v", promoted, err)
	}
	worker := "worker"
	root, err = svc.TransitionTask(ctx, "u_flow", project.ID, root.ID, TaskDelegated, 2, TaskUpdate{AssignedAgentID: &worker, IncrementAttempt: true}, flowTestEvent("root:delegated", "task_delegated"))
	if err != nil {
		t.Fatal(err)
	}
	root, err = svc.TransitionTask(ctx, "u_flow", project.ID, root.ID, TaskRunning, root.Version, TaskUpdate{}, flowTestEvent("root:running", "task_running"))
	if err != nil {
		t.Fatal(err)
	}
	result := "done"
	root, err = svc.TransitionTask(ctx, "u_flow", project.ID, root.ID, TaskSubmitted, root.Version, TaskUpdate{Result: &result}, flowTestEvent("root:submitted", "task_submitted"))
	if err != nil {
		t.Fatal(err)
	}
	root, err = svc.TransitionTask(ctx, "u_flow", project.ID, root.ID, TaskAccepted, root.Version, TaskUpdate{}, flowTestEvent("root:accepted", "task_accepted"))
	if err != nil {
		t.Fatal(err)
	}
	if root.Status != TaskAccepted {
		t.Fatalf("root status = %q", root.Status)
	}
	// This call represents an acceptance Outbox replay after a crash between
	// acceptance commit and the original synchronous promotion attempt.
	recovered, err := svc.PromoteReadyTasks(ctx, "u_flow", project.ID, "local", "acceptance-replay")
	if err != nil || len(recovered) != 1 || recovered[0].ID != downstream.ID || recovered[0].Status != TaskReady {
		t.Fatalf("recovered promotion = %v, err=%v", recovered, err)
	}
	again, err := svc.PromoteReadyTasks(ctx, "u_flow", project.ID, "local", "acceptance-replay")
	if err != nil || len(again) != 0 {
		t.Fatalf("idempotent promotion = %v, err=%v", again, err)
	}
}

func TestLoopServiceRejectsInvalidDecisionAndInactiveProject(t *testing.T) {
	svc, db := openFlowTestService(t)
	defer db.Close()
	ctx := context.Background()
	project := &store.TeamProjectRecord{ID: "project-loop-service", UserID: "u_flow", TeamID: "team", RequesterID: "manager", Mode: ModeLoop, Goal: "goal", AcceptanceCriteria: "stop when verified", IterationTemplate: "run, review, and decide"}
	missingTemplate := *project
	missingTemplate.ID = "project-loop-missing-template"
	missingTemplate.IterationTemplate = ""
	if err := svc.CreateProject(ctx, &missingTemplate, flowTestEvent("loop-project:missing-template", "project_created")); err == nil {
		t.Fatal("created LOOP project without iteration template")
	}
	if err := svc.CreateProject(ctx, project, flowTestEvent("loop-project:create", "project_created")); err != nil {
		t.Fatal(err)
	}
	iteration := &store.TeamLoopIterationRecord{UserID: "u_flow", ProjectID: project.ID, Iteration: 1, MaxIterations: 2, Status: LoopIterationCompleted, Decision: LoopDecisionContinue}
	if err := svc.RecordLoopIteration(ctx, iteration, flowTestEvent("loop:inactive", "loop_iteration_recorded")); err == nil {
		t.Fatal("recorded loop iteration in draft project")
	}
	if _, err := svc.TransitionProject(ctx, "u_flow", project.ID, ProjectActive, 1, flowTestEvent("loop-project:active", "project_active")); err != nil {
		t.Fatal(err)
	}
	iteration.Decision = "maybe"
	if err := svc.RecordLoopIteration(ctx, iteration, flowTestEvent("loop:invalid", "loop_iteration_recorded")); err == nil {
		t.Fatal("accepted invalid loop decision")
	}
}
