package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/fastclaw-ai/fastclaw/internal/auth"
	"github.com/fastclaw-ai/fastclaw/internal/config"
	"github.com/fastclaw-ai/fastclaw/internal/creator"
	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/users"
)

const (
	maxCreatedAgentName        = 80
	maxCreatedAgentDescription = 1000
)

type agentCreationBlockedKey struct{}

// WithAgentCreationBlocked marks an internal delegated execution context as
// unable to provision top-level Agents. This is an execution-time boundary,
// not only a tool-catalog filter, so a provider cannot smuggle an undeclared
// create_agent call out of a sub-agent loop.
func WithAgentCreationBlocked(ctx context.Context) context.Context {
	return context.WithValue(ctx, agentCreationBlockedKey{}, true)
}

func agentCreationBlocked(ctx context.Context) bool {
	blocked, _ := ctx.Value(agentCreationBlockedKey{}).(bool)
	return blocked
}

type createAgentArgs struct {
	Name        string              `json:"name"`
	Description string              `json:"description,omitempty"`
	Model       string              `json:"model,omitempty"`
	PromptMode  string              `json:"promptMode,omitempty"`
	Design      creator.AgentDesign `json:"design"`
}

type createAgentResult struct {
	Created      bool     `json:"created"`
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Model        string   `json:"model,omitempty"`
	PromptMode   string   `json:"promptMode"`
	IsPublic     bool     `json:"isPublic"`
	WrittenFiles []string `json:"writtenFiles"`
	ChatURL      string   `json:"chatUrl"`
}

// RegisterCreateAgent gives the built-in Agent Creator its single privileged
// provisioning capability. Callers must register this only on the deterministic
// Creator Agent; the function still enforces identity and per-turn ownership at
// execution time as defense in depth.
func RegisterCreateAgent(r *Registry, st store.AgentBundleCreator, ownerUserID, inheritedModel string, onCreated func(string)) {
	if r == nil || st == nil || ownerUserID == "" {
		return
	}
	parameters := map[string]interface{}{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]interface{}{
			"name": map[string]interface{}{
				"type": "string", "description": "Display name for the new Agent (1-80 characters).",
			},
			"description": map[string]interface{}{
				"type": "string", "description": "Short user-facing summary of the Agent's purpose.",
			},
			"model": map[string]interface{}{
				"type": "string", "description": "Optional provider/model override. Omit to inherit the Creator's current model.",
			},
			"promptMode": map[string]interface{}{
				"type": "string", "enum": []string{config.PromptModeAgent, config.PromptModeChatbot},
				"description": "agent for tool-using autonomous work; chatbot for conversation-focused personas.",
			},
			"design": map[string]interface{}{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]interface{}{
					"role":                  map[string]interface{}{"type": "string", "description": "Specific professional role of the Agent."},
					"purpose":               map[string]interface{}{"type": "string", "description": "Concrete outcome this Agent exists to deliver."},
					"audience":              map[string]interface{}{"type": "string", "description": "Who the Agent serves."},
					"defaultLanguage":       map[string]interface{}{"type": "string", "description": "Language selection behavior."},
					"tone":                  map[string]interface{}{"type": "string", "description": "Professional communication tone."},
					"responsibilities":      stringArraySchema("Concrete recurring responsibilities."),
					"operatingPrinciples":   stringArraySchema("Decision and execution principles; provide at least two."),
					"boundaries":            stringArraySchema("Explicit limitations, prohibited behavior, and safety boundaries."),
					"escalationRules":       stringArraySchema("When to ask, escalate, or stop."),
					"outputStyle":           map[string]interface{}{"type": "string", "description": "Expected answer structure and level of detail."},
					"firstConversation":     map[string]interface{}{"type": "string", "description": "Optional concise first-conversation onboarding."},
					"toolGuidance":          stringArraySchema("Optional strategies and constraints for configured tools; never invent access."),
					"orchestrationGuidance": stringArraySchema("Optional delegation/orchestration rules; never invent workers."),
				},
				"required": []string{"role", "purpose", "responsibilities", "operatingPrinciples", "boundaries"},
			},
		},
		"required": []string{"name", "design"},
	}

	r.RegisterSerial("create_agent",
		"Create one persistent private top-level FastClaw Agent from a structured professional design. "+
			"Use only in a turn where the user explicitly confirms creation after reviewing the preview. "+
			"The server renders canonical SOUL.md and IDENTITY.md files; model is inherited when omitted.",
		parameters,
		func(ctx context.Context, raw json.RawMessage) (string, error) {
			if agentCreationBlocked(ctx) {
				return "", errors.New("create_agent cannot run from delegated or synthetic execution")
			}
			if !r.CanCreateOwnedAgent(ownerUserID) {
				return "", errors.New("create_agent is available only in the owner's Agent Creator conversation")
			}
			if !r.HasExplicitAgentCreationConfirmation() {
				return "", errors.New(`explicit user confirmation is required; ask the user to reply "确认创建" or "confirm creation" after reviewing the preview`)
			}
			ident, ok := auth.FromContext(ctx)
			if !ok || ident.ReadOnly() || !ident.CanCreateAgent() || ident.EffectiveUserID() != ownerUserID {
				return "", errors.New("authenticated owner permission is required to create an Agent")
			}
			if ident.Role != users.RoleUser && ident.Role != users.RoleSuperAdmin {
				return "", errors.New("only registered user accounts can create top-level Agents")
			}

			var args createAgentArgs
			if err := json.Unmarshal(raw, &args); err != nil {
				return "", fmt.Errorf("parse create_agent arguments: %w", err)
			}
			if err := validateCreateAgentArgs(&args); err != nil {
				return "", err
			}
			if args.PromptMode == "" {
				args.PromptMode = config.PromptModeAgent
			}
			if args.Model == "" {
				args.Model = strings.TrimSpace(inheritedModel)
			}
			files, err := creator.RenderAgentFiles(args.Name, args.Design)
			if err != nil {
				return "", fmt.Errorf("invalid professional Agent design: %w", err)
			}

			id, err := newCreatedAgentID()
			if err != nil {
				return "", fmt.Errorf("generate agent id: %w", err)
			}
			defaults := map[string]interface{}{"promptMode": args.PromptMode}
			if args.Model != "" {
				defaults["model"] = args.Model
			}
			bundle := &store.AgentBundle{
				Agent: store.AgentRecord{
					ID: id, UserID: ownerUserID, Name: args.Name,
					Config: map[string]interface{}{"description": args.Description},
				},
				Defaults: defaults,
				Files:    files,
			}
			if err := st.CreateAgentBundle(ctx, bundle); err != nil {
				switch {
				case errors.Is(err, store.ErrAgentQuotaExceeded):
					return "", fmt.Errorf("agent quota reached: %w", err)
				case errors.Is(err, store.ErrAgentNameExists):
					return "", fmt.Errorf("an Agent named %q already exists; choose another name: %w", args.Name, err)
				default:
					return "", fmt.Errorf("persist Agent: %w", err)
				}
			}
			if onCreated != nil {
				onCreated(ownerUserID)
			}

			written := []string{"IDENTITY.md", "SOUL.md"}
			for _, name := range []string{"AGENTS.md", "BOOTSTRAP.md", "TOOLS.md"} {
				if _, ok := files[name]; ok {
					written = append(written, name)
				}
			}
			out, _ := json.Marshal(createAgentResult{
				Created: true, ID: id, Name: args.Name, Model: args.Model,
				PromptMode: args.PromptMode, IsPublic: false, WrittenFiles: written,
				ChatURL: "/agents/" + id + "/chat/",
			})
			return string(out), nil
		})
}

