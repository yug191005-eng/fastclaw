package gateway

import (
	"context"
	"testing"

	"github.com/fastclaw-ai/fastclaw/internal/config"
	"github.com/fastclaw-ai/fastclaw/internal/store"
)

func builtinProviderTestDB(t *testing.T) *store.DBStore {
	t.Helper()
	db, err := store.NewDBStore("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(context.Background()); err != nil {
		db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestEnsureBuiltinProviderSeedsSecureDefaults(t *testing.T) {
	db := builtinProviderTestDB(t)
	ctx := context.Background()
	changed, err := ensureBuiltinProvider(ctx, db, config.EnvBuiltinProvider{
		Name: "zygtoken", APIKey: "test-secret", APIBase: "https://api.zygtoken.com",
		APIType: "openai", Model: "gpt-5.5",
	})
	if err != nil || !changed {
		t.Fatalf("ensureBuiltinProvider changed=%v err=%v", changed, err)
	}
	rec, err := db.GetConfigByName(ctx, store.KindProvider, "", "", "zygtoken")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Data["apiKey"] != "test-secret" || rec.Data["apiBase"] != "https://api.zygtoken.com/v1" {
		t.Fatalf("provider data = %#v", rec.Data)
	}
	defaults, err := db.GetConfigByName(ctx, store.KindSetting, "", "", "agents.defaults")
	if err != nil || defaults.Data["model"] != "zygtoken/gpt-5.5" {
		t.Fatalf("defaults=%#v err=%v", defaults, err)
	}
}

func TestEnsureBuiltinProviderDoesNotOverwriteManagedConfiguration(t *testing.T) {
	db := builtinProviderTestDB(t)
	ctx := context.Background()
	if err := db.SaveConfig(ctx, &store.ConfigRecord{
		Kind: store.KindProvider, Name: "zygtoken", Enabled: true,
		Data: map[string]interface{}{"apiKey": "managed-secret", "apiBase": "https://managed.example/v1", "apiType": "openai"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveConfig(ctx, &store.ConfigRecord{
		Kind: store.KindSetting, Name: "agents.defaults", Enabled: true,
		Data: map[string]interface{}{"model": "other/existing-model", "temperature": 0.2},
	}); err != nil {
		t.Fatal(err)
	}
	changed, err := ensureBuiltinProvider(ctx, db, config.EnvBuiltinProvider{
		Name: "zygtoken", APIKey: "bootstrap-secret", APIBase: "https://api.zygtoken.com",
		APIType: "openai", Model: "gpt-5.5",
	})
	if err != nil || changed {
		t.Fatalf("ensureBuiltinProvider changed=%v err=%v", changed, err)
	}
	rec, _ := db.GetConfigByName(ctx, store.KindProvider, "", "", "zygtoken")
	if rec.Data["apiKey"] != "managed-secret" {
		t.Fatalf("managed provider overwritten: %#v", rec.Data)
	}
	defaults, _ := db.GetConfigByName(ctx, store.KindSetting, "", "", "agents.defaults")
	if defaults.Data["model"] != "other/existing-model" {
		t.Fatalf("managed default overwritten: %#v", defaults.Data)
	}
}

func TestEnsureBuiltinProviderRequiresCredential(t *testing.T) {
	db := builtinProviderTestDB(t)
	changed, err := ensureBuiltinProvider(context.Background(), db, config.EnvBuiltinProvider{
		Name: "zygtoken", APIBase: "https://api.zygtoken.com", APIType: "openai", Model: "gpt-5.5",
	})
	if err != nil || changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
}
