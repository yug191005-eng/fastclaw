package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fastclaw-ai/fastclaw/internal/auth"
	"github.com/fastclaw-ai/fastclaw/internal/config"
	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/users"
)

func TestTeamCRUDPersistsOwnerScopedTopology(t *testing.T) {
	ctx := context.Background()
	s, st, accts := newSkillInstallAuthServer(t, ctx)
	owner := createSkillInstallTestUser(t, ctx, accts, "team-owner", users.RoleUser)
	for _, ag := range []store.AgentRecord{
		{ID: "agt_manager", UserID: owner.ID, Name: "Manager"},
		{ID: "agt_leader", UserID: owner.ID, Name: "Team Leader"},
		{ID: "agt_worker_a", UserID: owner.ID, Name: "Researcher"},
		{ID: "agt_worker_b", UserID: owner.ID, Name: "Developer"},
	} {
		rec := ag
		if err := st.SaveAgent(ctx, &rec); err != nil {
			t.Fatalf("SaveAgent(%s): %v", ag.ID, err)
		}
	}
	ident := auth.Identity{UserID: owner.ID, Role: users.RoleUser, AuthMethod: "session"}

	createBody := `{"name":"Product Team","description":"MVP team","managerAgentId":"agt_manager","leaderAgentId":"agt_leader","workerAgentIds":["agt_worker_a","agt_worker_b"]}`
	createRR := httptest.NewRecorder()
	s.handleCreateTeam(createRR, teamHandlerRequest(http.MethodPost, "/api/teams", createBody, ident, ""))
	if createRR.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", createRR.Code, createRR.Body.String())
	}
	var created teamView
	if err := json.Unmarshal(createRR.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if created.ID == "" || created.LeaderAgentID != "agt_leader" ||
		created.ManagerAgentID != "agt_manager" || created.Leader.ID != "agt_leader" ||
		created.Manager.ID != "agt_manager" ||
		len(created.Workers) != 2 {
		t.Fatalf("created = %#v", created)
	}
	if created.RoomSessionID != teamRoomSessionID(created.ID) {
		t.Fatalf("room session = %q", created.RoomSessionID)
	}

	listRR := httptest.NewRecorder()
	s.handleListTeams(listRR, teamHandlerRequest(http.MethodGet, "/api/teams", "", ident, ""))
	if listRR.Code != http.StatusOK || !bytes.Contains(listRR.Body.Bytes(), []byte(created.ID)) {
		t.Fatalf("list status=%d body=%s", listRR.Code, listRR.Body.String())
	}

	updateBody := `{"name":"Product Delivery","managerAgentId":"agt_manager","leaderAgentId":"agt_leader","workerAgentIds":["agt_worker_b"]}`
	updateRR := httptest.NewRecorder()
	s.handleUpdateTeam(updateRR, teamHandlerRequest(http.MethodPut, "/api/teams/"+created.ID, updateBody, ident, created.ID))
	if updateRR.Code != http.StatusOK {
		t.Fatalf("update status=%d body=%s", updateRR.Code, updateRR.Body.String())
	}
	team, found, err := s.loadOwnedTeam(ctx, owner.ID, created.ID)
	if err != nil || !found || team.Name != "Product Delivery" || len(team.WorkerIDs()) != 1 {
		t.Fatalf("persisted team=%#v found=%v err=%v", team, found, err)
	}

	deleteRR := httptest.NewRecorder()
	s.handleDeleteTeam(deleteRR, teamHandlerRequest(http.MethodDelete, "/api/teams/"+created.ID, "", ident, created.ID))
	if deleteRR.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", deleteRR.Code, deleteRR.Body.String())
	}
	_, found, err = s.loadOwnedTeam(ctx, owner.ID, created.ID)
	if err != nil || found {
		t.Fatalf("team still exists: found=%v err=%v", found, err)
	}
}

