package setup

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fastclaw-ai/fastclaw/internal/auth"
	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/teamflow"
	"github.com/fastclaw-ai/fastclaw/internal/users"
)

type teamProjectDetail struct {
	Project      *store.TeamProjectRecord         `json:"project"`
	Tasks        []store.TeamTaskRecord           `json:"tasks"`
	Dependencies []store.TeamTaskDependencyRecord `json:"dependencies"`
	Iterations   []store.TeamLoopIterationRecord  `json:"iterations"`
}

type teamProjectTransitionRequest struct {
	TargetStatus    string `json:"targetStatus"`
	ExpectedVersion int64  `json:"expectedVersion"`
}

type teamOutboxRetryRequest struct {
	Destination string `json:"destination"`
}

func (s *Server) requireDurableTeamUser(w http.ResponseWriter, r *http.Request, write bool) (string, bool) {
	ident, ok := auth.FromContext(r.Context())
	if !ok {
		jsonResponse(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return "", false
	}
	if write && !s.requireWritable(w, r) {
		return "", false
	}
	if ident.AuthMethod == "apikey" && ident.APIKeyType == users.APIKeyTypeAgent {
		jsonResponse(w, http.StatusForbidden, map[string]any{"error": "user or admin authentication required"})
		return "", false
	}
	uid := ident.EffectiveUserID()
	if uid == "" {
		jsonResponse(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return "", false
	}
	return uid, true
}

func (s *Server) requireOwnedDurableTeam(w http.ResponseWriter, r *http.Request, write bool) (string, string, bool) {
	uid, ok := s.requireDurableTeamUser(w, r, write)
	if !ok {
		return "", "", false
	}
	teamID := strings.TrimSpace(r.PathValue("id"))
	if teamID == "" {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "team id is required"})
		return "", "", false
	}
	_, found, err := s.loadOwnedTeam(r.Context(), uid, teamID)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return "", "", false
	}
	if !found {
		jsonResponse(w, http.StatusNotFound, map[string]any{"error": "team not found"})
		return "", "", false
	}
	return uid, teamID, true
}

func (s *Server) requireOwnedTeamProject(w http.ResponseWriter, r *http.Request, write bool) (string, string, *store.TeamProjectRecord, bool) {
	uid, teamID, ok := s.requireOwnedDurableTeam(w, r, write)
	if !ok {
		return "", "", nil, false
	}
	projectID := strings.TrimSpace(r.PathValue("projectId"))
	if projectID == "" {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "project id is required"})
		return "", "", nil, false
	}
	project, err := teamflow.New(s.dataStore).GetProject(r.Context(), uid, projectID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && project.TeamID != teamID) {
		jsonResponse(w, http.StatusNotFound, map[string]any{"error": "project not found"})
		return "", "", nil, false
	}
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return "", "", nil, false
	}
	return uid, teamID, project, true
}

func writeTeamFlowError(w http.ResponseWriter, err error) {
	status, code := http.StatusInternalServerError, "team_flow_internal"
	switch {
	case errors.Is(err, store.ErrNotFound):
		status, code = http.StatusNotFound, "team_flow_not_found"
	case errors.Is(err, store.ErrTeamFlowConflict):
		status, code = http.StatusConflict, "team_flow_conflict"
	case errors.Is(err, store.ErrTeamFlowInvariant):
		status, code = http.StatusConflict, "team_flow_invariant"
	case strings.HasPrefix(err.Error(), "teamflow:"), strings.HasPrefix(err.Error(), "store: unsupported"):
		status, code = http.StatusBadRequest, "team_flow_invalid"
	}
	jsonResponse(w, status, map[string]any{"error": err.Error(), "code": code})
}

func decodeTeamFlowJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "invalid request: " + err.Error()})
		return false
	}
	return true
}

func (s *Server) handleListTeamProjects(w http.ResponseWriter, r *http.Request) {
	uid, teamID, ok := s.requireOwnedDurableTeam(w, r, false)
	if !ok {
		return
	}
	projects, err := teamflow.New(s.dataStore).ListProjects(r.Context(), uid, teamID)
	if err != nil {
		writeTeamFlowError(w, err)
		return
	}
	if projects == nil {
		projects = []store.TeamProjectRecord{}
	}
	jsonResponse(w, http.StatusOK, map[string]any{"projects": projects})
}

func (s *Server) handleGetTeamProject(w http.ResponseWriter, r *http.Request) {
	uid, _, project, ok := s.requireOwnedTeamProject(w, r, false)
	if !ok {
		return
	}
	flow := teamflow.New(s.dataStore)
	tasks, err := flow.ListTasks(r.Context(), uid, project.ID)
	if err != nil {
		writeTeamFlowError(w, err)
		return
	}
	dependencies, err := s.dataStore.ListTeamTaskDependencies(r.Context(), uid, project.ID)
	if err != nil {
		writeTeamFlowError(w, err)
		return
	}
	iterations, err := flow.ListLoopIterations(r.Context(), uid, project.ID)
	if err != nil {
		writeTeamFlowError(w, err)
		return
	}
	if tasks == nil {
		tasks = []store.TeamTaskRecord{}
	}
	if dependencies == nil {
		dependencies = []store.TeamTaskDependencyRecord{}
	}
	if iterations == nil {
		iterations = []store.TeamLoopIterationRecord{}
	}
	jsonResponse(w, http.StatusOK, teamProjectDetail{
		Project: project, Tasks: tasks, Dependencies: dependencies, Iterations: iterations,
	})
}

