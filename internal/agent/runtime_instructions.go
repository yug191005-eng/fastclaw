package agent

import (
	"context"
	"strings"
)

type runtimeInstructionsKey struct{}

// ContextWithRuntimeInstructions attaches server-generated, per-turn system
// instructions. Unlike client Params, callers cannot supply or override this
// channel through an HTTP request.
func ContextWithRuntimeInstructions(ctx context.Context, instructions string) context.Context {
	return context.WithValue(ctx, runtimeInstructionsKey{}, strings.TrimSpace(instructions))
}

func runtimeInstructionsFromContext(ctx context.Context) string {
	instructions, _ := ctx.Value(runtimeInstructionsKey{}).(string)
	return strings.TrimSpace(instructions)
}
