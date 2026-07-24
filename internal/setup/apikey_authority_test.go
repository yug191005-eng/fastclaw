package setup

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fastclaw-ai/fastclaw/internal/auth"
	"github.com/fastclaw-ai/fastclaw/internal/creator"
	"github.com/fastclaw-ai/fastclaw/internal/scope"
	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/users"
)

func TestCanIssueAPIKeyTypePreventsCredentialPrivilegeEscalation(t *testing.T) {
	tests := []struct {
		name      string
		identity  auth.Identity
		requested string
		want      bool
	}{
		{name: "session user may issue user key", identity: auth.Identity{AuthMethod: "session", Role: users.RoleUser}, requested: users.APIKeyTypeUser, want: true},
		{name: "agent key cannot issue agent key", identity: auth.Identity{AuthMethod: "apikey", APIKeyType: users.APIKeyTypeAgent}, requested: users.APIKeyTypeAgent, want: false},
		{name: "agent key cannot upgrade to user", identity: auth.Identity{AuthMethod: "apikey", APIKeyType: users.APIKeyTypeAgent}, requested: users.APIKeyTypeUser, want: false},
		{name: "user key cannot mint lower key", identity: auth.Identity{AuthMethod: "apikey", APIKeyType: users.APIKeyTypeUser}, requested: users.APIKeyTypeAgent, want: false},
		{name: "user key cannot upgrade to admin even on super admin account", identity: auth.Identity{AuthMethod: "apikey", APIKeyType: users.APIKeyTypeUser, Role: users.RoleSuperAdmin}, requested: users.APIKeyTypeAdmin, want: false},
		{name: "admin key may issue admin key", identity: auth.Identity{AuthMethod: "apikey", APIKeyType: users.APIKeyTypeAdmin, Role: users.RoleSuperAdmin}, requested: users.APIKeyTypeAdmin, want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := canIssueAPIKeyType(tc.identity, tc.requested); got != tc.want {
				t.Fatalf("canIssueAPIKeyType=%v want %v", got, tc.want)
			}
		})
	}

	if canManageAPIKeys(auth.Identity{AuthMethod: "apikey", APIKeyType: users.APIKeyTypeUser}) {
		t.Fatal("user-tier API key must not list/rotate/delete/set credentials")
	}
	if !canManageAPIKeys(auth.Identity{AuthMethod: "apikey", APIKeyType: users.APIKeyTypeAdmin}) {
		t.Fatal("admin-tier API key should retain credential management")
	}
}

func TestUserTierKeyOnSuperAdminAccountCannotMutateSystemScope(t *testing.T) {
	s := &Server{}
	request := func(keyType string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/providers", nil)
		return r.WithContext(auth.WithIdentity(r.Context(), auth.Identity{
			UserID: "u_admin", Role: users.RoleSuperAdmin, AuthMethod: "apikey", APIKeyType: keyType,
		}))
	}
	if s.authorizeScope(httptest.NewRecorder(), request(users.APIKeyTypeUser), scope.System, "", scopeWrite) {
		t.Fatal("user-tier key inherited super_admin account role for system write")
	}
	if !s.authorizeScope(httptest.NewRecorder(), request(users.APIKeyTypeAdmin), scope.System, "", scopeWrite) {
		t.Fatal("admin-tier key should authorize system write")
	}
	if sc, id := s.scopeForSave(request(users.APIKeyTypeUser)); sc != scope.User || id != "u_admin" {
		t.Fatalf("legacy config save escaped to %s/%s", sc, id)
	}
	if sc, id := s.scopeForSave(request(users.APIKeyTypeAdmin)); sc != scope.System || id != "" {
		t.Fatalf("admin key scope=%s/%s want system", sc, id)
	}
}