func (s *Server) handleListTeamProjectEvents(w http.ResponseWriter, r *http.Request) {
	uid, _, project, ok := s.requireOwnedTeamProject(w, r, false)
	if !ok {
		return
	}
	afterSequence := int64(0)
	if raw := strings.TrimSpace(r.URL.Query().Get("afterSequence")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "afterSequence must be a non-negative integer"})
			return
		}
		afterSequence = parsed
	}
	events, err := s.dataStore.ListTeamEvents(r.Context(), uid, project.ID, afterSequence)
	if err != nil {
		writeTeamFlowError(w, err)
		return
	}
	if events == nil {
		events = []store.TeamEventRecord{}
	}
	jsonResponse(w, http.StatusOK, map[string]any{"events": events})
}

func (s *Server) handleTransitionTeamProject(w http.ResponseWriter, r *http.Request) {
	uid, _, project, ok := s.requireOwnedTeamProject(w, r, true)
	if !ok {
		return
	}
	var req teamProjectTransitionRequest
	if !decodeTeamFlowJSON(w, r, &req) {
		return
	}
	if req.ExpectedVersion <= 0 {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "expectedVersion must be positive"})
		return
	}
	target := strings.ToLower(strings.TrimSpace(req.TargetStatus))
	var eventType string
	switch target {
	case teamflow.ProjectPaused:
		if project.Status != teamflow.ProjectActive {
			jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "only active projects can be paused"})
			return
		}
		eventType = "project_paused"
	case teamflow.ProjectActive:
		if project.Status != teamflow.ProjectPaused && project.Status != teamflow.ProjectBlocked {
			jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "only paused or blocked projects can be resumed"})
			return
		}
		eventType = "project_resumed"
	case teamflow.ProjectCancelled:
		eventType = "project_cancelled"
	default:
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "targetStatus must be paused, active, or cancelled"})
		return
	}
	destination := ""
	if target == teamflow.ProjectActive {
		destination = "local"
	}
	eventKey := "human:" + uid + ":" + project.ID + ":" + eventType + ":v" + strconv.FormatInt(req.ExpectedVersion, 10)
	flow := teamflow.New(s.dataStore)
	updated, err := flow.TransitionProject(r.Context(), uid, project.ID, target, req.ExpectedVersion, teamflow.Event{
		ActorAgentID:   "human:" + uid,
		EventType:      eventType,
		Payload:        map[string]any{"projectId": project.ID, "targetStatus": target, "expectedVersion": req.ExpectedVersion},
		Destination:    destination,
		IdempotencyKey: eventKey,
	})
	if err != nil {
		writeTeamFlowError(w, err)
		return
	}
	promoted := []store.TeamTaskRecord{}
	reconciliationQueued := false
	if target == teamflow.ProjectActive {
		promoted, err = flow.PromoteReadyTasks(r.Context(), uid, project.ID, "local", eventKey+":reconcile")
		if err != nil {
			reconciliationQueued = true
			promoted = []store.TeamTaskRecord{}
			slog.Warn("synchronous Team project resume reconciliation failed; durable retry remains queued", "project", project.ID, "error", err)
		}
		if promoted == nil {
			promoted = []store.TeamTaskRecord{}
		}
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"project": updated, "promotedTasks": promoted, "reconciliationQueued": reconciliationQueued,
	})
}

func (s *Server) handleListTeamOutbox(w http.ResponseWriter, r *http.Request) {
	uid, teamID, ok := s.requireOwnedDurableTeam(w, r, false)
	if !ok {
		return
	}
	status := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 || parsed > 1000 {
			jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "limit must be between 1 and 1000"})
			return
		}
		limit = parsed
	}
	deliveries, err := s.dataStore.ListTeamOutboxByTeam(r.Context(), uid, teamID, status, limit)
	if err != nil {
		writeTeamFlowError(w, err)
		return
	}
	if deliveries == nil {
		deliveries = []store.TeamOutboxDelivery{}
	}
	jsonResponse(w, http.StatusOK, map[string]any{"deliveries": deliveries})
}

func (s *Server) handleRetryTeamOutbox(w http.ResponseWriter, r *http.Request) {
	uid, teamID, ok := s.requireOwnedDurableTeam(w, r, true)
	if !ok {
		return
	}
	eventID := strings.TrimSpace(r.PathValue("eventId"))
	if eventID == "" {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "event id is required"})
		return
	}
	var req teamOutboxRetryRequest
	if !decodeTeamFlowJSON(w, r, &req) {
		return
	}
	destination := strings.TrimSpace(req.Destination)
	if destination == "" {
		destination = "local"
	}
	requeued, err := s.dataStore.RequeueTeamOutbox(r.Context(), uid, teamID, eventID, destination, time.Now().UTC())
	if err != nil {
		writeTeamFlowError(w, err)
		return
	}
	if !requeued {
		jsonResponse(w, http.StatusConflict, map[string]any{
			"error": "failed delivery was not found in this Team or is no longer eligible for retry",
			"code":  "team_outbox_not_retryable",
		})
		return
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"ok": true, "eventId": eventID, "destination": destination, "deliveryStatus": "pending",
	})
}