func TestTeamRejectsCrossOwnerAndAgentAPIKey(t *testing.T) {
	ctx := context.Background()
	s, st, accts := newSkillInstallAuthServer(t, ctx)
	owner := createSkillInstallTestUser(t, ctx, accts, "team-owner-2", users.RoleUser)
	other := createSkillInstallTestUser(t, ctx, accts, "team-other", users.RoleUser)
	for _, ag := range []store.AgentRecord{
		{ID: "agt_owner_manager", UserID: owner.ID, Name: "Manager"},
		{ID: "agt_foreign_worker", UserID: other.ID, Name: "Foreign"},
	} {
		rec := ag
		if err := st.SaveAgent(ctx, &rec); err != nil {
			t.Fatalf("SaveAgent: %v", err)
		}
	}
	body := `{"name":"Forbidden","managerAgentId":"agt_owner_manager","workerAgentIds":["agt_foreign_worker"]}`

	ownerRR := httptest.NewRecorder()
	s.handleCreateTeam(ownerRR, teamHandlerRequest(http.MethodPost, "/api/teams", body, auth.Identity{
		UserID: owner.ID, Role: users.RoleUser, AuthMethod: "session",
	}, ""))
	if ownerRR.Code != http.StatusBadRequest {
		t.Fatalf("cross-owner status=%d body=%s", ownerRR.Code, ownerRR.Body.String())
	}

	agentKeyRR := httptest.NewRecorder()
	s.handleCreateTeam(agentKeyRR, teamHandlerRequest(http.MethodPost, "/api/teams", body, auth.Identity{
		UserID: owner.ID, Role: users.RoleUser, AuthMethod: "apikey", APIKeyType: users.APIKeyTypeAgent,
	}, ""))
	if agentKeyRR.Code != http.StatusForbidden {
		t.Fatalf("agent key status=%d body=%s", agentKeyRR.Code, agentKeyRR.Body.String())
	}
}

func TestOrganizationUsesOneManagerAndOneLeaderPerTeam(t *testing.T) {
	teams := map[string]config.TeamEntry{
		"macro": {
			ManagerAgentID: "manager", LeaderAgentID: "macro-leader",
			WorkerAgentIDs: []string{"macro-worker"},
		},
	}
	equity := config.TeamEntry{
		ManagerAgentID: "manager", LeaderAgentID: "equity-leader",
		WorkerAgentIDs: []string{"equity-worker"},
	}
	if err := validateOrganizationTopology(teams, equity, ""); err != nil {
		t.Fatalf("valid organization topology: %v", err)
	}
	equity.ManagerAgentID = "other-manager"
	if err := validateOrganizationTopology(teams, equity, ""); err == nil {
		t.Fatal("expected second global Manager to be rejected")
	}
	equity.ManagerAgentID = "manager"
	equity.WorkerAgentIDs = []string{"macro-worker"}
	if err := validateOrganizationTopology(teams, equity, ""); err == nil {
		t.Fatal("expected Agent membership in two Teams to be rejected")
	}
}

func TestTeamValidationRejectsManagerAsOnlyWorker(t *testing.T) {
	ctx := context.Background()
	s, st, accts := newSkillInstallAuthServer(t, ctx)
	owner := createSkillInstallTestUser(t, ctx, accts, "team-owner-3", users.RoleUser)
	if err := st.SaveAgent(ctx, &store.AgentRecord{ID: "agt_only", UserID: owner.ID, Name: "Only"}); err != nil {
		t.Fatal(err)
	}
	_, err := s.validateTeam(ctx, owner.ID, teamWriteRequest{
		Name: "Invalid", ManagerAgentID: "agt_only", WorkerAgentIDs: []string{"agt_only"},
	})
	if err == nil {
		t.Fatal("expected manager/worker overlap to be rejected")
	}
}

func teamHandlerRequest(method, path, body string, ident auth.Identity, teamID string) *http.Request {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	if teamID != "" {
		req.SetPathValue("id", teamID)
	}
	return req.WithContext(auth.WithIdentity(req.Context(), ident))
}

func TestTeamRunGateIsSingleActivePerOwnerAndTeam(t *testing.T) {
	s := &Server{}
	if !s.tryAcquireTeamRun("usr_a", "team_a") {
		t.Fatal("first run should acquire")
	}
	if s.tryAcquireTeamRun("usr_a", "team_a") {
		t.Fatal("second run for same owner/team should be rejected")
	}
	if !s.tryAcquireTeamRun("usr_b", "team_a") {
		t.Fatal("different owner should have an independent gate")
	}
	s.releaseTeamRun("usr_a", "team_a")
	if !s.tryAcquireTeamRun("usr_a", "team_a") {
		t.Fatal("released run should be acquirable")
	}
	s.releaseTeamRun("usr_a", "team_a")
	s.releaseTeamRun("usr_b", "team_a")
}

