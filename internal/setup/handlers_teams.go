package setup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/fastclaw-ai/fastclaw/internal/auth"
	"github.com/fastclaw-ai/fastclaw/internal/config"
	"github.com/fastclaw-ai/fastclaw/internal/creator"
	"github.com/fastclaw-ai/fastclaw/internal/scope"
	"github.com/fastclaw-ai/fastclaw/internal/store"
	"github.com/fastclaw-ai/fastclaw/internal/users"
)

const (
	maxTeamWorkers     = 8
	defaultTeamRoomID  = "main"
	teamConfigNS       = "teams"
	defaultDelegations = 8
)

type teamWriteRequest struct {
	Name           string   `json:"name"`
	Description    string   `json:"description,omitempty"`
	ManagerAgentID string   `json:"managerAgentId"`
	LeaderAgentID  string   `json:"leaderAgentId,omitempty"`
	WorkerAgentIDs []string `json:"workerAgentIds"`
	MaxDelegations int      `json:"maxDelegations,omitempty"`
}

type teamAgentView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type teamView struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Description    string          `json:"description,omitempty"`
	LeaderAgentID  string          `json:"leaderAgentId"`
	ManagerAgentID string          `json:"managerAgentId"`
	WorkerAgentIDs []string        `json:"workerAgentIds"`
	MaxDelegations int             `json:"maxDelegations"`
	Leader         teamAgentView   `json:"leader"`
	Manager        teamAgentView   `json:"manager"`
	Workers        []teamAgentView `json:"workers"`
	RoomID         string          `json:"roomId"`
	RoomSessionID  string          `json:"roomSessionId"`
}

