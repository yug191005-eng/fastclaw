package api

import (
	"context"
	"testing"

	"github.com/fastclaw-ai/fastclaw/internal/auth"
	"github.com/fastclaw-ai/fastclaw/internal/bus"
	"github.com/fastclaw-ai/fastclaw/internal/creator"
	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/users"
)

func TestResolveWebSocketAgentSpaceRefreshesACLAndStaleCachePerFrame(t *testing.T) {
	ctx := context.Background()
	db, err := store.NewDBStore("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("NewDBStore: %v", err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	owner := &store.UserRecord{
		ID: "u_api", Username: "ws-owner", Email: "ws-owner@example.test", PasswordHash: "x",
		Role: users.RoleUser, Status: users.StatusActive, AgentQuota: -1,
	}
	if err := db.CreateUser(ctx, owner); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	creatorRec, _, err := creator.Ensure(ctx, db, owner.ID)
	if err != nil {
		t.Fatalf("Ensure Creator: %v", err)
	}
	keys, err := users.NewAPIKeys(db)
	if err != nil {
		t.Fatalf("NewAPIKeys: %v", err)
	}
	_, token, err := keys.Create(ctx, owner.ID, "ws-user", users.APIKeyTypeUser, nil)
	if err != nil {
		t.Fatalf("Create API key: %v", err)
	}
	authResolver, err := auth.NewResolver(db)
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}

	mgr := testAPIManager(t, creatorRec.ID)
	space := &UserSpaceView{UserID: owner.ID, Agents: mgr}
	resolver := &staleInjectResolver{space: space, home: t.TempDir(), bus: bus.New()}
	s := &Server{resolver: resolver, authResolver: authResolver}

	_, first, err := s.resolveWebSocketAgentSpace(ctx, token)
	if err != nil {
		t.Fatalf("first frame: %v", err)
	}
	if first.CanAccessAgent("agt_new") {
		t.Fatal("pre-create WebSocket identity unexpectedly saw future Agent")
	}

	if err := db.SaveAgent(ctx, &store.AgentRecord{ID: "agt_new", UserID: owner.ID, Name: "New Agent"}); err != nil {
		t.Fatalf("SaveAgent: %v", err)
	}
	refreshedSpace, fresh, err := s.resolveWebSocketAgentSpace(ctx, token)
	if err != nil {
		t.Fatalf("next frame: %v", err)
	}
	if !fresh.CanAccessAgent("agt_new") {
		t.Fatal("next WebSocket frame reused stale API-key ACL")
	}
	if refreshedSpace.Agents.AgentByID("agt_new") == nil {
		t.Fatal("next WebSocket frame did not repair stale UserSpace cache")
	}
	listed := buildAgentList(refreshedSpace, fresh)
	if len(listed) != 2 {
		t.Fatalf("agents.list length=%d want 2: %#v", len(listed), listed)
	}
}
