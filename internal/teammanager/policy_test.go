package teammanager

import "testing"

func TestRuntimeParamsPreserveManagerLeaderBoundary(t *testing.T) {
	params := RuntimeParams(Context{
		TeamID: "team-1", TeamName: "Delivery",
		ManagerID: "manager", ManagerName: "Chief",
		LeaderID: "leader", LeaderName: "Tech Lead",
	})
	if params["role"] != "manager" {
		t.Fatalf("role = %#v", params["role"])
	}
	leader, ok := params["teamLeader"].(map[string]string)
	if !ok || leader["agentId"] != "leader" {
		t.Fatalf("teamLeader = %#v", params["teamLeader"])
	}
	if _, exists := params["workerDelegationBudget"]; exists {
		t.Fatal("Team policy should not expose an invocation counter")
	}
}
