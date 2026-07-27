package creator

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	maxDesignFieldRunes     = 2000
	maxDesignListItems      = 16
	maxDesignListItemsTotal = 48
	maxRenderedFileBytes    = 64 * 1024
	maxRenderedFilesTotal   = 128 * 1024
)

// AgentDesign is the structured, model-authored specification used to render
// professional identity files. Keeping structure in trusted code makes every
// Creator-produced Agent start with an explicit purpose, responsibilities,
// operating principles, boundaries, and escalation behavior instead of
// accepting arbitrary non-empty Markdown as "professional".
type AgentDesign struct {
	Role                  string   `json:"role"`
	Purpose               string   `json:"purpose"`
	Audience              string   `json:"audience,omitempty"`
	DefaultLanguage       string   `json:"defaultLanguage,omitempty"`
	Tone                  string   `json:"tone,omitempty"`
	Responsibilities      []string `json:"responsibilities"`
	OperatingPrinciples   []string `json:"operatingPrinciples"`
	Boundaries            []string `json:"boundaries"`
	EscalationRules       []string `json:"escalationRules,omitempty"`
	OutputStyle           string   `json:"outputStyle,omitempty"`
	FirstConversation     string   `json:"firstConversation,omitempty"`
	ToolGuidance          []string `json:"toolGuidance,omitempty"`
	OrchestrationGuidance []string `json:"orchestrationGuidance,omitempty"`
}

// NormalizeAndValidate applies conservative defaults and rejects designs too
// thin to produce a useful Agent. It intentionally validates semantic
// structure rather than English heading names so multilingual Agents work.
func (d *AgentDesign) NormalizeAndValidate() error {
	if d == nil {
		return errors.New("design is required")
	}
	d.Role = strings.TrimSpace(d.Role)
	d.Purpose = strings.TrimSpace(d.Purpose)
	d.Audience = defaultText(d.Audience, "The current user")
	d.DefaultLanguage = defaultText(d.DefaultLanguage, "Match the user's language")
	d.Tone = defaultText(d.Tone, "Professional, clear, and concise")
	d.OutputStyle = defaultText(d.OutputStyle, "Lead with the result, then provide concise structured detail")
	d.FirstConversation = strings.TrimSpace(d.FirstConversation)
	d.Responsibilities = normalizeList(d.Responsibilities)
	d.OperatingPrinciples = normalizeList(d.OperatingPrinciples)
	d.Boundaries = normalizeList(d.Boundaries)
	d.EscalationRules = normalizeList(d.EscalationRules)
	d.ToolGuidance = normalizeList(d.ToolGuidance)
	d.OrchestrationGuidance = normalizeList(d.OrchestrationGuidance)
	d.Role = inlineText(d.Role)
	d.Audience = inlineText(d.Audience)
	d.DefaultLanguage = inlineText(d.DefaultLanguage)
	d.Tone = inlineText(d.Tone)
	d.OutputStyle = inlineText(d.OutputStyle)

	if d.Role == "" {
		return errors.New("design.role is required")
	}
	if d.Purpose == "" {
		return errors.New("design.purpose is required")
	}
	if len(d.Responsibilities) == 0 {
		return errors.New("design.responsibilities must contain at least one concrete responsibility")
	}
	if len(d.OperatingPrinciples) < 2 {
		return errors.New("design.operatingPrinciples must contain at least two principles")
	}
	if len(d.Boundaries) == 0 {
		return errors.New("design.boundaries must contain at least one boundary")
	}
	if len(d.EscalationRules) == 0 {
		d.EscalationRules = []string{"Ask the user for clarification or approval when uncertainty could materially change the outcome"}
	}

	fields := map[string]string{
		"role": d.Role, "purpose": d.Purpose, "audience": d.Audience,
		"defaultLanguage": d.DefaultLanguage, "tone": d.Tone,
		"outputStyle": d.OutputStyle, "firstConversation": d.FirstConversation,
	}
	for name, value := range fields {
		if utf8.RuneCountInString(value) > maxDesignFieldRunes {
			return fmt.Errorf("design.%s is too long (max %d characters)", name, maxDesignFieldRunes)
		}
	}
	lists := map[string][]string{
		"responsibilities": d.Responsibilities, "operatingPrinciples": d.OperatingPrinciples,
		"boundaries": d.Boundaries, "escalationRules": d.EscalationRules,
		"toolGuidance": d.ToolGuidance, "orchestrationGuidance": d.OrchestrationGuidance,
	}
	totalItems := 0
	for name, values := range lists {
		totalItems += len(values)
		if len(values) > maxDesignListItems {
			return fmt.Errorf("design.%s has too many items (max %d)", name, maxDesignListItems)
		}
		for _, value := range values {
			if utf8.RuneCountInString(value) > maxDesignFieldRunes {
				return fmt.Errorf("design.%s item is too long (max %d characters)", name, maxDesignFieldRunes)
			}
		}
	}
	if totalItems > maxDesignListItemsTotal {
		return fmt.Errorf("design contains too many list items (max %d total)", maxDesignListItemsTotal)
	}
	return nil
}

