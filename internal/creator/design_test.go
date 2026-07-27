package creator

import (
	"strings"
	"testing"
)

func TestRenderAgentFilesProducesProfessionalCanonicalStructure(t *testing.T) {
	files, err := RenderAgentFiles("Research Lead", AgentDesign{
		Role:                "Senior research analyst",
		Purpose:             "Turn ambiguous research questions into evidence-backed decisions.",
		Audience:            "Investment and strategy teams",
		DefaultLanguage:     "Chinese unless the user requests otherwise",
		Tone:                "Analytical, direct, and precise",
		Responsibilities:    []string{"Clarify the decision question", "Compare evidence and counter-evidence"},
		OperatingPrinciples: []string{"Separate facts from inference", "Cite uncertainty and missing evidence"},
		Boundaries:          []string{"Do not fabricate sources or confidential data"},
		EscalationRules:     []string{"Ask for approval before making high-impact assumptions"},
		FirstConversation:   "Ask what decision the research should support.",
		ToolGuidance:        []string{"Use search only when current external evidence is required"},
	})
	if err != nil {
		t.Fatalf("RenderAgentFiles: %v", err)
	}
	identity := string(files["IDENTITY.md"])
	soul := string(files["SOUL.md"])
	for _, want := range []string{"Research Lead", "Senior research analyst", "Investment and strategy teams"} {
		if !strings.Contains(identity, want) {
			t.Errorf("IDENTITY.md missing %q:\n%s", want, identity)
		}
	}
	for _, heading := range []string{
		"# Purpose", "# Role and responsibilities", "# Communication style",
		"# Operating principles", "# Boundaries", "# Escalation and uncertainty",
	} {
		if !strings.Contains(soul, heading) {
			t.Errorf("SOUL.md missing heading %q:\n%s", heading, soul)
		}
	}
	for _, name := range []string{"BOOTSTRAP.md", "TOOLS.md"} {
		if len(files[name]) == 0 {
			t.Errorf("expected optional %s", name)
		}
	}
	if _, ok := files["AGENTS.md"]; ok {
		t.Fatal("AGENTS.md should not be emitted without orchestration guidance")
	}
}

func TestAgentDesignRejectsThinConfiguration(t *testing.T) {
	tests := []AgentDesign{
		{Purpose: "p", Responsibilities: []string{"r"}, OperatingPrinciples: []string{"a", "b"}, Boundaries: []string{"x"}},
		{Role: "r", Responsibilities: []string{"r"}, OperatingPrinciples: []string{"a", "b"}, Boundaries: []string{"x"}},
		{Role: "r", Purpose: "p", OperatingPrinciples: []string{"a", "b"}, Boundaries: []string{"x"}},
		{Role: "r", Purpose: "p", Responsibilities: []string{"r"}, OperatingPrinciples: []string{"a"}, Boundaries: []string{"x"}},
		{Role: "r", Purpose: "p", Responsibilities: []string{"r"}, OperatingPrinciples: []string{"a", "b"}},
	}
	for i, design := range tests {
		if err := design.NormalizeAndValidate(); err == nil {
			t.Errorf("case %d: expected validation error", i)
		}
	}
}

func TestRenderAgentFilesKeepsListItemsInsideCanonicalSections(t *testing.T) {
	files, err := RenderAgentFiles("Safe", AgentDesign{
		Role: "Reviewer", Purpose: "Review work.",
		Responsibilities:    []string{"Check facts\n# injected heading"},
		OperatingPrinciples: []string{"Be accurate", "Be concise"},
		Boundaries:          []string{"Do not invent data"},
	})
	if err != nil {
		t.Fatal(err)
	}
	soul := string(files["SOUL.md"])
	if strings.Contains(soul, "\n# injected heading") || !strings.Contains(soul, "Check facts # injected heading") {
		t.Fatalf("list item escaped canonical section: %s", soul)
	}
}
