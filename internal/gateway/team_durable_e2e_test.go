package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fastclaw-ai/fastclaw/internal/agent"
	"github.com/fastclaw-ai/fastclaw/internal/bus"
	"github.com/fastclaw-ai/fastclaw/internal/config"
	"github.com/fastclaw-ai/fastclaw/internal/provider"
	"github.com/fastclaw-ai/fastclaw/internal/session"
	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/teamctx"
	"github.com/fastclaw-ai/fastclaw/internal/teamflow"
)

type durableE2EProvider struct {
	mu                     sync.Mutex
	db                     *store.DBStore
	userID                 string
	projectID              string
	rootTaskID             string
	childTaskID            string
	revisionSawFirstResult bool
	calls                  map[string]int
}

func durableToolCall(id, name string, args map[string]any) *provider.Response {
	payload, _ := json.Marshal(args)
	return &provider.Response{ToolCalls: []provider.ToolCall{{
		ID: id, Type: "function", Function: provider.FunctionCall{Name: name, Arguments: string(payload)},
	}}}
}

func hasMessageText(messages []provider.Message, text string) bool {
	for _, message := range messages {
		if strings.Contains(message.Content, text) {
			return true
		}
	}
	return false
}

func (p *durableE2EProvider) Chat(ctx context.Context, messages []provider.Message, tools []provider.Tool, model string, _ int, _ float64) (*provider.Response, error) {
	return p.respond(ctx, messages, tools, model)
}

func (p *durableE2EProvider) ChatStream(ctx context.Context, messages []provider.Message, tools []provider.Tool, model string, maxTokens int, temperature float64) (*provider.StreamReader, error) {
	response, err := p.respond(ctx, messages, tools, model)
	if err != nil {
		return nil, err
	}
	ch := make(chan provider.StreamChunk, 1)
	ch <- provider.StreamChunk{Content: response.Content, ToolCalls: response.ToolCalls, Done: true}
	close(ch)
	return provider.NewStreamReader(ch), nil
}

func (p *durableE2EProvider) respond(ctx context.Context, messages []provider.Message, tools []provider.Tool, model string) (*provider.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls[model]++
	switch model {
	case "test/manager":
		return p.managerResponse(ctx)
	case "test/leader":
		return p.leaderResponse(ctx)
	case "test/worker":
		return p.workerResponse(ctx, messages)
	default:
		return nil, fmt.Errorf("unexpected model %q", model)
	}
}

func (p *durableE2EProvider) managerResponse(ctx context.Context) (*provider.Response, error) {
	project, err := p.db.GetTeamProject(ctx, p.userID, p.projectID)
	if errors.Is(err, store.ErrNotFound) {
		return durableToolCall("manager-create-project", "project_flow", map[string]any{
			"action": "create", "projectId": "release", "mode": teamflow.ModeDAG,
			"goal": "ship a reviewed release", "acceptanceCriteria": "both tasks accepted",
		}), nil
	}
	if err != nil {
		return nil, err
	}
	if project.Status == teamflow.ProjectDraft {
		return durableToolCall("manager-activate-project", "project_flow", map[string]any{
			"action": "transition", "projectId": project.ID,
			"targetStatus": teamflow.ProjectActive, "expectedVersion": project.Version,
		}), nil
	}
	if project.Status == teamflow.ProjectCompleted {
		return &provider.Response{Content: "durable project completed"}, nil
	}
	tasks, err := p.db.ListTeamTasks(ctx, p.userID, p.projectID)
	if err != nil {
		return nil, err
	}
	if len(tasks) == 0 {
		return durableToolCall("manager-plan-with-leader", "spawn_subagent", map[string]any{
			"agentId": "leader", "task": "plan the durable release DAG and promote its root task",
		}), nil
	}
	allAccepted := true
	for _, task := range tasks {
		allAccepted = allAccepted && task.Status == teamflow.TaskAccepted
	}
	if allAccepted {
		return durableToolCall("manager-complete-project", "project_flow", map[string]any{
			"action": "transition", "projectId": project.ID,
			"targetStatus": teamflow.ProjectCompleted, "expectedVersion": project.Version,
		}), nil
	}
	return &provider.Response{Content: "durable project is active"}, nil
}

