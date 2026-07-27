package gateway

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/fastclaw-ai/fastclaw/internal/config"
	"github.com/fastclaw-ai/fastclaw/internal/provider"
	"github.com/fastclaw-ai/fastclaw/internal/scope"
	"github.com/fastclaw-ai/fastclaw/internal/store"
)

// ensureBuiltinProvider seeds a secure first-boot LLM provider when the
// operator supplied FASTCLAW_BUILTIN_PROVIDER_API_KEY. Existing provider and
// default-model rows are never overwritten: after bootstrap, the dashboard
// remains authoritative for runtime configuration.
func ensureBuiltinProvider(ctx context.Context, st store.Store, cfg config.EnvBuiltinProvider) (bool, error) {
	if st == nil || strings.TrimSpace(cfg.APIKey) == "" {
		return false, nil
	}
	name := strings.TrimSpace(cfg.Name)
	model := strings.TrimSpace(cfg.Model)
	apiType := strings.TrimSpace(cfg.APIType)
	if name == "" || strings.Contains(name, "/") {
		return false, errors.New("builtin provider name must be non-empty and cannot contain '/'")
	}
	if model == "" {
		return false, errors.New("builtin provider model is required")
	}
	if apiType == "" {
		apiType = "openai"
	}

	changed := false
	if _, err := st.GetConfigByName(ctx, store.KindProvider, "", "", name); errors.Is(err, store.ErrNotFound) {
		pcfg := config.ProviderConfig{
			APIKey: cfg.APIKey, APIBase: provider.NormalizeAPIBase(cfg.APIBase, apiType),
			APIType: apiType, AuthType: "bearer",
			Models: []config.ModelEntry{{ID: model, Name: model}},
		}
		if err := scope.SaveProvider(ctx, st, "", "", name, pcfg); err != nil {
			return false, fmt.Errorf("seed builtin provider: %w", err)
		}
		changed = true
	} else if err != nil {
		return false, fmt.Errorf("read builtin provider: %w", err)
	}

	defaults := map[string]interface{}{}
	defaultsRec, err := st.GetConfigByName(ctx, store.KindSetting, "", "", "agents.defaults")
	switch {
	case err == nil && defaultsRec != nil:
		for key, value := range defaultsRec.Data {
			defaults[key] = value
		}
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return changed, fmt.Errorf("read default model: %w", err)
	}
	if current, _ := defaults["model"].(string); strings.TrimSpace(current) == "" {
		defaults["model"] = name + "/" + model
		if err := scope.SaveSetting(ctx, st, "", "", "agents.defaults", defaults); err != nil {
			return changed, fmt.Errorf("seed builtin default model: %w", err)
		}
		changed = true
	}
	return changed, nil
}
