package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const teamOutboxDeliveryColumns = `o.event_id,o.destination,o.payload,o.delivery_status,o.retry_count,o.available_at,o.locked_by,o.locked_until,o.delivered_at,o.last_error,o.created_at,p.user_id,p.team_id,e.project_id,e.task_id,e.event_type,e.actor_agent_id,e.idempotency_key,e.sequence`

func scanTeamOutboxDelivery(scanner interface{ Scan(...any) error }) (TeamOutboxDelivery, error) {
	var delivery TeamOutboxDelivery
	var payload string
	var lockedUntil, deliveredAt sql.NullTime
	err := scanner.Scan(&delivery.EventID, &delivery.Destination, &payload,
		&delivery.DeliveryStatus, &delivery.RetryCount, &delivery.AvailableAt,
		&delivery.LockedBy, &lockedUntil, &deliveredAt, &delivery.LastError, &delivery.CreatedAt,
		&delivery.UserID, &delivery.TeamID, &delivery.ProjectID, &delivery.TaskID,
		&delivery.EventType, &delivery.ActorAgentID, &delivery.IdempotencyKey,
		&delivery.Sequence)
	if err != nil {
		return TeamOutboxDelivery{}, err
	}
	delivery.Payload = []byte(payload)
	if lockedUntil.Valid {
		delivery.LockedUntil = &lockedUntil.Time
	}
	if deliveredAt.Valid {
		delivery.DeliveredAt = &deliveredAt.Time
	}
	return delivery, nil
}

func (d *DBStore) ListTeamOutboxByTeam(ctx context.Context, userID, teamID, deliveryStatus string, limit int) ([]TeamOutboxDelivery, error) {
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(teamID) == "" {
		return nil, errors.New("store: user id and team id are required")
	}
	if deliveryStatus != "" && deliveryStatus != "pending" && deliveryStatus != "processing" && deliveryStatus != "delivered" && deliveryStatus != "failed" {
		return nil, fmt.Errorf("store: unsupported Team outbox delivery status %q", deliveryStatus)
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	query := fmt.Sprintf(`SELECT %s FROM team_outbox o JOIN team_events e ON e.id=o.event_id JOIN team_projects p ON p.id=e.project_id WHERE p.user_id=%s AND p.team_id=%s`, teamOutboxDeliveryColumns, d.ph(1), d.ph(2))
	args := []any{userID, teamID}
	next := 3
	if deliveryStatus != "" {
		query += fmt.Sprintf(` AND o.delivery_status=%s`, d.ph(next))
		args = append(args, deliveryStatus)
		next++
	}
	query += fmt.Sprintf(` ORDER BY o.created_at DESC,e.sequence DESC LIMIT %s`, d.ph(next))
	args = append(args, limit)
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TeamOutboxDelivery, 0)
	for rows.Next() {
		delivery, err := scanTeamOutboxDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, delivery)
	}
	return out, rows.Err()
}

// ClaimTeamOutbox atomically fences eligible rows for one dispatcher batch.
// The transaction remains short; transports are invoked only after commit.
func (d *DBStore) ClaimTeamOutbox(ctx context.Context, destination, claimToken string, now time.Time, lease time.Duration, limit int) ([]TeamOutboxDelivery, error) {
	if destination == "" || claimToken == "" || lease <= 0 {
		return nil, errors.New("store: destination, claim token, and positive lease are required")
	}
	if limit <= 0 || limit > 100 {
		limit = 10
	}
	now = now.UTC()
	lockedUntil := now.Add(lease)
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	selectSQL := fmt.Sprintf(`SELECT event_id FROM team_outbox WHERE destination=%s AND available_at<=%s AND (delivery_status='pending' OR (delivery_status='processing' AND (locked_until IS NULL OR locked_until<%s))) ORDER BY available_at,created_at LIMIT %s`, d.ph(1), d.ph(2), d.ph(3), d.ph(4))
	if d.dialect == "postgres" {
		selectSQL += ` FOR UPDATE SKIP LOCKED`
	}
	rows, err := tx.QueryContext(ctx, selectSQL, destination, now, now, limit)
	if err != nil {
		return nil, err
	}
	var eventIDs []string
	for rows.Next() {
		var eventID string
		if err := rows.Scan(&eventID); err != nil {
			rows.Close()
			return nil, err
		}
		eventIDs = append(eventIDs, eventID)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	claimed := make([]string, 0, len(eventIDs))
	for _, eventID := range eventIDs {
		res, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE team_outbox SET delivery_status='processing',locked_by=%s,locked_until=%s WHERE event_id=%s AND destination=%s AND available_at<=%s AND (delivery_status='pending' OR (delivery_status='processing' AND (locked_until IS NULL OR locked_until<%s)))`, d.ph(1), d.ph(2), d.ph(3), d.ph(4), d.ph(5), d.ph(6)), claimToken, lockedUntil, eventID, destination, now, now)
		if err != nil {
			return nil, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, err
		}
		if n == 1 {
			claimed = append(claimed, eventID)
		}
	}
	deliveries := make([]TeamOutboxDelivery, 0, len(claimed))
	for _, eventID := range claimed {
		row := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT %s FROM team_outbox o JOIN team_events e ON e.id=o.event_id JOIN team_projects p ON p.id=e.project_id WHERE o.event_id=%s AND o.destination=%s AND o.locked_by=%s AND o.delivery_status='processing'`, teamOutboxDeliveryColumns, d.ph(1), d.ph(2), d.ph(3)), eventID, destination, claimToken)
		delivery, err := scanTeamOutboxDelivery(row)
		if err != nil {
			return nil, err
		}
		deliveries = append(deliveries, delivery)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return deliveries, nil
}

