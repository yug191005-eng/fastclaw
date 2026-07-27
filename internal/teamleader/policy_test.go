package teamleader

import "testing"

func TestRuntimeParamsDefinesLeaderProtocolAndTrustedRoster(t *testing.T) {
	params := RuntimeParams(Context{
		TeamID: "team_1", TeamName: "Delivery", LeaderAgentID: "leader",
		LeaderName: "Delivery Lead",
		Workers:    []Worker{{AgentID: "researcher", Name: "Researcher"}, {AgentID: "builder", Name: "Builder"}},
	})
	if params["role"] != "team_leader" || params["protocolVersion"] != ProtocolVersion {
		t.Fatalf("unexpected leader contract: %#v", params)
	}
	if _, exists := params["maxDelegations"]; exists {
		t.Fatal("Team policy should not expose an invocation counter")
	}
	workers, ok := params["workers"].([]map[string]string)
	if !ok || len(workers) != 2 || workers[0]["agentId"] != "researcher" {
		t.Fatalf("workers=%#v", params["workers"])
	}
	protocol, ok := params["leadershipProtocol"].([]string)
	if !ok || len(protocol) < 5 {
		t.Fatalf("leadershipProtocol=%#v", params["leadershipProtocol"])
	}
}