func (s *Server) handleListTeams(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireTeamUser(w, r, false)
	if !ok {
		return
	}
	teams, err := s.loadOwnedTeams(r.Context(), uid)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	out := make([]teamView, 0, len(teams))
	for id, team := range teams {
		view, err := s.buildTeamView(r.Context(), uid, id, team)
		if err == nil {
			out = append(out, view)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if strings.EqualFold(out[i].Name, out[j].Name) {
			return out[i].ID < out[j].ID
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	jsonResponse(w, http.StatusOK, map[string]any{"teams": out})
}

func (s *Server) handleGetTeam(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireTeamUser(w, r, false)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	team, found, err := s.loadOwnedTeam(r.Context(), uid, id)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		jsonResponse(w, http.StatusNotFound, map[string]any{"error": "team not found"})
		return
	}
	view, err := s.buildTeamView(r.Context(), uid, id, team)
	if err != nil {
		jsonResponse(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	jsonResponse(w, http.StatusOK, view)
}

func (s *Server) handleCreateTeam(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireTeamUser(w, r, true)
	if !ok {
		return
	}
	s.teamsConfigMu.Lock()
	defer s.teamsConfigMu.Unlock()
	var req teamWriteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "invalid request: " + err.Error()})
		return
	}
	team, err := s.validateTeam(r.Context(), uid, req)
	if err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	teams, err := s.loadOwnedTeams(r.Context(), uid)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	for _, existing := range teams {
		if strings.EqualFold(existing.Name, team.Name) {
			jsonResponse(w, http.StatusConflict, map[string]any{"error": "a team with that name already exists"})
			return
		}
	}
	id, err := newTeamID()
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	teams[id] = team
	if err := s.saveOwnedTeams(r.Context(), uid, teams); err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.invalidateUser(uid)
	view, _ := s.buildTeamView(r.Context(), uid, id, team)
	jsonResponse(w, http.StatusCreated, view)
}

func (s *Server) handleUpdateTeam(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireTeamUser(w, r, true)
	if !ok {
		return
	}
	s.teamsConfigMu.Lock()
	defer s.teamsConfigMu.Unlock()
	id := strings.TrimSpace(r.PathValue("id"))
	teams, err := s.loadOwnedTeams(r.Context(), uid)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if _, found := teams[id]; !found {
		jsonResponse(w, http.StatusNotFound, map[string]any{"error": "team not found"})
		return
	}
	var req teamWriteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": "invalid request: " + err.Error()})
		return
	}
	team, err := s.validateTeam(r.Context(), uid, req)
	if err != nil {
		jsonResponse(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	for otherID, existing := range teams {
		if otherID != id && strings.EqualFold(existing.Name, team.Name) {
			jsonResponse(w, http.StatusConflict, map[string]any{"error": "a team with that name already exists"})
			return
		}
	}
	teams[id] = team
	if err := s.saveOwnedTeams(r.Context(), uid, teams); err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.invalidateUser(uid)
	view, _ := s.buildTeamView(r.Context(), uid, id, team)
	jsonResponse(w, http.StatusOK, view)
}

func (s *Server) handleDeleteTeam(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireTeamUser(w, r, true)
	if !ok {
		return
	}
	s.teamsConfigMu.Lock()
	defer s.teamsConfigMu.Unlock()
	id := strings.TrimSpace(r.PathValue("id"))
	teams, err := s.loadOwnedTeams(r.Context(), uid)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if _, found := teams[id]; !found {
		jsonResponse(w, http.StatusNotFound, map[string]any{"error": "team not found"})
		return
	}
	delete(teams, id)
	if err := s.saveOwnedTeams(r.Context(), uid, teams); err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.invalidateUser(uid)
	jsonResponse(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleGetTeamRoom(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.requireTeamUser(w, r, false)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	team, found, err := s.loadOwnedTeam(r.Context(), uid, id)
	if err != nil {
		jsonResponse(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		jsonResponse(w, http.StatusNotFound, map[string]any{"error": "team not found"})
		return
	}
	managerID := team.ManagerID()
	manager := s.resolveAgent(r, managerID)
	if manager == nil {
		jsonResponse(w, http.StatusConflict, map[string]any{"error": "team Manager is not available"})
		return
	}
	sessionID := teamRoomSessionID(id)
	view, _ := s.buildTeamView(r.Context(), uid, id, team)
	history := manager.WebChatHistory(sessionID)
	if history == nil {
		history = []map[string]any{}
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"team": view, "history": history,
	})
}

func (s *Server) requireTeamUser(w http.ResponseWriter, r *http.Request, write bool) (string, bool) {
	ident, ok := auth.FromContext(r.Context())
	if !ok {
		jsonResponse(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return "", false
	}
	// The lightweight implementation uses process-local Agent instances and
	// turn gates. Deployment manifests set FASTCLAW_GATEWAY_REPLICAS so Team
	// APIs fail closed instead of claiming cross-replica Agent serialization.
	if !lightweightTeamsAvailable() {
		jsonResponse(w, http.StatusServiceUnavailable, map[string]any{
			"error": "lightweight AgentTeams requires a single FastClaw gateway replica",
			"code":  "agent_teams_single_replica_required",
		})
		return "", false
	}
	if write && !s.requireWritable(w, r) {
		return "", false
	}
	// A type=agent key is scoped to individual Agent APIs. Team membership
	// would amplify that ACL into access to other Workers, so fail closed.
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

func (s *Server) validateTeam(ctx context.Context, uid string, req teamWriteRequest) (config.TeamEntry, error) {
	name := strings.TrimSpace(req.Name)
	managerID := strings.TrimSpace(req.ManagerAgentID)
	leaderID := strings.TrimSpace(req.LeaderAgentID)
	if managerID == "" {
		return config.TeamEntry{}, errors.New("managerAgentId is required")
	}
	// Compatibility for pre-three-layer clients: their Manager remains the
	// coordinator. New clients always send a distinct Leader.
	if leaderID == "" {
		leaderID = managerID
	} else if leaderID == managerID {
		return config.TeamEntry{}, errors.New("leaderAgentId must be different from managerAgentId")
	}
	if name == "" {
		return config.TeamEntry{}, errors.New("team name is required")
	}
	if len([]rune(name)) > 80 {
		return config.TeamEntry{}, errors.New("team name must be 80 characters or fewer")
	}
	seen := map[string]bool{managerID: true, leaderID: true}
	workers := make([]string, 0, len(req.WorkerAgentIDs))
	for _, raw := range req.WorkerAgentIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		workers = append(workers, id)
	}
	if len(workers) == 0 {
		return config.TeamEntry{}, errors.New("at least one distinct Worker is required")
	}
	if len(workers) > maxTeamWorkers {
		return config.TeamEntry{}, errors.New("a team can have at most 8 Workers")
	}
	memberIDs := []string{managerID}
	if leaderID != managerID {
		memberIDs = append(memberIDs, leaderID)
	}
	memberIDs = append(memberIDs, workers...)
	for _, id := range memberIDs {
		rec, err := s.dataStore.GetAgent(ctx, id)
		if err != nil || rec == nil {
			return config.TeamEntry{}, errors.New("agent not found: " + id)
		}
		if rec.UserID != uid {
			return config.TeamEntry{}, errors.New("all Team members must be Agents owned by the current user")
		}
		if creator.IsCreatorRecord(rec) {
			return config.TeamEntry{}, errors.New("the built-in Agent Creator cannot be used as a Team member")
		}
	}
	maxDelegations := req.MaxDelegations
	if maxDelegations == 0 {
		maxDelegations = defaultDelegations
	}
	if maxDelegations < 1 || maxDelegations > 16 {
		return config.TeamEntry{}, errors.New("maxDelegations must be between 1 and 16")
	}
	members := append([]string(nil), memberIDs...)
	return config.TeamEntry{
		Name: name, Description: strings.TrimSpace(req.Description),
		ManagerAgentID: managerID, LeaderAgentID: leaderID,
		WorkerAgentIDs: workers, MaxDelegations: maxDelegations,
		Agents: members, DefaultAgent: managerID, GroupBehavior: "mention-only",
	}, nil
}

func (s *Server) loadOwnedTeams(ctx context.Context, uid string) (map[string]config.TeamEntry, error) {
	teams := map[string]config.TeamEntry{}
	if s.dataStore == nil {
		return teams, errors.New("store not configured")
	}
	rec, err := s.dataStore.GetConfigByName(ctx, store.KindSetting, uid, "", teamConfigNS)
	if errors.Is(err, store.ErrNotFound) || rec == nil {
		return teams, nil
	}
	if err != nil {
		return nil, err
	}
	blob, err := json.Marshal(rec.Data)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(blob, &teams); err != nil {
		return nil, err
	}
	return teams, nil
}

func (s *Server) loadOwnedTeam(ctx context.Context, uid, id string) (config.TeamEntry, bool, error) {
	teams, err := s.loadOwnedTeams(ctx, uid)
	if err != nil {
		return config.TeamEntry{}, false, err
	}
	team, ok := teams[id]
	return team, ok, nil
}

func (s *Server) saveOwnedTeams(ctx context.Context, uid string, teams map[string]config.TeamEntry) error {
	return scope.SaveSetting(ctx, s.dataStore, uid, "", teamConfigNS, wrapKeyed(teams))
}

func (s *Server) buildTeamView(ctx context.Context, uid, id string, team config.TeamEntry) (teamView, error) {
	managerID := team.ManagerID()
	manager, err := s.dataStore.GetAgent(ctx, managerID)
	if err != nil || manager == nil || manager.UserID != uid {
		return teamView{}, errors.New("team Manager is missing or no longer owned by the user")
	}
	leaderID := team.LeaderID()
	leader, err := s.dataStore.GetAgent(ctx, leaderID)
	if err != nil || leader == nil || leader.UserID != uid {
		return teamView{}, errors.New("team Leader is missing or no longer owned by the user")
	}
	workers := make([]teamAgentView, 0, len(team.WorkerIDs()))
	workerIDs := make([]string, 0, len(team.WorkerIDs()))
	for _, workerID := range team.WorkerIDs() {
		rec, err := s.dataStore.GetAgent(ctx, workerID)
		if err != nil || rec == nil || rec.UserID != uid {
			return teamView{}, errors.New("team Worker is missing or no longer owned by the user: " + workerID)
		}
		workerIDs = append(workerIDs, workerID)
		workers = append(workers, teamAgentView{ID: workerID, Name: rec.Name})
	}
	maxDelegations := team.MaxDelegations
	if maxDelegations == 0 {
		maxDelegations = defaultDelegations
	}
	return teamView{
		ID: id, Name: defaultIfEmpty(team.Name, id), Description: team.Description,
		ManagerAgentID: managerID, LeaderAgentID: leaderID,
		WorkerAgentIDs: workerIDs, MaxDelegations: maxDelegations,
		Leader:  teamAgentView{ID: leaderID, Name: leader.Name},
		Manager: teamAgentView{ID: managerID, Name: manager.Name}, Workers: workers,
		RoomID: defaultTeamRoomID, RoomSessionID: teamRoomSessionID(id),
	}, nil
}

func teamRoomSessionID(teamID string) string {
	return "team-" + teamID + "-room-" + defaultTeamRoomID
}

func newTeamID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "team_" + hex.EncodeToString(buf), nil
}

func (s *Server) tryAcquireTeamRun(userID, teamID string) bool {
	key := userID + "/" + teamID
	s.teamRunsMu.Lock()
	defer s.teamRunsMu.Unlock()
	if s.activeTeamRuns == nil {
		s.activeTeamRuns = map[string]struct{}{}
	}
	if _, active := s.activeTeamRuns[key]; active {
		return false
	}
	s.activeTeamRuns[key] = struct{}{}
	return true
}

func (s *Server) releaseTeamRun(userID, teamID string) {
	key := userID + "/" + teamID
	s.teamRunsMu.Lock()
	delete(s.activeTeamRuns, key)
	s.teamRunsMu.Unlock()
}

func lightweightTeamsAvailable() bool {
	raw := strings.TrimSpace(os.Getenv("FASTCLAW_GATEWAY_REPLICAS"))
	if raw == "" {
		// SQLite/local is inherently a one-process deployment. Postgres is
		// shared-replica capable, so require an explicit replica declaration
		// there and fail closed when a custom manifest omits it.
		return !strings.EqualFold(strings.TrimSpace(os.Getenv("FASTCLAW_STORAGE_TYPE")), "postgres")
	}
	replicas, err := strconv.Atoi(raw)
	return err == nil && replicas == 1
}
