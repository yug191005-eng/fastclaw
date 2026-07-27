package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ErrTeamFlowConflict reports a stale version or unexpected source state.
var ErrTeamFlowConflict = errors.New("store: team flow version or state conflict")

// ErrTeamFlowInvariant reports a project-level state-machine invariant breach.
var ErrTeamFlowInvariant = errors.New("store: team flow invariant violation")

// TeamProjectRecord is a durable AgentTeam workflow project. It is unrelated
// to ProjectRecord, which only groups chat sessions and workspace files.
type TeamProjectRecord struct {
	ID                 string    `json:"id"`
	UserID             string    `json:"-"`
	TeamID             string    `json:"teamId"`
	RequesterID        string    `json:"requesterId,omitempty"`
	Mode               string    `json:"mode"`
	Status             string    `json:"status"`
	Goal               string    `json:"goal"`
	AcceptanceCriteria string    `json:"acceptanceCriteria,omitempty"`
	IterationTemplate  string    `json:"iterationTemplate,omitempty"`
	Version            int64     `json:"version"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

// TeamTaskRecord is one durable node in a Team project's DAG or loop.
type TeamTaskRecord struct {
	ID               string    `json:"id"`
	UserID           string    `json:"-"`
	ProjectID        string    `json:"projectId"`
	AssignedAgentID  string    `json:"assignedAgentId,omitempty"`
	Status           string    `json:"status"`
	Specification    string    `json:"specification"`
	Result           string    `json:"result,omitempty"`
	BlockedReason    string    `json:"blockedReason,omitempty"`
	RevisionFeedback string    `json:"revisionFeedback,omitempty"`
	Attempt          int       `json:"attempt"`
	Version          int64     `json:"version"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// TeamTaskDependencyRecord is a directed DAG edge: TaskID waits for
// DependsOnTaskID to become accepted.
type TeamTaskDependencyRecord struct {
	ProjectID       string `json:"projectId"`
	TaskID          string `json:"taskId"`
	DependsOnTaskID string `json:"dependsOnTaskId"`
}

// TeamLoopIterationRecord records one complete dispatch-submit-review cycle.
type TeamLoopIterationRecord struct {
	UserID        string    `json:"-"`
	ProjectID     string    `json:"projectId"`
	Iteration     int       `json:"iteration"`
	MaxIterations int       `json:"maxIterations"`
	Status        string    `json:"status"`
	Decision      string    `json:"decision,omitempty"`
	Summary       string    `json:"summary,omitempty"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// TeamEventRecord is the append-only audit timeline for one Team project.
type TeamEventRecord struct {
	ID             string          `json:"id"`
	ProjectID      string          `json:"projectId"`
	TaskID         string          `json:"taskId,omitempty"`
	EventType      string          `json:"eventType"`
	ActorAgentID   string          `json:"actorAgentId,omitempty"`
	Payload        json.RawMessage `json:"payload"`
	IdempotencyKey string          `json:"idempotencyKey"`
	Sequence       int64           `json:"sequence"`
	CreatedAt      time.Time       `json:"createdAt"`
}

// TeamOutboxRecord is a transport-neutral pending delivery.
type TeamOutboxRecord struct {
	EventID        string          `json:"eventId"`
	Destination    string          `json:"destination"`
	Payload        json.RawMessage `json:"payload"`
	DeliveryStatus string          `json:"deliveryStatus"`
	RetryCount     int             `json:"retryCount"`
	AvailableAt    time.Time       `json:"availableAt"`
	LockedBy       string          `json:"lockedBy,omitempty"`
	LockedUntil    *time.Time      `json:"lockedUntil,omitempty"`
	DeliveredAt    *time.Time      `json:"deliveredAt,omitempty"`
	LastError      string          `json:"lastError,omitempty"`
	CreatedAt      time.Time       `json:"createdAt"`
}

// TeamOutboxDelivery joins transport state with trusted event and project
// metadata. Dispatchers must authorize from these columns, never payload text.
type TeamOutboxDelivery struct {
	TeamOutboxRecord
	UserID         string `json:"-"`
	TeamID         string `json:"teamId"`
	ProjectID      string `json:"projectId"`
	TaskID         string `json:"taskId,omitempty"`
	EventType      string `json:"eventType"`
	ActorAgentID   string `json:"actorAgentId,omitempty"`
	IdempotencyKey string `json:"idempotencyKey"`
	Sequence       int64  `json:"sequence"`
}

// TeamTransitionEvent is written in the same transaction as a state CAS.
type TeamTransitionEvent struct {
	ActorAgentID   string
	EventType      string
	Payload        json.RawMessage
	Destination    string
	IdempotencyKey string
}

type TeamProjectTransition struct {
	UserID          string
	ProjectID       string
	ExpectedStatus  string
	ExpectedVersion int64
	NewStatus       string
	Event           TeamTransitionEvent
}

type TeamTaskTransition struct {
	UserID           string
	ProjectID        string
	TaskID           string
	ExpectedStatus   string
	ExpectedVersion  int64
	NewStatus        string
	AssignedAgentID  *string
	Result           *string
	BlockedReason    *string
	RevisionFeedback *string
	IncrementAttempt bool
	Event            TeamTransitionEvent
}

func (d *DBStore) CreateTeamProject(ctx context.Context, p *TeamProjectRecord, event TeamTransitionEvent) error {
	if p == nil || p.ID == "" || p.UserID == "" || p.TeamID == "" || !validTeamProjectMode(p.Mode) {
		return errors.New("store: CreateTeamProject requires id, user_id, team_id, and a valid mode")
	}
	if err := validateTransitionEvent(event); err != nil {
		return err
	}
	if p.Status == "" {
		p.Status = "draft"
	}
	if p.Status != "draft" {
		return fmt.Errorf("%w: new Team projects must start in draft", ErrTeamFlowInvariant)
	}
	if p.Mode == "LOOP" && strings.TrimSpace(p.IterationTemplate) == "" {
		return fmt.Errorf("%w: LOOP projects require an iteration template", ErrTeamFlowInvariant)
	}
	if p.Version <= 0 {
		p.Version = 1
	}
	now := time.Now().UTC()
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO team_projects
		(id,user_id,team_id,requester_id,mode,status,goal,acceptance_criteria,iteration_template,version,created_at,updated_at)
		VALUES (%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s)`,
		d.ph(1), d.ph(2), d.ph(3), d.ph(4), d.ph(5), d.ph(6), d.ph(7), d.ph(8), d.ph(9), d.ph(10), d.ph(11), d.ph(12)),
		p.ID, p.UserID, p.TeamID, p.RequesterID, p.Mode, p.Status, p.Goal, p.AcceptanceCriteria, p.IterationTemplate, p.Version, now, now)
	if err != nil {
		return err
	}
	if err := d.appendTeamEventTx(ctx, tx, p.ID, "", event, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	p.CreatedAt, p.UpdatedAt = now, now
	return nil
}