func (p *durableE2EProvider) leaderResponse(ctx context.Context) (*provider.Response, error) {
	tasks, err := p.db.ListTeamTasks(ctx, p.userID, p.projectID)
	if err != nil {
		return nil, err
	}
	if len(tasks) == 0 {
		return durableToolCall("leader-create-root", "task_flow", map[string]any{
			"action": "create", "projectId": p.projectID, "taskId": "root",
			"specification": "prepare release evidence",
		}), nil
	}
	if len(tasks) == 1 {
		return durableToolCall("leader-create-child", "task_flow", map[string]any{
			"action": "create", "projectId": p.projectID, "taskId": "child",
			"specification": "publish the reviewed release",
		}), nil
	}
	dependencies, err := p.db.ListTeamTaskDependencies(ctx, p.userID, p.projectID)
	if err != nil {
		return nil, err
	}
	if len(dependencies) == 0 {
		return durableToolCall("leader-link-child", "task_flow", map[string]any{
			"action": "set_dependencies", "projectId": p.projectID,
			"taskId": p.childTaskID, "dependencyIds": []string{p.rootTaskID},
		}), nil
	}
	var root, child *store.TeamTaskRecord
	for i := range tasks {
		switch tasks[i].ID {
		case p.rootTaskID:
			root = &tasks[i]
		case p.childTaskID:
			child = &tasks[i]
		}
	}
	if root == nil || child == nil {
		return nil, errors.New("durable E2E tasks missing")
	}
	if root.Status == teamflow.TaskPending {
		return durableToolCall("leader-promote-root", "task_flow", map[string]any{
			"action": "promote_ready", "projectId": p.projectID,
		}), nil
	}
	for _, task := range []*store.TeamTaskRecord{root, child} {
		if task.Status == teamflow.TaskReady {
			return durableToolCall("leader-delegate-"+task.ID, "task_flow", map[string]any{
				"action": "transition", "projectId": p.projectID, "taskId": task.ID,
				"targetStatus": teamflow.TaskDelegated, "assignedAgentId": "worker",
				"expectedVersion": task.Version,
			}), nil
		}
		if task.Status == teamflow.TaskSubmitted {
			if task.ID == p.rootTaskID && task.Attempt == 1 {
				return durableToolCall("leader-revise-root", "task_flow", map[string]any{
					"action": "transition", "projectId": p.projectID, "taskId": task.ID,
					"targetStatus": teamflow.TaskRevision, "assignedAgentId": "worker",
					"revisionFeedback": "add signed verification evidence", "expectedVersion": task.Version,
				}), nil
			}
			return durableToolCall("leader-accept-"+task.ID, "task_flow", map[string]any{
				"action": "transition", "projectId": p.projectID, "taskId": task.ID,
				"targetStatus": teamflow.TaskAccepted, "expectedVersion": task.Version,
			}), nil
		}
	}
	return &provider.Response{Content: "leader durable action complete"}, nil
}

func (p *durableE2EProvider) workerResponse(ctx context.Context, messages []provider.Message) (*provider.Response, error) {
	tasks, err := p.db.ListTeamTasks(ctx, p.userID, p.projectID)
	if err != nil {
		return nil, err
	}
	var task *store.TeamTaskRecord
	for i := range tasks {
		if tasks[i].AssignedAgentID == "worker" && (tasks[i].Status == teamflow.TaskDelegated || tasks[i].Status == teamflow.TaskRevision || tasks[i].Status == teamflow.TaskRunning) {
			task = &tasks[i]
			break
		}
	}
	if task == nil {
		return &provider.Response{Content: "worker durable action complete"}, nil
	}
	if task.Status == teamflow.TaskRevision {
		p.revisionSawFirstResult = hasMessageText(messages, "first root result")
	}
	if task.Status == teamflow.TaskDelegated || task.Status == teamflow.TaskRevision {
		return durableToolCall("worker-start-"+task.ID+fmt.Sprint(task.Attempt), "task_flow", map[string]any{
			"action": "transition", "projectId": p.projectID, "taskId": task.ID,
			"targetStatus": teamflow.TaskRunning, "expectedVersion": task.Version,
		}), nil
	}
	result := "child release published"
	if task.ID == p.rootTaskID {
		if task.Attempt == 1 {
			result = "first root result"
		} else {
			result = "revised root result with signed verification evidence"
		}
	}
	return durableToolCall("worker-submit-"+task.ID+fmt.Sprint(task.Attempt), "task_flow", map[string]any{
		"action": "transition", "projectId": p.projectID, "taskId": task.ID,
		"targetStatus": teamflow.TaskSubmitted, "result": result, "expectedVersion": task.Version,
	}), nil
}

