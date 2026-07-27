package gateway

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/teamflow"
)

func openRecoveryStore(t *testing.T, path string) *store.DBStore {
	t.Helper()
	db, err := store.NewDBStore("sqlite", "file:"+path+"?cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(context.Background()); err != nil {
		db.Close()
		t.Fatal(err)
	}
	return db
}

func recoveryEvent(key, eventType, destination string) store.TeamTransitionEvent {
	return store.TeamTransitionEvent{
		ActorAgentID: "human:u_recovery", EventType: eventType,
		Payload: []byte(`{}`), Destination: destination, IdempotencyKey: key,
	}
}

func seedResumeRecovery(t *testing.T, db *store.DBStore, suffix string) (string, string) {
	t.Helper()
	ctx := context.Background()
	userID, teamID := "u_recovery", "team_recovery"
	if _, err := db.GetUser(ctx, userID); err != nil {
		if err := db.CreateUser(ctx, &store.UserRecord{
			ID: userID, Username: userID, Email: userID + "@example.test", PasswordHash: "x",
			Role: "user", Status: "active", AgentQuota: -1,
		}); err != nil {
			t.Fatal(err)
		}
	}
	projectID, taskID := "project_"+suffix, "task_"+suffix
	project := &store.TeamProjectRecord{ID: projectID, UserID: userID, TeamID: teamID, Mode: teamflow.ModeDAG, Goal: "recover"}
	if err := db.CreateTeamProject(ctx, project, recoveryEvent(suffix+":create", "project_created", "")); err != nil {
		t.Fatal(err)
	}

	if _, err := db.TransitionTeamProject(ctx, store.TeamProjectTransition{
		UserID: userID, ProjectID: projectID, ExpectedStatus: teamflow.ProjectDraft, ExpectedVersion: 1,
		NewStatus: teamflow.ProjectActive, Event: recoveryEvent(suffix+":active", "project_active", ""),
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateTeamTask(ctx, &store.TeamTaskRecord{
		ID: taskID, UserID: userID, ProjectID: projectID, Specification: "recover after resume",
	}, recoveryEvent(suffix+":task", "task_created", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.TransitionTeamProject(ctx, store.TeamProjectTransition{
		UserID: userID, ProjectID: projectID, ExpectedStatus: teamflow.ProjectActive, ExpectedVersion: 2,
		NewStatus: teamflow.ProjectPaused, Event: recoveryEvent(suffix+":paused", "project_paused", ""),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.TransitionTeamProject(ctx, store.TeamProjectTransition{
		UserID: userID, ProjectID: projectID, ExpectedStatus: teamflow.ProjectPaused, ExpectedVersion: 3,
		NewStatus: teamflow.ProjectActive, Event: recoveryEvent(suffix+":resumed", "project_resumed", teamOutboxDestination),
	}); err != nil {
		t.Fatal(err)
	}
	return projectID, taskID
}

func assertResumeRecovered(t *testing.T, db *store.DBStore, projectID, taskID, eventID, staleToken string) {
	t.Helper()
	ctx := context.Background()
	task, err := db.GetTeamTask(ctx, "u_recovery", projectID, taskID)
	if err != nil || task.Status != teamflow.TaskReady {
		t.Fatalf("recovered task = %#v, err=%v", task, err)
	}
	delivered, err := db.ListTeamOutboxByTeam(ctx, "u_recovery", "team_recovery", "delivered", 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, delivery := range delivered {
		if delivery.EventID == eventID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("resume delivery %q was not acknowledged: %#v", eventID, delivered)
	}
	if ok, err := db.AckTeamOutbox(ctx, eventID, teamOutboxDestination, staleToken, time.Now()); err != nil || ok {
		t.Fatalf("stale owner ack = %v, err=%v", ok, err)
	}
	events, err := db.ListTeamEvents(ctx, "u_recovery", projectID, 0)
	if err != nil {
		t.Fatal(err)
	}
	readyCount := 0
	for _, event := range events {
		if event.EventType == "task_ready" {
			readyCount++
		}
	}
	if readyCount != 1 {
		t.Fatalf("task_ready event count = %d, want 1", readyCount)
	}
}

func TestTeamOutboxRestartAfterClaimBeforeDispatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claim-before-dispatch.db")
	db := openRecoveryStore(t, path)
	projectID, taskID := seedResumeRecovery(t, db, "claim")
	ctx := context.Background()
	const staleToken = "instance-a:claim"
	claimed, err := db.ClaimTeamOutbox(ctx, teamOutboxDestination, staleToken, time.Now(), time.Nanosecond, 1)
	if err != nil || len(claimed) != 1 || claimed[0].EventType != "project_resumed" {
		t.Fatalf("claimed = %#v, err=%v", claimed, err)
	}
	eventID := claimed[0].EventID
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	restarted := openRecoveryStore(t, path)
	defer restarted.Close()
	dispatcher := &TeamOutboxDispatcher{store: restarted, flow: teamflow.New(restarted), instanceID: "instance-b"}
	dispatcher.processNext(ctx)
	assertResumeRecovered(t, restarted, projectID, taskID, eventID, staleToken)
}

func TestTeamOutboxReplayAfterStateProgressBeforeAck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "progress-before-ack.db")
	db := openRecoveryStore(t, path)
	projectID, taskID := seedResumeRecovery(t, db, "progress")
	ctx := context.Background()
	const staleToken = "instance-a:progress"
	claimed, err := db.ClaimTeamOutbox(ctx, teamOutboxDestination, staleToken, time.Now(), time.Nanosecond, 1)
	if err != nil || len(claimed) != 1 || claimed[0].EventType != "project_resumed" {
		t.Fatalf("claimed = %#v, err=%v", claimed, err)
	}
	eventID := claimed[0].EventID
	instanceA := &TeamOutboxDispatcher{store: db, flow: teamflow.New(db), instanceID: "instance-a"}
	if err := instanceA.dispatch(ctx, claimed[0]); err != nil {
		t.Fatal(err)
	}
	progressed, err := db.GetTeamTask(ctx, "u_recovery", projectID, taskID)
	if err != nil || progressed.Status != teamflow.TaskReady {
		t.Fatalf("task before crash = %#v, err=%v", progressed, err)
	}
	// Simulate process exit after durable state progress but before Ack.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	restarted := openRecoveryStore(t, path)
	defer restarted.Close()
	instanceB := &TeamOutboxDispatcher{store: restarted, flow: teamflow.New(restarted), instanceID: "instance-b"}
	instanceB.processNext(ctx)
	assertResumeRecovered(t, restarted, projectID, taskID, eventID, staleToken)
}