func TestAgentKeyCannotReachSiblingOrMutateBuiltinCreator(t *testing.T) {
	db, err := store.NewDBStore("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("NewDBStore: %v", err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	owner := &store.UserRecord{ID: "u_acl", Username: "acl", Email: "acl@example.test", PasswordHash: "x", Role: users.RoleUser, Status: users.StatusActive, AgentQuota: -1}
	if err := db.CreateUser(ctx, owner); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	for _, id := range []string{"agt_a", "agt_b"} {
		if err := db.SaveAgent(ctx, &store.AgentRecord{ID: id, UserID: owner.ID, Name: id}); err != nil {
			t.Fatalf("SaveAgent(%s): %v", id, err)
		}
	}
	creatorRec, _, err := creator.Ensure(ctx, db, owner.ID)
	if err != nil {
		t.Fatalf("Ensure Creator: %v", err)
	}
	s := &Server{dataStore: db}
	request := func(agentIDs ...string) *http.Request {
		r := httptest.NewRequest(http.MethodPut, "/api/agents/target", nil)
		return r.WithContext(auth.WithIdentity(r.Context(), auth.Identity{
			UserID: owner.ID, Role: users.RoleUser, AuthMethod: "apikey", APIKeyType: users.APIKeyTypeAgent, APIKeyAgents: agentIDs,
		}))
	}
	if rec := s.requireAgentOwner(httptest.NewRecorder(), request("agt_a"), "agt_b"); rec != nil {
		t.Fatal("agent key scoped to A reached sibling B")
	}
	if rec := s.requireAgentOwner(httptest.NewRecorder(), request("agt_a"), "agt_a"); rec == nil {
		t.Fatal("agent key could not reach its explicitly scoped Agent")
	}
	creatorReq := request(creatorRec.ID)
	if s.requireBuiltinAgentMutable(httptest.NewRecorder(), creatorReq, creatorRec) {
		t.Fatal("non-admin API key may mutate built-in Creator")
	}
	if s.authorizeScope(httptest.NewRecorder(), creatorReq, scope.Agent, creatorRec.ID, scopeWrite) {
		t.Fatal("non-admin API key may mutate Creator agent scope")
	}

	for name, call := range map[string]func(http.ResponseWriter, *http.Request){
		"owner list":        s.handleListAgents,
		"nested owner list": s.handleListUserAgents,
	} {
		rr := httptest.NewRecorder()
		req := request("agt_a")
		if name == "nested owner list" {
			req.SetPathValue("id", owner.ID)
		}
		call(rr, req)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "agt_a") || strings.Contains(rr.Body.String(), "agt_b") || strings.Contains(rr.Body.String(), creatorRec.ID) {
			t.Fatalf("%s leaked out-of-scope Agents: status=%d body=%s", name, rr.Code, rr.Body.String())
		}
	}

	publicReq := httptest.NewRequest(http.MethodPut, "/api/agents/"+creatorRec.ID, strings.NewReader(`{"isPublic":true}`))
	publicReq.SetPathValue("id", creatorRec.ID)
	publicReq = publicReq.WithContext(auth.WithIdentity(publicReq.Context(), auth.Identity{UserID: owner.ID, Role: users.RoleUser, AuthMethod: "session"}))
	publicRR := httptest.NewRecorder()
	s.handleUpdateAgent(publicRR, publicReq)
	if publicRR.Code != http.StatusBadRequest {
		t.Fatalf("Creator public update status=%d body=%s", publicRR.Code, publicRR.Body.String())
	}
	privateRec, err := db.GetAgent(ctx, creatorRec.ID)
	if err != nil || privateRec.IsPublic {
		t.Fatalf("Creator became public: rec=%#v err=%v", privateRec, err)
	}
}

