package teamctx

import (
	"context"
	"testing"
)

func TestScopeEnforcesWorkerAllowlistAndDelegationBudget(t *testing.T) {
	scope := &Scope{
		UserID: "u1", TeamID: "team1", ManagerAgentID: "manager",
		WorkerAgentIDs: map[string]struct{}{"worker": {}}, MaxDelegations: 2,
	}
	if scope.AllowDelegation("other") {
		t.Fatal("non-member Worker was allowed")
	}
	if !scope.AllowDelegation("worker") || !scope.AllowDelegation("worker") {
		t.Fatal("allowed Worker did not receive its delegation budget")
	}
	if scope.AllowDelegation("worker") {
		t.Fatal("delegation budget was exceeded")
	}
	ctx := WithScope(context.Background(), scope)
	got, ok := FromContext(ctx)
	if !ok || got != scope {
		t.Fatalf("FromContext = %v, %v", got, ok)
	}
}
