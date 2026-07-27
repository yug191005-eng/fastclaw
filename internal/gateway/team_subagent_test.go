package gateway

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/fastclaw-ai/fastclaw/internal/agent"
	agenttools "github.com/fastclaw-ai/fastclaw/internal/agent/tools"
	"github.com/fastclaw-ai/fastclaw/internal/bus"
	"github.com/fastclaw-ai/fastclaw/internal/config"
	"github.com/fastclaw-ai/fastclaw/internal/provider"
	"github.com/fastclaw-ai/fastclaw/internal/teamctx"
)

type teamTestProvider struct{}

func (teamTestProvider) Chat(context.Context, []provider.Message, []provider.Tool, string, int, float64) (*provider.Response, error) {
	return &provider.Response{Content: "worker result"}, nil
}

func (teamTestProvider) ChatStream(context.Context, []provider.Message, []provider.Tool, string, int, float64) (*provider.StreamReader, error) {
	ch := make(chan provider.StreamChunk, 1)
	ch <- provider.StreamChunk{Content: "worker result", Done: true}
	close(ch)
	return provider.NewStreamReader(ch), nil
}

func TestTeamSubAgentSpawnerEnforcesTrustedScope(t *testing.T) {
	t.Setenv("FASTCLAW_HOME", t.TempDir())
	resolved := []config.ResolvedAgent{
		{ID: "manager", UserID: "u1", DisplayName: "Manager", Model: "test/model", MaxTokens: 64, MaxToolIterations: 2},
		{ID: "leader", UserID: "u1", DisplayName: "Leader", Model: "test/model", MaxTokens: 64, MaxToolIterations: 2},
		{ID: "worker", UserID: "u1", DisplayName: "Worker", Model: "test/model", MaxTokens: 64, MaxToolIterations: 2},
	}
	mgr, err := agent.NewManager(resolved, teamTestProvider{}, bus.New(), agent.WithUserID("u1"))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	spawner := &teamSubAgentSpawner{agents: mgr, userID: "u1"}
	msg := bus.InboundMessage{UserID: "manager", Text: "do the work"}

	if _, err := spawner.SpawnSubAgent(context.Background(), "worker", msg); err == nil || !strings.Contains(err.Error(), "only available") {
		t.Fatalf("unscoped error = %v", err)
	}
	scope := &teamctx.Scope{
		UserID: "u1", TeamID: "team1", RoomID: "main",
		ManagerAgentID: "manager", LeaderAgentID: "leader",
		WorkerAgentIDs: map[string]struct{}{"worker": {}}, MaxDelegations: 3,
	}
	ctx := teamctx.WithScope(context.Background(), scope)
	if got, err := spawner.SpawnSubAgent(ctx, "leader", msg); err != nil || got != "worker result" {
		t.Fatalf("Manager→Leader result = %q, err=%v", got, err)
	}
	if _, err := spawner.SpawnSubAgent(ctx, "not-member", msg); err == nil || !strings.Contains(err.Error(), "not a Worker") {
		if err == nil || !strings.Contains(err.Error(), "outside") {
			t.Fatalf("non-member error = %v", err)
		}
	}
	msg.UserID = "leader"
	if got, err := spawner.SpawnSubAgent(ctx, "worker", msg); err != nil || got != "worker result" {
		t.Fatalf("Leader→Worker result = %q, err=%v", got, err)
	}
	msg.UserID = "worker"
	if _, err := spawner.SpawnSubAgent(ctx, "leader", msg); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("Worker delegation error = %v", err)
	}
}

