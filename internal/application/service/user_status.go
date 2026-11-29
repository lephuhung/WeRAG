package service

import (
	"context"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// SetUserActive locks or unlocks an account through the repository's
// transactional guard (no self-lock, never the last active SuperAdmin).
// Locking revokes every token the account holds — also when the account
// was already locked, so a retry cleans up after a failed revoke. Access
// JWTs already handed out stop working on their next request anyway:
// ValidateToken loads the user and refuses an inactive one.
func (s *userService) SetUserActive(ctx context.Context, userID, actorID string, active bool) (*types.User, bool, error) {
	user, changed, err := s.userRepo.SetUserActive(ctx, userID, actorID, active)
	if err != nil {
		return nil, false, err
	}
	if !active && s.tokenRepo != nil {
		if err := s.tokenRepo.RevokeTokensByUserID(ctx, userID); err != nil {
			// The lock itself holds: ValidateToken / RefreshToken refuse the
			// inactive row and revoke again on the next attempt.
			logger.Warnf(ctx, "[admin] revoke tokens of locked user %s: %v", userID, err)
		}
	}
	return user, changed, nil
}

// MarkEmailVerified confirms an account's address on a SuperAdmin's word.
func (s *userService) MarkEmailVerified(ctx context.Context, userID string) (*types.User, bool, error) {
	return s.userRepo.MarkEmailVerified(ctx, userID, time.Now())
}
