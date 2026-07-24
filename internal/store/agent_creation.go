package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"
)

// Errors returned by CreateAgentBundle. Callers can use errors.Is to turn
// these into stable, user-facing messages without parsing driver errors.
var (
	ErrAgentOwnerNotFound = errors.New("store: agent owner not found")
	ErrAgentOwnerDisabled = errors.New("store: agent owner is disabled")
	ErrAgentOwnerRole     = errors.New("store: agent owner cannot own agents")
	ErrAgentQuotaExceeded = errors.New("store: agent quota exceeded")
	ErrAgentNameExists    = errors.New("store: agent name already exists")
	ErrAgentIDExists      = errors.New("store: agent id already exists")
)

// AgentBundle is the complete durable definition of a newly-created Agent.
// The record, scoped defaults, and identity files are inserted in one SQL
// transaction so a failed create never leaves a half-configured Agent.
type AgentBundle struct {
	Agent AgentRecord
	// Defaults is written to the agent-scoped agents.defaults config row.
	// Typical keys are model and promptMode.
	Defaults map[string]interface{}
	// Files are owner-keyed identity files accepted from self-service
	// creators. This intentionally uses the narrow five-file allowlist.
	Files map[string][]byte
	// ProvisioningFiles and Settings are trusted platform-only inputs used
	// by admin fork/provisioning. They are still allowlisted by the store,
	// but may include additional identity/knowledge files and skills.entries.
	ProvisioningFiles map[string][]byte
	Settings          map[string]map[string]interface{}
	Knowledge         []AgentKnowledgeBundle

	// BypassQuota is reserved for trusted platform-created built-ins and
	// explicit platform-admin provisioning. It must never be populated from
	// an LLM tool argument.
	BypassQuota bool
	// SkipNameConflict lets a deterministic built-in coexist with a user Agent
	// that happens to have the same display name. Normal user creation keeps
	// this false to avoid ambiguous names in the UI and CLI.
	SkipNameConflict bool
}

// AgentKnowledgeBundle is the derived search index for one raw knowledge file
// included in ProvisioningFiles. Both raw content and chunks commit with the
// Agent row, so a failed admin fork cannot leave a partially usable Agent.
type AgentKnowledgeBundle struct {
	Path   string
	Hash   string
	Chunks []string
}

// AgentBundleCreator is a narrow capability interface. Keeping it separate
// from Store avoids forcing every Store test double to implement provisioning,
// while DBStore provides the production implementation.
type AgentBundleCreator interface {
	CreateAgentBundle(ctx context.Context, bundle *AgentBundle) error
}

// IsBuiltinAgent reports whether an Agent is platform-provisioned rather than
// user-created. Built-ins remain visible in the Agent list but do not consume
// the user's self-service agent_quota.
func IsBuiltinAgent(agent AgentRecord) bool {
	if agent.Config == nil {
		return false
	}
	v, _ := agent.Config["builtin"].(string)
	return strings.TrimSpace(v) != ""
}

var agentBundleFiles = map[string]bool{
	"SOUL.md":      true,
	"IDENTITY.md":  true,
	"BOOTSTRAP.md": true,
	"AGENTS.md":    true,
	"TOOLS.md":     true,
}

var agentProvisioningFiles = map[string]bool{
	"SOUL.md": true, "IDENTITY.md": true, "BOOTSTRAP.md": true,
	"AGENTS.md": true, "TOOLS.md": true, "HEARTBEAT.md": true,
	"KNOWLEDGE.md": true, "agent.json": true,
}

var agentProvisioningSettings = map[string]bool{
	"agents.defaults": true,
	"skills.entries":  true,
}

func validAgentProvisioningFile(name string) bool {
	if agentProvisioningFiles[name] {
		return true
	}
	return strings.HasPrefix(name, "knowledge/") && path.Clean(name) == name && name != "knowledge/"
}

