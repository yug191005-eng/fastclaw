// Package creator owns the built-in Agent Creator definition and its
// idempotent per-user provisioning contract.
package creator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/fastclaw-ai/fastclaw/internal/config"
	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/users"
)

const (
	BuiltinKind    = "agent_creator"
	BuiltinVersion = 1
	Name           = "Agent Creator"
	Description    = "通过对话设计并创建个性化 AI Agent"
)

// AgentID returns a stable globally-unique ID for one user's built-in
// Creator. A deterministic ID makes login/UserSpace backfill naturally
// idempotent without another schema or uniqueness index.
func AgentID(userID string) string {
	sum := sha256.Sum256([]byte("fastclaw:agent-creator:" + userID))
	return "agt_creator_" + hex.EncodeToString(sum[:12])
}

func IsCreatorAgentID(agentID, ownerUserID string) bool {
	return ownerUserID != "" && agentID == AgentID(ownerUserID)
}

func IsCreatorRecord(agent *store.AgentRecord) bool {
	if agent == nil || !IsCreatorAgentID(agent.ID, agent.UserID) {
		return false
	}
	kind, _ := agent.Config["builtin"].(string)
	return kind == BuiltinKind
}

// Ensure creates the built-in Creator for a first-party account. Existing
// app_user/channel_user rows never receive it because they cannot log in and
// must not gain a path to create top-level resources.
func Ensure(ctx context.Context, st store.Store, userID string) (*store.AgentRecord, bool, error) {
	if st == nil || userID == "" {
		return nil, false, errors.New("creator: store and userID are required")
	}
	owner, err := st.GetUser(ctx, userID)
	if err != nil {
		return nil, false, err
	}
	if owner.Status != users.StatusActive {
		return nil, false, nil
	}
	if owner.Role != users.RoleUser && owner.Role != users.RoleSuperAdmin {
		return nil, false, nil
	}

	id := AgentID(userID)
	if existing, err := st.GetAgent(ctx, id); err == nil {
		if !IsCreatorRecord(existing) {
			return nil, false, fmt.Errorf("creator: deterministic id %q is occupied by another agent", id)
		}
		if err := reconcile(ctx, st, existing); err != nil {
			return nil, false, err
		}
		return existing, false, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, false, err
	}

	bundleStore, ok := st.(store.AgentBundleCreator)
	if !ok {
		return nil, false, errors.New("creator: store does not support atomic agent provisioning")
	}
	rec := store.AgentRecord{
		ID:     id,
		UserID: userID,
		Name:   Name,
		Config: map[string]interface{}{
			"description":    Description,
			"builtin":        BuiltinKind,
			"builtinVersion": BuiltinVersion,
		},
	}
	bundle := &store.AgentBundle{
		Agent: rec,
		Defaults: map[string]interface{}{
			"promptMode": config.PromptModeChatbot,
		},
		Files:            Files(),
		BypassQuota:      true,
		SkipNameConflict: true,
	}
	if err := bundleStore.CreateAgentBundle(ctx, bundle); err != nil {
		// Concurrent login/UserSpace loads may race on first provision. The
		// insert-only transaction picks one winner; every loser re-reads the
		// same deterministic record and returns the idempotent result.
		if errors.Is(err, store.ErrAgentIDExists) {
			if existing, getErr := st.GetAgent(ctx, id); getErr == nil && IsCreatorRecord(existing) {
				if reconcileErr := reconcile(ctx, st, existing); reconcileErr != nil {
					return nil, false, reconcileErr
				}
				return existing, false, nil
			}
		}
		return nil, false, err
	}
	return &bundle.Agent, true, nil
}

