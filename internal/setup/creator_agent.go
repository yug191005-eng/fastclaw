package setup

import (
	"context"
	"errors"

	"github.com/fastclaw-ai/fastclaw/internal/creator"
)

// ensureCreatorAgent eagerly provisions the per-user built-in Creator on
// registration/login/admin-created accounts. UserSpace loading repeats the
// same idempotent check so historical users and non-browser auth paths are
// covered as well.
func (s *Server) ensureCreatorAgent(ctx context.Context, userID string) error {
	if s == nil || s.dataStore == nil {
		return errors.New("Agent Creator store is not configured")
	}
	_, created, err := creator.Ensure(ctx, s.dataStore, userID)
	if err != nil {
		return err
	}
	if created {
		s.invalidateUser(userID)
	}
	return nil
}