func TestWireTeamSubagentsRegistersToolOnlyOnManagerAndLeader(t *testing.T) {
	t.Setenv("FASTCLAW_HOME", t.TempDir())
	resolved := []config.ResolvedAgent{
		{ID: "manager", UserID: "u1", DisplayName: "Manager", Model: "test/model", MaxTokens: 64},
		{ID: "leader", UserID: "u1", DisplayName: "Leader", Model: "test/model", MaxTokens: 64},
		{ID: "worker", UserID: "u1", DisplayName: "Worker", Model: "test/model", MaxTokens: 64},
	}
	mgr, err := agent.NewManager(resolved, teamTestProvider{}, bus.New(), agent.WithUserID("u1"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Teams: map[string]config.TeamEntry{
		"team1": {ManagerAgentID: "manager", LeaderAgentID: "leader", WorkerAgentIDs: []string{"worker"}},
	}}
	wireTeamSubagents(cfg, mgr, "u1")
	if !hasRegisteredTool(mgr.AgentByID("manager").RegisteredTools(), "spawn_subagent") {
		t.Fatal("Manager is missing spawn_subagent")
	}
	if !hasRegisteredTool(mgr.AgentByID("leader").RegisteredTools(), "spawn_subagent") {
		t.Fatal("Team Leader is missing spawn_subagent")
	}
	if hasRegisteredTool(mgr.AgentByID("worker").RegisteredTools(), "spawn_subagent") {
		t.Fatal("Worker unexpectedly received spawn_subagent")
	}
}

func hasRegisteredTool(tools []agenttools.ToolInfo, name string) bool {
	for _, tool := range tools {
		if tool.Name == name {
			return true
		}
	}
	return false
}

type orchestrationTestProvider struct {
	mu                 sync.Mutex
	managerCalls       int
	chatCalls          int
	leaderCalls        int
	workerCalls        int
	managerSawContract bool
	leaderSawContract  bool
	workerSawContract  bool
}

func (p *orchestrationTestProvider) Chat(_ context.Context, _ []provider.Message, _ []provider.Tool, _ string, _ int, _ float64) (*provider.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.chatCalls++
	switch p.chatCalls {
	case 1:
		p.leaderCalls++
		return &provider.Response{ToolCalls: []provider.ToolCall{{
			ID: "call_worker", Type: "function",
			Function: provider.FunctionCall{Name: "spawn_subagent", Arguments: `{"agentId":"worker","task":"analyze the risk"}`},
		}}}, nil
	case 2:
		p.workerCalls++
		return &provider.Response{Content: "worker analysis"}, nil
	default:
		p.leaderCalls++
		return &provider.Response{Content: "leader synthesis from worker"}, nil
	}
}

func (p *orchestrationTestProvider) ChatStream(_ context.Context, messages []provider.Message, _ []provider.Tool, model string, _ int, _ float64) (*provider.StreamReader, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	sawContract := false
	for _, message := range messages {
		if message.Role == "system" && strings.Contains(message.Content, "# Trusted AgentTeam Runtime Contract") {
			sawContract = true
		}
	}
	chunk := provider.StreamChunk{Done: true}
	if model == "test/manager" {
		p.managerSawContract = p.managerSawContract || sawContract
		p.managerCalls++
		if p.managerCalls == 1 {
			chunk.ToolCalls = []provider.ToolCall{{
				ID: "call_leader", Type: "function",
				Function: provider.FunctionCall{Name: "spawn_subagent", Arguments: `{"agentId":"leader","task":"deliver the release assessment"}`},
			}}
		} else {
			chunk.Content = "manager synthesis from leader"
		}
	} else if model == "test/leader" {
		p.leaderSawContract = p.leaderSawContract || sawContract
		p.leaderCalls++
		if p.leaderCalls == 1 {
			chunk.ToolCalls = []provider.ToolCall{{
				ID: "call_worker", Type: "function",
				Function: provider.FunctionCall{Name: "spawn_subagent", Arguments: `{"agentId":"worker","task":"analyze the risk"}`},
			}}
		} else {
			chunk.Content = "leader synthesis from worker"
		}
	} else {
		p.workerSawContract = p.workerSawContract || sawContract
		p.workerCalls++
		chunk.Content = "worker analysis"
	}
	ch := make(chan provider.StreamChunk, 1)
	ch <- chunk
	close(ch)
	return provider.NewStreamReader(ch), nil
}

func TestManagerLeaderWorkerCollaborationEndToEnd(t *testing.T) {
	t.Setenv("FASTCLAW_HOME", t.TempDir())
	prov := &orchestrationTestProvider{}
	resolved := []config.ResolvedAgent{
		{ID: "manager", UserID: "u1", DisplayName: "Manager", Model: "test/manager", MaxTokens: 128, MaxToolIterations: 4},
		{ID: "leader", UserID: "u1", DisplayName: "Leader", Model: "test/leader", MaxTokens: 128, MaxToolIterations: 4},
		{ID: "worker", UserID: "u1", DisplayName: "Worker", Model: "test/worker", MaxTokens: 128, MaxToolIterations: 2},
	}
	mgr, err := agent.NewManager(resolved, prov, bus.New(), agent.WithUserID("u1"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Teams: map[string]config.TeamEntry{
		"team1": {ManagerAgentID: "manager", LeaderAgentID: "leader", WorkerAgentIDs: []string{"worker"}, MaxDelegations: 3},
	}}
	wireTeamSubagents(cfg, mgr, "u1")
	scope := &teamctx.Scope{
		UserID: "u1", TeamID: "team1", RoomID: "main",
		ManagerAgentID: "manager", LeaderAgentID: "leader",
		WorkerAgentIDs: map[string]struct{}{"worker": {}}, MaxDelegations: 3,
		LeaderInstructions: "# Trusted AgentTeam Runtime Contract\n\nTeam Leader instructions",
	}
	events := make(chan agent.ChatEvent, 32)
	ctx := teamctx.WithScope(context.Background(), scope)
	ctx = agent.ContextWithRuntimeInstructions(ctx, "# Trusted AgentTeam Runtime Contract\n\nManager instructions")
	ctx = agent.ContextWithStream(ctx, events, nil, nil, "", "", "")
	result := mgr.AgentByID("manager").HandleWebChatStream(ctx, "team-session", "", "u1", "assess the release", nil, map[string]any{
		"agentTeam": map[string]any{"workers": []string{"worker"}},
	}, nil)
	if result != "manager synthesis from leader" {
		t.Fatalf("result = %q", result)
	}
	prov.mu.Lock()
	managerCalls, leaderCalls, workerCalls := prov.managerCalls, prov.leaderCalls, prov.workerCalls
	managerSawContract, leaderSawContract, workerSawContract := prov.managerSawContract, prov.leaderSawContract, prov.workerSawContract
	prov.mu.Unlock()
	if managerCalls != 2 || leaderCalls != 2 || workerCalls != 1 {
		t.Fatalf("provider calls manager=%d leader=%d worker=%d", managerCalls, leaderCalls, workerCalls)
	}
	if !managerSawContract || !leaderSawContract || workerSawContract {
		t.Fatalf("trusted contracts manager=%v leader=%v worker=%v", managerSawContract, leaderSawContract, workerSawContract)
	}
	seen := map[string]bool{}
	drain := true
	for drain {
		select {
		case event := <-events:
			seen[event.Type] = true
		default:
			drain = false
		}
	}
	for _, eventType := range []string{
		"team_leader_started", "team_leader_completed",
		"team_worker_started", "team_worker_completed",
		"tool_call", "tool_result", "content", "done",
	} {
		if !seen[eventType] {
			t.Errorf("missing event %q; saw %#v", eventType, seen)
		}
	}
}
