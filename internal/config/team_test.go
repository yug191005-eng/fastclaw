package config

import (
	"reflect"
	"testing"
)

func TestTeamEntryNormalizesNativeAndLegacyShapes(t *testing.T) {
	t.Run("three-level", func(t *testing.T) {
		team := TeamEntry{ManagerAgentID: "manager", LeaderAgentID: "leader", WorkerAgentIDs: []string{"worker"}}
		if got := team.LeaderID(); got != "leader" {
			t.Fatalf("LeaderID = %q", got)
		}
		if got := team.ManagerID(); got != "manager" {
			t.Fatalf("ManagerID = %q", got)
		}
		if got := team.MemberIDs(); !reflect.DeepEqual(got, []string{"manager", "leader", "worker"}) {
			t.Fatalf("MemberIDs = %#v", got)
		}
	})
	t.Run("native", func(t *testing.T) {
		team := TeamEntry{ManagerAgentID: "manager", WorkerAgentIDs: []string{"worker-a", "worker-b"}}
		if got := team.ManagerID(); got != "manager" {
			t.Fatalf("ManagerID = %q", got)
		}
		if got := team.LeaderID(); got != "manager" {
			t.Fatalf("legacy LeaderID = %q", got)
		}
		if got := team.WorkerIDs(); !reflect.DeepEqual(got, []string{"worker-a", "worker-b"}) {
			t.Fatalf("WorkerIDs = %#v", got)
		}
	})
	t.Run("legacy", func(t *testing.T) {
		team := TeamEntry{Agents: []string{"manager", "worker-a", "manager", "worker-b"}, DefaultAgent: "manager"}
		if got := team.ManagerID(); got != "manager" {
			t.Fatalf("ManagerID = %q", got)
		}
		if got := team.MemberIDs(); !reflect.DeepEqual(got, []string{"manager", "worker-a", "worker-b"}) {
			t.Fatalf("MemberIDs = %#v", got)
		}
	})
}