const teamProjectColumns = `team_id,requester_id,mode,status,goal,acceptance_criteria,iteration_template,version,created_at,updated_at`

func scanTeamProject(p *TeamProjectRecord, scanner interface{ Scan(...any) error }) error {
	return scanner.Scan(&p.TeamID, &p.RequesterID, &p.Mode, &p.Status, &p.Goal, &p.AcceptanceCriteria, &p.IterationTemplate, &p.Version, &p.CreatedAt, &p.UpdatedAt)
}

func (d *DBStore) GetTeamProject(ctx context.Context, userID, projectID string) (*TeamProjectRecord, error) {
	p := &TeamProjectRecord{ID: projectID, UserID: userID}
	err := scanTeamProject(p, d.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT %s FROM team_projects WHERE user_id=%s AND id=%s`, teamProjectColumns, d.ph(1), d.ph(2)), userID, projectID))
	if err != nil {
		return nil, scanErr(err)
	}
	return p, nil
}

func (d *DBStore) ListTeamProjects(ctx context.Context, userID, teamID string) ([]TeamProjectRecord, error) {
	query := fmt.Sprintf(`SELECT id,%s FROM team_projects WHERE user_id=%s`, teamProjectColumns, d.ph(1))
	args := []any{userID}
	if teamID != "" {
		query += fmt.Sprintf(` AND team_id=%s`, d.ph(2))
		args = append(args, teamID)
	}
	query += ` ORDER BY updated_at DESC`
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TeamProjectRecord
	for rows.Next() {
		p := TeamProjectRecord{UserID: userID}
		if err := rows.Scan(&p.ID, &p.TeamID, &p.RequesterID, &p.Mode, &p.Status, &p.Goal, &p.AcceptanceCriteria, &p.IterationTemplate, &p.Version, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (d *DBStore) TransitionTeamProject(ctx context.Context, tr TeamProjectTransition) (*TeamProjectRecord, error) {
	if err := validateProjectTransition(tr); err != nil {
		return nil, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := d.lockTeamProject(ctx, tx, tr.UserID, tr.ProjectID); err != nil {
		return nil, err
	}
	if tr.NewStatus == "completed" {
		var projectMode string
		if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT mode FROM team_projects WHERE id=%s`, d.ph(1)), tr.ProjectID).Scan(&projectMode); err != nil {
			return nil, err
		}
		var total, incomplete int
		err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*),COALESCE(SUM(CASE WHEN status<>'accepted' THEN 1 ELSE 0 END),0) FROM team_tasks WHERE project_id=%s`, d.ph(1)), tr.ProjectID).Scan(&total, &incomplete)
		if err != nil {
			return nil, err
		}
		if total == 0 || incomplete != 0 {
			return nil, fmt.Errorf("%w: completed projects require at least one task and all tasks accepted", ErrTeamFlowInvariant)
		}
		if projectMode == "LOOP" {
			var decision string
			err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT decision FROM team_loop_iterations WHERE project_id=%s ORDER BY iteration DESC LIMIT 1`, d.ph(1)), tr.ProjectID).Scan(&decision)
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("%w: completed LOOP projects require a recorded stop decision", ErrTeamFlowInvariant)
			}
			if err != nil {
				return nil, err
			}
			if decision != "stop" {
				return nil, fmt.Errorf("%w: completed LOOP projects require the latest iteration to stop", ErrTeamFlowInvariant)
			}
		}
	}
	now := time.Now().UTC()
	res, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE team_projects SET status=%s,version=version+1,updated_at=%s WHERE user_id=%s AND id=%s AND status=%s AND version=%s`, d.ph(1), d.ph(2), d.ph(3), d.ph(4), d.ph(5), d.ph(6)), tr.NewStatus, now, tr.UserID, tr.ProjectID, tr.ExpectedStatus, tr.ExpectedVersion)
	if err != nil {
		return nil, err
	}
	if err := requireOneRow(res); err != nil {
		return nil, err
	}
	if err := d.appendTeamEventTx(ctx, tx, tr.ProjectID, "", tr.Event, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetTeamProject(ctx, tr.UserID, tr.ProjectID)
}

func validateProjectTransition(tr TeamProjectTransition) error {
	if tr.UserID == "" || tr.ProjectID == "" || !validTeamProjectTransition(tr.ExpectedStatus, tr.NewStatus) || tr.ExpectedVersion <= 0 {
		return errors.New("store: invalid TeamProjectTransition")
	}
	return validateTransitionEvent(tr.Event)
}

func (d *DBStore) CreateTeamTask(ctx context.Context, task *TeamTaskRecord, event TeamTransitionEvent) error {
	if task == nil || task.ID == "" || task.UserID == "" || task.ProjectID == "" {
		return errors.New("store: CreateTeamTask requires id, user_id, and project_id")
	}
	if err := validateTransitionEvent(event); err != nil {
		return err
	}
	if task.Status == "" {
		task.Status = "pending"
	}
	if task.Status != "pending" {
		return fmt.Errorf("%w: new Team tasks must start pending", ErrTeamFlowInvariant)
	}
	if task.Version <= 0 {
		task.Version = 1
	}
	now := time.Now().UTC()
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := d.lockTeamProject(ctx, tx, task.UserID, task.ProjectID); err != nil {
		return err
	}
	if err := d.requireActiveTeamProjectTx(ctx, tx, task.ProjectID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO team_tasks (id,project_id,assigned_agent_id,status,specification,result,blocked_reason,attempt,version,created_at,updated_at) VALUES (%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s)`, d.ph(1), d.ph(2), d.ph(3), d.ph(4), d.ph(5), d.ph(6), d.ph(7), d.ph(8), d.ph(9), d.ph(10), d.ph(11)), task.ID, task.ProjectID, task.AssignedAgentID, task.Status, task.Specification, task.Result, task.BlockedReason, task.Attempt, task.Version, now, now)
	if err != nil {
		return err
	}
	if err := d.appendTeamEventTx(ctx, tx, task.ProjectID, task.ID, event, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	task.CreatedAt, task.UpdatedAt = now, now
	return nil
}