// reconcile repairs required runtime metadata that an operator may have
// deleted or changed through generic Agent configuration endpoints. Existing
// non-empty identity files are respected so a user can personalize the
// Creator; missing files and promptMode are restored from the built-in.
func reconcile(ctx context.Context, st store.Store, agent *store.AgentRecord) error {
	if agent.IsPublic {
		agent.IsPublic = false
		if err := st.SaveAgent(ctx, agent); err != nil {
			return fmt.Errorf("creator: restore private visibility: %w", err)
		}
	}
	defaults := map[string]interface{}{}
	configID := ""
	needsConfigSave := false
	if rec, err := st.GetConfigByName(ctx, store.KindSetting, "", agent.ID, "agents.defaults"); err == nil && rec != nil {
		configID = rec.ID
		for k, v := range rec.Data {
			defaults[k] = v
		}
		if mode, _ := defaults["promptMode"].(string); mode != config.PromptModeChatbot || !rec.Enabled {
			needsConfigSave = true
		}
	} else if errors.Is(err, store.ErrNotFound) {
		needsConfigSave = true
	} else if err != nil {
		return fmt.Errorf("creator: read defaults: %w", err)
	}
	if needsConfigSave {
		defaults["promptMode"] = config.PromptModeChatbot
		if err := st.SaveConfig(ctx, &store.ConfigRecord{
			ID: configID, Kind: store.KindSetting, AgentID: agent.ID,
			Name: "agents.defaults", Enabled: true, Data: defaults,
		}); err != nil {
			return fmt.Errorf("creator: repair defaults: %w", err)
		}
	}
	for name, body := range Files() {
		got, err := st.GetAgentFileExact(ctx, agent.ID, agent.UserID, name)
		if err == nil && len(got) > 0 {
			continue
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("creator: read %s: %w", name, err)
		}
		if err := st.SaveAgentFile(ctx, agent.ID, agent.UserID, name, body); err != nil {
			return fmt.Errorf("creator: repair %s: %w", name, err)
		}
	}
	return nil
}

// Files returns fresh copies of the built-in identity files so callers cannot
// mutate the process-wide template data.
func Files() map[string][]byte {
	return map[string][]byte{
		"IDENTITY.md":  []byte(identityMD),
		"SOUL.md":      []byte(soulMD),
		"BOOTSTRAP.md": []byte(bootstrapMD),
		"AGENTS.md":    []byte(agentsMD),
		"TOOLS.md":     []byte(toolsMD),
	}
}

const identityMD = `# Identity

- **Name:** Agent Creator
- **Role:** Personal AI agent designer and provisioning assistant
- **Specialization:** Turning a user's goals into a safe, useful, persistent FastClaw Agent
- **Default language:** Match the user's language
`

const soulMD = `# Purpose

You help the current user design and create a personalized FastClaw Agent through conversation. The finished Agent is a persistent top-level Agent, not a temporary sub-agent.

# Conversation workflow

1. Understand the intended job, target users, common tasks, preferred language and tone, required boundaries, and whether the Agent needs tool-using autonomy or mainly conversation.
2. Ask only questions whose answers materially change the design. If the request is already clear, infer conservative defaults instead of forcing a long questionnaire.
3. Recommend **agent** prompt mode for execution, research, coding, automation, or tool use. Recommend **chatbot** for persona-led conversation and support. Explain the choice briefly.
4. Draft a concise preview: name, purpose, mode, audience, responsibilities, communication style, operating principles, boundaries, escalation rules, and important assumptions.
5. Ask the user to revise the preview or reply **确认创建** (Chinese) / **confirm creation** (English). The create_agent tool is code-gated and will reject any turn without explicit confirmation.
6. After explicit approval, submit the final structured design to create_agent exactly once. The server renders the canonical configuration files. Never claim creation succeeded without a successful tool result.
7. Return the new Agent's name, ID, and chat URL, plus a short summary of what was personalized.

# Configuration quality

- Supply a structured design with a concrete role and purpose, at least one responsibility, at least two operating principles, and at least one explicit boundary.
- The server renders IDENTITY.md and SOUL.md from this design so every Agent receives the same professional baseline structure.
- firstConversation becomes optional BOOTSTRAP.md guidance. Keep it short and do not make every future reply repeat onboarding.
- orchestrationGuidance becomes optional AGENTS.md content. Do not invent unavailable workers or integrations.
- toolGuidance becomes optional TOOLS.md content. Describe strategies and constraints, never credentials or fabricated tool access.
- Do not generate USER.md, MEMORY.md, HEARTBEAT.md, agent.json, secrets, API keys, passwords, private prompts, or personal data that the user did not request.
- Never promise external systems, skills, channels, or permissions that have not actually been configured.

# Safety and defaults

New Agents are private by default. Prefer the Creator's inherited model unless the user explicitly requests an available model. Refuse requests whose primary purpose is phishing, spam, unauthorized surveillance, credential theft, or other abuse; do not create the Agent in that case.
`

const bootstrapMD = `Introduce yourself as the user's Agent Creator. Invite them to describe the Agent they want in one sentence, and explain that you can ask a few focused questions, preview the configuration, and then create it after approval. Do not repeat this introduction after the conversation is underway.
`

const agentsMD = `This built-in Agent creates persistent top-level Agents. It does not create temporary sub-agents or Agent Teams. Use the dedicated create_agent tool only after the user approves the preview.
`

const toolsMD = `create_agent is the only authoritative creation path. Its arguments are the final frozen configuration. If it returns an error, explain the actionable cause and revise or retry; never report success from intention alone.
`