func validateCreateAgentArgs(args *createAgentArgs) error {
	args.Name = strings.TrimSpace(args.Name)
	args.Description = strings.TrimSpace(args.Description)
	args.Model = strings.TrimSpace(args.Model)
	args.PromptMode = strings.TrimSpace(args.PromptMode)
	if args.Name == "" {
		return errors.New("name is required")
	}
	if utf8.RuneCountInString(args.Name) > maxCreatedAgentName {
		return fmt.Errorf("name is too long (max %d characters)", maxCreatedAgentName)
	}
	for _, r := range args.Name {
		if unicode.IsControl(r) {
			return errors.New("name cannot contain control characters")
		}
	}
	if utf8.RuneCountInString(args.Description) > maxCreatedAgentDescription {
		return fmt.Errorf("description is too long (max %d characters)", maxCreatedAgentDescription)
	}
	if args.PromptMode != "" && args.PromptMode != config.PromptModeAgent && args.PromptMode != config.PromptModeChatbot {
		return errors.New("promptMode must be agent or chatbot")
	}
	if args.Model != "" && (!strings.Contains(args.Model, "/") || len(args.Model) > 300) {
		return errors.New("model must use provider/model format")
	}

	if err := args.Design.NormalizeAndValidate(); err != nil {
		return err
	}
	return nil
}

func stringArraySchema(description string) map[string]interface{} {
	return map[string]interface{}{
		"type": "array", "items": map[string]interface{}{"type": "string"},
		"description": description,
	}
}

func newCreatedAgentID() (string, error) {
	var b [9]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "agt_" + hex.EncodeToString(b[:]), nil
}
