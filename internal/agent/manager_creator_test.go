package agent

import (
	"context"
	"testing"

	"github.com/fastclaw-ai/fastclaw/internal/auth"
	"github.com/fastclaw-ai/fastclaw/internal/bus"
	"github.com/fastclaw-ai/fastclaw/internal/creator"
	"github.com/fastclaw-ai/fastclaw/internal/users"
)

func TestDefaultAgentIgnoresAuxiliaryCreator(t *testing.T) {
	owner := "u_default"
	creatorID := creator.AgentID(owner)
	creatorAgent := &Agent{name: creatorID}
	regularA := &Agent{name: "agt_regular_a"}
	regularB := &Agent{name: "agt_regular_b"}

	tests := []struct {
		name   string
		agents map[string]*Agent
		want   string
	}{
		{name: "creator only", agents: map[string]*Agent{creatorID: creatorAgent}, want: creatorID},
		{name: "creator plus one regular", agents: map[string]*Agent{creatorID: creatorAgent, regularA.name: regularA}, want: regularA.name},
		{name: "creator plus multiple regular", agents: map[string]*Agent{creatorID: creatorAgent, regularA.name: regularA, regularB.name: regularB}, want: ""},
		{name: "one regular without creator", agents: map[string]*Agent{regularA.name: regularA}, want: regularA.name},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := &Manager{uid: owner, agents: tc.agents}
			m.recomputeDefaultAgent()
			got := ""
			if m.DefaultAgent() != nil {
				got = m.DefaultAgent().Name()
			}
			if got != tc.want {
				t.Fatalf("DefaultAgent=%q want %q", got, tc.want)
			}
		})
	}
}

func TestAPIKeyToolAccessSeparatesProvisioningFromIdentityAdmin(t *testing.T) {
	a := &Agent{ownerUserID: "u_owner"}
	msg := bus.InboundMessage{Channel: "api", UserID: "u_owner"}
	ctx := func(keyType string) context.Context {
		return auth.WithIdentity(context.Background(), auth.Identity{
			UserID: "u_owner", Role: users.RoleUser, AuthMethod: "apikey", APIKeyType: keyType,
		})
	}
	if a.callerHasAdminToolAccess(ctx(users.APIKeyTypeAgent), msg) || a.callerHasAdminToolAccess(ctx(users.APIKeyTypeUser), msg) {
		t.Fatal("non-admin API key received owner-only identity tool access")
	}
	if !a.callerHasAdminToolAccess(ctx(users.APIKeyTypeAdmin), msg) {
		t.Fatal("admin API key should retain owner-only identity tool access")
	}
	if a.callerCanCreateOwnedAgent(ctx(users.APIKeyTypeAgent), msg) {
		t.Fatal("type=agent key received create_agent access")
	}
	if !a.callerCanCreateOwnedAgent(ctx(users.APIKeyTypeUser), msg) {
		t.Fatal("type=user owner key should retain create_agent access")
	}
}