func TestConcurrentTeamCreatesDoNotLoseSiblingWrite(t *testing.T) {
	ctx := context.Background()
	s, st, accts := newSkillInstallAuthServer(t, ctx)
	owner := createSkillInstallTestUser(t, ctx, accts, "team-concurrent-owner", users.RoleUser)
	for _, ag := range []store.AgentRecord{
		{ID: "agt_concurrent_manager", UserID: owner.ID, Name: "Manager"},
		{ID: "agt_concurrent_leader_a", UserID: owner.ID, Name: "Leader A"},
		{ID: "agt_concurrent_worker_a", UserID: owner.ID, Name: "Worker A"},
		{ID: "agt_concurrent_leader_b", UserID: owner.ID, Name: "Leader B"},
		{ID: "agt_concurrent_worker_b", UserID: owner.ID, Name: "Worker B"},
	} {
		rec := ag
		if err := st.SaveAgent(ctx, &rec); err != nil {
			t.Fatal(err)
		}
	}
	ident := auth.Identity{UserID: owner.ID, Role: users.RoleUser, AuthMethod: "session"}
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for index, name := range []string{"Concurrent A", "Concurrent B"} {
		index, name := index, name
		go func() {
			<-start
			suffix := []string{"a", "b"}[index]
			body, _ := json.Marshal(teamWriteRequest{
				Name: name, ManagerAgentID: "agt_concurrent_manager",
				LeaderAgentID:  "agt_concurrent_leader_" + suffix,
				WorkerAgentIDs: []string{"agt_concurrent_worker_" + suffix},
			})
			rr := httptest.NewRecorder()
			s.handleCreateTeam(rr, teamHandlerRequest(http.MethodPost, "/api/teams", string(body), ident, ""))
			results <- rr
		}()
	}
	close(start)
	for i := 0; i < 2; i++ {
		if rr := <-results; rr.Code != http.StatusCreated {
			t.Fatalf("concurrent create status=%d body=%s", rr.Code, rr.Body.String())
		}
	}
	teams, err := s.loadOwnedTeams(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(teams) != 2 {
		t.Fatalf("concurrent creates persisted %d teams, want 2: %#v", len(teams), teams)
	}
}

func TestLegacyTeamStreamFailsClosedForForeignMemberAndAgentKey(t *testing.T) {
	ctx := context.Background()
	s, st, accts := newSkillInstallAuthServer(t, ctx)
	owner := createSkillInstallTestUser(t, ctx, accts, "legacy-owner", users.RoleUser)
	other := createSkillInstallTestUser(t, ctx, accts, "legacy-other", users.RoleUser)
	if err := st.SaveAgent(ctx, &store.AgentRecord{ID: "agt_legacy_foreign", UserID: other.ID, Name: "Foreign"}); err != nil {
		t.Fatal(err)
	}
	body := `{"teamId":"legacy","message":"hello","members":[{"agentId":"agt_legacy_foreign"}]}`

	foreignRR := httptest.NewRecorder()
	s.handleTeamChatStream(foreignRR, teamHandlerRequest(http.MethodPost, "/api/chat/team/stream", body, auth.Identity{
		UserID: owner.ID, Role: users.RoleUser, AuthMethod: "session",
	}, ""))
	if foreignRR.Code != http.StatusNotFound {
		t.Fatalf("foreign legacy member status=%d body=%s", foreignRR.Code, foreignRR.Body.String())
	}

	agentKeyRR := httptest.NewRecorder()
	s.handleTeamChatStream(agentKeyRR, teamHandlerRequest(http.MethodPost, "/api/chat/team/stream", body, auth.Identity{
		UserID: owner.ID, Role: users.RoleUser, AuthMethod: "apikey", APIKeyType: users.APIKeyTypeAgent,
	}, ""))
	if agentKeyRR.Code != http.StatusForbidden {
		t.Fatalf("agent key legacy status=%d body=%s", agentKeyRR.Code, agentKeyRR.Body.String())
	}
}

func TestTeamStreamRejectsSlashContinuationMessages(t *testing.T) {
	if !teamMessageStartsSlashCommand("  /goal resume") {
		t.Fatal("leading slash command was not recognized")
	}
	if teamMessageStartsSlashCommand("analyze /api routes") {
		t.Fatal("slash in ordinary task text must remain allowed")
	}
}

func TestTeamAPIFailsClosedWhenGatewayMayHaveMultipleReplicas(t *testing.T) {
	t.Setenv("FASTCLAW_GATEWAY_REPLICAS", "2")
	ctx := context.Background()
	s, _, accts := newSkillInstallAuthServer(t, ctx)
	owner := createSkillInstallTestUser(t, ctx, accts, "team-multireplica-owner", users.RoleUser)
	rr := httptest.NewRecorder()
	s.handleListTeams(rr, teamHandlerRequest(http.MethodGet, "/api/teams", "", auth.Identity{
		UserID: owner.ID, Role: users.RoleUser, AuthMethod: "session",
	}, ""))
	if rr.Code != http.StatusServiceUnavailable || !bytes.Contains(rr.Body.Bytes(), []byte("agent_teams_single_replica_required")) {
		t.Fatalf("multi-replica status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestLightweightTeamsReplicaSettingIsFailClosed(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"", true}, {"1", true}, {"2", false}, {"10", false}, {"invalid", false}, {"0", false},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv("FASTCLAW_GATEWAY_REPLICAS", tc.value)
			if got := lightweightTeamsAvailable(); got != tc.want {
				t.Fatalf("lightweightTeamsAvailable()=%v want %v for %q", got, tc.want, tc.value)
			}
		})
	}
}

