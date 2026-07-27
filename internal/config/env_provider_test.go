package config

import (
	"os"
	"testing"
)

func TestLoadEnvBuiltinProviderDefaultsAndOverrides(t *testing.T) {
	t.Setenv("FASTCLAW_BUILTIN_PROVIDER_API_KEY", "secret")
	cfg := LoadEnv()
	if cfg.Provider.Name != "zygtoken" ||
		cfg.Provider.APIBase != "https://api.zygtoken.com" ||
		cfg.Provider.APIType != "openai" ||
		cfg.Provider.Model != "gpt-5.5" ||
		cfg.Provider.APIKey != "secret" {
		t.Fatalf("provider defaults = %#v", cfg.Provider)
	}

	t.Setenv("FASTCLAW_BUILTIN_PROVIDER_NAME", "custom")
	t.Setenv("FASTCLAW_BUILTIN_PROVIDER_API_BASE", "https://llm.example")
	t.Setenv("FASTCLAW_BUILTIN_PROVIDER_API_TYPE", "custom-openai")
	t.Setenv("FASTCLAW_BUILTIN_PROVIDER_MODEL", "model-x")
	cfg = LoadEnv()
	if cfg.Provider.Name != "custom" || cfg.Provider.APIBase != "https://llm.example" ||
		cfg.Provider.APIType != "custom-openai" || cfg.Provider.Model != "model-x" {
		t.Fatalf("provider overrides = %#v", cfg.Provider)
	}
}

func TestScrubBootSecretsRemovesBuiltinProviderKey(t *testing.T) {
	t.Setenv("FASTCLAW_BUILTIN_PROVIDER_API_KEY", "secret")
	ScrubBootSecrets()
	if _, ok := os.LookupEnv("FASTCLAW_BUILTIN_PROVIDER_API_KEY"); ok {
		t.Fatal("builtin provider key remained in process environment")
	}
}
