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
		UserID: "u1", TeamID: "team1", RoomID: "main", ManagerAgentID: "manager",
		WorkerAgentIDs: map[string]struct{}{"worker": {}}, MaxDelegations: 2,
	}
	ctx := teamctx.WithScope(context.Background(), scope)
	if got, err := spawner.SpawnSubAgent(ctx, "worker", msg); err != nil || got != "worker result" {
		t.Fatalf("allowed result = %q, err=%v", got, err)
	}
	if _, err := spawner.SpawnSubAgent(ctx, "not-member", msg); err == nil || !strings.Contains(err.Error(), "not a Worker") {
		t.Fatalf("non-member error = %v", err)
	}
	msg.UserID = "worker"
	if _, err := spawner.SpawnSubAgent(ctx, "worker", msg); err == nil || !strings.Contains(err.Error(), "only this team's Manager") {
		t.Fatalf("nested delegation error = %v", err)
	}
}

func TestWireTeamSubagentsRegistersToolOnlyOnManagers(t *testing.T) {
	t.Setenv("FASTCLAW_HOME", t.TempDir())
	resolved := []config.ResolvedAgent{
		{ID: "manager", UserID: "u1", DisplayName: "Manager", Model: "test/model", MaxTokens: 64},
		{ID: "worker", UserID: "u1", DisplayName: "Worker", Model: "test/model", MaxTokens: 64},
	}
	mgr, err := agent.NewManager(resolved, teamTestProvider{}, bus.New(), agent.WithUserID("u1"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Teams: map[string]config.TeamEntry{
		"team1": {ManagerAgentID: "manager", WorkerAgentIDs: []string{"worker"}},
	}}
	wireTeamSubagents(cfg, mgr, "u1")
	if !hasRegisteredTool(mgr.AgentByID("manager").RegisteredTools(), "spawn_subagent") {
		t.Fatal("Manager is missing spawn_subagent")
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
	mu           sync.Mutex
	managerCalls int
	workerCalls  int
}

func (p *orchestrationTestProvider) Chat(_ context.Context, _ []provider.Message, _ []provider.Tool, model string, _ int, _ float64) (*provider.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if model == "test/worker" {
		p.workerCalls++
		return &provider.Response{Content: "worker analysis"}, nil
	}
	return &provider.Response{Content: "manager fallback"}, nil
}

func (p *orchestrationTestProvider) ChatStream(_ context.Context, _ []provider.Message, _ []provider.Tool, model string, _ int, _ float64) (*provider.StreamReader, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	chunk := provider.StreamChunk{Done: true}
	if model == "test/manager" {
		p.managerCalls++
		if p.managerCalls == 1 {
			chunk.ToolCalls = []provider.ToolCall{{
				ID: "call_worker", Type: "function",
				Function: provider.FunctionCall{Name: "spawn_subagent", Arguments: `{"agentId":"worker","task":"analyze the risk"}`},
			}}
		} else {
			chunk.Content = "manager synthesis from worker"
		}
	} else {
		p.workerCalls++
		chunk.Content = "worker analysis"
	}
	ch := make(chan provider.StreamChunk, 1)
	ch <- chunk
	close(ch)
	return provider.NewStreamReader(ch), nil
}

func TestManagerWorkerCollaborationEndToEnd(t *testing.T) {
	t.Setenv("FASTCLAW_HOME", t.TempDir())
	prov := &orchestrationTestProvider{}
	resolved := []config.ResolvedAgent{
		{ID: "manager", UserID: "u1", DisplayName: "Manager", Model: "test/manager", MaxTokens: 128, MaxToolIterations: 4},
		{ID: "worker", UserID: "u1", DisplayName: "Worker", Model: "test/worker", MaxTokens: 128, MaxToolIterations: 2},
	}
	mgr, err := agent.NewManager(resolved, prov, bus.New(), agent.WithUserID("u1"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Teams: map[string]config.TeamEntry{
		"team1": {ManagerAgentID: "manager", WorkerAgentIDs: []string{"worker"}, MaxDelegations: 2},
	}}
	wireTeamSubagents(cfg, mgr, "u1")
	scope := &teamctx.Scope{
		UserID: "u1", TeamID: "team1", RoomID: "main", ManagerAgentID: "manager",
		WorkerAgentIDs: map[string]struct{}{"worker": {}}, MaxDelegations: 2,
	}
	events := make(chan agent.ChatEvent, 32)
	ctx := teamctx.WithScope(context.Background(), scope)
	ctx = agent.ContextWithStream(ctx, events, nil, nil, "", "", "")
	result := mgr.AgentByID("manager").HandleWebChatStream(ctx, "team-session", "", "u1", "assess the release", nil, map[string]any{
		"agentTeam": map[string]any{"workers": []string{"worker"}},
	}, nil)
	if result != "manager synthesis from worker" {
		t.Fatalf("result = %q", result)
	}
	prov.mu.Lock()
	managerCalls, workerCalls := prov.managerCalls, prov.workerCalls
	prov.mu.Unlock()
	if managerCalls != 2 || workerCalls != 1 {
		t.Fatalf("provider calls manager=%d worker=%d", managerCalls, workerCalls)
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
	for _, eventType := range []string{"team_worker_started", "team_worker_completed", "tool_call", "tool_result", "content", "done"} {
		if !seen[eventType] {
			t.Errorf("missing event %q; saw %#v", eventType, seen)
		}
	}
}
