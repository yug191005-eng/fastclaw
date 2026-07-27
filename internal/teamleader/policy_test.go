package teamleader

import "testing"

func TestRuntimeParamsDefinesLeaderProtocolAndTrustedRoster(t *testing.T) {
	params := RuntimeParams(Context{
		TeamID: "team_1", TeamName: "Delivery", LeaderAgentID: "leader",
		LeaderName: "Delivery Lead", MaxDelegations: 4,
		Workers: []Worker{{AgentID: "researcher", Name: "Researcher"}, {AgentID: "builder", Name: "Builder"}},
	})
	if params["role"] != "team_leader" || params["protocolVersion"] != ProtocolVersion {
		t.Fatalf("unexpected leader contract: %#v", params)
	}
	if params["maxDelegations"] != 4 {
		t.Fatalf("maxDelegations=%#v", params["maxDelegations"])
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