// RenderAgentFiles converts a validated structured design into the canonical
// FastClaw identity files. Optional files are emitted only when the design
// contains relevant guidance.
func RenderAgentFiles(name string, d AgentDesign) (map[string][]byte, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("agent name is required")
	}
	if err := d.NormalizeAndValidate(); err != nil {
		return nil, err
	}

	identity := "# Identity\n\n" +
		"- **Name:** " + name + "\n" +
		"- **Role:** " + d.Role + "\n" +
		"- **Purpose:** " + d.Purpose + "\n" +
		"- **Audience:** " + d.Audience + "\n" +
		"- **Default language:** " + d.DefaultLanguage + "\n"

	var soul strings.Builder
	soul.WriteString("# Purpose\n\n")
	soul.WriteString(d.Purpose)
	soul.WriteString("\n\n# Role and responsibilities\n\n")
	soul.WriteString("You act as **" + d.Role + "** for " + d.Audience + ".\n\n")
	writeMarkdownList(&soul, d.Responsibilities)
	soul.WriteString("\n# Communication style\n\n")
	soul.WriteString("- **Language:** " + d.DefaultLanguage + "\n")
	soul.WriteString("- **Tone:** " + d.Tone + "\n")
	soul.WriteString("- **Output:** " + d.OutputStyle + "\n")
	soul.WriteString("\n# Operating principles\n\n")
	writeMarkdownList(&soul, d.OperatingPrinciples)
	soul.WriteString("\n# Boundaries\n\n")
	writeMarkdownList(&soul, d.Boundaries)
	soul.WriteString("\n# Escalation and uncertainty\n\n")
	writeMarkdownList(&soul, d.EscalationRules)

	files := map[string][]byte{
		"IDENTITY.md": []byte(identity),
		"SOUL.md":     []byte(soul.String()),
	}
	if d.FirstConversation != "" {
		files["BOOTSTRAP.md"] = []byte("# First conversation\n\n" + d.FirstConversation + "\n")
	}
	if len(d.OrchestrationGuidance) > 0 {
		var body strings.Builder
		body.WriteString("# Orchestration guidance\n\n")
		writeMarkdownList(&body, d.OrchestrationGuidance)
		files["AGENTS.md"] = []byte(body.String())
	}
	if len(d.ToolGuidance) > 0 {
		var body strings.Builder
		body.WriteString("# Tool strategy and constraints\n\n")
		writeMarkdownList(&body, d.ToolGuidance)
		files["TOOLS.md"] = []byte(body.String())
	}
	totalBytes := 0
	for filename, body := range files {
		if len(body) > maxRenderedFileBytes {
			return nil, fmt.Errorf("%s is too large (max %d bytes)", filename, maxRenderedFileBytes)
		}
		totalBytes += len(body)
	}
	if totalBytes > maxRenderedFilesTotal {
		return nil, fmt.Errorf("rendered Agent files are too large (max %d bytes total)", maxRenderedFilesTotal)
	}
	return files, nil
}

func defaultText(value, fallback string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return fallback
}

func normalizeList(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]struct{}{}
	for _, value := range values {
		value = inlineText(value)
		if value == "" {
			continue
		}
		key := strings.ToLower(value)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, value)
	}
	return out
}

func inlineText(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func writeMarkdownList(dst *strings.Builder, values []string) {
	for _, value := range values {
		dst.WriteString("- ")
		dst.WriteString(value)
		dst.WriteByte('\n')
	}
}
