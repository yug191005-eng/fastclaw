package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func seedAgentCreationUser(t *testing.T, db *DBStore, id string, quota int64) {
	t.Helper()
	err := db.CreateUser(context.Background(), &UserRecord{
		ID: id, Username: id, Email: id + "@example.test", PasswordHash: "x",
		Role: "user", Status: "active", AgentQuota: quota,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
}

func TestCreateAgentBundlePersistsRecordDefaultsAndOwnerFiles(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()
	ctx := context.Background()
	seedAgentCreationUser(t, db, "u_bundle", -1)

	bundle := &AgentBundle{
		Agent:    AgentRecord{ID: "agt_bundle", UserID: "u_bundle", Name: "Researcher", Config: map[string]interface{}{"description": "Deep research"}},
		Defaults: map[string]interface{}{"model": "openai/gpt-4o-mini", "promptMode": "agent"},
		Files: map[string][]byte{
			"SOUL.md":     []byte("# Soul\nCareful and cited."),
			"IDENTITY.md": []byte("# Identity\nResearcher"),
			"TOOLS.md":    []byte("Prefer primary sources."),
		},
	}
	if err := db.CreateAgentBundle(ctx, bundle); err != nil {
		t.Fatalf("CreateAgentBundle: %v", err)
	}
	rec, err := db.GetAgent(ctx, "agt_bundle")
	if err != nil {
		t.Fatalf("GetAgent: %v", err)
	}
	if rec.UserID != "u_bundle" || rec.Name != "Researcher" || rec.IsPublic {
		t.Fatalf("unexpected agent: %#v", rec)
	}
	defaults, err := db.GetConfigByName(ctx, KindSetting, "", "agt_bundle", "agents.defaults")
	if err != nil {
		t.Fatalf("GetConfigByName: %v", err)
	}
	if defaults.Data["model"] != "openai/gpt-4o-mini" || defaults.Data["promptMode"] != "agent" {
		t.Fatalf("unexpected defaults: %#v", defaults.Data)
	}
	for name, want := range bundle.Files {
		got, err := db.GetAgentFileExact(ctx, "agt_bundle", "u_bundle", name)
		if err != nil {
			t.Fatalf("GetAgentFileExact(%s): %v", name, err)
		}
		if string(got) != string(want) {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestCreateAgentBundlePersistsTrustedProvisioningPayload(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()
	ctx := context.Background()
	seedAgentCreationUser(t, db, "u_provision", 0)
	knowledgePath := "knowledge/aaaaaaaaaaaa-policy.md"
	bundle := &AgentBundle{
		Agent: AgentRecord{ID: "agt_provision", UserID: "u_provision", Name: "Provisioned"},
		ProvisioningFiles: map[string][]byte{
			"HEARTBEAT.md": []byte("heartbeat"),
			knowledgePath:  []byte("Refund policy is thirty days."),
		},
		Settings: map[string]map[string]interface{}{
			"agents.defaults": {"model": "openai/gpt-4o-mini", "promptMode": "agent"},
			"skills.entries":  {"research": map[string]interface{}{"enabled": true}},
		},
		Knowledge:   []AgentKnowledgeBundle{{Path: knowledgePath, Hash: "hash-policy", Chunks: []string{"Refund policy is thirty days."}}},
		BypassQuota: true, SkipNameConflict: true,
	}
	if err := db.CreateAgentBundle(ctx, bundle); err != nil {
		t.Fatalf("CreateAgentBundle: %v", err)
	}
	if got, err := db.GetAgentFileExact(ctx, bundle.Agent.ID, bundle.Agent.UserID, "HEARTBEAT.md"); err != nil || string(got) != "heartbeat" {
		t.Fatalf("HEARTBEAT.md=%q err=%v", got, err)
	}
	if cfg, err := db.GetConfigByName(ctx, KindSetting, "", bundle.Agent.ID, "skills.entries"); err != nil || cfg.Data["research"] == nil {
		t.Fatalf("skills.entries=%#v err=%v", cfg, err)
	}
	if chunks, err := db.SearchAgentKnowledgeChunks(ctx, bundle.Agent.ID, bundle.Agent.UserID, "Refund", 5); err != nil || len(chunks) != 1 {
		t.Fatalf("knowledge chunks=%#v err=%v", chunks, err)
	}
}

func TestCreateAgentBundleRollsBackOnProvisioningChunkFailure(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()
	ctx := context.Background()
	seedAgentCreationUser(t, db, "u_provision_rollback", -1)
	knowledgePath := "knowledge/bbbbbbbbbbbb-duplicate.md"
	bundle := &AgentBundle{
		Agent:             AgentRecord{ID: "agt_provision_rollback", UserID: "u_provision_rollback", Name: "Rollback"},
		ProvisioningFiles: map[string][]byte{knowledgePath: []byte("raw")},
		Settings:          map[string]map[string]interface{}{"agents.defaults": {"model": "openai/test"}},
		Knowledge: []AgentKnowledgeBundle{
			{Path: knowledgePath, Hash: "one", Chunks: []string{"first"}},
			{Path: knowledgePath, Hash: "two", Chunks: []string{"duplicate primary key"}},
		},
		BypassQuota: true,
	}
	if err := db.CreateAgentBundle(ctx, bundle); err == nil {
		t.Fatal("expected duplicate knowledge chunk failure")
	}
	if _, err := db.GetAgent(ctx, bundle.Agent.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("failed provisioning left Agent row: %v", err)
	}
	if _, err := db.GetAgentFileExact(ctx, bundle.Agent.ID, bundle.Agent.UserID, knowledgePath); !errors.Is(err, ErrNotFound) {
		t.Fatalf("failed provisioning left file row: %v", err)
	}
	if _, err := db.GetConfigByName(ctx, KindSetting, "", bundle.Agent.ID, "agents.defaults"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("failed provisioning left config row: %v", err)
	}
}

func TestCreateAgentBundleBuiltinDoesNotConsumeQuota(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()
	ctx := context.Background()
	seedAgentCreationUser(t, db, "u_quota", 1)

	builtin := &AgentBundle{
		Agent:       AgentRecord{ID: "agt_builtin", UserID: "u_quota", Name: "Agent Creator", Config: map[string]interface{}{"builtin": "agent_creator"}},
		Defaults:    map[string]interface{}{"promptMode": "chatbot"},
		Files:       map[string][]byte{"SOUL.md": []byte("creator"), "IDENTITY.md": []byte("creator")},
		BypassQuota: true, SkipNameConflict: true,
	}
	if err := db.CreateAgentBundle(ctx, builtin); err != nil {
		t.Fatalf("create builtin: %v", err)
	}
	first := &AgentBundle{Agent: AgentRecord{ID: "agt_first", UserID: "u_quota", Name: "First"}, Files: map[string][]byte{"SOUL.md": []byte("s"), "IDENTITY.md": []byte("i")}}
	if err := db.CreateAgentBundle(ctx, first); err != nil {
		t.Fatalf("builtin consumed quota: %v", err)
	}
	second := &AgentBundle{Agent: AgentRecord{ID: "agt_second", UserID: "u_quota", Name: "Second"}, Files: map[string][]byte{"SOUL.md": []byte("s"), "IDENTITY.md": []byte("i")}}
	if err := db.CreateAgentBundle(ctx, second); !errors.Is(err, ErrAgentQuotaExceeded) {
		t.Fatalf("second create error = %v, want ErrAgentQuotaExceeded", err)
	}
	if _, err := db.GetAgent(ctx, "agt_second"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("quota failure left agent row: %v", err)
	}
}

func TestCreateAgentBundleRejectsDuplicateNameAndIDWithoutOverwrite(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()
	ctx := context.Background()
	seedAgentCreationUser(t, db, "u_conflict", -1)

	original := &AgentBundle{Agent: AgentRecord{ID: "agt_same", UserID: "u_conflict", Name: "Helper"}, Files: map[string][]byte{"SOUL.md": []byte("original"), "IDENTITY.md": []byte("original")}}
	if err := db.CreateAgentBundle(ctx, original); err != nil {
		t.Fatalf("create original: %v", err)
	}
	duplicateName := &AgentBundle{Agent: AgentRecord{ID: "agt_other", UserID: "u_conflict", Name: "helper"}, Files: map[string][]byte{"SOUL.md": []byte("new"), "IDENTITY.md": []byte("new")}}
	if err := db.CreateAgentBundle(ctx, duplicateName); !errors.Is(err, ErrAgentNameExists) {
		t.Fatalf("duplicate name error = %v", err)
	}
	collision := &AgentBundle{Agent: AgentRecord{ID: "agt_same", UserID: "u_conflict", Name: "Different"}, Files: map[string][]byte{"SOUL.md": []byte("overwritten"), "IDENTITY.md": []byte("overwritten")}, SkipNameConflict: true}
	if err := db.CreateAgentBundle(ctx, collision); !errors.Is(err, ErrAgentIDExists) {
		t.Fatalf("id collision error = %v", err)
	}
	rec, _ := db.GetAgent(ctx, "agt_same")
	if rec.Name != "Helper" {
		t.Fatalf("ID collision overwrote record: %#v", rec)
	}
	soul, _ := db.GetAgentFileExact(ctx, "agt_same", "u_conflict", "SOUL.md")
	if string(soul) != "original" {
		t.Fatalf("ID collision overwrote file: %q", soul)
	}
}

func TestCreateAgentBundleRejectsUnsupportedFilesBeforeWriting(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()
	ctx := context.Background()
	seedAgentCreationUser(t, db, "u_files", -1)
	bundle := &AgentBundle{Agent: AgentRecord{ID: "agt_bad", UserID: "u_files", Name: "Bad"}, Files: map[string][]byte{"USER.md": []byte("owner profile")}}
	if err := db.CreateAgentBundle(ctx, bundle); err == nil {
		t.Fatal("expected unsupported file error")
	}
	if _, err := db.GetAgent(ctx, "agt_bad"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("invalid bundle left agent row: %v", err)
	}
}

func TestCreateAgentBundleConcurrentSQLiteStoresRespectQuota(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quota.db")
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	db1, err := NewDBStore("sqlite", dsn)
	if err != nil {
		t.Fatalf("open db1: %v", err)
	}
	defer db1.Close()
	if err := db1.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	db2, err := NewDBStore("sqlite", dsn)
	if err != nil {
		t.Fatalf("open db2: %v", err)
	}
	defer db2.Close()
	seedAgentCreationUser(t, db1, "u_concurrent", 1)

	start := make(chan struct{})
	results := make(chan error, 2)
	create := func(db *DBStore, id, name string) {
		<-start
		results <- db.CreateAgentBundle(context.Background(), &AgentBundle{
			Agent: AgentRecord{ID: id, UserID: "u_concurrent", Name: name},
			Files: map[string][]byte{"SOUL.md": []byte("s"), "IDENTITY.md": []byte("i")},
		})
	}
	go create(db1, "agt_concurrent_a", "A")
	go create(db2, "agt_concurrent_b", "B")
	close(start)

	successes, quotaErrors := 0, 0
	for i := 0; i < 2; i++ {
		err := <-results
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrAgentQuotaExceeded):
			quotaErrors++
		default:
			t.Fatalf("unexpected concurrent error: %v", err)
		}
	}
	if successes != 1 || quotaErrors != 1 {
		t.Fatalf("successes=%d quotaErrors=%d", successes, quotaErrors)
	}
	agents, err := db1.ListAgents(context.Background(), "u_concurrent")
	if err != nil || len(agents) != 1 {
		t.Fatalf("agents=%#v err=%v", agents, err)
	}
}
