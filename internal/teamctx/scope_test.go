package teamctx

import (
	"context"
	"testing"
)

func TestScopeEnforcesOrganizationalAllowlist(t *testing.T) {
	scope := &Scope{
		UserID: "u1", TeamID: "team1", ManagerAgentID: "manager", LeaderAgentID: "leader",
		WorkerAgentIDs: map[string]struct{}{"worker": {}},
	}
	if _, ok := scope.AllowDelegation("manager", "worker"); ok {
		t.Fatal("Manager bypassed Team Leader")
	}
	if role, ok := scope.AllowDelegation("manager", "leader"); !ok || role != "leader" {
		t.Fatalf("Manager→Leader = %q, %v", role, ok)
	}
	if role, ok := scope.AllowDelegation("leader", "worker"); !ok || role != "worker" {
		t.Fatalf("Leader→Worker = %q, %v", role, ok)
	}
	if role, ok := scope.AllowDelegation("leader", "worker"); !ok || role != "worker" {
		t.Fatal("substantive Worker re-delegation should not be blocked by a Team call counter")
	}
	ctx := WithScope(context.Background(), scope)
	got, ok := FromContext(ctx)
	if !ok || got != scope {
		t.Fatalf("FromContext = %v, %v", got, ok)
	}
}

func TestScopeAllowsMeaningfulLeaderReDelegation(t *testing.T) {
	scope := &Scope{
		ManagerAgentID: "manager", LeaderAgentID: "leader",
		WorkerAgentIDs: map[string]struct{}{"worker": {}},
	}
	for i := 0; i < 2; i++ {
		if role, ok := scope.AllowDelegation("manager", "leader"); !ok || role != "leader" {
			t.Fatalf("Manager→Leader call %d = %q, %v", i+1, role, ok)
		}
	}
	if _, ok := scope.AllowDelegation("manager", "worker"); ok {
		t.Fatal("Manager bypassed Leader")
	}
}
