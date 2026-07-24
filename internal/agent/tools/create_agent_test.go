package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/fastclaw-ai/fastclaw/internal/auth"
	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/users"
)

type captureAgentBundleStore struct {
	bundle *store.AgentBundle
	err    error
}

func (s *captureAgentBundleStore) CreateAgentBundle(_ context.Context, bundle *store.AgentBundle) error {
	s.bundle = bundle
	return s.err
}

func ownerCreatorRegistry(t *testing.T) *Registry {
	t.Helper()
	r := NewRegistry(t.TempDir(), t.TempDir())
	r.SetOwnerUserID("u_owner")
	r.SetAgentOwnerUserID("u_owner")
	r.SetChatterUserID("u_owner")
	r.SetCallerIsAdmin(true)
	r.SetCallerCanCreateOwnedAgent(true)
	r.SetMessageSource("")
	return r
}

func ownerContext() context.Context {
	return auth.WithIdentity(context.Background(), auth.Identity{
		UserID: "u_owner", Role: users.RoleUser, AuthMethod: "session",
	})
}

func validCreateAgentJSON() []byte {
	return []byte(`{
		"name":"Support Pro",
		"description":"Bilingual support assistant",
		"promptMode":"chatbot",
		"files":{
			"SOUL.md":"# Purpose\nResolve support questions.\n# Boundaries\nEscalate billing disputes.",
			"IDENTITY.md":"# Identity\n- Name: Support Pro\n- Role: Support specialist",
			"BOOTSTRAP.md":"Greet the customer briefly."
		}
	}`)
}

func TestCreateAgentToolPersistsPersonalizedBundleAndInvalidates(t *testing.T) {
	r := ownerCreatorRegistry(t)
	st := &captureAgentBundleStore{}
	invalidated := ""
	RegisterCreateAgent(r, st, "u_owner", "openai/gpt-4o-mini", func(uid string) { invalidated = uid })
	fn := r.GetFunc("create_agent")
	if fn == nil {
		t.Fatal("create_agent not registered")
	}
	out, err := fn(ownerContext(), validCreateAgentJSON())
	if err != nil {
		t.Fatalf("create_agent: %v", err)
	}
	if st.bundle == nil {
		t.Fatal("bundle was not persisted")
	}
	if st.bundle.Agent.UserID != "u_owner" || st.bundle.Agent.Name != "Support Pro" || st.bundle.Agent.IsPublic {
		t.Fatalf("unexpected agent: %#v", st.bundle.Agent)
	}
	if got := st.bundle.Defaults["model"]; got != "openai/gpt-4o-mini" {
		t.Fatalf("inherited model = %#v", got)
	}
	if got := st.bundle.Defaults["promptMode"]; got != "chatbot" {
		t.Fatalf("prompt mode = %#v", got)
	}
	if string(st.bundle.Files["SOUL.md"]) == "" || string(st.bundle.Files["IDENTITY.md"]) == "" {
		t.Fatalf("identity files missing: %#v", st.bundle.Files)
	}
	if invalidated != "u_owner" {
		t.Fatalf("invalidated %q, want owner", invalidated)
	}
	var result createAgentResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("result JSON: %v (%s)", err, out)
	}
	if !result.Created || !strings.HasPrefix(result.ID, "agt_") || result.ChatURL != "/agents/"+result.ID+"/chat/" {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestCreateAgentToolAllowsOwnerUserAPIKey(t *testing.T) {
	r := ownerCreatorRegistry(t)
	st := &captureAgentBundleStore{}
	RegisterCreateAgent(r, st, "u_owner", "openai/gpt-4o-mini", nil)
	ctx := auth.WithIdentity(context.Background(), auth.Identity{
		UserID: "u_owner", Role: users.RoleUser, AuthMethod: "apikey", APIKeyType: users.APIKeyTypeUser,
	})
	if _, err := r.GetFunc("create_agent")(ctx, validCreateAgentJSON()); err != nil {
		t.Fatalf("owner user API key should create through Creator: %v", err)
	}
	if st.bundle == nil || st.bundle.Agent.UserID != "u_owner" {
		t.Fatalf("unexpected bundle: %#v", st.bundle)
	}
}

func TestCreateAgentToolFailsClosedForUntrustedTurns(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*Registry) context.Context
	}{
		{name: "missing identity", setup: func(r *Registry) context.Context { return context.Background() }},
		{name: "foreign userspace", setup: func(r *Registry) context.Context { r.SetOwnerUserID("u_viewer"); return ownerContext() }},
		{name: "foreign agent owner", setup: func(r *Registry) context.Context { r.SetAgentOwnerUserID("u_other"); return ownerContext() }},
		{name: "runtime source", setup: func(r *Registry) context.Context { r.SetMessageSource("cron"); return ownerContext() }},
		{name: "delegated context", setup: func(r *Registry) context.Context { return WithAgentCreationBlocked(ownerContext()) }},
		{name: "agent api key", setup: func(r *Registry) context.Context {
			return auth.WithIdentity(context.Background(), auth.Identity{UserID: "u_owner", Role: users.RoleUser, AuthMethod: "apikey", APIKeyType: users.APIKeyTypeAgent})
		}},
		{name: "act as", setup: func(r *Registry) context.Context {
			return auth.WithIdentity(context.Background(), auth.Identity{UserID: "u_admin", Role: users.RoleSuperAdmin, AuthMethod: "session", ActAsUserID: "u_owner"})
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := ownerCreatorRegistry(t)
			st := &captureAgentBundleStore{}
			RegisterCreateAgent(r, st, "u_owner", "openai/gpt-4o-mini", nil)
			ctx := tc.setup(r)
			_, err := r.GetFunc("create_agent")(ctx, validCreateAgentJSON())
			if err == nil {
				t.Fatal("expected permission error")
			}
			if st.bundle != nil {
				t.Fatal("untrusted turn reached persistence")
			}
		})
	}
}

func TestCreateAgentToolValidatesFilesAndModel(t *testing.T) {
	r := ownerCreatorRegistry(t)
	st := &captureAgentBundleStore{}
	RegisterCreateAgent(r, st, "u_owner", "openai/gpt-4o-mini", nil)
	bad := []byte(`{"name":"Bad","model":"not-a-qualified-model","files":{"SOUL.md":"x","IDENTITY.md":"y"}}`)
	if _, err := r.GetFunc("create_agent")(ownerContext(), bad); err == nil {
		t.Fatal("expected invalid model error")
	}
	missing := []byte(`{"name":"Bad","files":{"SOUL.md":"x"}}`)
	if _, err := r.GetFunc("create_agent")(ownerContext(), missing); err == nil {
		t.Fatal("expected missing IDENTITY.md error")
	}
	if st.bundle != nil {
		t.Fatal("invalid request reached persistence")
	}
}