func (d *DBStore) RenewTeamOutbox(ctx context.Context, eventID, destination, claimToken string, lockedUntil time.Time) (bool, error) {
	res, err := d.db.ExecContext(ctx, fmt.Sprintf(`UPDATE team_outbox SET locked_until=%s WHERE event_id=%s AND destination=%s AND delivery_status='processing' AND locked_by=%s`, d.ph(1), d.ph(2), d.ph(3), d.ph(4)), lockedUntil.UTC(), eventID, destination, claimToken)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (d *DBStore) AckTeamOutbox(ctx context.Context, eventID, destination, claimToken string, deliveredAt time.Time) (bool, error) {
	res, err := d.db.ExecContext(ctx, fmt.Sprintf(`UPDATE team_outbox SET delivery_status='delivered',delivered_at=%s,locked_by='',locked_until=NULL,last_error='' WHERE event_id=%s AND destination=%s AND delivery_status='processing' AND locked_by=%s`, d.ph(1), d.ph(2), d.ph(3), d.ph(4)), deliveredAt.UTC(), eventID, destination, claimToken)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (d *DBStore) RetryTeamOutbox(ctx context.Context, eventID, destination, claimToken string, availableAt time.Time, terminal bool, lastError string) (bool, error) {
	status := "pending"
	if terminal {
		status = "failed"
	}
	res, err := d.db.ExecContext(ctx, fmt.Sprintf(`UPDATE team_outbox SET delivery_status=%s,retry_count=retry_count+1,available_at=%s,locked_by='',locked_until=NULL,delivered_at=NULL,last_error=%s WHERE event_id=%s AND destination=%s AND delivery_status='processing' AND locked_by=%s`, d.ph(1), d.ph(2), d.ph(3), d.ph(4), d.ph(5), d.ph(6)), status, availableAt.UTC(), lastError, eventID, destination, claimToken)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// RequeueTeamOutbox returns one owner-scoped failed delivery to the pending
// queue. The tenant and Team predicates are part of the UPDATE so a stale or
// forged control-plane request can never requeue another Team's delivery.
func (d *DBStore) RequeueTeamOutbox(ctx context.Context, userID, teamID, eventID, destination string, availableAt time.Time) (bool, error) {
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(teamID) == "" || strings.TrimSpace(eventID) == "" || strings.TrimSpace(destination) == "" {
		return false, errors.New("store: user id, team id, event id, and destination are required")
	}
	query := fmt.Sprintf(`UPDATE team_outbox SET delivery_status='pending',retry_count=0,available_at=%s,locked_by='',locked_until=NULL,delivered_at=NULL,last_error='' WHERE event_id=%s AND destination=%s AND delivery_status='failed' AND EXISTS (SELECT 1 FROM team_events e JOIN team_projects p ON p.id=e.project_id WHERE e.id=team_outbox.event_id AND p.user_id=%s AND p.team_id=%s)`, d.ph(1), d.ph(2), d.ph(3), d.ph(4), d.ph(5))
	res, err := d.db.ExecContext(ctx, query, availableAt.UTC(), eventID, destination, userID, teamID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