const teamTaskColumns = `t.assigned_agent_id,t.status,t.specification,t.result,t.blocked_reason,t.revision_feedback,t.attempt,t.version,t.created_at,t.updated_at`

func scanTeamTask(t *TeamTaskRecord, scanner interface{ Scan(...any) error }) error {
	return scanner.Scan(&t.AssignedAgentID, &t.Status, &t.Specification, &t.Result, &t.BlockedReason, &t.RevisionFeedback, &t.Attempt, &t.Version, &t.CreatedAt, &t.UpdatedAt)
}

func (d *DBStore) GetTeamTask(ctx context.Context, userID, projectID, taskID string) (*TeamTaskRecord, error) {
	t := &TeamTaskRecord{ID: taskID, UserID: userID, ProjectID: projectID}
	err := scanTeamTask(t, d.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT %s FROM team_tasks t JOIN team_projects p ON p.id=t.project_id WHERE p.user_id=%s AND t.project_id=%s AND t.id=%s`, teamTaskColumns, d.ph(1), d.ph(2), d.ph(3)), userID, projectID, taskID))
	if err != nil {
		return nil, scanErr(err)
	}
	return t, nil
}

func (d *DBStore) ListTeamTasks(ctx context.Context, userID, projectID string) ([]TeamTaskRecord, error) {
	rows, err := d.db.QueryContext(ctx, fmt.Sprintf(`SELECT t.id,%s FROM team_tasks t JOIN team_projects p ON p.id=t.project_id WHERE p.user_id=%s AND t.project_id=%s ORDER BY t.created_at,t.id`, teamTaskColumns, d.ph(1), d.ph(2)), userID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TeamTaskRecord
	for rows.Next() {
		t := TeamTaskRecord{UserID: userID, ProjectID: projectID}
		if err := rows.Scan(&t.ID, &t.AssignedAgentID, &t.Status, &t.Specification, &t.Result, &t.BlockedReason, &t.RevisionFeedback, &t.Attempt, &t.Version, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (d *DBStore) ReplaceTeamTaskDependencies(ctx context.Context, userID, projectID, taskID string, dependencyIDs []string, event TeamTransitionEvent) error {
	if err := validateTransitionEvent(event); err != nil {
		return err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := d.lockTeamProject(ctx, tx, userID, projectID); err != nil {
		return err
	}
	if err := d.requireActiveTeamProjectTx(ctx, tx, projectID); err != nil {
		return err
	}
	var exists int
	var taskStatus string
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*),COALESCE(MAX(status),'') FROM team_tasks WHERE project_id=%s AND id=%s`, d.ph(1), d.ph(2)), projectID, taskID).Scan(&exists, &taskStatus); err != nil {
		return err
	}
	if exists != 1 {
		return ErrNotFound
	}
	if taskStatus != "pending" {
		return fmt.Errorf("%w: dependencies can only be changed while a task is pending", ErrTeamFlowInvariant)
	}
	seen := map[string]bool{}
	cleaned := make([]string, 0, len(dependencyIDs))
	for _, dependencyID := range dependencyIDs {
		dependencyID = strings.TrimSpace(dependencyID)
		if dependencyID == "" || seen[dependencyID] {
			continue
		}
		if dependencyID == taskID {
			return errors.New("store: task cannot depend on itself")
		}
		seen[dependencyID] = true
		if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM team_tasks WHERE project_id=%s AND id=%s`, d.ph(1), d.ph(2)), projectID, dependencyID).Scan(&exists); err != nil {
			return err
		}
		if exists != 1 {
			return fmt.Errorf("store: dependency %q: %w", dependencyID, ErrNotFound)
		}
		cleaned = append(cleaned, dependencyID)
	}
	cycle, err := d.teamDependencyCycleTx(ctx, tx, projectID, taskID, cleaned)
	if err != nil {
		return err
	}
	if cycle {
		return errors.New("store: team task dependencies must be acyclic")
	}
	if _, err = tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM team_task_dependencies WHERE project_id=%s AND task_id=%s`, d.ph(1), d.ph(2)), projectID, taskID); err != nil {
		return err
	}
	for _, dependencyID := range cleaned {
		if _, err = tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO team_task_dependencies (project_id,task_id,depends_on_task_id) VALUES (%s,%s,%s)`, d.ph(1), d.ph(2), d.ph(3)), projectID, taskID, dependencyID); err != nil {
			return err
		}
	}
	if err := d.appendTeamEventTx(ctx, tx, projectID, taskID, event, time.Now().UTC()); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DBStore) teamDependencyCycleTx(ctx context.Context, tx *sql.Tx, projectID, replacedTaskID string, replacements []string) (bool, error) {
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(`SELECT task_id,depends_on_task_id FROM team_task_dependencies WHERE project_id=%s AND task_id<>%s`, d.ph(1), d.ph(2)), projectID, replacedTaskID)
	if err != nil {
		return false, err
	}
	graph := map[string][]string{replacedTaskID: replacements}
	for rows.Next() {
		var taskID, dependencyID string
		if err := rows.Scan(&taskID, &dependencyID); err != nil {
			rows.Close()
			return false, err
		}
		graph[taskID] = append(graph[taskID], dependencyID)
	}
	if err := rows.Close(); err != nil {
		return false, err
	}
	visiting, visited := map[string]bool{}, map[string]bool{}
	var visit func(string) bool
	visit = func(taskID string) bool {
		if visiting[taskID] {
			return true
		}
		if visited[taskID] {
			return false
		}
		visiting[taskID] = true
		for _, dependencyID := range graph[taskID] {
			if visit(dependencyID) {
				return true
			}
		}
		visiting[taskID] = false
		visited[taskID] = true
		return false
	}
	for taskID := range graph {
		if visit(taskID) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (d *DBStore) ListTeamTaskDependencies(ctx context.Context, userID, projectID string) ([]TeamTaskDependencyRecord, error) {
	rows, err := d.db.QueryContext(ctx, fmt.Sprintf(`SELECT e.task_id,e.depends_on_task_id FROM team_task_dependencies e JOIN team_projects p ON p.id=e.project_id WHERE p.user_id=%s AND e.project_id=%s ORDER BY e.task_id,e.depends_on_task_id`, d.ph(1), d.ph(2)), userID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TeamTaskDependencyRecord
	for rows.Next() {
		r := TeamTaskDependencyRecord{ProjectID: projectID}
		if err := rows.Scan(&r.TaskID, &r.DependsOnTaskID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (d *DBStore) TransitionTeamTask(ctx context.Context, tr TeamTaskTransition) (*TeamTaskRecord, error) {
	if err := validateTaskTransition(tr); err != nil {
		return nil, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := d.lockTeamProject(ctx, tx, tr.UserID, tr.ProjectID); err != nil {
		return nil, err
	}
	if err := d.requireActiveTeamProjectTx(ctx, tx, tr.ProjectID); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	attemptDelta := 0
	if tr.IncrementAttempt {
		attemptDelta = 1
	}
	assignedSet, resultSet := tr.AssignedAgentID != nil, tr.Result != nil
	blockedSet, feedbackSet := tr.BlockedReason != nil, tr.RevisionFeedback != nil
	assigned, result, blocked, feedback := "", "", "", ""
	if assignedSet {
		assigned = *tr.AssignedAgentID
	}
	if resultSet {
		result = *tr.Result
	}
	if blockedSet {
		blocked = *tr.BlockedReason
	}
	if feedbackSet {
		feedback = *tr.RevisionFeedback
	}
	query := fmt.Sprintf(`UPDATE team_tasks SET status=%s,assigned_agent_id=CASE WHEN %s THEN %s ELSE assigned_agent_id END,result=CASE WHEN %s THEN %s ELSE result END,blocked_reason=CASE WHEN %s THEN %s ELSE blocked_reason END,revision_feedback=CASE WHEN %s THEN %s ELSE revision_feedback END,attempt=attempt+%s,version=version+1,updated_at=%s WHERE project_id=%s AND id=%s AND status=%s AND version=%s`, d.ph(1), d.ph(2), d.ph(3), d.ph(4), d.ph(5), d.ph(6), d.ph(7), d.ph(8), d.ph(9), d.ph(10), d.ph(11), d.ph(12), d.ph(13), d.ph(14), d.ph(15))
	res, err := tx.ExecContext(ctx, query, tr.NewStatus, assignedSet, assigned, resultSet, result, blockedSet, blocked, feedbackSet, feedback, attemptDelta, now, tr.ProjectID, tr.TaskID, tr.ExpectedStatus, tr.ExpectedVersion)
	if err != nil {
		return nil, err
	}
	if err = requireOneRow(res); err != nil {
		return nil, err
	}
	if err := d.appendTeamEventTx(ctx, tx, tr.ProjectID, tr.TaskID, tr.Event, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetTeamTask(ctx, tr.UserID, tr.ProjectID, tr.TaskID)
}

func validateTaskTransition(tr TeamTaskTransition) error {
	if tr.UserID == "" || tr.ProjectID == "" || tr.TaskID == "" || !validTeamTaskTransition(tr.ExpectedStatus, tr.NewStatus) || tr.ExpectedVersion <= 0 {
		return errors.New("store: invalid TeamTaskTransition")
	}
	if tr.NewStatus == "revision" {
		if tr.AssignedAgentID == nil || strings.TrimSpace(*tr.AssignedAgentID) == "" || tr.RevisionFeedback == nil || strings.TrimSpace(*tr.RevisionFeedback) == "" || !tr.IncrementAttempt {
			return fmt.Errorf("%w: revision requires feedback, an assignee, and a new attempt", ErrTeamFlowInvariant)
		}
	}
	return validateTransitionEvent(tr.Event)
}

func validateTransitionEvent(event TeamTransitionEvent) error {
	if strings.TrimSpace(event.EventType) == "" || strings.TrimSpace(event.IdempotencyKey) == "" {
		return errors.New("store: team transition event type and idempotency key are required")
	}
	if len(event.Payload) > 0 && !json.Valid(event.Payload) {
		return errors.New("store: team transition event payload must be valid JSON")
	}
	return nil
}

func requireOneRow(result sql.Result) error {
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrTeamFlowConflict
	}
	return nil
}

func (d *DBStore) lockTeamProject(ctx context.Context, tx *sql.Tx, userID, projectID string) error {
	query := fmt.Sprintf(`SELECT id FROM team_projects WHERE user_id=%s AND id=%s`, d.ph(1), d.ph(2))
	if d.dialect == "postgres" {
		query += ` FOR UPDATE`
	}
	var id string
	if err := tx.QueryRowContext(ctx, query, userID, projectID).Scan(&id); err != nil {
		return scanErr(err)
	}
	return nil
}

func (d *DBStore) requireActiveTeamProjectTx(ctx context.Context, tx *sql.Tx, projectID string) error {
	var status string
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT status FROM team_projects WHERE id=%s`, d.ph(1)), projectID).Scan(&status); err != nil {
		return scanErr(err)
	}
	if status != "active" {
		return fmt.Errorf("%w: project %q must be active, currently %s", ErrTeamFlowInvariant, projectID, status)
	}
	return nil
}