func TestLightweightTeamsPostgresRequiresExplicitSingleReplica(t *testing.T) {
	t.Setenv("FASTCLAW_STORAGE_TYPE", "postgres")
	t.Setenv("FASTCLAW_GATEWAY_REPLICAS", "")
	if lightweightTeamsAvailable() {
		t.Fatal("Postgres deployment without an explicit replica count must fail closed")
	}
	t.Setenv("FASTCLAW_GATEWAY_REPLICAS", "1")
	if !lightweightTeamsAvailable() {
		t.Fatal("explicit single-replica Postgres deployment should allow lightweight Teams")
	}
}

func TestTeamStreamProtocolErrorStillTerminatesWithDone(t *testing.T) {
	rr := httptest.NewRecorder()
	endTeamStreamWithError(rr, rr, "agt_manager", "unexpected continuation")
	body := rr.Body.String()
	errorAt := strings.Index(body, `"type":"error"`)
	doneAt := strings.Index(body, `"type":"done"`)
	if errorAt < 0 || doneAt <= errorAt {
		t.Fatalf("stream must emit error then terminal done, body=%q", body)
	}
}

func TestTeamMutationProtectsActiveWorkflowTopology(t *testing.T) {
	ctx := context.Background()
	s, st, accts := newSkillInstallAuthServer(t, ctx)
	owner := createSkillInstallTestUser(t, ctx, accts, "team-flow-guard-owner", users.RoleUser)
	for _, ag := range []store.AgentRecord{
		{ID: "guard_manager", UserID: owner.ID, Name: "Manager"},
		{ID: "guard_leader", UserID: owner.ID, Name: "Leader"},
		{ID: "guard_leader_2", UserID: owner.ID, Name: "Leader 2"},
		{ID: "guard_worker_a", UserID: owner.ID, Name: "Worker A"},
		{ID: "guard_worker_b", UserID: owner.ID, Name: "Worker B"},
	} {
		rec := ag
		if err := st.SaveAgent(ctx, &rec); err != nil {
			t.Fatal(err)
		}
	}
	ident := auth.Identity{UserID: owner.ID, Role: users.RoleUser, AuthMethod: "session"}
	createBody := `{"name":"Guarded Team","managerAgentId":"guard_manager","leaderAgentId":"guard_leader","workerAgentIds":["guard_worker_a","guard_worker_b"]}`
	createRR := httptest.NewRecorder()
	s.handleCreateTeam(createRR, teamHandlerRequest(http.MethodPost, "/api/teams", createBody, ident, ""))
	if createRR.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", createRR.Code, createRR.Body.String())
	}
	var created teamView
	if err := json.Unmarshal(createRR.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	event := func(key, eventType string) store.TeamTransitionEvent {
		return store.TeamTransitionEvent{ActorAgentID: "guard_leader", EventType: eventType, Payload: []byte(`{}`), Destination: "local", IdempotencyKey: key}
	}
	project := &store.TeamProjectRecord{ID: "guard-project", UserID: owner.ID, TeamID: created.ID, RequesterID: "guard_manager", Mode: "DAG", Goal: "ship"}
	if err := st.CreateTeamProject(ctx, project, event("guard:project", "project_created")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.TransitionTeamProject(ctx, store.TeamProjectTransition{
		UserID: owner.ID, ProjectID: project.ID, ExpectedStatus: "draft", ExpectedVersion: 1,
		NewStatus: "active", Event: event("guard:active", "project_active"),
	}); err != nil {
		t.Fatal(err)
	}
	task := &store.TeamTaskRecord{ID: "guard-task", UserID: owner.ID, ProjectID: project.ID, Specification: "work"}
	if err := st.CreateTeamTask(ctx, task, event("guard:task", "task_created")); err != nil {
		t.Fatal(err)
	}
	workerA := "guard_worker_a"
	for _, transition := range []store.TeamTaskTransition{
		{UserID: owner.ID, ProjectID: project.ID, TaskID: task.ID, ExpectedStatus: "pending", ExpectedVersion: 1, NewStatus: "ready", Event: event("guard:ready", "task_ready")},
		{UserID: owner.ID, ProjectID: project.ID, TaskID: task.ID, ExpectedStatus: "ready", ExpectedVersion: 2, NewStatus: "delegated", AssignedAgentID: &workerA, IncrementAttempt: true, Event: event("guard:delegated", "task_delegated")},
	} {
		if _, err := st.TransitionTeamTask(ctx, transition); err != nil {
			t.Fatal(err)
		}
	}
	update := func(body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		s.handleUpdateTeam(rr, teamHandlerRequest(http.MethodPut, "/api/teams/"+created.ID, body, ident, created.ID))
		return rr
	}
	changeLeader := `{"name":"Guarded Team","managerAgentId":"guard_manager","leaderAgentId":"guard_leader_2","workerAgentIds":["guard_worker_a","guard_worker_b"]}`
	if rr := update(changeLeader); rr.Code != http.StatusConflict {
		t.Fatalf("change leader status=%d body=%s", rr.Code, rr.Body.String())
	}
	removeAssigned := `{"name":"Guarded Team","managerAgentId":"guard_manager","leaderAgentId":"guard_leader","workerAgentIds":["guard_worker_b"]}`
	if rr := update(removeAssigned); rr.Code != http.StatusConflict {
		t.Fatalf("remove assigned Worker status=%d body=%s", rr.Code, rr.Body.String())
	}
	removeUnassigned := `{"name":"Guarded Team","managerAgentId":"guard_manager","leaderAgentId":"guard_leader","workerAgentIds":["guard_worker_a"]}`
	if rr := update(removeUnassigned); rr.Code != http.StatusOK {
		t.Fatalf("remove unassigned Worker status=%d body=%s", rr.Code, rr.Body.String())
	}
	deleteTeam := func() *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		s.handleDeleteTeam(rr, teamHandlerRequest(http.MethodDelete, "/api/teams/"+created.ID, "", ident, created.ID))
		return rr
	}
	if rr := deleteTeam(); rr.Code != http.StatusConflict || !bytes.Contains(rr.Body.Bytes(), []byte(`"projectId":"guard-project"`)) {
		t.Fatalf("delete active Team status=%d body=%s", rr.Code, rr.Body.String())
	}
	if _, err := st.TransitionTeamProject(ctx, store.TeamProjectTransition{
		UserID: owner.ID, ProjectID: project.ID, ExpectedStatus: "active", ExpectedVersion: 2,
		NewStatus: "cancelled", Event: event("guard:cancelled", "project_cancelled"),
	}); err != nil {
		t.Fatal(err)
	}
	if rr := deleteTeam(); rr.Code != http.StatusOK {
		t.Fatalf("delete terminal Team status=%d body=%s", rr.Code, rr.Body.String())
	}
}
