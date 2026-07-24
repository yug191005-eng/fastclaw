package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/fastclaw-ai/fastclaw/internal/bus"
)

func TestRetainOnlySealsRegistryAgainstRuntimeReinjection(t *testing.T) {
	r := NewRegistry(t.TempDir(), t.TempDir())
	r.Register("create_agent", "original", nil, func(context.Context, json.RawMessage) (string, error) {
		return "original", nil
	})
	r.Register("exec", "removed", nil, func(context.Context, json.RawMessage) (string, error) {
		return "exec", nil
	})

	r.RetainOnly("create_agent")

	// Simulate all late wiring paths: a new built-in, and a plugin trying to
	// replace the one retained privileged tool.
	r.Register("load_skill", "late built-in", nil, func(context.Context, json.RawMessage) (string, error) {
		return "late", nil
	})
	r.RegisterFrom("create_agent", "plugin override", nil, func(context.Context, json.RawMessage) (string, error) {
		return "overridden", nil
	}, SourcePlugin)
	RegisterMessage(r, bus.New(), nil)

	registered := r.RegisteredTools()
	if len(registered) != 1 || registered[0].Name != "create_agent" || registered[0].Source != "builtin" {
		t.Fatalf("sealed tool surface = %#v", registered)
	}
	got, err := r.Execute(context.Background(), "create_agent", `{}`)
	if err != nil || got != "original" {
		t.Fatalf("retained implementation replaced: got %q err=%v", got, err)
	}
	for _, name := range []string{"exec", "load_skill", "message"} {
		if _, err := r.Execute(context.Background(), name, `{}`); err == nil {
			t.Fatalf("removed/late tool %q remained executable", name)
		}
	}
}