func validTeamProjectMode(mode string) bool { return mode == "DAG" || mode == "LOOP" }

func validTeamProjectStatus(status string) bool {
	switch status {
	case "draft", "active", "paused", "blocked", "completed", "cancelled":
		return true
	default:
		return false
	}
}

func validTeamProjectTransition(from, to string) bool {
	if !validTeamProjectStatus(from) || !validTeamProjectStatus(to) {
		return false
	}
	switch from {
	case "draft":
		return to == "active" || to == "cancelled"
	case "active":
		return to == "paused" || to == "blocked" || to == "completed" || to == "cancelled"
	case "paused", "blocked":
		return to == "active" || to == "cancelled"
	default:
		return false
	}
}

func validTeamTaskStatus(status string) bool {
	switch status {
	case "pending", "ready", "delegated", "running", "submitted", "accepted", "revision", "blocked", "interrupted":
		return true
	default:
		return false
	}
}

func validTeamTaskTransition(from, to string) bool {
	if !validTeamTaskStatus(from) || !validTeamTaskStatus(to) {
		return false
	}
	switch from {
	case "pending":
		return to == "ready" || to == "blocked" || to == "interrupted"
	case "ready":
		return to == "delegated" || to == "blocked" || to == "interrupted"
	case "delegated":
		return to == "running" || to == "ready" || to == "blocked" || to == "interrupted"
	case "running":
		return to == "submitted" || to == "blocked" || to == "interrupted"
	case "submitted":
		return to == "accepted" || to == "revision" || to == "blocked"
	case "revision":
		return to == "running" || to == "blocked" || to == "interrupted"
	case "blocked", "interrupted":
		return to == "ready"
	default:
		return false
	}
}