func drainDurableOutbox(t *testing.T, dispatcher *TeamOutboxDispatcher, db *store.DBStore, userID string) {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < 100; i++ {
		pending, err := db.ListTeamOutbox(ctx, userID, "pending", 1000)
		if err != nil {
			t.Fatal(err)
		}
		processing, err := db.ListTeamOutbox(ctx, userID, "processing", 1000)
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == 0 && len(processing) == 0 {
			return
		}
		dispatcher.processNext(ctx)
	}
	pending, _ := db.ListTeamOutbox(ctx, userID, "pending", 1000)
	processing, _ := db.ListTeamOutbox(ctx, userID, "processing", 1000)
	failed, _ := db.ListTeamOutbox(ctx, userID, "failed", 1000)
	t.Fatalf("outbox did not drain: pending=%d processing=%d failed=%#v", len(pending), len(processing), failed)
}

func TestDurableTeamDAGRevisionPromotionCompletesEndToEnd(t *testing.T) {
	t.Setenv("FASTCLAW_HOME", t.TempDir())
	ctx := context.Background()
	db, err := store.NewDBStore("sqlite", "file::memory:?cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const userID, teamID = "u_durable_e2e", "team_durable_e2e"
	if err := db.CreateUser(ctx, &store.UserRecord{
		ID: userID, Username: userID, Email: userID + "@example.test", PasswordHash: "x",
		Role: "user", Status: "active", AgentQuota: -1,
	}); err != nil {
		t.Fatal(err)
	}
	projectID := canonicalFlowID("project", userID, teamID, "release")
	rootTaskID := canonicalFlowID("task", projectID, "root")
	childTaskID := canonicalFlowID("task", projectID, "child")
	fake := &durableE2EProvider{
		db: db, userID: userID, projectID: projectID, rootTaskID: rootTaskID, childTaskID: childTaskID,
		calls: map[string]int{},
	}
	resolved := []config.ResolvedAgent{
		{ID: "manager", UserID: userID, DisplayName: "Manager", Model: "test/manager", MaxTokens: 256, MaxToolIterations: 8},
		{ID: "leader", UserID: userID, DisplayName: "Leader", Model: "test/leader", MaxTokens: 256, MaxToolIterations: 8},
		{ID: "worker", UserID: userID, DisplayName: "Worker", Model: "test/worker", MaxTokens: 256, MaxToolIterations: 4},
	}
	messageBus := bus.New()
	agents, err := agent.NewManager(resolved, fake, messageBus, agent.WithUserID(userID), agent.WithSessionStore(session.NewStoreAdapter(db, userID)))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Teams: map[string]config.TeamEntry{
		teamID: {Name: "Durable Team", ManagerAgentID: "manager", LeaderAgentID: "leader", WorkerAgentIDs: []string{"worker"}},
	}}
	wireTeamSubagents(cfg, agents, userID, db)
	wireTeamFlowTools(cfg, agents, db, userID)
	space := &UserSpace{UserID: userID, Config: cfg, Provider: fake, Agents: agents}
	registry := &userSpaceRegistry{spaces: map[string]*userSpaceEntry{
		userID: {space: space, lastUsed: time.Now()},
	}, idleTTL: time.Hour}
	gateway := &Gateway{bus: messageBus, users: registry, store: db}
	dispatcher := NewTeamOutboxDispatcher(db, gateway, "durable-e2e")

	scope, managerInstructions := teamctx.BuildRuntime(teamctx.RuntimeConfig{
		UserID: userID, TeamID: teamID, TeamName: "Durable Team", RoomID: "main",
		Manager: teamctx.RuntimeMember{AgentID: "manager", Name: "Manager"},
		Leader:  teamctx.RuntimeMember{AgentID: "leader", Name: "Leader"},
		Workers: []teamctx.RuntimeMember{{AgentID: "worker", Name: "Worker"}},
	})
	managerCtx := teamctx.WithScope(ctx, scope)
	managerCtx = agent.ContextWithRuntimeInstructions(managerCtx, managerInstructions)
	managerCtx = agent.ContextWithStream(managerCtx, nil, nil, nil, "", "", "")
	initial := agents.AgentByID("manager").HandleWebChatStream(managerCtx, "durable-team-room", "", userID, "ship the release", nil, nil, nil)
	if !strings.Contains(initial, "active") {
		t.Fatalf("initial Manager result = %q", initial)
	}

	drainDurableOutbox(t, dispatcher, db, userID)
	project, err := db.GetTeamProject(ctx, userID, projectID)
	if err != nil || project.Status != teamflow.ProjectCompleted {
		t.Fatalf("project = %#v, err=%v", project, err)
	}
	root, err := db.GetTeamTask(ctx, userID, projectID, rootTaskID)
	if err != nil {
		t.Fatal(err)
	}
	child, err := db.GetTeamTask(ctx, userID, projectID, childTaskID)
	if err != nil {
		t.Fatal(err)
	}
	if root.Status != teamflow.TaskAccepted || root.Attempt != 2 || !strings.Contains(root.Result, "signed verification") || !strings.Contains(root.RevisionFeedback, "signed verification") {
		t.Fatalf("root task = %#v", root)
	}
	if child.Status != teamflow.TaskAccepted || child.Attempt != 1 {
		t.Fatalf("child task = %#v", child)
	}
	fake.mu.Lock()
	revisionSawFirstResult := fake.revisionSawFirstResult
	calls := map[string]int{}
	for model, count := range fake.calls {
		calls[model] = count
	}
	fake.mu.Unlock()
	if !revisionSawFirstResult {
		t.Fatal("revision Worker session did not retain the first submission context")
	}
	for _, model := range []string{"test/manager", "test/leader", "test/worker"} {
		if calls[model] == 0 {
			t.Fatalf("model %s was never invoked: %#v", model, calls)
		}
	}

	events, err := db.ListTeamEvents(ctx, userID, projectID, 0)
	if err != nil {
		t.Fatal(err)
	}
	expectedOrder := []string{
		"project_created", "project_active", "task_dependencies_replaced",
		"task_ready", "task_delegated", "task_submitted", "task_revision",
		"task_submitted", "task_accepted", "task_ready", "task_delegated",
		"task_submitted", "task_accepted", "project_completed",
	}
	position := 0
	for _, event := range events {
		if position < len(expectedOrder) && event.EventType == expectedOrder[position] {
			position++
		}
	}
	if position != len(expectedOrder) {
		types := make([]string, 0, len(events))
		for _, event := range events {
			types = append(types, event.EventType)
		}
		t.Fatalf("event order matched %d/%d; events=%v", position, len(expectedOrder), types)
	}
	for _, status := range []string{"pending", "processing", "failed"} {
		rows, err := db.ListTeamOutbox(ctx, userID, status, 1000)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 0 {
			t.Fatalf("outbox status %s has %d rows: %#v", status, len(rows), rows)
		}
	}
	delivered, err := db.ListTeamOutbox(ctx, userID, "delivered", 1000)
	if err != nil || len(delivered) == 0 {
		t.Fatalf("delivered outbox = %#v, err=%v", delivered, err)
	}
}
