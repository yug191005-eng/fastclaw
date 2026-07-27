package teamctx

import (
	"context"
	"testing"
)

func TestScopeEnforcesWorkerAllowlistAndDelegationBudget(t *testing.T) {
	scope := &Scope{
		UserID: "u1", TeamID: "team1", ManagerAgentID: "manager", LeaderAgentID: "leader",
		WorkerAgentIDs: map[string]struct{}{"worker": {}}, MaxDelegations: 1,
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
	if _, ok := scope.AllowDelegation("leader", "worker"); ok {
		t.Fatal("delegation budget was exceeded")
	}
	ctx := WithScope(context.Background(), scope)
	got, ok := FromContext(ctx)
	if !ok || got != scope {
		t.Fatalf("FromContext = %v, %v", got, ok)
	}
}
