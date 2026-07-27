package teamflow

import "context"

// Assignment is the transport-neutral command for waking one Team Agent.
// Durable state remains in ProjectFlow/TaskFlow; transports only deliver it.
type Assignment struct {
	EventID   string
	EventType string
	UserID    string
	TeamID    string
	RoomID    string
	ProjectID string
	TaskID    string
	// SessionKey is a stable workflow conversation identity. EventID remains
	// the per-delivery idempotency key and must not fragment Agent context.
	SessionKey    string
	CallerAgentID string
	TargetAgentID string
	Prompt        string
}

// TeamTransport dispatches an assignment through a local Agent runtime or an
// external bus such as Matrix. Implementations provide at-least-once delivery;
// business idempotency is enforced by the state machine and outbox.
type TeamTransport interface {
	Dispatch(ctx context.Context, assignment Assignment) (string, error)
}
