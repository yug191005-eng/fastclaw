package creator

import (
	"context"
	"testing"

	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/users"
)

func creatorTestDB(t *testing.T) *store.DBStore {
	t.Helper()
	db, err := store.NewDBStore("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("NewDBStore: %v", err)
	}
	if err := db.Migrate(context.Background()); err != nil {
		db.Close()
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestEnsureCreatesOneQuotaExemptCreatorWithTemplates(t *testing.T) {
	db := creatorTestDB(t)
	ctx := context.Background()
	user := &store.UserRecord{ID: "u_creator", Username: "creator", Email: "creator@example.test", PasswordHash: "x", Role: users.RoleUser, Status: users.StatusActive, AgentQuota: 0}
	if err := db.CreateUser(ctx, user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	first, created, err := Ensure(ctx, db, user.ID)
	if err != nil {
		t.Fatalf("Ensure first: %v", err)
	}
	if !created || first.ID != AgentID(user.ID) || !IsCreatorRecord(first) {
		t.Fatalf("unexpected first result: created=%v record=%#v", created, first)
	}
	second, created, err := Ensure(ctx, db, user.ID)
	if err != nil {
		t.Fatalf("Ensure second: %v", err)
	}
	if created || second.ID != first.ID {
		t.Fatalf("Ensure is not idempotent: created=%v second=%#v", created, second)
	}

	if err := db.DeleteAgentFile(ctx, first.ID, user.ID, "SOUL.md"); err != nil {
		t.Fatalf("DeleteAgentFile: %v", err)
	}
	if err := db.SaveConfig(ctx, &store.ConfigRecord{Kind: store.KindSetting, AgentID: first.ID, Name: "agents.defaults", Enabled: true, Data: map[string]interface{}{"promptMode": "agent"}}); err != nil {
		t.Fatalf("replace defaults: %v", err)
	}
	first.IsPublic = true
	if err := db.SaveAgent(ctx, first); err != nil {
		t.Fatalf("make Creator public fixture: %v", err)
	}
	if _, created, err := Ensure(ctx, db, user.ID); err != nil || created {
		t.Fatalf("repair Ensure: created=%v err=%v", created, err)
	}
	if soul, err := db.GetAgentFileExact(ctx, first.ID, user.ID, "SOUL.md"); err != nil || len(soul) == 0 {
		t.Fatalf("SOUL.md was not repaired: len=%d err=%v", len(soul), err)
	}
	privateRec, err := db.GetAgent(ctx, first.ID)
	if err != nil || privateRec.IsPublic {
		t.Fatalf("Creator privacy was not repaired: rec=%#v err=%v", privateRec, err)
	}
	repaired, err := db.GetConfigByName(ctx, store.KindSetting, "", first.ID, "agents.defaults")
	if err != nil || repaired.Data["promptMode"] != "chatbot" {
		t.Fatalf("promptMode was not repaired: %#v err=%v", repaired, err)
	}
	agents, err := db.ListAgents(ctx, user.ID)
	if err != nil || len(agents) != 1 {
		t.Fatalf("agents=%#v err=%v", agents, err)
	}
	for _, name := range []string{"IDENTITY.md", "SOUL.md", "BOOTSTRAP.md", "AGENTS.md", "TOOLS.md"} {
		body, err := db.GetAgentFileExact(ctx, first.ID, user.ID, name)
		if err != nil || len(body) == 0 {
			t.Fatalf("missing %s: len=%d err=%v", name, len(body), err)
		}
	}
	defaults, err := db.GetConfigByName(ctx, store.KindSetting, "", first.ID, "agents.defaults")
	if err != nil || defaults.Data["promptMode"] != "chatbot" {
		t.Fatalf("creator defaults=%#v err=%v", defaults, err)
	}
}

func TestEnsureSkipsNonLoginUsers(t *testing.T) {
	db := creatorTestDB(t)
	ctx := context.Background()
	for _, role := range []string{users.RoleAppUser, users.RoleChannelUser} {
		id := "u_" + role
		if err := db.CreateUser(ctx, &store.UserRecord{ID: id, Username: id, Email: id + "@example.test", Role: role, Status: users.StatusActive, AgentQuota: -1}); err != nil {
			t.Fatalf("CreateUser(%s): %v", role, err)
		}
		rec, created, err := Ensure(ctx, db, id)
		if err != nil || created || rec != nil {
			t.Fatalf("Ensure(%s) = rec=%#v created=%v err=%v", role, rec, created, err)
		}
	}
}
