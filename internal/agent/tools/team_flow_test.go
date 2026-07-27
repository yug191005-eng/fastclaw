package tools

import "testing"

func TestValidateLoopProjectRequiresFixedContract(t *testing.T) {
	req := ProjectFlowRequest{
		Action: "create", ProjectID: "loop", Mode: "LOOP", Goal: "improve",
		AcceptanceCriteria: "quality threshold",
	}
	if err := validateProjectFlowRequest(req); err == nil {
		t.Fatal("accepted LOOP create without iterationTemplate")
	}
	req.IterationTemplate = "execute, review, and decide"
	if err := validateProjectFlowRequest(req); err != nil {
		t.Fatalf("valid LOOP create: %v", err)
	}
}

func TestValidateRevisionRequiresFeedbackAndAssignee(t *testing.T) {
	req := TaskFlowRequest{
		Action: "transition", ProjectID: "project", TaskID: "task",
		TargetStatus: "revision", ExpectedVersion: 5,
	}
	if err := validateTaskFlowRequest(req); err == nil {
		t.Fatal("accepted revision without feedback and assignee")
	}
	req.AssignedAgentID = "worker"
	req.RevisionFeedback = "add evidence"
	if err := validateTaskFlowRequest(req); err != nil {
		t.Fatalf("valid revision: %v", err)
	}
}