// CreateAgentBundle atomically inserts a private top-level Agent, its
// agent-scoped defaults, and owner-keyed identity files. It uses insert-only
// statements: an ID collision can never overwrite an existing Agent.
func (d *DBStore) CreateAgentBundle(ctx context.Context, bundle *AgentBundle) error {
	const maxAttempts = 4
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err := d.createAgentBundleOnce(ctx, bundle)
		if d.dialect != "sqlite" || !isSQLiteBusy(err) || attempt == maxAttempts-1 {
			return err
		}
		// A second SQLite connection can lose the read→write race with a
		// committed creator transaction and receive BUSY_SNAPSHOT. Roll the
		// whole transaction back and retry from a fresh snapshot.
		delay := time.Duration(attempt+1) * 25 * time.Millisecond
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
	return nil
}

func isSQLiteBusy(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "sqlite_busy") || strings.Contains(msg, "database is locked")
}

func (d *DBStore) createAgentBundleOnce(ctx context.Context, bundle *AgentBundle) error {
	if bundle == nil {
		return errors.New("store: agent bundle is required")
	}
	agent := &bundle.Agent
	agent.ID = strings.TrimSpace(agent.ID)
	agent.UserID = strings.TrimSpace(agent.UserID)
	agent.Name = strings.TrimSpace(agent.Name)
	if agent.ID == "" || agent.UserID == "" || agent.Name == "" {
		return errors.New("store: agent bundle requires id, user_id, and name")
	}
	for name := range bundle.Files {
		if !agentBundleFiles[name] {
			return fmt.Errorf("store: unsupported agent bundle file %q", name)
		}
	}
	for name := range bundle.ProvisioningFiles {
		if !validAgentProvisioningFile(name) {
			return fmt.Errorf("store: unsupported provisioning file %q", name)
		}
		if _, duplicate := bundle.Files[name]; duplicate {
			return fmt.Errorf("store: duplicate bundle file %q", name)
		}
	}
	for name := range bundle.Settings {
		if !agentProvisioningSettings[name] {
			return fmt.Errorf("store: unsupported provisioning setting %q", name)
		}
	}
	for _, knowledge := range bundle.Knowledge {
		if !strings.HasPrefix(knowledge.Path, "knowledge/") || path.Clean(knowledge.Path) != knowledge.Path {
			return fmt.Errorf("store: invalid knowledge path %q", knowledge.Path)
		}
		if _, ok := bundle.ProvisioningFiles[knowledge.Path]; !ok {
			return fmt.Errorf("store: knowledge path %q has no raw provisioning file", knowledge.Path)
		}
	}

	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Serialize creation per owner. Postgres needs an explicit row lock;
	// SQLite DBStore is configured with MaxOpenConns(1), so its write
	// transactions are already process-serialized.
	ownerQuery := fmt.Sprintf(`SELECT role, status, agent_quota FROM users WHERE id = %s`, d.ph(1))
	if d.dialect == "postgres" {
		ownerQuery += " FOR UPDATE"
	}
	var role, status string
	var quota int64
	if err := tx.QueryRowContext(ctx, ownerQuery, agent.UserID).Scan(&role, &status, &quota); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAgentOwnerNotFound
		}
		return err
	}
	if status != "active" {
		return ErrAgentOwnerDisabled
	}
	if role != "user" && role != "super_admin" {
		return ErrAgentOwnerRole
	}

	rows, err := tx.QueryContext(ctx,
		fmt.Sprintf(`SELECT name, config FROM agents WHERE user_id = %s`, d.ph(1)), agent.UserID)
	if err != nil {
		return err
	}
	ownedCount := int64(0)
	nameConflict := false
	for rows.Next() {
		var name, rawConfig string
		if err := rows.Scan(&name, &rawConfig); err != nil {
			rows.Close()
			return err
		}
		var cfg map[string]interface{}
		_ = json.Unmarshal([]byte(rawConfig), &cfg)
		if builtin, _ := cfg["builtin"].(string); strings.TrimSpace(builtin) == "" {
			ownedCount++
		}
		if strings.EqualFold(strings.TrimSpace(name), agent.Name) {
			nameConflict = true
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if nameConflict && !bundle.SkipNameConflict {
		return ErrAgentNameExists
	}
	if !bundle.BypassQuota && quota >= 0 && ownedCount >= quota {
		return fmt.Errorf("%w (%d)", ErrAgentQuotaExceeded, quota)
	}

	now := time.Now().UTC()
	if agent.CreatedAt.IsZero() {
		agent.CreatedAt = now
	}
	agent.UpdatedAt = now
	agent.IsPublic = false // conversational creation is private by default
	cfgData, err := json.Marshal(agent.Config)
	if err != nil {
		return fmt.Errorf("store: marshal agent config: %w", err)
	}
	insertAgent := fmt.Sprintf(`INSERT INTO agents
		(id, user_id, name, config, is_public, created_at, updated_at)
		VALUES (%s, %s, %s, %s, %s, %s, %s)`,
		d.ph(1), d.ph(2), d.ph(3), d.ph(4), d.ph(5), d.ph(6), d.ph(7))
	if _, err := tx.ExecContext(ctx, insertAgent,
		agent.ID, agent.UserID, agent.Name, string(cfgData), false, agent.CreatedAt, agent.UpdatedAt); err != nil {
		if isUniqueViolation(err) {
			return ErrAgentIDExists
		}
		return err
	}

	settings := make(map[string]map[string]interface{}, len(bundle.Settings)+1)
	for name, data := range bundle.Settings {
		copyData := make(map[string]interface{}, len(data))
		for k, v := range data {
			copyData[k] = v
		}
		settings[name] = copyData
	}
	if len(bundle.Defaults) > 0 {
		defaults := settings["agents.defaults"]
		if defaults == nil {
			defaults = map[string]interface{}{}
			settings["agents.defaults"] = defaults
		}
		for k, v := range bundle.Defaults {
			defaults[k] = v
		}
	}
	settingNames := make([]string, 0, len(settings))
	for name := range settings {
		settingNames = append(settingNames, name)
	}
	sort.Strings(settingNames)
	insertConfig := fmt.Sprintf(`INSERT INTO configs
		(id, kind, scope, scope_id, name, enabled, data, created_at, updated_at)
		VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s)`,
		d.ph(1), d.ph(2), d.ph(3), d.ph(4), d.ph(5), d.ph(6), d.ph(7), d.ph(8), d.ph(9))
	for _, name := range settingNames {
		data, err := json.Marshal(settings[name])
		if err != nil {
			return fmt.Errorf("store: marshal agent setting %s: %w", name, err)
		}
		if _, err := tx.ExecContext(ctx, insertConfig,
			randomConfigID(), KindSetting, "agent", agent.ID, name, true,
			string(data), now, now); err != nil {
			return err
		}
	}

	files := make(map[string][]byte, len(bundle.Files)+len(bundle.ProvisioningFiles))
	for name, data := range bundle.Files {
		files[name] = data
	}
	for name, data := range bundle.ProvisioningFiles {
		files[name] = data
	}
	filenames := make([]string, 0, len(files))
	for name := range files {
		filenames = append(filenames, name)
	}
	sort.Strings(filenames)
	insertFile := fmt.Sprintf(`INSERT INTO agent_files
		(agent_id, user_id, filename, content, updated_at)
		VALUES (%s, %s, %s, %s, %s)`, d.ph(1), d.ph(2), d.ph(3), d.ph(4), d.ph(5))
	for _, name := range filenames {
		if _, err := tx.ExecContext(ctx, insertFile,
			agent.ID, agent.UserID, name, string(files[name]), now); err != nil {
			return err
		}
	}

	insertChunk := fmt.Sprintf(`INSERT INTO agent_knowledge_chunks
		(agent_id, user_id, path, hash, chunk_index, content, created_at, updated_at)
		VALUES (%s, %s, %s, %s, %s, %s, %s, %s)`,
		d.ph(1), d.ph(2), d.ph(3), d.ph(4), d.ph(5), d.ph(6), d.ph(7), d.ph(8))
	for _, knowledge := range bundle.Knowledge {
		for i, chunk := range knowledge.Chunks {
			chunk = strings.TrimSpace(chunk)
			if chunk == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, insertChunk,
				agent.ID, agent.UserID, knowledge.Path, knowledge.Hash, i, chunk, now, now); err != nil {
				return err
			}
		}
	}

	return tx.Commit()
}
