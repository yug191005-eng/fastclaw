package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fastclaw-ai/fastclaw/internal/auth"
	"github.com/fastclaw-ai/fastclaw/internal/config"
	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/users"
)

func teamFlowHandlerRequest(method, path, body string, ident auth.Identity, teamID, projectID, eventID string) *http.Request {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", teamID)
	if projectID != "" {
		req.SetPathValue("projectId", projectID)
	}
	if eventID != "" {
		req.SetPathValue("eventId", eventID)
	}
	return req.WithContext(auth.WithIdentity(req.Context(), ident))
}

func controlPlaneEvent(key, eventType, destination string) store.TeamTransitionEvent {
	return store.TeamTransitionEvent{
		ActorAgentID: "leader", EventType: eventType, Payload: []byte(`{}`),
		Destination: destination, IdempotencyKey: key,
	}
}

func seedControlPlaneTeam(t *testing.T, ctx context.Context, s *Server, uid, teamID string) {
	t.Helper()
	if err := s.saveOwnedTeams(ctx, uid, map[string]config.TeamEntry{
		teamID: {Name: "Control Team", ManagerAgentID: "manager", LeaderAgentID: "leader", WorkerAgentIDs: []string{"worker"}},
	}); err != nil {
		t.Fatal(err)
	}
}

func seedControlPlaneProject(t *testing.T, ctx context.Context, st store.Store, uid, teamID, projectID string) *store.TeamProjectRecord {
	t.Helper()
	project := &store.TeamProjectRecord{
		ID: projectID, UserID: uid, TeamID: teamID, RequesterID: "manager", Mode: "DAG", Goal: "ship",
	}
	if err := st.CreateTeamProject(ctx, project, controlPlaneEvent(projectID+":create", "project_created", "")); err != nil {
		t.Fatal(err)
	}
	active, err := st.TransitionTeamProject(ctx, store.TeamProjectTransition{
		UserID: uid, ProjectID: projectID, ExpectedStatus: "draft", ExpectedVersion: 1, NewStatus: "active",
		Event: controlPlaneEvent(projectID+":active", "project_active", ""),
	})
	if err != nil {
		t.Fatal(err)
	}
	return active
}