func TestAgentMutationSurfacesEnforceACLAndBuiltinProtection(t *testing.T) {
	db, err := store.NewDBStore("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("NewDBStore: %v", err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	owner := &store.UserRecord{ID: "u_mutation", Username: "mutation", Email: "mutation@example.test", PasswordHash: "x", Role: users.RoleUser, Status: users.StatusActive, AgentQuota: -1}
	if err := db.CreateUser(ctx, owner); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	for _, id := range []string{"agt_allowed", "agt_sibling"} {
		if err := db.SaveAgent(ctx, &store.AgentRecord{ID: id, UserID: owner.ID, Name: id}); err != nil {
			t.Fatalf("SaveAgent(%s): %v", id, err)
		}
	}
	creatorRec, _, err := creator.Ensure(ctx, db, owner.ID)
	if err != nil {
		t.Fatalf("Ensure Creator: %v", err)
	}
	s := &Server{dataStore: db}
	request := func(target string, grants ...string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/agents/"+target+"/mutation", nil)
		r.SetPathValue("id", target)
		r.SetPathValue("name", "blocked.md")
		return r.WithContext(auth.WithIdentity(r.Context(), auth.Identity{
			UserID: owner.ID, Role: users.RoleUser, AuthMethod: "apikey", APIKeyType: users.APIKeyTypeAgent, APIKeyAgents: grants,
		}))
	}
	cases := []struct {
		name   string
		target string
		grants []string
	}{
		{name: "sibling ACL", target: "agt_sibling", grants: []string{"agt_allowed"}},
		{name: "builtin Creator", target: creatorRec.ID, grants: []string{creatorRec.ID}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertForbidden := func(surface string, call func(http.ResponseWriter, *http.Request)) {
				rr := httptest.NewRecorder()
				call(rr, request(tc.target, tc.grants...))
				if rr.Code != http.StatusForbidden {
					t.Fatalf("%s status=%d body=%s", surface, rr.Code, rr.Body.String())
				}
			}
			assertForbidden("knowledge upload", s.handleUploadAgentKnowledgeFile)
			assertForbidden("knowledge delete", s.handleDeleteAgentKnowledgeFile)
			assertForbidden("skill delete", s.handleDeleteAgentSkill)

			rr := httptest.NewRecorder()
			if s.authorizeSkillInstallTarget(rr, request(tc.target, tc.grants...), tc.target) || rr.Code != http.StatusForbidden {
				t.Fatalf("skill install allowed=%v status=%d body=%s", rr.Code == http.StatusOK, rr.Code, rr.Body.String())
			}
			rr = httptest.NewRecorder()
			if _, _, ok := s.resolveChannelBindingScope(rr, request(tc.target, tc.grants...), tc.target); ok || rr.Code != http.StatusForbidden {
				t.Fatalf("channel mutation allowed=%v status=%d body=%s", ok, rr.Code, rr.Body.String())
			}
		})
	}

	for _, keyType := range []string{users.APIKeyTypeAgent, users.APIKeyTypeUser} {
		for _, filename := range []string{"USER.md", "MEMORY.md"} {
			for _, method := range []string{http.MethodPut, http.MethodDelete} {
				var body *strings.Reader
				if method == http.MethodPut {
					body = strings.NewReader(`{"content":"poison"}`)
				} else {
					body = strings.NewReader("")
				}
				req := httptest.NewRequest(method, "/api/agents/"+creatorRec.ID+"/system-files/"+filename, body)
				req.SetPathValue("id", creatorRec.ID)
				req.SetPathValue("name", filename)
				req = req.WithContext(auth.WithIdentity(req.Context(), auth.Identity{
					UserID: owner.ID, Role: users.RoleUser, AuthMethod: "apikey", APIKeyType: keyType, APIKeyAgents: []string{creatorRec.ID},
				}))
				rr := httptest.NewRecorder()
				if method == http.MethodPut {
					s.handlePutAgentSystemFile(rr, req)
				} else {
					s.handleDeleteAgentSystemFile(rr, req)
				}
				if rr.Code != http.StatusForbidden {
					t.Fatalf("%s %s with %s key status=%d body=%s", method, filename, keyType, rr.Code, rr.Body.String())
				}
			}
		}
	}
}