func (d *DBStore) appendTeamEventTx(ctx context.Context, tx *sql.Tx, projectID, taskID string, event TeamTransitionEvent, now time.Time) error {
	payload := event.Payload
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	var sequence int64
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT COALESCE(MAX(sequence),0)+1 FROM team_events WHERE project_id=%s`, d.ph(1)), projectID).Scan(&sequence); err != nil {
		return err
	}
	eventID := uuid.NewString()
	_, err := tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO team_events (id,project_id,task_id,event_type,actor_agent_id,payload,idempotency_key,sequence,created_at) VALUES (%s,%s,%s,%s,%s,%s,%s,%s,%s)`, d.ph(1), d.ph(2), d.ph(3), d.ph(4), d.ph(5), d.ph(6), d.ph(7), d.ph(8), d.ph(9)), eventID, projectID, taskID, event.EventType, event.ActorAgentID, string(payload), event.IdempotencyKey, sequence, now)
	if err != nil {
		return err
	}
	if strings.TrimSpace(event.Destination) == "" {
		return nil
	}
	envelope, err := json.Marshal(map[string]any{"eventId": eventID, "eventType": event.EventType, "projectId": projectID, "taskId": taskID, "idempotencyKey": event.IdempotencyKey, "payload": payload})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO team_outbox (event_id,destination,payload,delivery_status,retry_count,available_at,created_at) VALUES (%s,%s,%s,'pending',0,%s,%s)`, d.ph(1), d.ph(2), d.ph(3), d.ph(4), d.ph(5)), eventID, event.Destination, string(envelope), now, now)
	return err
}

func (d *DBStore) SaveTeamLoopIteration(ctx context.Context, it *TeamLoopIterationRecord, event TeamTransitionEvent) error {
	if it == nil || it.UserID == "" || it.ProjectID == "" || it.Iteration <= 0 || it.MaxIterations <= 0 || it.Status != "completed" || (it.Decision != "continue" && it.Decision != "stop") {
		return errors.New("store: invalid TeamLoopIterationRecord")
	}
	if it.Iteration > it.MaxIterations || (it.Decision == "continue" && it.Iteration >= it.MaxIterations) {
		return fmt.Errorf("%w: invalid bounded loop decision", ErrTeamFlowInvariant)
	}
	if err := validateTransitionEvent(event); err != nil {
		return err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := d.lockTeamProject(ctx, tx, it.UserID, it.ProjectID); err != nil {
		return err
	}
	var mode, projectStatus string
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT mode,status FROM team_projects WHERE id=%s`, d.ph(1)), it.ProjectID).Scan(&mode, &projectStatus); err != nil {
		return scanErr(err)
	}
	if mode != "LOOP" || projectStatus != "active" {
		return fmt.Errorf("%w: loop iterations require an active LOOP project", ErrTeamFlowInvariant)
	}
	var taskCount, incompleteTasks int
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*),COALESCE(SUM(CASE WHEN status<>'accepted' THEN 1 ELSE 0 END),0) FROM team_tasks WHERE project_id=%s`, d.ph(1)), it.ProjectID).Scan(&taskCount, &incompleteTasks); err != nil {
		return err
	}
	if taskCount == 0 || incompleteTasks != 0 {
		return fmt.Errorf("%w: loop decisions require at least one task and all tasks accepted", ErrTeamFlowInvariant)
	}

	var existing TeamLoopIterationRecord
	existing.UserID, existing.ProjectID = it.UserID, it.ProjectID
	err = tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT iteration,max_iterations,status,decision,summary,created_at,updated_at FROM team_loop_iterations WHERE project_id=%s AND iteration=%s`, d.ph(1), d.ph(2)), it.ProjectID, it.Iteration).Scan(&existing.Iteration, &existing.MaxIterations, &existing.Status, &existing.Decision, &existing.Summary, &existing.CreatedAt, &existing.UpdatedAt)
	if err == nil {
		if existing.MaxIterations != it.MaxIterations || existing.Status != it.Status || existing.Decision != it.Decision || existing.Summary != it.Summary {
			return fmt.Errorf("%w: loop iteration %d is immutable", ErrTeamFlowConflict, it.Iteration)
		}
		it.CreatedAt, it.UpdatedAt = existing.CreatedAt, existing.UpdatedAt
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	expectedIteration := 1
	var lastIteration, fixedMax int
	var lastDecision string
	err = tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT iteration,max_iterations,decision FROM team_loop_iterations WHERE project_id=%s ORDER BY iteration DESC LIMIT 1`, d.ph(1)), it.ProjectID).Scan(&lastIteration, &fixedMax, &lastDecision)
	if err == nil {
		expectedIteration = lastIteration + 1
		if lastDecision == "stop" {
			return fmt.Errorf("%w: loop already stopped at iteration %d", ErrTeamFlowInvariant, lastIteration)
		}
		if fixedMax != it.MaxIterations {
			return fmt.Errorf("%w: maxIterations is fixed at %d", ErrTeamFlowInvariant, fixedMax)
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if it.Iteration != expectedIteration {
		return fmt.Errorf("%w: expected loop iteration %d, got %d", ErrTeamFlowInvariant, expectedIteration, it.Iteration)
	}

	now := time.Now().UTC()
	query := fmt.Sprintf(`INSERT INTO team_loop_iterations (project_id,iteration,max_iterations,status,decision,summary,created_at,updated_at) VALUES (%s,%s,%s,%s,%s,%s,%s,%s)`, d.ph(1), d.ph(2), d.ph(3), d.ph(4), d.ph(5), d.ph(6), d.ph(7), d.ph(8))
	if _, err = tx.ExecContext(ctx, query, it.ProjectID, it.Iteration, it.MaxIterations, it.Status, it.Decision, it.Summary, now, now); err != nil {
		return err
	}
	if err := d.appendTeamEventTx(ctx, tx, it.ProjectID, "", event, now); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	it.CreatedAt, it.UpdatedAt = now, now
	return nil
}

func (d *DBStore) ListTeamLoopIterations(ctx context.Context, userID, projectID string) ([]TeamLoopIterationRecord, error) {
	rows, err := d.db.QueryContext(ctx, fmt.Sprintf(`SELECT l.iteration,l.max_iterations,l.status,l.decision,l.summary,l.created_at,l.updated_at FROM team_loop_iterations l JOIN team_projects p ON p.id=l.project_id WHERE p.user_id=%s AND l.project_id=%s ORDER BY l.iteration`, d.ph(1), d.ph(2)), userID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TeamLoopIterationRecord
	for rows.Next() {
		it := TeamLoopIterationRecord{UserID: userID, ProjectID: projectID}
		if err := rows.Scan(&it.Iteration, &it.MaxIterations, &it.Status, &it.Decision, &it.Summary, &it.CreatedAt, &it.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (d *DBStore) ListTeamEvents(ctx context.Context, userID, projectID string, afterSequence int64) ([]TeamEventRecord, error) {
	rows, err := d.db.QueryContext(ctx, fmt.Sprintf(`SELECT e.id,e.task_id,e.event_type,e.actor_agent_id,e.payload,e.idempotency_key,e.sequence,e.created_at FROM team_events e JOIN team_projects p ON p.id=e.project_id WHERE p.user_id=%s AND e.project_id=%s AND e.sequence>%s ORDER BY e.sequence`, d.ph(1), d.ph(2), d.ph(3)), userID, projectID, afterSequence)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TeamEventRecord
	for rows.Next() {
		e := TeamEventRecord{ProjectID: projectID}
		var payload string
		if err := rows.Scan(&e.ID, &e.TaskID, &e.EventType, &e.ActorAgentID, &payload, &e.IdempotencyKey, &e.Sequence, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.Payload = json.RawMessage(payload)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (d *DBStore) ListTeamOutbox(ctx context.Context, userID, deliveryStatus string, limit int) ([]TeamOutboxRecord, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	query := fmt.Sprintf(`SELECT o.event_id,o.destination,o.payload,o.delivery_status,o.retry_count,o.available_at,o.locked_by,o.locked_until,o.delivered_at,o.last_error,o.created_at FROM team_outbox o JOIN team_events e ON e.id=o.event_id JOIN team_projects p ON p.id=e.project_id WHERE p.user_id=%s`, d.ph(1))
	args := []any{userID}
	next := 2
	if deliveryStatus != "" {
		query += fmt.Sprintf(` AND o.delivery_status=%s`, d.ph(next))
		args = append(args, deliveryStatus)
		next++
	}
	query += fmt.Sprintf(` ORDER BY o.created_at LIMIT %s`, d.ph(next))
	args = append(args, limit)
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TeamOutboxRecord
	for rows.Next() {
		var o TeamOutboxRecord
		var payload string
		var lockedUntil, deliveredAt sql.NullTime
		if err := rows.Scan(&o.EventID, &o.Destination, &payload, &o.DeliveryStatus, &o.RetryCount, &o.AvailableAt, &o.LockedBy, &lockedUntil, &deliveredAt, &o.LastError, &o.CreatedAt); err != nil {
			return nil, err
		}
		o.Payload = json.RawMessage(payload)
		if lockedUntil.Valid {
			o.LockedUntil = &lockedUntil.Time
		}
		if deliveredAt.Valid {
			o.DeliveredAt = &deliveredAt.Time
		}
		out = append(out, o)
	}
	return out, rows.Err()
}