func TestTeamWorkflowControlPlaneSnapshotTimelineAndTransitions(t *testing.T) {
	t.Setenv("FASTCLAW_GATEWAY_REPLICAS", "2")
	ctx := context.Background()
	s, st, accts := newSkillInstallAuthServer(t, ctx)
	owner := createSkillInstallTestUser(t, ctx, accts, "workflow-owner", users.RoleUser)
	const teamID, projectID = "workflow-team", "workflow-project"
	seedControlPlaneTeam(t, ctx, s, owner.ID, teamID)
	project := seedControlPlaneProject(t, ctx, st, owner.ID, teamID, projectID)

	for _, task := range []*store.TeamTaskRecord{
		{ID: "task-root", UserID: owner.ID, ProjectID: projectID, Specification: "root"},
		{ID: "task-child", UserID: owner.ID, ProjectID: projectID, Specification: "child"},
	} {
		if err := st.CreateTeamTask(ctx, task, controlPlaneEvent(task.ID+":create", "task_created", "")); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.ReplaceTeamTaskDependencies(ctx, owner.ID, projectID, "task-child", []string{"task-root"}, controlPlaneEvent("task-child:deps", "task_dependencies_set", "")); err != nil {
		t.Fatal(err)
	}
	ident := auth.Identity{UserID: owner.ID, Role: users.RoleUser, AuthMethod: "session"}

	listRR := httptest.NewRecorder()
	s.handleListTeamProjects(listRR, teamFlowHandlerRequest(http.MethodGet, "/api/teams/"+teamID+"/projects", "", ident, teamID, "", ""))
	if listRR.Code != http.StatusOK || !strings.Contains(listRR.Body.String(), projectID) {
		t.Fatalf("list status=%d body=%s", listRR.Code, listRR.Body.String())
	}

	detailRR := httptest.NewRecorder()
	s.handleGetTeamProject(detailRR, teamFlowHandlerRequest(http.MethodGet, "/api/teams/"+teamID+"/projects/"+projectID, "", ident, teamID, projectID, ""))
	if detailRR.Code != http.StatusOK {
		t.Fatalf("detail status=%d body=%s", detailRR.Code, detailRR.Body.String())
	}
	var detail teamProjectDetail
	if err := json.Unmarshal(detailRR.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Project.ID != projectID || len(detail.Tasks) != 2 || len(detail.Dependencies) != 1 || len(detail.Iterations) != 0 {
		t.Fatalf("detail = %#v", detail)
	}

	eventsRR := httptest.NewRecorder()
	s.handleListTeamProjectEvents(eventsRR, teamFlowHandlerRequest(http.MethodGet, "/api/teams/"+teamID+"/projects/"+projectID+"/events?afterSequence=2", "", ident, teamID, projectID, ""))
	if eventsRR.Code != http.StatusOK {
		t.Fatalf("events status=%d body=%s", eventsRR.Code, eventsRR.Body.String())
	}
	var timeline struct {
		Events []store.TeamEventRecord `json:"events"`
	}
	if err := json.Unmarshal(eventsRR.Body.Bytes(), &timeline); err != nil {
		t.Fatal(err)
	}
	if len(timeline.Events) != 3 || timeline.Events[0].Sequence <= 2 {
		t.Fatalf("timeline = %#v", timeline.Events)
	}

	pauseRR := httptest.NewRecorder()
	pauseBody := `{"targetStatus":"paused","expectedVersion":` + strconv.FormatInt(project.Version, 10) + `}`
	s.handleTransitionTeamProject(pauseRR, teamFlowHandlerRequest(http.MethodPost, "/transition", pauseBody, ident, teamID, projectID, ""))
	if pauseRR.Code != http.StatusOK {
		t.Fatalf("pause status=%d body=%s", pauseRR.Code, pauseRR.Body.String())
	}
	var paused struct {
		Project store.TeamProjectRecord `json:"project"`
	}
	if err := json.Unmarshal(pauseRR.Body.Bytes(), &paused); err != nil {
		t.Fatal(err)
	}
	if paused.Project.Status != "paused" {
		t.Fatalf("paused project = %#v", paused.Project)
	}

	resumeRR := httptest.NewRecorder()
	resumeBody := `{"targetStatus":"active","expectedVersion":` + strconv.FormatInt(paused.Project.Version, 10) + `}`
	s.handleTransitionTeamProject(resumeRR, teamFlowHandlerRequest(http.MethodPost, "/transition", resumeBody, ident, teamID, projectID, ""))
	if resumeRR.Code != http.StatusOK {
		t.Fatalf("resume status=%d body=%s", resumeRR.Code, resumeRR.Body.String())
	}
	root, err := st.GetTeamTask(ctx, owner.ID, projectID, "task-root")
	if err != nil || root.Status != "ready" {
		t.Fatalf("root after resume = %#v, err=%v", root, err)
	}

	staleRR := httptest.NewRecorder()
	staleBody := `{"targetStatus":"paused","expectedVersion":` + strconv.FormatInt(paused.Project.Version, 10) + `}`
	s.handleTransitionTeamProject(staleRR, teamFlowHandlerRequest(http.MethodPost, "/transition", staleBody, ident, teamID, projectID, ""))
	if staleRR.Code != http.StatusConflict || !strings.Contains(staleRR.Body.String(), "team_flow_conflict") {
		t.Fatalf("stale transition status=%d body=%s", staleRR.Code, staleRR.Body.String())
	}
	current, err := st.GetTeamProject(ctx, owner.ID, projectID)
	if err != nil {
		t.Fatal(err)
	}
	cancelRR := httptest.NewRecorder()
	cancelBody := `{"targetStatus":"cancelled","expectedVersion":` + strconv.FormatInt(current.Version, 10) + `}`
	s.handleTransitionTeamProject(cancelRR, teamFlowHandlerRequest(http.MethodPost, "/transition", cancelBody, ident, teamID, projectID, ""))
	if cancelRR.Code != http.StatusOK || !strings.Contains(cancelRR.Body.String(), `"status":"cancelled"`) {
		t.Fatalf("cancel status=%d body=%s", cancelRR.Code, cancelRR.Body.String())
	}
}

func TestTeamWorkflowControlPlaneAuthAndProjectScope(t *testing.T) {
	ctx := context.Background()
	s, st, accts := newSkillInstallAuthServer(t, ctx)
	owner := createSkillInstallTestUser(t, ctx, accts, "workflow-scope-owner", users.RoleUser)
	other := createSkillInstallTestUser(t, ctx, accts, "workflow-scope-other", users.RoleUser)
	const teamID, projectID = "shared-team-key", "private-project"
	seedControlPlaneTeam(t, ctx, s, owner.ID, teamID)
	seedControlPlaneTeam(t, ctx, s, other.ID, teamID)
	seedControlPlaneProject(t, ctx, st, owner.ID, teamID, projectID)

	otherIdent := auth.Identity{UserID: other.ID, Role: users.RoleUser, AuthMethod: "session"}
	foreignRR := httptest.NewRecorder()
	s.handleGetTeamProject(foreignRR, teamFlowHandlerRequest(http.MethodGet, "/project", "", otherIdent, teamID, projectID, ""))
	if foreignRR.Code != http.StatusNotFound {
		t.Fatalf("cross-owner detail status=%d body=%s", foreignRR.Code, foreignRR.Body.String())
	}

	agentKeyRR := httptest.NewRecorder()
	s.handleListTeamProjects(agentKeyRR, teamFlowHandlerRequest(http.MethodGet, "/projects", "", auth.Identity{
		UserID: owner.ID, Role: users.RoleUser, AuthMethod: "apikey", APIKeyType: users.APIKeyTypeAgent,
	}, teamID, "", ""))
	if agentKeyRR.Code != http.StatusForbidden {
		t.Fatalf("agent key status=%d body=%s", agentKeyRR.Code, agentKeyRR.Body.String())
	}

	readOnlyRR := httptest.NewRecorder()
	s.handleTransitionTeamProject(readOnlyRR, teamFlowHandlerRequest(http.MethodPost, "/transition", `{"targetStatus":"paused","expectedVersion":2}`, auth.Identity{
		UserID: owner.ID, Role: users.RoleSuperAdmin, AuthMethod: "session", ActAsUserID: other.ID,
	}, teamID, projectID, ""))
	if readOnlyRR.Code != http.StatusForbidden {
		t.Fatalf("read-only status=%d body=%s", readOnlyRR.Code, readOnlyRR.Body.String())
	}
}

func TestTeamWorkflowOutboxListAndManualRetry(t *testing.T) {
	ctx := context.Background()
	s, st, accts := newSkillInstallAuthServer(t, ctx)
	owner := createSkillInstallTestUser(t, ctx, accts, "workflow-outbox-owner", users.RoleUser)
	const teamID, projectID = "outbox-team", "outbox-project"
	seedControlPlaneTeam(t, ctx, s, owner.ID, teamID)
	seedControlPlaneProject(t, ctx, st, owner.ID, teamID, projectID)
	task := &store.TeamTaskRecord{ID: "outbox-task", UserID: owner.ID, ProjectID: projectID, Specification: "work"}
	if err := st.CreateTeamTask(ctx, task, controlPlaneEvent("outbox-task:create", "task_created", "local")); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	claimed, err := st.ClaimTeamOutbox(ctx, "local", "api-test-claim", now, time.Minute, 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim = %v, err=%v", claimed, err)
	}
	eventID := claimed[0].EventID
	if ok, err := st.RetryTeamOutbox(ctx, eventID, "local", "api-test-claim", now, true, "provider timed out"); err != nil || !ok {
		t.Fatalf("fail delivery = %v, err=%v", ok, err)
	}
	ident := auth.Identity{UserID: owner.ID, Role: users.RoleUser, AuthMethod: "session"}

	listRR := httptest.NewRecorder()
	s.handleListTeamOutbox(listRR, teamFlowHandlerRequest(http.MethodGet, "/outbox?status=failed", "", ident, teamID, "", ""))
	if listRR.Code != http.StatusOK || !strings.Contains(listRR.Body.String(), "provider timed out") || !strings.Contains(listRR.Body.String(), eventID) {
		t.Fatalf("list failed status=%d body=%s", listRR.Code, listRR.Body.String())
	}

	retryRR := httptest.NewRecorder()
	s.handleRetryTeamOutbox(retryRR, teamFlowHandlerRequest(http.MethodPost, "/retry", `{"destination":"local"}`, ident, teamID, "", eventID))
	if retryRR.Code != http.StatusOK || !strings.Contains(retryRR.Body.String(), `"deliveryStatus":"pending"`) {
		t.Fatalf("retry status=%d body=%s", retryRR.Code, retryRR.Body.String())
	}
	pending, err := st.ListTeamOutboxByTeam(ctx, owner.ID, teamID, "pending", 100)
	if err != nil || len(pending) != 1 || pending[0].EventID != eventID || pending[0].RetryCount != 0 || pending[0].LastError != "" {
		t.Fatalf("pending deliveries = %#v, err=%v", pending, err)
	}

	againRR := httptest.NewRecorder()
	s.handleRetryTeamOutbox(againRR, teamFlowHandlerRequest(http.MethodPost, "/retry", `{}`, ident, teamID, "", eventID))
	if againRR.Code != http.StatusConflict || !strings.Contains(againRR.Body.String(), "team_outbox_not_retryable") {
		t.Fatalf("repeat retry status=%d body=%s", againRR.Code, againRR.Body.String())
	}
}
