package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/fastclaw-ai/fastclaw/internal/agent"
	"github.com/fastclaw-ai/fastclaw/internal/auth"
	"github.com/fastclaw-ai/fastclaw/internal/bus"
	"github.com/fastclaw-ai/fastclaw/internal/config"
	"github.com/fastclaw-ai/fastclaw/internal/creator"
	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/users"
)

func testAPIManager(t *testing.T, ids ...string) *agent.Manager {
	t.Helper()
	home := t.TempDir()
	t.Setenv("FASTCLAW_HOME", home)
	resolved := make([]config.ResolvedAgent, 0, len(ids))
	for _, id := range ids {
		resolved = append(resolved, config.ResolvedAgent{ID: id, UserID: "u_api", DisplayName: id, Home: filepath.Join(home, id)})
	}
	mgr, err := agent.NewManager(resolved, nil, bus.New(), agent.WithUserID("u_api"))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	return mgr
}

func TestResolveAgentExplicitIDNeverFallsBack(t *testing.T) {
	mgr := testAPIManager(t, "agt_a")
	space := &UserSpaceView{UserID: "u_api", Agents: mgr}
	if got := resolveAgent(space, "agt_missing"); got != nil {
		t.Fatalf("explicit missing ID fell back to %q", got.Name())
	}
	if got := resolveAgent(space, "agt_a"); got == nil || got.Name() != "agt_a" {
		t.Fatalf("explicit existing ID = %#v", got)
	}
}

func TestResolveAgentWithoutIDRequiresDeterministicDefault(t *testing.T) {
	one := &UserSpaceView{UserID: "u_api", Agents: testAPIManager(t, "agt_a")}
	if got := resolveAgent(one, ""); got == nil || got.Name() != "agt_a" {
		t.Fatalf("single default = %#v", got)
	}
	many := &UserSpaceView{UserID: "u_api", Agents: testAPIManager(t, "agt_a", "agt_b")}
	if got := resolveAgent(many, ""); got != nil {
		t.Fatalf("multiple Agents should require explicit ID, got %q", got.Name())
	}
}

type staleInjectResolver struct {
	space *UserSpaceView
	home  string
	bus   *bus.MessageBus
}

func (r *staleInjectResolver) UserSpaceFor(string) (*UserSpaceView, error) { return r.space, nil }
func (r *staleInjectResolver) LocalAgentManager() *agent.Manager           { return r.space.Agents }
func (r *staleInjectResolver) IsCloudMode() bool                           { return true }
func (r *staleInjectResolver) EnsureAgent(_ context.Context, userID, agentID string) error {
	return r.space.Agents.AddAgent(config.ResolvedAgent{
		ID: agentID, UserID: userID, DisplayName: agentID, Home: filepath.Join(r.home, agentID),
	}, nil, r.bus)
}

func TestRefreshAuthorizedAgentsRepairsStaleCreatorOnlyCache(t *testing.T) {
	ownerID := "u_api"
	creatorID := creator.AgentID(ownerID)
	mgr := testAPIManager(t, creatorID)
	space := &UserSpaceView{UserID: ownerID, Agents: mgr}
	resolver := &staleInjectResolver{space: space, home: t.TempDir(), bus: bus.New()}
	s := &Server{resolver: resolver}
	ident := auth.Identity{
		UserID: ownerID, Role: users.RoleUser, AuthMethod: "apikey", APIKeyType: users.APIKeyTypeUser,
		APIKeyAgents: []string{creatorID, "agt_new"},
	}

	s.refreshAuthorizedAgents(context.Background(), space, ident)
	if space.Agents.AgentByID("agt_new") == nil {
		t.Fatal("freshly authorized Agent was not injected into stale cache")
	}
	if def := space.Agents.DefaultAgent(); def == nil || def.Name() != "agt_new" {
		t.Fatalf("default after reconcile = %#v, want agt_new", def)
	}
	listed := buildAgentList(space, ident)
	if len(listed) != 2 {
		t.Fatalf("reconciled list length=%d want 2: %#v", len(listed), listed)
	}
}

func TestHandleListAgentsRepairsStaleSessionCache(t *testing.T) {
	ctx := context.Background()
	db, err := store.NewDBStore("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("NewDBStore: %v", err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	owner := &store.UserRecord{ID: "u_api", Username: "session-owner", Email: "session-owner@example.test", PasswordHash: "x", Role: users.RoleUser, Status: users.StatusActive, AgentQuota: -1}
	if err := db.CreateUser(ctx, owner); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	creatorRec, _, err := creator.Ensure(ctx, db, owner.ID)
	if err != nil {
		t.Fatalf("Ensure Creator: %v", err)
	}
	if err := db.SaveAgent(ctx, &store.AgentRecord{ID: "agt_session_new", UserID: owner.ID, Name: "Session New"}); err != nil {
		t.Fatalf("SaveAgent: %v", err)
	}
	authResolver, err := auth.NewResolver(db)
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}
	mgr := testAPIManager(t, creatorRec.ID)
	space := &UserSpaceView{UserID: owner.ID, Agents: mgr}
	resolver := &staleInjectResolver{space: space, home: t.TempDir(), bus: bus.New()}
	s := &Server{resolver: resolver, authResolver: authResolver}
	ident := auth.Identity{UserID: owner.ID, Role: users.RoleUser, AuthMethod: "session"}
	req := httptest.NewRequest(http.MethodGet, "/v1/agents", nil)
	req = req.WithContext(auth.WithIdentity(req.Context(), ident))
	rr := httptest.NewRecorder()

	s.HandleListAgents(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if space.Agents.AgentByID("agt_session_new") == nil {
		t.Fatal("session request did not inject freshly owned Agent")
	}
	if got := len(buildAgentList(space, ident)); got != 2 {
		t.Fatalf("listed %d Agents, want 2", got)
	}
}
